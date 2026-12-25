package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"holdexar/server-go/internal/access"
	"holdexar/server-go/internal/config"
	"holdexar/server-go/internal/events"
	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/secretbox"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

const (
	keySteamID          = "account.steam_id"
	keySteamAPIKey      = "account.steam_api_key"
	keyOnboardingDone   = "ui.onboarding_done"
	keyAutoPrice        = "crawl.auto_price"
	keyBackupAuto       = "backup.auto"
	keyUpdateNotified   = "ui.update_notified"
	keyUpdateSkipped    = "ui.update_skipped_version"
	keyUpdateNotify     = "ui.update_notify"
	keyUpdateAuto       = "ui.update_auto"
	keyUpdateBeta       = "ui.update_beta"
	keyDirectNotice     = "ui.direct_notice_seen"
	keySidebarExpandAll = "ui.sidebar_expand_all"
	keyShowNewBadges    = "ui.show_new_badges"
	keyTheme            = "ui.theme"
	keyAccent           = "ui.accent"
	keyLANEnabled       = "access.lan_enabled"
	keyLANBindScope     = "access.lan_bind_scope"
	keyLANPassword      = "access.lan_password"
)

const (
	KeyLANEnabled      = keyLANEnabled
	KeyLANPassword     = keyLANPassword
	KeyLANPasswordHash = keyLANPassword + "_hash"
	KeyLANBindScope    = keyLANBindScope
	KeyUpdateBeta      = keyUpdateBeta
	KeyShowNewBadges   = keyShowNewBadges
)

// OnBindScopeChange 监听范围切换回调（落库前调用，失败即保持原监听不落库；nil 时空转）。
var OnBindScopeChange func(scope string) error

var resolveDataDir = func() string {
	dir, err := config.ResolveDataDir()
	if err != nil {
		return ""
	}
	return dir
}

type Options struct {
	Bus     *events.Bus
	Changed func(context.Context, []string, []string)
	// SessionGate 改密时吊销已签发解锁会话（nil 不轮换）。
	SessionGate *access.Gate
}

func Register(mux *http.ServeMux, db *sql.DB, gate *store.WriteGate, options ...Options) {
	h := &handler{db: db, gate: gate, dataDir: resolveDataDir()}
	if len(options) > 0 {
		h.options = options[0]
	}
	mux.HandleFunc("GET /api/v1/settings", h.handleGet)
	mux.HandleFunc("PUT /api/v1/settings", h.handlePut)
	mux.HandleFunc("GET /api/v1/settings/fetch", h.handleFetchGet)
	mux.HandleFunc("PUT /api/v1/settings/fetch", h.handleFetchPut)
	registerSteamLocalRoutes(mux, h)
}

type CapabilitiesPayload struct {
	SelfUpdate bool `json:"self_update"`
}

// Capabilities 运行时能力面快照钩子（nil 不输出 capabilities 字段）。
var Capabilities func() *CapabilitiesPayload

type handler struct {
	db      *sql.DB
	gate    *store.WriteGate
	dataDir string
	options Options
}

type accountPayload struct {
	SteamID     any    `json:"steam_id"`
	SteamAPIKey string `json:"steam_api_key"`
	HasAPIKey   bool   `json:"has_api_key"`
}

// lanAccessPayload 口令原文永不回显，仅暴露 has_password 与 password_source；启用局域网加密通道时附证书模式与指纹。
type lanAccessPayload struct {
	Enabled        bool   `json:"enabled"`
	EnvForced      bool   `json:"env_forced"`
	HasPassword    bool   `json:"has_password"`
	PasswordSource string `json:"password_source"`
	BindScope      string `json:"bind_scope"`
	EnvHostForced  bool   `json:"env_host_forced"`
	TLSMode        string `json:"tls_mode,omitempty"`
	TLSFingerprint string `json:"tls_fingerprint,omitempty"`
}

