// 所有库写必须经 WriteGate；闸内禁止网络与文件 IO。
package dbwriter

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

const (
	batchWriteChunk   = 300 // 一段事务最多写入的款数：写者位按段交还，交互写可在段间插入
	insertChunkRows   = 2000
	missingMaxRetries = 5 // 连续「真实响应缺价」次数上限，穷尽转 blocked

	// 写闸积压背压：后台排队超阈值时按深度线性退避，降速不丢数据。
	backpressureDepth = 32
	backpressureStep  = 50 * time.Millisecond
	backpressureCap   = 2 * time.Second
)

var BeijingLoc = timeutil.ZoneUTC8

func FormatNaive(t time.Time) string {
	return timeutil.FormatMicro(t)
}

var backpressureActive atomic.Bool

type Writer struct {
	DB       *sql.DB
	Gate     *store.WriteGate
	Now      func() time.Time // 北京挂钟；缺省 UTC+8 固定偏移
	EventKey func(time.Time) *string
	FxRates  map[string]float64
	Log      func(format string, args ...any)
	// SeriesOverrides 由宿主在闸外装填，派生链闸内不做文件 IO。
	SeriesOverrides map[string][]int64
	SkipDerived     bool
	Diag            func(context.Context) map[string]any
	onWriteGate     func()
}

func NewWriter(db *sql.DB, gate *store.WriteGate) *Writer {
	return &Writer{
		DB:   db,
		Gate: gate,
		Now:  timeutil.Now,
		Log:  func(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) },
	}
}

// LoadFxRates 刷新汇率缓存（Query 失败清空缓存，缺汇率时仅 CNY=1.0 生效）。
func (w *Writer) LoadFxRates(ctx context.Context) error {
	rows, err := w.DB.QueryContext(ctx, "SELECT currency_code, rate_to_cny FROM fx_rates")
	if err != nil {
		w.FxRates = map[string]float64{}
		return fmt.Errorf("加载汇率失败: %w", err)
	}
	defer rows.Close()
	rates := map[string]float64{}
	for rows.Next() {
		var cc string
		var rate float64
		if err := rows.Scan(&cc, &rate); err != nil {
			return fmt.Errorf("汇率行读取失败: %w", err)
		}
		rates[cc] = rate
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("汇率遍历失败: %w", err)
	}
	w.FxRates = rates
	return nil
}

// UpsertTaskBatch 按 batchWriteChunk 分段过写闸提交（段前按积压退避，段间交还写者位）；
// 段体失败时本段回退 writeChunkSlow。
func (w *Writer) UpsertTaskBatch(ctx context.Context, entries []BatchEntry) ([]bool, error) {
	results, _, err := w.UpsertBatchWithAux(ctx, entries, AuxBatch{})
	return results, err
}

// UpsertBatchWithAux 将批量游戏价格与附属写库合并提交：entries 的末段（或全部 <= batchWriteChunk 时整批）
// 与 aux 在同一次 WriteGate.WithWrite 事务内落盘并一次 COMMIT，保持各子项 savepoint 隔离语义。
func (w *Writer) UpsertBatchWithAux(ctx context.Context, entries []BatchEntry, aux AuxBatch) ([]bool, AuxResult, error) {
	results := make([]bool, len(entries))
	var auxOut AuxResult
	prep, prepErr := prepareAux(aux)
	if prepErr != nil {
		auxOut.WriteErr = prepErr
		if len(entries) == 0 {
			return results, auxOut, nil
		}
		prep = nil
	}
	if len(entries) == 0 {
		if prep == nil {
			return results, auxOut, nil
		}
		return results, w.commitAuxStandalone(ctx, prep), nil
	}
	for start := 0; start < len(entries); start += batchWriteChunk {
		end := min(start+batchWriteChunk, len(entries))
		chunk := entries[start:end]
		var chunkAux *preparedAux
		if end == len(entries) {
			chunkAux = prep
		}
		w.backpressurePace(ctx)
		ok, degraded, chunkAuxRes, err := w.writeChunkWithAux(ctx, chunk, chunkAux)
		if err != nil {
			if chunkAux != nil {
				auxOut = chunkAuxRes
			} else if prep != nil {
				auxOut.WriteErr = err
				if keys := allMissingKeys(prep); len(keys) > 0 {
					auxOut.MissingErr = &RegionStatusWriteError{Pairs: sortMissingKeys(keys)}
				}
			}
			if prep != nil && prep.tagsErr != nil && auxOut.TagsErr == nil {
				auxOut.TagsErr = prep.tagsErr
			}
			return nil, auxOut, err
		}
		if degraded {
			slow, slowAuxRes, err := w.writeChunkSlowWithAux(ctx, chunk, chunkAux)
			if err != nil {
				return nil, slowAuxRes, err
			}
			copy(results[start:], slow)
			if chunkAux != nil {
				auxOut = slowAuxRes
			}
			continue
		}
		copy(results[start:], ok)
		if chunkAux != nil {
			auxOut = chunkAuxRes
		}
	}
	if prep != nil && prep.tagsErr != nil && auxOut.TagsErr == nil {
		auxOut.TagsErr = prep.tagsErr
	}
	return results, auxOut, nil
}

