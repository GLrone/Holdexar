package main

// 忘记密码找回（5 个端点均在 access.PublicPaths）：登录启动与完成时均核验 Steam 账号已绑定后再签发会话。
// 攻击面控制：/login/start、/login/code 与 /complete 校对端维度解锁限速，/cancel 按 256 位窗口令牌静默作用域取消。

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"holdexar/server-go/internal/access"
	"holdexar/server-go/internal/account"
)

var (
	// 验证频率上限（全局）：同时只允许一个验证进程，两次发起间隔≥5s，
	// 一小时内至多 5 次真实发起——校验失败/忙态不占预算，成败记录由登录链即清。
	recoveryRateMu      sync.Mutex
	recoveryStartTimes  []time.Time
	lastRecoveryStartAt time.Time
)

func registerRecovery(mux *http.ServeMux, accountService *account.Service, db *sql.DB, gate *access.Gate, logLine func(string, ...any)) {
	boundSetCheck := func(steamID string) error {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM steam_accounts WHERE steam_id=?`, steamID).Scan(&n); err != nil {
			return fmt.Errorf("绑定账号核对失败：%v", err)
		}
		if n == 0 {
			return fmt.Errorf("数据库中没有该 Steam 账号的绑定记录，无法用于验证找回。如你是号主，请改用访问密码解锁后在应用内绑定该账号")
		}
		return nil
	}
	write := func(w http.ResponseWriter, payload any) {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(payload); err != nil {
			http.Error(w, "响应序列化失败", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}))
	}

	mux.HandleFunc("POST /api/v1/session/recovery/login/start", func(w http.ResponseWriter, r *http.Request) {
		peer := access.PeerKey(r.RemoteAddr)
		if remaining := access.UnlockLockedSeconds(peer); remaining > 0 {
			write(w, map[string]any{"ok": false, "error": fmt.Sprintf("尝试次数过多，%d 秒后可重试", int(remaining)+1)})
			return
		}
		recoveryRateMu.Lock()
		now := time.Now()
		if now.Sub(lastRecoveryStartAt) < 5*time.Second {
			recoveryRateMu.Unlock()
			write(w, map[string]any{"ok": false, "error": "操作过于频繁，请至少间隔 5 秒后再试"})
			return
		}
		// 检查与设锚同一临界区，避免并发请求同时通过间隔检查。
		lastRecoveryStartAt = now
		recoveryRateMu.Unlock()
		var body struct {
			Account  string `json:"account"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body); err != nil {
			access.RecordUnlockFailureFor(peer)
			write(w, map[string]any{"ok": false, "error": "请求体无法读取"})
			return
		}
		if body.Account == "" || body.Password == "" {
			// 校验失败不占小时窗（防零凭据探针烧光预算），但间隔锚已推进（无法高频探测）。
			write(w, map[string]any{"ok": false, "error": "请填写账号与密码"})
			return
		}
		if accountService.RecoveryInFlight() {
			// 忙态尝试不占小时窗：防攻击者借号主在途验证烧光预算。
			write(w, map[string]any{"ok": false, "busy": true, "error": "已有验证进行中，请稍候"})
			return
		}
		recoveryRateMu.Lock()
		kept := recoveryStartTimes[:0]
		for _, ts := range recoveryStartTimes {
			if now.Sub(ts) < time.Hour {
				kept = append(kept, ts)
			}
		}
		recoveryStartTimes = kept
		if len(recoveryStartTimes) >= 5 {
			recoveryRateMu.Unlock()
			write(w, map[string]any{"ok": false, "error": "一小时内验证次数已达上限（5 次），请一小时后再试"})
			return
		}
		recoveryRateMu.Unlock()
		res, err := accountService.StartRecoveryLogin(r.Context(), body.Account, body.Password, boundSetCheck, func() {
			access.RecordUnlockFailureFor(peer)
		})
		if err != nil {
			access.RecordUnlockFailureFor(peer)
			write(w, map[string]any{"ok": false, "error": "找回登录启动失败"})
			return
		}
		if res["busy"] != true {
			// 真实发起：计入小时窗（后续成败不影响计数，成败记录由登录链即清）。
			recoveryRateMu.Lock()
			recoveryStartTimes = append(recoveryStartTimes, time.Now())
			recoveryRateMu.Unlock()
		}
		if res["ok"] == false && res["busy"] != true {
			access.RecordUnlockFailureFor(peer)
		}
		write(w, res)
	})

	mux.HandleFunc("POST /api/v1/session/recovery/login/code", func(w http.ResponseWriter, r *http.Request) {
		peer := access.PeerKey(r.RemoteAddr)
		if remaining := access.UnlockLockedSeconds(peer); remaining > 0 {
			write(w, map[string]any{"ok": false, "error": fmt.Sprintf("尝试次数过多，%d 秒后可重试", int(remaining)+1)})
			return
		}
		var body struct {
			Code  string `json:"code"`
			Token string `json:"token"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body); err != nil {
			access.RecordUnlockFailureFor(peer)
			write(w, map[string]any{"ok": false, "error": "请求体无法读取"})
			return
		}
		res, err := accountService.SubmitRecoveryLoginCodeFor(r.Context(), body.Token, body.Code)
		if err != nil {
			access.RecordUnlockFailureFor(peer)
			write(w, map[string]any{"ok": false, "error": "找回验证码提交失败"})
			return
		}
		if res["ok"] == false {
			access.RecordUnlockFailureFor(peer)
		}
		write(w, res)
	})

	mux.HandleFunc("GET /api/v1/session/recovery/login/status", func(w http.ResponseWriter, r *http.Request) {
		// 进度仅对发起验证的窗口可见：令牌不符一律返回空闲态。
		write(w, accountService.RecoveryStatusFor(r.URL.Query().Get("t")))
	})

	mux.HandleFunc("POST /api/v1/session/recovery/cancel", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body)
		// 令牌作用域取消：无令牌/不符静默不动作——他人验证不可被击杀，也不泄露是否存在验证。
		write(w, accountService.CancelRecoveryLoginFor(body.Token))
	})

	mux.HandleFunc("POST /api/v1/session/recovery/complete", func(w http.ResponseWriter, r *http.Request) {
		peer := access.PeerKey(r.RemoteAddr)
		if remaining := access.UnlockLockedSeconds(peer); remaining > 0 {
			write(w, map[string]any{"ok": false, "error": fmt.Sprintf("尝试次数过多，%d 秒后可重试", int(remaining)+1)})
			return
		}
		var body struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body)
		steamID, done := accountService.ConsumeRecoverySteamIDFor(body.Token)
		if !done {
			access.RecordUnlockFailureFor(peer)
			write(w, map[string]any{"ok": false, "error": "Steam 登录流程未完成"})
			return
		}
		if err := boundSetCheck(steamID); err != nil {
			access.RecordUnlockFailureFor(peer)
			write(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		gate.Issue(w, r)
		access.RecordUnlockSuccessFor(peer)
		logLine("找回完成：Steam 登录身份通过绑定核验，已签发会话")
		write(w, map[string]any{"ok": true})
	})
}
