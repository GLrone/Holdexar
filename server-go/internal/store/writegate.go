package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"holdexar/hostkit"
)

type WritePriority int

const (
	PriorityInteractive WritePriority = 0
	PriorityBackground  WritePriority = 10
)

func (p WritePriority) queueIndex() (int, error) {
	switch p {
	case PriorityInteractive:
		return 0, nil
	case PriorityBackground:
		return 1, nil
	}
	return 0, fmt.Errorf("未知的写优先级 %d", int(p))
}

func (p WritePriority) label() string {
	switch p {
	case PriorityInteractive:
		return "交互"
	case PriorityBackground:
		return "后台"
	}
	return fmt.Sprintf("优先级%d", int(p))
}

func (p WritePriority) pyName() string {
	if p == PriorityInteractive {
		return "INTERACTIVE"
	}
	return "BACKGROUND"
}

const (
	defaultWaitTimeout = 60 * time.Second
	defaultLockTimeout = 60 * time.Second
	defaultHoldWarn    = 5 * time.Second
	lockPollInterval   = 25 * time.Millisecond

	// 两类队列都有积压时，交互侧连续授权上限；此后必须移交一个后台请求。
	// 后台份额下界 = 1/(interactiveBurst+1)，结构性防饿死；无竞争时单类不受限。
	defaultInteractiveBurst = 16

	// WAL 自修剪：持续并发读会阻止检查点重置使 WAL 无界增长；
	// 闸周期检查尺寸，超阈值即用非阻塞 TRUNCATE 检查点抢读者空档收敛。
	defaultWalTrimThreshold = 64 << 20
	defaultWalTrimInterval  = 10 * time.Second
)

type writeReq struct {
	seq      uint64
	priority WritePriority
	queue    int
	reply    chan *Lease
	reject   chan error
}

var (
	ErrWritesPaused = errors.New("数据库正在整理，写入暂不可用")
	ErrWritesBusy   = errors.New("数据库正在写入，写入暂不可用")
	ErrGateClosed   = errors.New("数据库写闸已关闭")
)

// Lease 写者位凭证，持有人须显式调用 Done 释放。
type Lease struct {
	gate   *WriteGate
	seq    uint64
	file   *os.File
	cached bool
	done   sync.Once
}

func (l *Lease) Done() {
	l.done.Do(func() {
		if l.file != nil {
			if l.cached {
				l.gate.releaseProcessLock(l.file)
			} else {
				unlockFile(l.file)
			}
			l.file = nil
		}
		if l.gate.closedCh == nil {
			l.gate.doneCh <- l.seq
			return
		}
		select {
		case l.gate.doneCh <- l.seq:
		case <-l.gate.closedCh:
		}
	})
}

// WriteGate 单 Actor 单写者闸：交互与后台双队列加权轮转（交互连发上限、后台强制份额），
// 持闸期间同步持有跨进程文件锁；内置 WAL 尺寸看门狗周期自修剪。
type WriteGate struct {
	db       *sql.DB
	dbPath   string
	lockPath string

	reqCh              chan *writeReq
	doneCh             chan uint64
	abortCh            chan uint64
	warnCh             chan uint64
	pauseCh            chan chan error
	resumeCh           chan struct{}
	diagCh             chan chan map[string]any
	closedCh           chan struct{}
	doneRun            chan struct{}
	doneWatchdog       chan struct{}
	cancelWatchdog     context.CancelFunc
	closeOnce          sync.Once
	seq                atomic.Uint64
	waitingInteractive atomic.Int64
	waitingBackground  atomic.Int64

	lockMu   sync.Mutex
	lockFile *os.File

	waitTimeout      time.Duration
	lockTimeout      time.Duration
	holdWarnAfter    time.Duration
	interactiveBurst int
	walTrimThreshold int64
	walTrimInterval  time.Duration
	warnFn           func(format string, args ...any)
}

func NewWriteGate(db *sql.DB, dbPath string) *WriteGate {
	return newWriteGate(db, dbPath, defaultWalTrimThreshold, defaultWalTrimInterval)
}

func newWriteGate(db *sql.DB, dbPath string, walTrimThreshold int64, walTrimInterval time.Duration) *WriteGate {
	watchdogCtx, cancelWatchdog := context.WithCancel(context.Background())
	g := &WriteGate{
		db:               db,
		dbPath:           dbPath,
		lockPath:         processWriteLockPath(dbPath),
		reqCh:            make(chan *writeReq),
		doneCh:           make(chan uint64),
		abortCh:          make(chan uint64),
		warnCh:           make(chan uint64, 1),
		pauseCh:          make(chan chan error),
		resumeCh:         make(chan struct{}, 1),
		diagCh:           make(chan chan map[string]any),
		closedCh:         make(chan struct{}),
		doneRun:          make(chan struct{}),
		doneWatchdog:     make(chan struct{}),
		cancelWatchdog:   cancelWatchdog,
		waitTimeout:      defaultWaitTimeout,
		lockTimeout:      defaultLockTimeout,
		holdWarnAfter:    defaultHoldWarn,
		interactiveBurst: defaultInteractiveBurst,
		walTrimThreshold: walTrimThreshold,
		walTrimInterval:  walTrimInterval,
		warnFn:           func(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) },
	}
	go g.run()
	go g.trimWALWatchdog(watchdogCtx)
	return g
}