func (w *Writer) waitingBackgroundDepth(ctx context.Context) int {
	if w.Diag != nil {
		switch v := w.Diag(ctx)["waiting_background"].(type) {
		case int:
			return v
		case int64:
			return int(v)
		case float64:
			return int(v)
		}
		return 0
	}
	if w.Gate == nil {
		return 0
	}
	return w.Gate.WaitingBackground()
}

func (w *Writer) backpressurePace(ctx context.Context) {
	depth := w.waitingBackgroundDepth(ctx)
	if depth <= backpressureDepth {
		if backpressureActive.CompareAndSwap(true, false) {
			w.Log("写库积压回落，抓取提交恢复正常节奏 │ 积压段数=%d", depth)
		}
		return
	}
	if backpressureActive.CompareAndSwap(false, true) {
		w.Log("写库积压 %d 段，抓取提交自行放慢（背压生效） │ 积压段数=%d", depth, depth)
	}
	sleep := min(time.Duration(depth-backpressureDepth)*backpressureStep, backpressureCap)
	timer := time.NewTimer(sleep)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func (w *Writer) writeChunkWithAux(ctx context.Context, entries []BatchEntry, aux *preparedAux) ([]bool, bool, AuxResult, error) {
	var auxOut AuxResult
	results := make([]bool, len(entries))
	for i := range results {
		results[i] = true
	}
	var entryErr error
	err := w.withBackgroundWrite(ctx, func(conn *sql.Conn) error {
		if err := w.writeChunkTx(ctx, conn, entries); err != nil {
			entryErr = err
			return err
		}
		if aux != nil {
			auxOut = AuxResult{}
			return w.commitAuxInTx(ctx, conn, aux, &auxOut, true)
		}
		return nil
	})
	if err != nil {
		if entryErr != nil {
			w.Log("价格批量写段失败，整段作废（%d 款）: %v", len(entries), entryErr)
			for i := range results {
				results[i] = false
			}
			return results, true, AuxResult{}, nil
		}
		if aux != nil {
			if auxOut.WriteErr == nil {
				auxOut.WriteErr = err
			}
			if keys := allMissingKeys(aux); len(keys) > 0 {
				auxOut.MissingErr = &RegionStatusWriteError{Pairs: sortMissingKeys(keys)}
			}
		}
		return nil, false, auxOut, err
	}
	return results, false, auxOut, nil
}

func (w *Writer) writeChunkTx(ctx context.Context, conn *sql.Conn, entries []BatchEntry) error {
	okIDs := make([]int64, 0, len(entries))
	for _, e := range entries {
		if e.Game.AppID != 0 {
			okIDs = append(okIDs, e.Game.AppID)
		}
	}

	known, latest, err := queryBaselines(ctx, conn, entries)
	if err != nil {
		return fmt.Errorf("基线查询失败: %w", err)
	}

	var catalogBefore map[int64]derived.CatalogRow
	if len(okIDs) > 0 {
		if catalogBefore, err = derived.CatalogInputs(ctx, conn, okIDs); err != nil {
			return fmt.Errorf("派生目录快照读取失败: %w", err)
		}
	}

	// 缺失免费态字段的行保留库内已有标记，按列形状分两组写入。
	var freeRows, plainRows []gameRowValues
	type entryPlan struct {
		entry    *BatchEntry
		now      time.Time
		eventKey *string
	}
	plans := make([]entryPlan, len(entries))
	eventKeys := map[string]*string{}
	for i := range entries {
		e := &entries[i]
		row := w.normalizeGame(e.Game, e.Prices)
		if row.hasFree {
			freeRows = append(freeRows, row)
		} else {
			plainRows = append(plainRows, row)
		}
		ek, cached := eventKeys[row.updatedAt]
		if !cached {
			if w.EventKey != nil {
				ek = w.EventKey(row.nowTime)
			}
			eventKeys[row.updatedAt] = ek
		}
		plans[i] = entryPlan{entry: e, now: row.nowTime, eventKey: ek}
	}

	if len(freeRows) > 0 {
		if err := upsertGames(ctx, conn, freeRows, true); err != nil {
			return fmt.Errorf("游戏元数据写入失败: %w", err)
		}
	}
	if len(plainRows) > 0 {
		if err := upsertGames(ctx, conn, plainRows, false); err != nil {
			return fmt.Errorf("游戏元数据写入失败: %w", err)
		}
	}

	var allCurrent []currentRow
	var allHistory []historyRow
	var allCatalog []subCatalogRow
	okGroups := map[string][]int64{}
	degradedGroups := map[string][]int64{}
	noOptionsGroups := map[string][]int64{}
	okRegionSets := map[string]map[string]bool{}
	degradedRegionSets := map[string]map[string]bool{}
	noOptionsRegionSets := map[string]map[string]bool{}
	for _, p := range plans {
		if len(p.entry.Prices) == 0 {
			continue
		}
		cur, hist, cat, okRegions, degradedRegions := w.planPriceRows(
			p.entry.Prices,
			baseline{known: known[p.entry.Game.AppID], latest: latest[p.entry.Game.AppID]},
			p.now, p.eventKey,
		)
		allCurrent = append(allCurrent, cur...)
		allHistory = append(allHistory, hist...)
		allCatalog = append(allCatalog, cat...)
		if len(okRegions) > 0 {
			key := regionSetKey(okRegions)
			okGroups[key] = append(okGroups[key], p.entry.Game.AppID)
			okRegionSets[key] = okRegions
		}
		if len(degradedRegions) > 0 {
			key := regionSetKey(degradedRegions)
			degradedGroups[key] = append(degradedGroups[key], p.entry.Game.AppID)
			degradedRegionSets[key] = degradedRegions
		}
		if noOptRegions := collectNoOptionsRegions(cur); len(noOptRegions) > 0 {
			key := regionSetKey(noOptRegions)
			noOptionsGroups[key] = append(noOptionsGroups[key], p.entry.Game.AppID)
			noOptionsRegionSets[key] = noOptRegions
		}
	}

	if len(allCatalog) > 0 {
		if err := upsertSubCatalog(ctx, conn, allCatalog); err != nil {
			return fmt.Errorf("版本账本写入失败: %w", err)
		}
	}

	if len(allCurrent) > 0 {
		if err := upsertCurrentPrices(ctx, conn, allCurrent); err != nil {
			return fmt.Errorf("现价写入失败: %w", err)
		}
		// 按「ok 区集合相同的款」分组清零 fail_count，避免 appid×区笛卡尔积误清。
		for _, key := range sortedKeys(okGroups) {
			if err := clearFailCount(ctx, conn, okGroups[key], okRegionSets[key]); err != nil {
				return fmt.Errorf("欠账清账失败: %w", err)
			}
		}
		// 降级行经 bump 递增 fail_count（常规 upsert 不带 fail_count 防误清）。
		for _, key := range sortedKeys(degradedGroups) {
			if err := bumpMissingLedger(ctx, conn, degradedGroups[key], degradedRegionSets[key]); err != nil {
				return fmt.Errorf("欠账结转失败: %w", err)
			}
		}
		for _, key := range sortedKeys(noOptionsGroups) {
			if err := bumpNoOptionsLedger(ctx, conn, noOptionsGroups[key], noOptionsRegionSets[key]); err != nil {
				return fmt.Errorf("无单独选项欠账结转失败: %w", err)
			}
		}
	}

	if len(allHistory) > 0 {
		if err := upsertHistory(ctx, conn, allHistory); err != nil {
			return fmt.Errorf("价格历史写入失败: %w", err)
		}
	}

	// 复活清标包在 SAVEPOINT 中，失败仅回滚清标不拖垮主段。
	if _, err := conn.ExecContext(ctx, "SAVEPOINT hx_clear_removed"); err != nil {
		return fmt.Errorf("收尾保存点建立失败: %w", err)
	}
	if _, err := clearRemovedMarks(ctx, conn, okIDs); err != nil {
		_, _ = conn.ExecContext(context.Background(),
			"ROLLBACK TO SAVEPOINT hx_clear_removed")
		_, _ = conn.ExecContext(context.Background(),
			"RELEASE SAVEPOINT hx_clear_removed")
	} else if _, err := conn.ExecContext(ctx, "RELEASE SAVEPOINT hx_clear_removed"); err != nil {
		return fmt.Errorf("收尾保存点释放失败: %w", err)
	}
	// 派生列维护与批写同事务执行，SeriesOverrides 由宿主闸外装填。
	if len(okIDs) > 0 {
		derived.SetClock(w.Now)
		if _, err := derived.UpdatePriceDerived(ctx, conn, okIDs, derived.Options{
			Now:           w.Now(),
			Overrides:     w.SeriesOverrides,
			History:       true,
			CatalogBefore: catalogBefore,
		}); err != nil {
			return fmt.Errorf("派生列维护失败: %w", err)
		}
	}
	return nil
}

type RegionPair struct {
	AppID      int64
	RegionCode string
}

type RegionStatusWriteError struct {
	Pairs []RegionPair
}

func (e *RegionStatusWriteError) Error() string {
	return fmt.Sprintf("地区数据未能保存：%d 项", len(e.Pairs))
}

func prepareMissingOrder(pairs []RegionPair) []missingKey {
	if len(pairs) == 0 {
		return nil
	}
	seen := map[missingKey]bool{}
	order := make([]missingKey, 0, len(pairs))
	for _, p := range pairs {
		cc := strings.ToUpper(p.RegionCode)
		k := missingKey{p.AppID, cc}
		if seen[k] {
			continue
		}
		seen[k] = true
		order = append(order, k)
	}
	return order
}

// MarkRegionStatusMissingBatch 批量记 missing 欠账：保留原价与 last_success_at，传输失败不递增 fail_count，同批按 (appid,区) 去重。
func (w *Writer) MarkRegionStatusMissingBatch(ctx context.Context, pairs []RegionPair) (int, error) {
	if len(pairs) == 0 {
		return 0, nil
	}
	nowStr := FormatNaive(w.Now())
	order := prepareMissingOrder(pairs)
	err := w.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		return markMissingBatch(ctx, conn, order, nowStr)
	})
	if err != nil {
		return 0, &RegionStatusWriteError{Pairs: sortMissingKeys(order)}
	}
	return len(order), nil
}

