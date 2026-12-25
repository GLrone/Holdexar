package wishlist

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"holdexar/server-go/internal/secretbox"
	"holdexar/server-go/internal/store"
)

const (
	platformSteam         = "steam"
	platformCommunity     = "community"
	externalKeyPrefix     = "ext:"
	extAuthSettingPrefix  = "wishlist.auth."
	extCredentialPurpose  = "wishlist.community.cookies"
	providerCmdSettingKey = "wishlist.provider_cmd"
	maxProviderOutput     = 8 << 20
	maxQRSessions         = 16
)

type externalRunner interface {
	Available(ctx context.Context) bool
	Run(ctx context.Context, subcmd string, payload any) ([]byte, error)
}

type ProviderError struct {
	Code    string
	Message string
	// Captcha 仅 captcha 错误携带：本机验证页地址，随响应回给前端。
	Captcha string
}

func (e *ProviderError) Error() string { return e.Message }

type externalResolveResp struct {
	OK       bool   `json:"ok"`
	Code     string `json:"code"`
	Error    string `json:"error"`
	UserID   string `json:"userId"`
	Nickname string `json:"nickname"`
	Avatar   string `json:"avatar"`
}

type externalSyncItem struct {
	AppID   int64 `json:"appid"`
	AddedAt int64 `json:"addedAt"`
}

type externalSyncResp struct {
	OK       bool               `json:"ok"`
	Code     string             `json:"code"`
	Error    string             `json:"error"`
	UserID   string             `json:"userId"`
	Nickname string             `json:"nickname"`
	Avatar   string             `json:"avatar"`
	Items    []externalSyncItem `json:"items"`
}

type externalQRStartResp struct {
	OK      bool              `json:"ok"`
	Code    string            `json:"code"`
	Error   string            `json:"error"`
	QRUrl   string            `json:"qrUrl"`
	QRToken string            `json:"qrToken"`
	Expire  int               `json:"expire"`
	Cookies map[string]string `json:"cookies"`
}

type externalQRPollResp struct {
	OK       bool              `json:"ok"`
	Code     string            `json:"code"`
	Error    string            `json:"error"`
	State    string            `json:"state"`
	UserID   string            `json:"userId"`
	Nickname string            `json:"nickname"`
	Avatar   string            `json:"avatar"`
	Cookies  map[string]string `json:"cookies"`
}

type qrSession struct {
	Token     string
	QRUrl     string
	Cookies   map[string]string
	ExpiresAt time.Time
}

type localProviderRunner struct {
	db            *sql.DB
	dataDir       string
	installRoot   string
	resolvePlugin func(capability string) (string, bool)

	scriptMu     sync.Mutex
	cachedScript string
	cachedAt     time.Time
}

const providerResolveCacheTTL = 10 * time.Second

func newLocalProviderRunner(db *sql.DB, dataDir, installRoot string, resolvePlugin func(string) (string, bool)) externalRunner {
	return &localProviderRunner{db: db, dataDir: dataDir, installRoot: installRoot, resolvePlugin: resolvePlugin}
}

func normalizePlatform(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", platformSteam:
		return platformSteam, nil
	case platformCommunity:
		return platformCommunity, nil
	default:
		return "", &InputError{"不支持的账号平台"}
	}
}

func normalizeProviderID(sid string) string {
	return strings.TrimPrefix(sid, externalKeyPrefix)
}

func cloneCookies(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		if k != "" {
			out[k] = v
		}
	}
	return out
}

func isRegularFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func (r *localProviderRunner) settingCmd(ctx context.Context) string {
	if r.db == nil {
		return ""
	}
	var raw string
	if err := r.db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE "key"=?`, providerCmdSettingKey).Scan(&raw); err != nil {
		return ""
	}
	var decoded string
	if json.Unmarshal([]byte(raw), &decoded) == nil {
		return strings.TrimSpace(decoded)
	}
	return strings.TrimSpace(raw)
}

func (r *localProviderRunner) resolveScript(ctx context.Context) string {
	if explicit := strings.TrimSpace(os.Getenv("HOLDEXAR_WISHLIST_PROVIDER")); explicit != "" {
		if isRegularFile(explicit) {
			return explicit
		}
	}
	if r.resolvePlugin != nil {
		if bin, ok := r.resolvePlugin("wishlist"); ok && isRegularFile(bin) {
			return bin
		}
		return ""
	}
	r.scriptMu.Lock()
	if r.cachedScript != "" && time.Since(r.cachedAt) < providerResolveCacheTTL && isRegularFile(r.cachedScript) {
		found := r.cachedScript
		r.scriptMu.Unlock()
		return found
	}
	r.scriptMu.Unlock()

	if explicit := r.settingCmd(ctx); isRegularFile(explicit) {
		r.scriptMu.Lock()
		r.cachedScript = explicit
		r.cachedAt = time.Now()
		r.scriptMu.Unlock()
		return explicit
	}
	return ""
}

func (r *localProviderRunner) resolvePython(scriptDir string) string {
	var scriptBins, venvBins []string
	if runtime.GOOS == "windows" {
		scriptBins = []string{"python.exe"}
		venvBins = []string{filepath.Join(".venv", "Scripts", "python.exe")}
	} else {
		scriptBins = []string{"python3", "python"}
		venvBins = []string{
			filepath.Join(".venv", "bin", "python3"),
			filepath.Join(".venv", "bin", "python"),
		}
	}
	for _, name := range scriptBins {
		if cand := filepath.Join(scriptDir, name); isRegularFile(cand) {
			return cand
		}
	}
	if r.installRoot != "" {
		for _, rel := range venvBins {
			if cand := filepath.Join(r.installRoot, rel); isRegularFile(cand) {
				return cand
			}
		}
	}
	for _, name := range []string{"python3", "python"} {
		if bin, err := exec.LookPath(name); err == nil {
			return bin
		}
	}
	return ""
}

func (r *localProviderRunner) Available(ctx context.Context) bool {
	return r.resolveScript(ctx) != ""
}

func (r *localProviderRunner) Run(ctx context.Context, subcmd string, payload any) ([]byte, error) {
	script := r.resolveScript(ctx)
	if script == "" {
		return nil, &ProviderError{Code: "provider_missing", Message: "外部愿望单插件未安装或未启用，请在插件管理中配置"}
	}
	input, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	timeout := 30 * time.Second
	if subcmd == "sync" {
		timeout = 90 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var bin string
	var args []string
	if strings.EqualFold(filepath.Ext(script), ".py") {
		py := r.resolvePython(filepath.Dir(script))
		if py == "" {
			return nil, &ProviderError{Code: "runtime_missing", Message: "未找到可用 Python 运行时，无法执行外部愿望单组件"}
		}
		bin = py
		args = []string{script, subcmd}
	} else {
		bin = script
		args = []string{subcmd}
	}

	cmd := exec.CommandContext(runCtx, bin, args...)
	cmd.WaitDelay = 3 * time.Second
	cmd.Env = directPluginEnv(os.Environ())
	cmd.Stdin = bytes.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedWriter{buf: &stdout, limit: maxProviderOutput}
	cmd.Stderr = &limitedWriter{buf: &stderr, limit: 8192}
	err = cmd.Run()
	out := bytes.TrimSpace(stdout.Bytes())
	if err == nil {
		return out, nil
	}
	var status struct {
		OK *bool `json:"ok"`
	}
	if len(out) > 0 && json.Unmarshal(out, &status) == nil && status.OK != nil && !*status.OK {
		return out, nil
	}
	detail := strings.TrimSpace(stderr.String())
	if detail == "" {
		detail = err.Error()
	}
	return nil, fmt.Errorf("外部愿望单组件执行失败：%s", detail)
}

type limitedWriter struct {
	buf   *bytes.Buffer
	limit int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if remain := w.limit - w.buf.Len(); remain > 0 {
		n := len(p)
		if n > remain {
			n = remain
		}
		w.buf.Write(p[:n])
	}
	return len(p), nil
}

func directPluginEnv(base []string) []string {
	out := make([]string, 0, len(base))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(k)) {
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY":
			continue
		}
		out = append(out, kv)
	}
	return out
}

func (s *Service) runner() externalRunner {
	if s.opts.ProviderRunner != nil {
		return s.opts.ProviderRunner
	}
	return newLocalProviderRunner(s.pool.DB, s.opts.DataDir, s.opts.InstallRoot, s.opts.ResolvePlugin)
}

func (s *Service) runBridgeJSON(ctx context.Context, subcmd string, req, dest any) error {
	raw, err := s.runner().Run(ctx, subcmd, req)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(dest); err != nil {
		return fmt.Errorf("外部愿望单响应无效：%w", err)
	}
	var tail any
	if err := dec.Decode(&tail); !errors.Is(err, io.EOF) {
		return fmt.Errorf("外部愿望单响应格式异常")
	}
	return nil
}

func mapBridgeError(code, msg string) error {
	if msg == "" {
		msg = "外部愿望单请求失败"
	}
	switch code {
	case "invalid_input", "user_not_found":
		return &InputError{msg}
	default:
		return &ProviderError{Code: code, Message: msg}
	}
}

type communityUser struct {
	UserID   string `json:"userId"`
	Nickname string `json:"nickname"`
	Level    int64  `json:"level"`
	Summary  string `json:"summary"`
	Avatar   string `json:"avatar"`
}

// 用户完成验证码后的票据长度上限，超出即视为无效。
const (
	captchaTicketMaxLen  = 512
	captchaRandstrMaxLen = 64
)

func (s *Service) searchCommunityUsers(parent context.Context, query, ticket, randstr string) ([]communityUser, error) {
	query = strings.TrimSpace(query)
	if query == "" || utf8.RuneCountInString(query) > 100 {
		return nil, &InputError{"请输入 1 至 100 个字符的用户昵称"}
	}
	ticket, randstr = strings.TrimSpace(ticket), strings.TrimSpace(randstr)
	if (ticket == "") != (randstr == "") || len(ticket) > captchaTicketMaxLen || len(randstr) > captchaRandstrMaxLen {
		return nil, &InputError{"验证票据无效，请重新完成验证"}
	}
	ctx, done, err := s.work(parent)
	if err != nil {
		return nil, err
	}
	defer done()
	var resp struct {
		OK    bool            `json:"ok"`
		Code  string          `json:"code"`
		Error string          `json:"error"`
		Users []communityUser `json:"users"`
	}
	payload := map[string]string{"input": query}
	if ticket != "" {
		payload["captchaTicket"], payload["captchaRandstr"] = ticket, randstr
	}
	if err := s.runBridgeJSON(ctx, "search", payload, &resp); err != nil {
		return nil, err
	}
	if !resp.OK {
		if resp.Code == "invalid_args" {
			return nil, &InputError{"当前组件不支持昵称搜索，请使用用户 ID 或主页链接绑定"}
		}
		err := mapBridgeError(resp.Code, resp.Error)
		var prov *ProviderError
		if errors.As(err, &prov) && prov.Code == "captcha" {
			prov.Captcha = s.opts.CaptchaURL
		}
		return nil, err
	}
	if resp.Users == nil {
		return nil, errors.New("外部用户搜索响应无效")
	}
	return resp.Users, nil
}

func (s *Service) resolveCommunityAccount(ctx context.Context, raw string) (externalResolveResp, error) {
	var resp externalResolveResp
	if err := s.runBridgeJSON(ctx, "resolve", map[string]any{"input": raw}, &resp); err != nil {
		return resp, err
	}
	if !resp.OK {
		return resp, mapBridgeError(resp.Code, resp.Error)
	}
	if strings.TrimSpace(resp.UserID) == "" {
		return resp, &InputError{"未获取到有效用户编号"}
	}
	return resp, nil
}

func (s *Service) syncCommunityAccount(ctx context.Context, row trackedRow) (externalSyncResp, error) {
	return s.communityList(ctx, row, "all")
}

func (s *Service) communityList(ctx context.Context, row trackedRow, scope string) (externalSyncResp, error) {
	var resp externalSyncResp
	uid := normalizeProviderID(cmpExternalID(row))
	payload := map[string]any{
		"userId":   uid,
		"authMode": row.AuthMode,
		"scope":    scope,
	}
	if row.AuthMode == "authenticated" {
		cookies, err := s.loadExternalCookies(ctx, row.ID)
		if err != nil {
			return resp, err
		}
		payload["cookies"] = cookies
	}
	if err := s.runBridgeJSON(ctx, "sync", payload, &resp); err != nil {
		return resp, err
	}
	if !resp.OK {
		return resp, mapBridgeError(resp.Code, resp.Error)
	}
	if (resp.UserID != "" || scope == "following") && normalizeProviderID(resp.UserID) != uid {
		return resp, &InputError{"返回的外部账号不匹配，请核对绑定账号"}
	}
	return resp, nil
}

func cmpExternalID(row trackedRow) string {
	if strings.TrimSpace(row.ExternalID) != "" {
		return strings.TrimSpace(row.ExternalID)
	}
	return normalizeProviderID(row.ID)
}

func (s *Service) encryptExternalCookies(cookies map[string]string) (string, error) {
	if s.opts.DataDir == "" {
		return "", fmt.Errorf("凭据加密目录未配置")
	}
	raw, err := json.Marshal(cookies)
	if err != nil {
		return "", err
	}
	return secretbox.EncryptSecretIn(s.opts.DataDir, string(raw), extCredentialPurpose)
}

func (s *Service) saveExternalCookiesTx(ctx context.Context, conn *sql.Conn, sid, cipher string) error {
	enc, err := json.Marshal(cipher)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, `INSERT INTO app_settings("key",value_json,updated_at) VALUES(?,?,?) ON CONFLICT("key") DO UPDATE SET value_json=excluded.value_json,updated_at=excluded.updated_at`, extAuthSettingPrefix+sid, string(enc), trackedStamp(s.now()))
	return err
}

func (s *Service) loadExternalCookies(ctx context.Context, sid string) (map[string]string, error) {
	if s.opts.DataDir == "" {
		return nil, &ProviderError{Code: "auth_expired", Message: "登录凭据不可用，请重新扫码绑定"}
	}
	var raw string
	err := s.pool.DB.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE "key"=?`, extAuthSettingPrefix+sid).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &ProviderError{Code: "auth_expired", Message: "登录态已失效，请重新扫码绑定"}
	}
	if err != nil {
		return nil, err
	}
	var cipher string
	if err := json.Unmarshal([]byte(raw), &cipher); err != nil {
		return nil, err
	}
	plain, err := secretbox.DecryptSecretIn(s.opts.DataDir, cipher, extCredentialPurpose)
	if err != nil {
		return nil, &ProviderError{Code: "auth_expired", Message: "登录凭据解密失败，请重新扫码绑定"}
	}
	var cookies map[string]string
	if err := json.Unmarshal([]byte(plain), &cookies); err != nil {
		return nil, err
	}
	return cookies, nil
}

