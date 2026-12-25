package account

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
)

type LoginState struct {
	State         string `json:"state"`
	Message       string `json:"message"`
	Error         string `json:"error"`
	CodeHint      string `json:"code_hint"`
	CodeAvailable bool   `json:"code_available"`
	StartedAt     string `json:"started_at"`
	UpdatedAt     string `json:"updated_at"`
}

// newAttemptToken 生成找回验证的一次性窗口令牌：256 位随机原语，服务端只存
// SHA-256 摘要并以常数时间比较校验——明文令牌仅出现在发起窗口的响应里。
func newAttemptToken() (token string, tokenHash string) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", ""
	}
	token = base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(token))
	return token, hex.EncodeToString(sum[:])
}

type loginAttempt struct {
	ctx              context.Context
	cancel           context.CancelFunc
	finish           func()
	infoMu           sync.Mutex
	auth             *loginAuth
	state            LoginState
	running          bool
	steamID          string
	codeGuard        int
	interval         time.Duration
	isRecovery       bool
	recoveryConsumed bool
	tokenHash        string
	guard            func(string) error
	onFail           func()
}

// ConsumeRecoverySteamID 消费找回登录完成态，每次找回登录至多兑现一次。
func (s *Service) ConsumeRecoverySteamID() (string, bool) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	a := s.login
	if a == nil || !a.isRecovery || a.recoveryConsumed || a.running || a.state.State != "done" || a.steamID == "" {
		return "", false
	}
	a.recoveryConsumed = true
	steamID := a.steamID
	// 一次性消费：完成即归位空闲，陈旧的「验证成功」不再残留在后续解锁页。
	a.finish()
	s.login = nil
	return steamID, true
}

// recoveryTokenMatchesLocked 校验窗口令牌（常数时间比较 SHA-256 摘要）；须持 loginMu。
func (s *Service) recoveryTokenMatchesLocked(token string) bool {
	if s.login == nil || !s.login.isRecovery || s.login.tokenHash == "" || token == "" {
		return false
	}
	sum := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(s.login.tokenHash)) == 1
}

// RecoveryInFlight 是否存在进行中的找回验证（频率记账的预检：忙态尝试不占小时窗）。
func (s *Service) RecoveryInFlight() bool {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	return s.login != nil && s.login.isRecovery && s.login.running
}

// CancelRecoveryLoginFor 令牌作用域取消：令牌不符静默不动作（不泄露是否存在进行中的验证）。
func (s *Service) CancelRecoveryLoginFor(token string) map[string]any {
	s.loginMu.Lock()
	if !s.recoveryTokenMatchesLocked(token) {
		s.loginMu.Unlock()
		return map[string]any{"ok": true}
	}
	s.loginMu.Unlock()
	return s.cancelLogin(true)
}

// RecoveryStatusFor 仅供发起验证的窗口读取进度：令牌不匹配一律返回空闲态，
// 其他窗口既看不到他人验证进度，也无法消费他人结果。
func (s *Service) RecoveryStatusFor(token string) LoginState {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if !s.recoveryTokenMatchesLocked(token) {
		return s.newLoginState("idle", "")
	}
	return s.loginStatusLocked()
}

// SubmitRecoveryLoginCodeFor 令牌作用域的验证码提交；令牌不符按无会话拒绝。
func (s *Service) SubmitRecoveryLoginCodeFor(ctx context.Context, token, code string) (map[string]any, error) {
	s.loginMu.Lock()
	matched := s.recoveryTokenMatchesLocked(token)
	s.loginMu.Unlock()
	if !matched {
		return map[string]any{"ok": false, "no_session": true, "state": s.RecoveryStatusFor(token), "error": "当前没有属于本窗口的验证"}, nil
	}
	return s.SubmitRecoveryLoginCode(ctx, code)
}

// ConsumeRecoverySteamIDFor 令牌作用域的一次性兑现：只有发起验证的窗口能完成。
func (s *Service) ConsumeRecoverySteamIDFor(token string) (string, bool) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if !s.recoveryTokenMatchesLocked(token) {
		return "", false
	}
	a := s.login
	if a == nil || a.recoveryConsumed || a.running || a.state.State != "done" || a.steamID == "" {
		return "", false
	}
	a.recoveryConsumed = true
	steamID := a.steamID
	a.finish()
	s.login = nil
	return steamID, true
}