// AuxBatch 聚合单批爬取的非价格附属落库（非游戏类型、清缺失标记、标签、捆绑包发现、缺失记账），
// 通过一次 WriteGate 事务提交以消除多轮写锁与 COMMIT 往返。
type AuxBatch struct {
	Types        map[int64]string
	ClearMissing []RegionPair
	Tags         map[int64][][2]int64
	Discoveries  []BundleDiscovery
	Missing      []RegionPair
	NoPrice      []RegionPair
}

type AuxResult struct {
	WriteErr   error
	TagsErr    error
	BundleErr  error
	MissingErr error
}

func (aux AuxBatch) isEmpty() bool {
	return len(aux.Types) == 0 && len(aux.ClearMissing) == 0 && len(aux.Tags) == 0 && len(aux.Discoveries) == 0 && len(aux.Missing) == 0 && len(aux.NoPrice) == 0
}

type preparedAux struct {
	typesRaw     string
	typesIDs     []int64
	clearRaw     string
	clearIDs     []int64
	cleanClear   []RegionPair
	tagsIDsRaw   string
	tagsRaw      string
	hasTags      bool
	tagsNonEmpty bool
	discoveries  []BundleDiscovery
	missing      []missingKey
	noPrice      []missingKey
	tagsErr      error
}

func allMissingKeys(p *preparedAux) []missingKey {
	if p == nil || (len(p.missing) == 0 && len(p.noPrice) == 0) {
		return nil
	}
	if len(p.noPrice) == 0 {
		return p.missing
	}
	if len(p.missing) == 0 {
		return p.noPrice
	}
	out := make([]missingKey, 0, len(p.missing)+len(p.noPrice))
	out = append(out, p.missing...)
	out = append(out, p.noPrice...)
	return out
}