func (s *Service) deleteExternalCookiesTx(ctx context.Context, conn *sql.Conn, sid string) error {
	_, err := conn.ExecContext(ctx, `DELETE FROM app_settings WHERE "key"=?`, extAuthSettingPrefix+sid)
	return err
}

func (s *Service) ProviderStatus(ctx context.Context) map[string]any {
	return map[string]any{
		platformCommunity: map[string]any{
			"available":  s.runner().Available(ctx),
			"supportsQR": true,
		},
	}
}

func randomSessionToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func (s *Service) pruneQRSessionsLocked(now time.Time) {
	for tok, sess := range s.qrSessions {
		if now.After(sess.ExpiresAt) {
			delete(s.qrSessions, tok)
		}
	}
	for len(s.qrSessions) >= maxQRSessions {
		var oldest string
		var oldestAt time.Time
		for tok, sess := range s.qrSessions {
			if oldest == "" || sess.ExpiresAt.Before(oldestAt) {
				oldest = tok
				oldestAt = sess.ExpiresAt
			}
		}
		if oldest == "" {
			break
		}
		delete(s.qrSessions, oldest)
	}
}

func (s *Service) StartProviderQR(parent context.Context, platform string) (map[string]any, error) {
	norm, err := normalizePlatform(platform)
	if err != nil {
		return nil, err
	}
	if norm != platformCommunity {
		return nil, &InputError{"该平台不支持扫码绑定"}
	}
	ctx, done, err := s.work(parent)
	if err != nil {
		return nil, err
	}
	defer done()

	var resp externalQRStartResp
	if err := s.runBridgeJSON(ctx, "qr-start", map[string]any{}, &resp); err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, mapBridgeError(resp.Code, resp.Error)
	}
	imgURL, err := qrDataURL(resp.QRUrl)
	if err != nil {
		return nil, err
	}
	token, err := randomSessionToken()
	if err != nil {
		return nil, err
	}
	ttl := resp.Expire
	if ttl <= 0 {
		ttl = 120
	}
	now := s.now()
	s.mu.Lock()
	if s.qrSessions == nil {
		s.qrSessions = map[string]*qrSession{}
	}
	s.pruneQRSessionsLocked(now)
	s.qrSessions[token] = &qrSession{
		Token:     token,
		QRUrl:     resp.QRUrl,
		Cookies:   cloneCookies(resp.Cookies),
		ExpiresAt: now.Add(time.Duration(ttl) * time.Second),
	}
	s.mu.Unlock()
	return map[string]any{
		"token":     token,
		"qrUrl":     resp.QRUrl,
		"qrDataUrl": imgURL,
		"expire":    ttl,
	}, nil
}