type settingsResponse struct {
	Account          accountPayload       `json:"account"`
	OnboardingDone   bool                 `json:"onboarding_done"`
	AutoPrice        bool                 `json:"auto_price"`
	BackupAuto       bool                 `json:"backup_auto"`
	UpdateNotified   string               `json:"update_notified"`
	UpdateSkipped    string               `json:"update_skipped"`
	UpdateNotify     bool                 `json:"update_notify"`
	UpdateAuto       bool                 `json:"update_auto"`
	UpdateBeta       bool                 `json:"update_beta"`
	DirectNoticeSeen bool                 `json:"direct_notice_seen"`
	SidebarExpandAll bool                 `json:"sidebar_expand_all"`
	ShowNewBadges    bool                 `json:"show_new_badges"`
	Theme            string               `json:"theme"`
	Accent           string               `json:"accent"`
	LanAccess        lanAccessPayload     `json:"lan_access"`
	Capabilities     *CapabilitiesPayload `json:"capabilities,omitempty"`
}

func (h *handler) handleGet(w http.ResponseWriter, r *http.Request) {
	resp, err := h.readSettings(r.Context())
	if err != nil {
		httpx.WriteJSON(w, http.StatusInternalServerError, httpx.DetailNull())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

var settingsReadKeys = []string{
	keySteamID, keySteamAPIKey,
	keyOnboardingDone, keyAutoPrice, keyBackupAuto, keyUpdateNotify, keyUpdateAuto, keyUpdateBeta, keyDirectNotice, keySidebarExpandAll, keyShowNewBadges,
	keyUpdateNotified, keyUpdateSkipped, keyTheme, keyAccent,
	KeyLANPasswordHash, keyLANPassword, keyLANBindScope,
}

func validAccent(value string) bool {
	return value == "blue" || value == "jade" || value == "violet" || value == "rose"
}

func (h *handler) readSettings(ctx context.Context) (*settingsResponse, error) {
	vals, err := h.kvValues(ctx, settingsReadKeys)
	if err != nil {
		return nil, err
	}
	resp := &settingsResponse{}
	resp.Account.SteamID = orEmpty(vals[keySteamID])

	apiKey := decryptSecretValue(h.dataDir, keySteamAPIKey, vals[keySteamAPIKey])
	resp.Account.SteamAPIKey = maskKey(apiKey)
	resp.Account.HasAPIKey = apiKey != ""

	boolKeys := []struct {
		key    string
		target *bool
		def    bool
	}{
		{keyOnboardingDone, &resp.OnboardingDone, false},
		{keyAutoPrice, &resp.AutoPrice, true},
		{keyBackupAuto, &resp.BackupAuto, true},
		{keyUpdateNotify, &resp.UpdateNotify, true},
		{keyUpdateAuto, &resp.UpdateAuto, false},
		{keyUpdateBeta, &resp.UpdateBeta, false},
		{keyDirectNotice, &resp.DirectNoticeSeen, false},
		{keySidebarExpandAll, &resp.SidebarExpandAll, false},
		{keyShowNewBadges, &resp.ShowNewBadges, true},
	}
	for _, b := range boolKeys {
		v := vals[b.key]
		if !v.present {
			v.val = b.def
		}
		*b.target = pyBool(v.val)
	}

	strKeys := []struct {
		key    string
		target *string
		def    string
	}{
		{keyUpdateNotified, &resp.UpdateNotified, ""},
		{keyUpdateSkipped, &resp.UpdateSkipped, ""},
		{keyTheme, &resp.Theme, "dark"},
	}
	for _, s := range strKeys {
		v := vals[s.key]
		if !v.present {
			v.val = s.def
		}
		*s.target = pyStrOr(v.val, s.def)
	}
	resp.Accent, _ = vals[keyAccent].val.(string)
	if !validAccent(resp.Accent) {
		resp.Accent = "blue"
	}
	if Capabilities != nil {
		resp.Capabilities = Capabilities()
	}
	hasUserHash := false
	if v := vals[KeyLANPasswordHash]; v.present && pyBool(v.val) {
		hasUserHash = true
	}
	hasLegacySecret := false
	if !hasUserHash {
		hasLegacySecret = decryptSecretValue(h.dataDir, keyLANPassword, vals[keyLANPassword]) != ""
	}
	passwordSource := "none"
	if hasUserHash || hasLegacySecret {
		passwordSource = "user"
	} else if access.EnvPassword() != "" {
		passwordSource = "env"
	}
	bindScope := access.BindScopeLoopback
	if v := vals[keyLANBindScope]; v.present {
		if s := pyStrOr(v.val, access.BindScopeLoopback); access.ValidBindScope(s) {
			bindScope = s
		}
	}
	tlsStatus := access.CurrentTLSInfo()
	resp.LanAccess = lanAccessPayload{
		Enabled:        access.LANEnabled(),
		EnvForced:      access.EnvForced(),
		HasPassword:    passwordSource != "none",
		PasswordSource: passwordSource,
		BindScope:      bindScope,
		EnvHostForced:  access.EnvHostForced(),
	}
	if tlsStatus.Active {
		resp.LanAccess.TLSMode = tlsStatus.Mode
		resp.LanAccess.TLSFingerprint = tlsStatus.Fingerprint
	}
	return resp, nil
}

type kvValue struct {
	present bool
	val     any
}

func decodeKVValue(raw string) (kvValue, error) {
	var val any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&val); err != nil {
		return kvValue{}, err
	}
	return kvValue{present: true, val: val}, nil
}

func decryptSecretValue(dataDir, key string, v kvValue) string {
	if !v.present {
		return ""
	}
	s, ok := v.val.(string)
	if !ok || s == "" {
		return ""
	}
	if !secretbox.IsEncrypted(s) {
		return s
	}
	plain, err := secretbox.DecryptSecretIn(dataDir, s, secretbox.SecretPurpose(key))
	if err != nil {
		return ""
	}
	return plain
}

func (h *handler) kvValues(ctx context.Context, keys []string) (map[string]kvValue, error) {
	out := make(map[string]kvValue, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	args := make([]any, len(keys))
	for i, k := range keys {
		args[i] = k
	}
	query := "SELECT key, value_json FROM app_settings WHERE key IN (?" + strings.Repeat(",?", len(keys)-1) + ")"
	rows, err := h.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var raw sql.NullString
		if err := rows.Scan(&key, &raw); err != nil {
			return nil, err
		}
		if !raw.Valid {
			continue
		}
		kv, err := decodeKVValue(raw.String)
		if err != nil {
			return nil, err
		}
		out[key] = kv
	}
	return out, rows.Err()
}

func (h *handler) kvValue(ctx context.Context, key string) (kvValue, error) {
	var raw sql.NullString
	err := h.db.QueryRowContext(ctx,
		"SELECT value_json FROM app_settings WHERE key = ?", key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return kvValue{}, nil
	}
	if err != nil {
		return kvValue{}, err
	}
	if !raw.Valid {
		return kvValue{}, nil
	}
	return decodeKVValue(raw.String)
}

func ReadBool(ctx context.Context, db *sql.DB, key string, def bool) (bool, error) {
	var raw sql.NullString
	err := db.QueryRowContext(ctx,
		"SELECT value_json FROM app_settings WHERE key = ?", key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return def, nil
	}
	if err != nil {
		return false, err
	}
	if !raw.Valid {
		return def, nil
	}
	var val any
	if err := json.Unmarshal([]byte(raw.String), &val); err != nil {
		return false, err
	}
	return pyBool(val), nil
}

func ReadSecret(ctx context.Context, db *sql.DB, dataDir, key string) (string, error) {
	var raw sql.NullString
	err := db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key=?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !raw.Valid {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var value any
	if err = json.Unmarshal([]byte(raw.String), &value); err != nil {
		return "", err
	}
	s, ok := value.(string)
	if !ok || s == "" {
		return "", nil
	}
	if !secretbox.IsEncrypted(s) {
		return s, nil
	}
	plain, derr := secretbox.DecryptSecretIn(dataDir, s, secretbox.SecretPurpose(key))
	if derr != nil {
		return "", nil
	}
	return plain, nil
}

func ReadValue(ctx context.Context, db *sql.DB, key string) (string, error) {
	var raw sql.NullString
	err := db.QueryRowContext(ctx,
		"SELECT value_json FROM app_settings WHERE key = ?", key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !raw.Valid {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var val any
	if err := json.Unmarshal([]byte(raw.String), &val); err != nil {
		return "", err
	}
	s, _ := val.(string)
	return s, nil
}

func DeleteValue(ctx context.Context, conn *sql.Conn, key string) error {
	_, err := conn.ExecContext(ctx, `DELETE FROM app_settings WHERE key = ?`, key)
	return err
}

func (h *handler) lanPasswordExists(ctx context.Context) (bool, error) {
	if v, err := h.kvValue(ctx, KeyLANPasswordHash); err != nil {
		return false, err
	} else if v.present && pyBool(v.val) {
		return true, nil
	}
	stored, err := ReadSecret(ctx, h.db, h.dataDir, keyLANPassword)
	if err != nil {
		return false, err
	}
	if stored != "" {
		return true, nil
	}
	return access.EnvPassword() != "", nil
}

func maskKey(key string) string {
	r := []rune(key)
	if len(r) == 0 {
		return ""
	}
	if len(r) > 4 {
		return "****" + string(r[len(r)-4:])
	}
	return "****"
}

func orEmpty(v kvValue) any {
	if !v.present || !pyBool(v.val) {
		return ""
	}
	return v.val
}

func pyBool(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		f, err := x.Float64()
		return err == nil && f != 0
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

func pyStrOr(v any, def string) string {
	if !pyBool(v) {
		return def
	}
	switch x := v.(type) {
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return "False"
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return pyFloatStr(f, x.String())
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func pyFloatStr(f float64, raw string) string {
	if !strings.ContainsAny(raw, ".eE") {
		return raw
	}
	if math.Trunc(f) == f && math.Abs(f) < 1e16 {
		return strconv.FormatFloat(f, 'f', -1, 64) + ".0"
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

func (h *handler) handlePut(w http.ResponseWriter, r *http.Request) {
	fields, err := httpx.DecodeJSONObject(w, r, 1<<20)
	if err != nil {
		httpx.WriteValidationError(w, err.Error())
		return
	}
	req, err := parseUpdate(fields)
	if err != nil {
		httpx.WriteValidationError(w, err.Error())
		return
	}
	// 局域网访问密码至少 8 位（422）；空串清密或已有口令（含 env）改密时
	// 触发会话轮换，吊销已签发解锁会话。
	rotateSession := false
	disableLAN := false
	if lan := req.lanAccess; lan != nil {
		pw := ""
		if lan.password != nil {
			pw = strings.TrimSpace(*lan.password)
		}
		if lan.password != nil && pw == "" {
			rotateSession = true
			off := false
			lan.enabled = &off
		} else if pw != "" && !strings.HasPrefix(pw, "****") {
			if len([]rune(pw)) < 8 {
				httpx.WriteValidationError(w, "访问密码至少 8 位")
				return
			}
			prev, perr := h.lanPasswordExists(r.Context())
			if perr != nil {
				httpx.WriteJSON(w, http.StatusInternalServerError, httpx.DetailNull())
				return
			}
			rotateSession = prev
		} else if lan.enabled != nil && *lan.enabled {
			ok, err := h.lanPasswordExists(r.Context())
			if err != nil {
				httpx.WriteJSON(w, http.StatusInternalServerError, httpx.DetailNull())
				return
			}
			if !ok {
				httpx.WriteValidationError(w, "请先设置浏览器访问密码")
				return
			}
		}
		disableLAN = lan.enabled != nil && !*lan.enabled && access.LANEnabled() && !access.EnvForced()
	}
	// 监听范围切换：落库前热重建监听面，失败保持原监听不落库；环境变量显式指定监听地址时锁死设置面。
	if req.lanAccess != nil && req.lanAccess.bindScope != nil {
		if access.EnvHostForced() {
			httpx.WriteValidationError(w, "环境变量已指定监听地址，不可在此切换监听范围")
			return
		}
		current := access.BindScopeLoopback
		if v, err := h.kvValue(r.Context(), keyLANBindScope); err != nil {
			httpx.WriteJSON(w, http.StatusInternalServerError, httpx.DetailNull())
			return
		} else if v.present {
			if s := pyStrOr(v.val, access.BindScopeLoopback); access.ValidBindScope(s) {
				current = s
			}
		}
		if scope := *req.lanAccess.bindScope; scope != current && OnBindScopeChange != nil {
			if err := OnBindScopeChange(scope); err != nil {
				httpx.WriteValidationError(w, "监听范围切换失败："+err.Error())
				return
			}
		}
	}
	writes, err := h.buildWrites(req)
	if err != nil {
		httpx.WriteJSON(w, http.StatusInternalServerError, httpx.DetailNull())
		return
	}
	if len(writes) > 0 {
		err := h.gate.WithWrite(r.Context(), store.PriorityInteractive, func(conn *sql.Conn) error {
			return applyWrites(r.Context(), conn, writes)
		})
		if err != nil {
			httpx.WriteJSON(w, http.StatusInternalServerError, httpx.DetailNull())
			return
		}
		if req.lanAccess != nil {
			if req.lanAccess.enabled != nil {
				access.SetLANEnabled(*req.lanAccess.enabled)
			}
			access.RefreshExtraHosts()
		}
		h.notify(r.Context(), writes, nil)
	}
	if (rotateSession || disableLAN) && h.options.SessionGate != nil {
		h.options.SessionGate.Reset()
		if !disableLAN {
			h.options.SessionGate.Issue(w, r)
		}
	}
	resp, err := h.readSettings(r.Context())
	if err != nil {
		httpx.WriteJSON(w, http.StatusInternalServerError, httpx.DetailNull())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

type kvWrite struct {
	key   string
	value string
	drop  bool
}

func WriteValue(ctx context.Context, conn *sql.Conn, key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return applyWrites(ctx, conn, []kvWrite{{key: key, value: string(raw)}})
}

func applyWrites(ctx context.Context, conn *sql.Conn, writes []kvWrite) error {
	if len(writes) == 0 {
		return nil
	}
	rows := make([][2]string, 0, len(writes))
	for _, write := range writes {
		if write.drop {
			if _, err := conn.ExecContext(ctx, `DELETE FROM app_settings WHERE key = ?`, write.key); err != nil {
				return err
			}
			continue
		}
		rows = append(rows, [2]string{write.key, write.value})
	}
	if len(rows) == 0 {
		return nil
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, `INSERT INTO app_settings(key,value_json,updated_at) SELECT json_extract(value,'$[0]'),json_extract(value,'$[1]'),? FROM json_each(?) WHERE 1
 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=excluded.updated_at`, beijingNow(), string(raw))
	return err
}

func beijingNow() string {
	return timeutil.FormatMicro(timeutil.Now())
}

type lanAccessUpdate struct {
	enabled   *bool
	password  *string
	bindScope *string
}

type updateReq struct {
	steamID          *string
	steamAPIKey      *string
	onboardingDone   *bool
	autoPrice        *bool
	backupAuto       *bool
	updateNotified   *string
	updateSkipped    *string
	updateNotify     *bool
	updateAuto       *bool
	updateBeta       *bool
	directNoticeSeen *bool
	sidebarExpandAll *bool
	showNewBadges    *bool
	theme            *string
	accent           *string
	lanAccess        *lanAccessUpdate
}

func parseUpdate(fields map[string]any) (*updateReq, error) {
	req := &updateReq{}
	if raw, ok := fields["account"]; ok && raw != nil {
		obj, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("参数 account 必须为对象")
		}
		if v, present := obj["steam_id"]; present && v != nil {
			s, err := wantStr(v, "account.steam_id")
			if err != nil {
				return nil, err
			}
			trimmed := strings.TrimSpace(s)
			req.steamID = &trimmed
		}
		if v, present := obj["steam_api_key"]; present && v != nil {
			s, err := wantStr(v, "account.steam_api_key")
			if err != nil {
				return nil, err
			}
			trimmed := strings.TrimSpace(s)
			req.steamAPIKey = &trimmed
		}
	}
	if raw, ok := fields["lan_access"]; ok && raw != nil {
		obj, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("参数 lan_access 必须为对象")
		}
		req.lanAccess = &lanAccessUpdate{}
		if v, present := obj["enabled"]; present && v != nil {
			b, err := wantBool(v, "lan_access.enabled")
			if err != nil {
				return nil, err
			}
			req.lanAccess.enabled = &b
		}
		if v, present := obj["password"]; present && v != nil {
			s, err := wantStr(v, "lan_access.password")
			if err != nil {
				return nil, err
			}
			req.lanAccess.password = &s
		}
		if v, present := obj["bind_scope"]; present && v != nil {
			s, err := wantStr(v, "lan_access.bind_scope")
			if err != nil {
				return nil, err
			}
			if !access.ValidBindScope(s) {
				return nil, fmt.Errorf("监听范围仅支持 loopback 或 lan")
			}
			req.lanAccess.bindScope = &s
		}
	}
	boolSpecs := []struct {
		name   string
		target **bool
	}{
		{"onboarding_done", &req.onboardingDone},
		{"auto_price", &req.autoPrice},
		{"backup_auto", &req.backupAuto},
		{"update_notify", &req.updateNotify},
		{"update_auto", &req.updateAuto},
		{"update_beta", &req.updateBeta},
		{"direct_notice_seen", &req.directNoticeSeen},
		{"sidebar_expand_all", &req.sidebarExpandAll},
		{"show_new_badges", &req.showNewBadges},
	}
	for _, b := range boolSpecs {
		raw, ok := fields[b.name]
		if !ok || raw == nil {
			continue
		}
		v, err := wantBool(raw, b.name)
		if err != nil {
			return nil, err
		}
		*b.target = &v
	}
	strSpecs := []struct {
		name   string
		trim   bool
		target **string
	}{
		{"update_notified", true, &req.updateNotified},
		{"update_skipped", true, &req.updateSkipped},
		{"theme", false, &req.theme},
		{"accent", false, &req.accent},
	}
	for _, s := range strSpecs {
		raw, ok := fields[s.name]
		if !ok || raw == nil {
			continue
		}
		v, err := wantStr(raw, s.name)
		if err != nil {
			return nil, err
		}
		if s.trim {
			v = strings.TrimSpace(v)
		}
		*s.target = &v
	}
	if req.accent != nil && !validAccent(*req.accent) {
		return nil, fmt.Errorf("不支持的强调色 accent")
	}
	return req, nil
}

// buildWrites 将写入意图转为 KV 写操作（纯加密计算在写闸外完成）；
// **** 掩码不回写，steam_api_key 空串跳过，lan_access.password 空串清双键。
func (h *handler) buildWrites(req *updateReq) ([]kvWrite, error) {
	var writes []kvWrite
	push := func(key string, val any) {
		b, _ := json.Marshal(val)
		writes = append(writes, kvWrite{key: key, value: string(b)})
	}
	if req.steamID != nil {
		push(keySteamID, *req.steamID)
	}
	if req.steamAPIKey != nil {
		key := *req.steamAPIKey
		if key != "" && !strings.HasPrefix(key, "****") {
			token, err := secretbox.EncryptSecretIn(h.dataDir, key, secretbox.SecretPurpose(keySteamAPIKey))
			if err != nil {
				return nil, err
			}
			push(keySteamAPIKey, token)
		}
	}
	if req.onboardingDone != nil {
		push(keyOnboardingDone, *req.onboardingDone)
	}
	if req.autoPrice != nil {
		push(keyAutoPrice, *req.autoPrice)
	}
	if req.backupAuto != nil {
		push(keyBackupAuto, *req.backupAuto)
	}
	if req.updateNotified != nil {
		push(keyUpdateNotified, *req.updateNotified)
	}
	if req.updateSkipped != nil {
		push(keyUpdateSkipped, *req.updateSkipped)
	}
	if req.updateNotify != nil {
		push(keyUpdateNotify, *req.updateNotify)
	}
	if req.updateAuto != nil {
		push(keyUpdateAuto, *req.updateAuto)
	}
	if req.updateBeta != nil {
		push(keyUpdateBeta, *req.updateBeta)
	}
	if req.directNoticeSeen != nil {
		push(keyDirectNotice, *req.directNoticeSeen)
	}
	if req.sidebarExpandAll != nil {
		push(keySidebarExpandAll, *req.sidebarExpandAll)
	}
	if req.showNewBadges != nil {
		push(keyShowNewBadges, *req.showNewBadges)
	}
	if req.theme != nil && (*req.theme == "dark" || *req.theme == "light") {
		push(keyTheme, *req.theme)
	}
	if req.accent != nil {
		push(keyAccent, *req.accent)
	}
	if req.lanAccess != nil {
		if req.lanAccess.enabled != nil {
			push(keyLANEnabled, *req.lanAccess.enabled)
		}
		if req.lanAccess.bindScope != nil {
			push(keyLANBindScope, *req.lanAccess.bindScope)
		}
		if req.lanAccess.password != nil {
			password := strings.TrimSpace(*req.lanAccess.password)
			if password == "" {
				writes = append(writes,
					kvWrite{key: KeyLANPasswordHash, drop: true},
					kvWrite{key: keyLANPassword, drop: true},
				)
			} else if !strings.HasPrefix(password, "****") {
				push(KeyLANPasswordHash, access.HashPassword(password))
				writes = append(writes, kvWrite{key: keyLANPassword, drop: true})
			}
		}
	}
	return writes, nil
}

func wantStr(raw any, field string) (string, error) {
	s, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("参数 %s 必须为字符串", field)
	}
	return s, nil
}

func wantBool(raw any, field string) (bool, error) {
	switch x := raw.(type) {
	case bool:
		return x, nil
	case string:
		switch strings.ToLower(x) {
		case "true", "t", "y", "yes", "on", "1":
			return true, nil
		case "false", "f", "n", "no", "off", "0":
			return false, nil
		}
	case json.Number:
		if f, err := x.Float64(); err == nil && (f == 0 || f == 1) {
			return f == 1, nil
		}
	}
	return false, fmt.Errorf("参数 %s 必须为布尔值", field)
}

func decodeSteamIDImport(w http.ResponseWriter, r *http.Request) (string, error) {
	fields, err := httpx.DecodeJSONObject(w, r, 1<<20)
	if err != nil {
		return "", err
	}
	value, present := fields["steam_id"]
	if !present || value == nil {
		return "", fmt.Errorf("缺少参数 steam_id")
	}
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("参数 steam_id 必须为字符串")
	}
	if len(text) != 17 {
		return "", fmt.Errorf("参数 steam_id 必须为 17 位字符串")
	}
	return text, nil
}