func (s *Service) newLoginState(state, message string) LoginState {
	stamp := s.now().Format("2006-01-02T15:04:05")
	return LoginState{State: state, Message: message, StartedAt: stamp, UpdatedAt: stamp}
}
func (s *Service) LoginStatus() LoginState {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	return s.loginStatusLocked()
}
func (s *Service) loginStatusLocked() LoginState {
	if s.login == nil {
		return s.newLoginState("idle", "")
	}
	return s.login.state
}
func (s *Service) updateLogin(a *loginAttempt, state, message, failure string) bool {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.login != a || !a.running {
		return false
	}
	a.state.State, a.state.Message, a.state.Error = state, message, failure
	a.state.UpdatedAt = s.now().Format("2006-01-02T15:04:05")
	if state == "failed" || state == "done" || state == "idle" {
		a.running = false
	}
	return true
}

// doneMessage 完成态文案：带账号昵称让用户确认登对了号；昵称查不到时回通用文案。
func (s *Service) doneMessage(ctx context.Context, steamID string) string {
	persona := ""
	if s.db != nil {
		_ = s.db.QueryRowContext(ctx,
			`SELECT COALESCE(persona_name,'') FROM steam_accounts WHERE steam_id=?`, steamID,
		).Scan(&persona)
	}
	if persona == "" {
		return "验证成功，正在进入应用…"
	}
	return "验证成功（" + persona + "），正在进入应用…"
}

func loginErrorText(err error) string {
	var failure *loginFailure
	if errors.As(err, &failure) {
		return failure.message
	}
	return "登录收尾失败，请重试"
}
func (s *Service) failLogin(a *loginAttempt, err error) {
	if errors.Is(a.ctx.Err(), context.Canceled) {
		s.updateLogin(a, "idle", "", "")
		return
	}
	message := loginErrorText(err)
	if errors.Is(a.ctx.Err(), context.DeadlineExceeded) {
		message = "登录等待超时，请重试"
	}
	if s.updateLogin(a, "failed", "", message) {
		if a.onFail != nil {
			a.onFail()
		}
		s.opts.Log("应用内账号密码登录未完成 │ 原因=%s", message)
		// 成败记录均不残留：失败后短暂保留给发起窗口看结果，随后归位空闲。
		time.AfterFunc(10*time.Second, func() { s.discardAttempt(a) })
	}
}