// Close 幂等停止写闸后台调度与 WAL 看门狗并等待退出。
func (g *WriteGate) Close() {
	if g == nil {
		return
	}
	g.closeOnce.Do(func() {
		if g.cancelWatchdog != nil {
			g.cancelWatchdog()
		}
		if g.closedCh != nil {
			close(g.closedCh)
		}
	})
	if g.doneRun != nil {
		<-g.doneRun
	}
	if g.doneWatchdog != nil {
		<-g.doneWatchdog
	}
	g.closeCachedLock()
}

// trimWALWatchdog 周期检查 WAL 尺寸，超阈值即经 TruncateWAL 非阻塞抢读者空档收敛；
// 闸忙或读者活跃时静默跳过，等下一轮。
func (g *WriteGate) trimWALWatchdog(ctx context.Context) {
	defer close(g.doneWatchdog)
	ticker := time.NewTicker(g.walTrimInterval)
	defer ticker.Stop()
	failed := 0
	for {
		select {
		case <-g.closedCh:
			return
		case <-ticker.C:
		}
		size, err := walSize(g.dbPath + "-wal")
		if err != nil || size < g.walTrimThreshold {
			failed = 0
			continue
		}
		result, err := g.TruncateWAL(ctx, g.dbPath)
		if errors.Is(err, ErrGateClosed) || ctx.Err() != nil {
			return
		}
		if err != nil {
			failed++
		} else if busy, _ := result["busy"].(bool); busy {
			failed++
		} else if _, skipped := result["skipped"]; skipped {
			continue
		} else {
			failed = 0
		}
		if failed == 3 {
			g.warnFn("WAL 已达 %.1f MB 且连续三轮修剪失败（读活跃或闸忙），将继续按 %v 周期重试",
				float64(size)/1e6, g.walTrimInterval)
		}
	}
}

// processWriteLockPath 在系统临时目录按规范化绝对路径 SHA-256 前缀生成跨进程锁路径。
func processWriteLockPath(dbPath string) string {
	return hostkit.ProcessWriteLockPath(dbPath)
}

func (g *WriteGate) run() {
	defer close(g.doneRun)
	var queues [2][]*writeReq
	var owner *writeReq
	var holdStart time.Time
	var holdTimer *time.Timer
	var warned bool
	var paused bool
	var interactiveStreak int

	grant := func(req *writeReq) {
		if holdTimer != nil {
			holdTimer.Stop()
		}
		owner = req
		holdStart = time.Now()
		warned = false
		holdTimer = time.AfterFunc(g.holdWarnAfter, func() {
			select {
			case g.warnCh <- req.seq:
			case <-g.closedCh:
			}
		})
		req.reply <- &Lease{gate: g, seq: req.seq}
	}

	clearOwner := func() {
		if holdTimer != nil {
			holdTimer.Stop()
			holdTimer = nil
		}
		owner = nil
	}

	handoff := func() {
		interactive, background := len(queues[0]), len(queues[1])
		if interactive == 0 && background == 0 {
			return
		}
		// 两类都有积压时按加权轮转：交互连发未达上限先交互，否则强制移交后台；
		// 仅一类积压时自由服务（无竞争不做人为限速）。
		if interactive > 0 && (background == 0 || interactiveStreak < g.interactiveBurst) {
			req := queues[0][0]
			queues[0] = queues[0][1:]
			g.waitingInteractive.Store(int64(len(queues[0])))
			interactiveStreak++
			grant(req)
			return
		}
		req := queues[1][0]
		queues[1] = queues[1][1:]
		g.waitingBackground.Store(int64(len(queues[1])))
		interactiveStreak = 0
		grant(req)
	}

	syncWaitCounts := func() {
		g.waitingInteractive.Store(int64(len(queues[0])))
		g.waitingBackground.Store(int64(len(queues[1])))
	}

	for {
		select {
		case reply := <-g.pauseCh:
			if paused {
				reply <- ErrWritesPaused
			} else if owner != nil || len(queues[0]) > 0 || len(queues[1]) > 0 {
				reply <- ErrWritesBusy
			} else {
				paused = true
				reply <- nil
			}
		case <-g.resumeCh:
			paused = false
		case req := <-g.reqCh:
			if paused {
				req.reject <- ErrWritesPaused
				continue
			}
			// 写者位空出且无人排队才直接授予，后来者不得插队；无竞争不计连发
			if owner == nil && len(queues[0]) == 0 && len(queues[1]) == 0 {
				interactiveStreak = 0
				grant(req)
			} else {
				queues[req.queue] = append(queues[req.queue], req)
				syncWaitCounts()
			}
		case seq := <-g.doneCh:
			if owner != nil && owner.seq == seq {
				clearOwner()
				handoff()
			}
		case seq := <-g.abortCh:
			if owner != nil && owner.seq == seq {
				// 排队者放弃前已被授权：代为释放并移交，防写者位悬空
				clearOwner()
				handoff()
				continue
			}
			for i := 0; i < len(queues); i++ {
				for j, r := range queues[i] {
					if r.seq == seq {
						queues[i] = append(queues[i][:j], queues[i][j+1:]...)
						syncWaitCounts()
						break
					}
				}
			}
		case seq := <-g.warnCh:
			if owner != nil && owner.seq == seq && !warned {
				warned = true
				g.warnFn("%s写事务占用写锁已超过 %v 秒仍未释放",
					owner.priority.label(), time.Since(holdStart).Round(100*time.Millisecond))
			}
		case reply := <-g.diagCh:
			snap := map[string]any{
				"busy":                owner != nil,
				"depth":               0,
				"owner_priority":      nil,
				"owner_label":         nil,
				"waiting_interactive": len(queues[0]),
				"waiting_background":  len(queues[1]),
				"interactive_streak":  interactiveStreak,
				"interactive_burst":   g.interactiveBurst,
			}
			if owner != nil {
				snap["depth"] = 1
				snap["owner_priority"] = owner.priority.pyName()
			}
			reply <- snap
		case <-g.closedCh:
			clearOwner()
			for i := range queues {
				for _, r := range queues[i] {
					r.reject <- ErrGateClosed
				}
				queues[i] = nil
			}
			syncWaitCounts()
			return
		}
	}
}