func prepareAux(aux AuxBatch) (*preparedAux, error) {
	if aux.isEmpty() {
		return nil, nil
	}
	typesRaw, typesIDs, err := prepareNonGameTypes(aux.Types)
	if err != nil {
		return nil, err
	}
	clearRaw, clearIDs, cleanClear, err := prepareClearMissing(aux.ClearMissing)
	if err != nil {
		return nil, err
	}
	tagsIDsRaw, tagsRaw, hasTags, tagsErr := prepareUpsertTags(aux.Tags)
	return &preparedAux{
		typesRaw:     typesRaw,
		typesIDs:     typesIDs,
		clearRaw:     clearRaw,
		clearIDs:     clearIDs,
		cleanClear:   cleanClear,
		tagsIDsRaw:   tagsIDsRaw,
		tagsRaw:      tagsRaw,
		hasTags:      hasTags,
		tagsNonEmpty: len(aux.Tags) > 0,
		discoveries:  aux.Discoveries,
		missing:      prepareMissingOrder(aux.Missing),
		noPrice:      prepareMissingOrder(aux.NoPrice),
		tagsErr:      tagsErr,
	}, nil
}

func (w *Writer) CommitAuxBatch(ctx context.Context, aux AuxBatch) AuxResult {
	_, auxRes, _ := w.UpsertBatchWithAux(ctx, nil, aux)
	return auxRes
}