// discardAttempt 将已收尾的验证尝试归位空闲，防止后来者或其他窗口重复利用。
func (s *Service) discardAttempt(a *loginAttempt) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.login == a && !a.running {
		a.finish()
		s.login = nil
	}
}
func (s *Service) StartLogin(parent context.Context, account, password string) (map[string]any, error) {
	return s.startLogin(parent, account, password, false, nil, nil)
}
func (s *Service) StartRecoveryLogin(parent context.Context, account, password string, guard func(string) error, onFail func()) (map[string]any, error) {
	return s.startLogin(parent, account, password, true, guard, onFail)
}
func (s *Service) startLogin(parent context.Context, account, password string, isRecovery bool, guard func(string) error, onFail func()) (map[string]any, error) {
	s.loginMu.Lock()
	if s.login != nil && s.login.running {
		// 对外响应一律剥离全局状态槽：busy 细节只属于持令牌的发起窗口。
		s.loginMu.Unlock()
		return map[string]any{"ok": false, "busy": true, "error": "已有验证进行中，请稍候"}, nil
	}
	account = strings.TrimSpace(account)
	if account == "" || password == "" {
		s.loginMu.Unlock()
		return map[string]any{"ok": false, "error": "请填写账号与密码"}, nil
	}
	// 未消费的找回完成态是号主的一次性结果：不可被新尝试覆盖（60 秒内自动归位）。
	if s.login != nil && s.login.isRecovery && !s.login.recoveryConsumed && !s.login.running && s.login.state.State == "done" {
		s.loginMu.Unlock()
		return map[string]any{"ok": false, "busy": true, "error": "上一次验证结果待处理，请稍候再试"}, nil
	}
	life, done, err := s.work(s.life)
	if err != nil {
		s.loginMu.Unlock()
		return nil, err
	}
	timeout := s.opts.LoginTimeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(life, timeout)
	a := &loginAttempt{
		ctx: ctx, cancel: cancel,
		state:      s.newLoginState("signing", "正在尝试登录 Steam…"),
		running:    true,
		isRecovery: isRecovery,
		guard:      guard,
	}
	var attemptToken string
	if isRecovery {
		attemptToken, a.tokenHash = newAttemptToken()
	}
	var finished sync.Once
	a.finish = func() {
		finished.Do(func() {
			cancel()
			a.infoMu.Lock()
			a.auth = nil
			a.infoMu.Unlock()
			done()
		})
	}
	s.login = a
	s.loginMu.Unlock()
	stopParent := context.AfterFunc(parent, cancel)
	auth, err := s.opts.Steam.beginLogin(ctx, account, password)
	stopParent()
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		s.failLogin(a, err)
		a.finish()
		return map[string]any{"ok": false, "error": loginErrorText(err)}, nil
	}
	a.infoMu.Lock()
	a.auth = auth
	a.steamID, a.codeGuard, a.interval = auth.steamID, auth.codeGuard, auth.interval
	a.infoMu.Unlock()
	state, message := "awaiting_confirmation", ""
	emailConfirm := false
	deviceConfirm := false
	for _, g := range auth.guards {
		emailConfirm = emailConfirm || g == 5
		deviceConfirm = deviceConfirm || g == 4
	}
	if auth.deviceOK {
		message = "密码验证成功；本机已获 Steam 信任，正在验证账号…"
	} else if auth.codeGuard != 0 {
		// 验证码优先于确认链接：邮件里「验证码 + 确认链接」双通道并存时，
		// 输入验证码是应用内可直接完成的方式，不能被链接路径遮蔽。
		state = "awaiting_code"
		if auth.codeGuard == 2 {
			message = "密码验证成功；Steam 已发送验证码到注册邮箱，请输入邮件中的验证码（或点击邮件中的确认链接）"
		} else {
			message = "密码验证成功；请输入 Steam 手机令牌上的验证码"
		}
	} else if emailConfirm {
		message = "密码验证成功；请打开 Steam 注册邮箱，点击确认链接以继续"
	} else if deviceConfirm {
		message = "密码验证成功；请在 Steam 手机应用中确认本次登录"
	}
	s.loginMu.Lock()
	if s.login == a && a.running {
		a.state.CodeAvailable = auth.codeGuard != 0
		if auth.codeGuard == 2 {
			a.state.CodeHint = "email"
		} else if auth.codeGuard == 3 {
			a.state.CodeHint = "totp"
		}
	}
	s.loginMu.Unlock()
	if !s.updateLogin(a, state, message, "") {
		a.finish()
		return map[string]any{"ok": false, "error": "验证已失效，请重新发起"}, nil
	}
	a.onFail = onFail
	go s.pollLoginAttempt(a)
	result := map[string]any{"ok": true, "state": s.LoginStatus()}
	if attemptToken != "" {
		result["attempt_token"] = attemptToken
	}
	return result, nil
}
func (s *Service) pollLoginAttempt(a *loginAttempt) {
	defer a.finish()
	for {
		if err := s.opts.Steam.sleep(a.ctx, a.interval); err != nil {
			s.failLogin(a, err)
			return
		}
		a.infoMu.Lock()
		rejected, token, err := s.opts.Steam.pollLogin(a.ctx, a.auth)
		a.infoMu.Unlock()
		if err != nil {
			s.failLogin(a, err)
			return
		}
		if rejected {
			s.failLogin(a, &loginFailure{message: "本次登录未获确认（手机上已拒绝或已超时），请重新登录"})
			return
		}
		if token == "" {
			continue
		}
		if !s.updateLogin(a, "finalizing", "密码验证成功，正在验证账号…", "") {
			return
		}
		if a.guard != nil {
			if err := a.guard(a.steamID); err != nil {
				s.failLogin(a, &loginFailure{message: err.Error()})
				return
			}
		}
		var cookies string
		for attempt := 0; attempt < 4; attempt++ {
			cookies, err = s.opts.Steam.WebCookies(a.ctx, token, a.steamID, nil)
			if err == nil {
				break
			}
			var wallet *WalletError
			if errors.As(err, &wallet) && wallet.Kind == "owner" || attempt == 3 || a.ctx.Err() != nil {
				s.failLogin(a, err)
				return
			}
			s.updateLogin(a, "finalizing", "Steam 会话暂未建立，正在自动重试…", "")
			s.opts.Log("Steam 登录收尾未完成，正在自动重试 │ 次数=%d", attempt+1)
			if err = s.opts.Steam.sleep(a.ctx, time.Duration(attempt+1)*2*time.Second); err != nil {
				s.failLogin(a, err)
				return
			}
		}
		if _, err = s.bindCookies(a.ctx, cookies, s.refreshProfileInBackground); err != nil {
			s.failLogin(a, err)
			return
		}
		s.opts.Log("应用内登录成功并已绑定账号 │ SteamID=%s", a.steamID)
		s.updateLogin(a, "done", s.doneMessage(a.ctx, a.steamID), "")
		// 完成态不残留：普通登录 10 秒归位；找回完成保留 60 秒供持令牌窗口兑现，
		// 兑现即归位（防后来者读到陈旧成功或覆盖号主的一次性结果）。
		discardDelay := 10 * time.Second
		if a.isRecovery {
			discardDelay = 60 * time.Second
		}
		time.AfterFunc(discardDelay, func() { s.discardAttempt(a) })
		return
	}
}
func (s *Service) SubmitLoginCode(parent context.Context, code string) (map[string]any, error) {
	return s.submitLoginCode(parent, code, false)
}
func (s *Service) SubmitRecoveryLoginCode(parent context.Context, code string) (map[string]any, error) {
	return s.submitLoginCode(parent, code, true)
}
func (s *Service) submitLoginCode(parent context.Context, code string, requireRecovery bool) (map[string]any, error) {
	s.loginMu.Lock()
	a := s.login
	waiting := a != nil && a.running && (!requireRecovery || a.isRecovery) && (a.state.State == "awaiting_code" || a.state.State == "awaiting_confirmation") && a.codeGuard != 0
	s.loginMu.Unlock()
	if !waiting {
		return map[string]any{"ok": false, "no_session": true, "state": s.LoginStatus(), "error": "当前没有等待验证码的登录"}, nil
	}
	if strings.TrimSpace(code) == "" {
		return map[string]any{"ok": false, "state": s.LoginStatus(), "error": "请输入验证码"}, nil
	}
	ctx, done, err := s.work(parent)
	if err != nil {
		return nil, err
	}
	defer done()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(a.ctx, cancel)
	defer func() { stop(); cancel() }()
	a.infoMu.Lock()
	s.loginMu.Lock()
	waiting = s.login == a && a.running && (!requireRecovery || a.isRecovery) && (a.state.State == "awaiting_code" || a.state.State == "awaiting_confirmation")
	s.loginMu.Unlock()
	if waiting {
		err = s.opts.Steam.submitLoginGuard(ctx, a.auth, code)
	}
	a.infoMu.Unlock()
	if !waiting {
		return map[string]any{"ok": false, "no_session": true, "state": s.LoginStatus(), "error": "当前没有等待验证码的登录"}, nil
	}
	if err != nil {
		return map[string]any{"ok": false, "state": s.LoginStatus(), "error": loginErrorText(err)}, nil
	}
	s.loginMu.Lock()
	if s.login == a && a.running && (a.state.State == "awaiting_code" || a.state.State == "awaiting_confirmation") {
		a.state.State, a.state.Message, a.state.Error = "awaiting_confirmation", "验证码验证成功，正在验证账号…", ""
		a.state.UpdatedAt = s.now().Format("2006-01-02T15:04:05")
	}
	s.loginMu.Unlock()
	return map[string]any{"ok": true, "state": s.LoginStatus()}, nil
}
func (s *Service) CancelLogin() map[string]any {
	return s.cancelLogin(false)
}
func (s *Service) CancelRecoveryLogin() map[string]any {
	return s.cancelLogin(true)
}
func (s *Service) cancelLogin(requireRecovery bool) map[string]any {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if a := s.login; a != nil && a.running && (!requireRecovery || a.isRecovery) {
		a.cancel()
		a.running = false
		a.state.State, a.state.Message, a.state.Error = "idle", "", ""
		a.state.UpdatedAt = s.now().Format("2006-01-02T15:04:05")
	}
	return map[string]any{"ok": true, "state": s.loginStatusLocked()}
}