// Acquire 依次取得进程内写者位与跨进程文件锁（不可重入，须显式 Done）。
func (g *WriteGate) Acquire(ctx context.Context, priority WritePriority) (*Lease, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	qi, err := priority.queueIndex()
	if err != nil {
		return nil, err
	}
	req := &writeReq{
		seq:      g.seq.Add(1),
		priority: priority,
		queue:    qi,
		reply:    make(chan *Lease, 1),
		reject:   make(chan error, 1),
	}
	select {
	case g.reqCh <- req:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-g.closedCh:
		return nil, ErrGateClosed
	}
	timer := time.NewTimer(g.waitTimeout)
	defer timer.Stop()
	select {
	case lease := <-req.reply:
		// 进程内授权在前、跨进程锁在后；锁取不得则交还写者位
		f, lerr := g.acquireProcessLock(ctx)
		if lerr != nil {
			lease.Done()
			return nil, lerr
		}
		lease.file = f
		lease.cached = true
		return lease, nil
	case err := <-req.reject:
		return nil, err
	case <-timer.C:
		return nil, g.abandon(req, errors.New("等待数据库写入超时"))
	case <-ctx.Done():
		return nil, g.abandon(req, ctx.Err())
	case <-g.closedCh:
		return nil, g.abandon(req, ErrGateClosed)
	}
}

// PauseWrites 仅在未暂停且空闲无排队时进入维护窗口拒绝新写（直到 ResumeWrites）；
// 已暂停返回 ErrWritesPaused，持闸或有排队返回 ErrWritesBusy。
func (g *WriteGate) PauseWrites(ctx context.Context) error {
	reply := make(chan error, 1)
	select {
	case g.pauseCh <- reply:
	case <-ctx.Done():
		return ctx.Err()
	case <-g.closedCh:
		return ErrGateClosed
	}
	select {
	case err := <-reply:
		if err == nil {
			g.closeCachedLock()
		}
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-g.closedCh:
		return ErrGateClosed
	}
}

func (g *WriteGate) WaitingBackground() int {
	if g == nil {
		return 0
	}
	return int(g.waitingBackground.Load())
}

func (g *WriteGate) ResumeWrites() {
	select {
	case g.resumeCh <- struct{}{}:
	default:
	}
}

// CloseDB 关闭写闸持有的写连接池，供恢复替换主库前释放全部句柄。
func (g *WriteGate) CloseDB() error {
	if g == nil {
		return nil
	}
	g.closeCachedLock()
	if g.db == nil {
		return nil
	}
	return g.db.Close()
}

// LockProcessWrite 获取与写闸同源的跨进程写锁文件（供停写维护窗口内独占操作使用）。
func (g *WriteGate) LockProcessWrite(ctx context.Context) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	f, err := lockFile(g.lockPath, g.lockTimeout, ctx)
	if err != nil {
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() { unlockFile(f) })
	}, nil
}