func (w *Writer) withBackgroundWrite(ctx context.Context, fn func(*sql.Conn) error) error {
	if w.onWriteGate != nil {
		w.onWriteGate()
	}
	return w.Gate.WithWrite(ctx, store.PriorityBackground, fn)
}

func (w *Writer) commitAuxStandalone(ctx context.Context, aux *preparedAux) AuxResult {
	var out AuxResult
	if aux.tagsErr != nil {
		out.TagsErr = aux.tagsErr
	}
	var bodyOut AuxResult
	gateErr := w.withBackgroundWrite(ctx, func(conn *sql.Conn) error {
		bodyOut = AuxResult{}
		return w.commitAuxInTx(ctx, conn, aux, &bodyOut, false)
	})
	if gateErr != nil {
		if bodyOut.WriteErr != nil {
			out.WriteErr = bodyOut.WriteErr
		} else {
			out.WriteErr = gateErr
		}
		if keys := allMissingKeys(aux); len(keys) > 0 {
			out.MissingErr = &RegionStatusWriteError{Pairs: sortMissingKeys(keys)}
		}
		return out
	}
	if out.TagsErr == nil {
		out.TagsErr = bodyOut.TagsErr
	}
	out.BundleErr = bodyOut.BundleErr
	out.MissingErr = bodyOut.MissingErr
	out.WriteErr = bodyOut.WriteErr
	return out
}