func (s *Service) PollProviderQR(parent context.Context, token string) (map[string]any, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, &InputError{"二维码会话不能为空"}
	}
	s.mu.Lock()
	sess := s.qrSessions[token]
	var qrURL string
	var cookies map[string]string
	var expired bool
	if sess != nil {
		if s.now().After(sess.ExpiresAt) {
			delete(s.qrSessions, token)
			expired = true
		} else {
			qrURL = sess.QRUrl
			cookies = cloneCookies(sess.Cookies)
		}
	}
	s.mu.Unlock()
	if sess == nil || expired {
		return map[string]any{"state": "expired"}, nil
	}

	ctx, done, err := s.work(parent)
	if err != nil {
		return nil, err
	}
	defer done()

	var resp externalQRPollResp
	if err := s.runBridgeJSON(ctx, "qr-poll", map[string]any{"qrUrl": qrURL, "cookies": cookies}, &resp); err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, mapBridgeError(resp.Code, resp.Error)
	}
	state := strings.ToLower(strings.TrimSpace(resp.State))
	switch state {
	case "", "wait", "ready":
		if state == "" {
			state = "wait"
		}
		s.mu.Lock()
		if cur := s.qrSessions[token]; cur != nil && len(resp.Cookies) > 0 {
			cur.Cookies = cloneCookies(resp.Cookies)
		}
		s.mu.Unlock()
		return map[string]any{"state": state}, nil
	case "ok":
		uid := strings.TrimSpace(resp.UserID)
		if uid == "" || len(resp.Cookies) == 0 {
			return nil, fmt.Errorf("扫码成功但登录凭据不完整")
		}
		cipher, err := s.encryptExternalCookies(resp.Cookies)
		if err != nil {
			return nil, err
		}
		sid := externalKeyPrefix + uid
		stamp := trackedStamp(s.now())
		err = s.pool.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
			_, e := conn.ExecContext(ctx, `INSERT INTO tracked_accounts(steamid,platform,external_id,auth_mode,label,persona_name,avatar_url,kinds_json,created_at) VALUES(?,?,?,?,NULL,?,?,?,?)
 ON CONFLICT(steamid) DO UPDATE SET platform=excluded.platform,external_id=excluded.external_id,auth_mode='authenticated',
 persona_name=COALESCE(NULLIF(excluded.persona_name,''),tracked_accounts.persona_name),
 avatar_url=COALESCE(NULLIF(excluded.avatar_url,''),tracked_accounts.avatar_url),
 kinds_json='{"wishlist":true,"owned":false}'`,
				sid, platformCommunity, uid, "authenticated",
				optionalText(strings.TrimSpace(resp.Nickname)),
				optionalText(strings.TrimSpace(resp.Avatar)),
				`{"wishlist":true,"owned":false}`,
				stamp,
			)
			if e != nil {
				return e
			}
			return s.saveExternalCookiesTx(ctx, conn, sid, cipher)
		})
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		delete(s.qrSessions, token)
		s.mu.Unlock()
		s.pool.Log("已扫码绑定外部愿望单账户 │ 账户=%s", sid)
		s.RequestSync(sid, true)
		return map[string]any{
			"state":       "ok",
			"steamid":     sid,
			"platform":    platformCommunity,
			"externalId":  uid,
			"authMode":    "authenticated",
			"personaName": optionalText(strings.TrimSpace(resp.Nickname)),
			"avatarUrl":   optionalText(strings.TrimSpace(resp.Avatar)),
		}, nil
	default:
		s.mu.Lock()
		delete(s.qrSessions, token)
		s.mu.Unlock()
		return map[string]any{"state": "expired"}, nil
	}
}

func (s *Service) CancelProviderQR(token string) {
	token = strings.TrimSpace(token)
	if token == "" {
		return
	}
	s.mu.Lock()
	delete(s.qrSessions, token)
	s.mu.Unlock()
}