// Diagnostics 返回写闸与连接池诊断快照（owner_label 恒 nil；ctx 取消返回 nil）。
func (g *WriteGate) Diagnostics(ctx context.Context) map[string]any {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil
	}
	reply := make(chan map[string]any, 1)
	select {
	case g.diagCh <- reply:
	case <-ctx.Done():
		return nil
	case <-g.closedCh:
		return nil
	}
	select {
	case snap := <-reply:
		var stats sql.DBStats
		if g.db != nil {
			stats = g.db.Stats()
		}
		overflow := 0
		if stats.MaxOpenConnections > 0 {
			overflow = stats.OpenConnections - stats.MaxOpenConnections
		}
		snap["pool"] = map[string]any{
			"type":       "*sql.DB",
			"status":     fmt.Sprintf("Pool size: %d  Connections in pool: %d  Current Overflow: %d  Current Checked out connections: %d", stats.MaxOpenConnections, stats.Idle, overflow, stats.InUse),
			"size":       stats.MaxOpenConnections,
			"checkedOut": stats.InUse,
			"checkedIn":  stats.Idle,
			"overflow":   overflow,
		}
		return snap
	case <-ctx.Done():
		return nil
	case <-g.closedCh:
		return nil
	}
}

// abandon 通知 Actor 按 seq 退队并回收竞态下已授予的凭证。
func (g *WriteGate) abandon(req *writeReq, cause error) error {
	select {
	case g.abortCh <- req.seq:
	case <-g.closedCh:
	}
	select {
	case lease := <-req.reply:
		lease.Done()
	default:
	}
	return cause
}

// WithWrite 以 BEGIN IMMEDIATE 独占执行 fn（报错或 panic 自动回滚）；fn 不得自管事务。
func (g *WriteGate) WithWrite(ctx context.Context, priority WritePriority, fn func(*sql.Conn) error) error {
	lease, err := g.Acquire(ctx, priority)
	if err != nil {
		return err
	}
	defer lease.Done()
	conn, err := g.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("获取数据库写连接失败: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("开启写事务失败: %w", err)
	}
	open := true
	defer func() {
		if open {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	if err := fn(conn); err != nil {
		return err
	}
	// fn 成功后提交不可取消：COMMIT 若随 ctx 取消会「报错但可能已提交」，结果不可判；
	// 提交一旦开始必须走到底，取消语义只作用于排队与执行段。
	if _, err := conn.ExecContext(context.WithoutCancel(ctx), "COMMIT"); err != nil {
		return fmt.Errorf("提交写事务失败: %w", err)
	}
	open = false
	return nil
}

func openLockHandle(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("跨进程写锁文件打开失败: %w", err)
	}
	if info, serr := f.Stat(); serr == nil && info.Size() == 0 {
		if _, werr := f.Write([]byte{0}); werr != nil {
			f.Close()
			return nil, fmt.Errorf("跨进程写锁文件初始化失败: %w", werr)
		}
	}
	return f, nil
}

func lockOpenHandle(f *os.File, timeout time.Duration, ctx context.Context) error {
	deadline := time.Now().Add(timeout)
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		if err := lockFileExclusive(f); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("等待数据库写入超时")
		}
		if timer == nil {
			timer = time.NewTimer(lockPollInterval)
		} else {
			timer.Reset(lockPollInterval)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (g *WriteGate) acquireProcessLock(ctx context.Context) (*os.File, error) {
	g.lockMu.Lock()
	f := g.lockFile
	if f == nil {
		var err error
		f, err = openLockHandle(g.lockPath)
		if err != nil {
			g.lockMu.Unlock()
			return nil, err
		}
		g.lockFile = f
	}
	g.lockMu.Unlock()
	if err := lockOpenHandle(f, g.lockTimeout, ctx); err != nil {
		return nil, err
	}
	return f, nil
}

func (g *WriteGate) releaseProcessLock(f *os.File) {
	g.lockMu.Lock()
	if g.lockFile == f && f != nil {
		unlockFileExclusive(f)
	}
	g.lockMu.Unlock()
}

func (g *WriteGate) closeCachedLock() {
	g.lockMu.Lock()
	f := g.lockFile
	g.lockFile = nil
	g.lockMu.Unlock()
	if f != nil {
		_ = f.Close()
	}
}

// lockFile 在系统临时目录创建锁文件并按 25ms 轮询非阻塞独占锁（依赖临时目录本地盘支持文件锁）。
func lockFile(path string, timeout time.Duration, ctx context.Context) (*os.File, error) {
	f, err := openLockHandle(path)
	if err != nil {
		return nil, err
	}
	if err := lockOpenHandle(f, timeout, ctx); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func unlockFile(f *os.File) {
	unlockFileExclusive(f)
	_ = f.Close()
}