func (w *Writer) commitAuxInTx(ctx context.Context, conn *sql.Conn, p *preparedAux, out *AuxResult, isolateCore bool) error {
	now := w.Now()
	nowStr := FormatNaive(now)
	hasCore := len(p.typesIDs) > 0 || len(p.cleanClear) > 0
	if hasCore {
		runCore := func() error {
			if len(p.typesIDs) > 0 {
				if e := w.markNonGameTypesConn(ctx, conn, p.typesIDs, p.typesRaw, now); e != nil {
					return e
				}
			}
			if len(p.cleanClear) > 0 {
				if _, e := w.clearMissingRegionsConn(ctx, conn, p.clearIDs, p.clearRaw, now); e != nil {
					return &RegionStatusWriteError{Pairs: sortRegionPairs(p.cleanClear)}
				}
			}
			return nil
		}
		if isolateCore {
			if e := execWithSavepoint(ctx, conn, "hx_aux_core", runCore); e != nil {
				out.WriteErr = e
				if keys := allMissingKeys(p); len(keys) > 0 {
					out.MissingErr = &RegionStatusWriteError{Pairs: sortMissingKeys(keys)}
				}
				return nil
			}
		} else if e := runCore(); e != nil {
			out.WriteErr = e
			return e
		}
	}
	if p.hasTags {
		if e := execWithSavepoint(ctx, conn, "hx_aux_tags", func() error {
			return upsertTagsConn(ctx, conn, p.tagsIDsRaw, p.tagsRaw, p.tagsNonEmpty)
		}); e != nil {
			out.TagsErr = e
		}
	}
	if len(p.discoveries) > 0 {
		if e := execWithSavepoint(ctx, conn, "hx_aux_bundles", func() error {
			_, err := recordBundleDiscoveriesConn(ctx, conn, p.discoveries)
			return err
		}); e != nil {
			out.BundleErr = e
		}
	}
	if len(p.missing) > 0 || len(p.noPrice) > 0 {
		var failed []missingKey
		if len(p.missing) > 0 {
			if e := execWithSavepoint(ctx, conn, "hx_aux_missing", func() error {
				return markMissingBatch(ctx, conn, p.missing, nowStr)
			}); e != nil {
				failed = append(failed, p.missing...)
			}
		}
		if len(p.noPrice) > 0 {
			if e := execWithSavepoint(ctx, conn, "hx_aux_noprice", func() error {
				return markNoPriceBatch(ctx, conn, p.noPrice, nowStr)
			}); e != nil {
				failed = append(failed, p.noPrice...)
			}
		}
		if len(failed) > 0 {
			out.MissingErr = &RegionStatusWriteError{Pairs: sortMissingKeys(failed)}
		}
	}
	return nil
}

func execWithSavepoint(ctx context.Context, conn *sql.Conn, name string, fn func() error) error {
	if _, err := conn.ExecContext(ctx, "SAVEPOINT "+name); err != nil {
		return err
	}
	if err := fn(); err != nil {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK TO SAVEPOINT "+name)
		_, _ = conn.ExecContext(context.Background(), "RELEASE SAVEPOINT "+name)
		return err
	}
	_, err := conn.ExecContext(ctx, "RELEASE SAVEPOINT "+name)
	return err
}

func sortRegionPairs(clean []RegionPair) []RegionPair {
	out := slices.Clone(clean)
	slices.SortFunc(out, func(a, b RegionPair) int {
		if c := cmp.Compare(a.AppID, b.AppID); c != 0 {
			return c
		}
		return strings.Compare(a.RegionCode, b.RegionCode)
	})
	return out
}

func sortMissingKeys(order []missingKey) []RegionPair {
	sorted := make([]RegionPair, 0, len(order))
	for _, k := range order {
		sorted = append(sorted, RegionPair{AppID: k.appid, RegionCode: k.cc})
	}
	slices.SortFunc(sorted, func(a, b RegionPair) int {
		if c := cmp.Compare(a.AppID, b.AppID); c != 0 {
			return c
		}
		return strings.Compare(a.RegionCode, b.RegionCode)
	})
	return sorted
}

func collectNoOptionsRegions(cur []currentRow) map[string]bool {
	var out map[string]bool
	for i := range cur {
		if cur[i].status == "missing" && !cur[i].degraded {
			if out == nil {
				out = map[string]bool{}
			}
			out[cur[i].region] = true
		}
	}
	return out
}

func regionSetKey(regions map[string]bool) string {
	list := make([]string, 0, len(regions))
	for r := range regions {
		list = append(list, r)
	}
	slices.Sort(list)
	return strings.Join(list, ",")
}

func sortedKeys(m map[string][]int64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func inPlaceholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}
