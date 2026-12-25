package notifications

import (
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"

	"holdexar/server-go/internal/config"
	"holdexar/server-go/internal/secretbox"
)

const smtpPasswordKey = "smtp.password"

var dataDirResolver = config.ResolveDataDir

type smtpSummaryView struct {
	Configured  bool   `json:"configured"`
	Complete    bool   `json:"complete"`
	Host        any    `json:"host"`
	Port        int64  `json:"port"`
	UserMasked  string `json:"userMasked"`
	HasPassword bool   `json:"hasPassword"`
	UseSSL      bool   `json:"useSsl"`
}

func decodeSettingJSON(raw sql.NullString) (any, bool, error) {
	if !raw.Valid || raw.String == "" {
		return nil, true, nil
	}
	dec := json.NewDecoder(strings.NewReader(raw.String))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, true, err
	}
	return value, true, nil
}

func (h *handler) smtpView(r *http.Request) (*smtpSummaryView, error) {
	ctx := r.Context()
	rows, err := h.db.QueryContext(ctx,
		`SELECT key, value_json FROM app_settings WHERE key IN ('smtp.host','smtp.port','smtp.user','smtp.password','smtp.to_addr','smtp.use_ssl')`)
	if err != nil {
		return nil, err
	}
	values := make(map[string]any, 6)
	present := make(map[string]bool, 6)
	for rows.Next() {
		var key string
		var raw sql.NullString
		if err = rows.Scan(&key, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		val, ok, decErr := decodeSettingJSON(raw)
		if decErr != nil {
			rows.Close()
			return nil, decErr
		}
		if ok {
			values[key] = val
			present[key] = true
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	host := values["smtp.host"]
	if !present["smtp.host"] {
		host = ""
	}
	port := pyInt(values["smtp.port"], 465)
	user := values["smtp.user"]
	pwdConfigured, err := passwordConfiguredValue(values[smtpPasswordKey], present[smtpPasswordKey])
	if err != nil {
		return nil, err
	}
	toAddr := values["smtp.to_addr"]
	useSsl := values["smtp.use_ssl"]
	if !present["smtp.use_ssl"] {
		useSsl = true
	}

	configured := truthy(toAddr) && truthy(host)
	return &smtpSummaryView{
		Configured:  configured,
		Complete:    configured && truthy(user) && pwdConfigured && port > 0,
		Host:        host,
		Port:        port,
		UserMasked:  maskAccount(user),
		HasPassword: pwdConfigured,
		UseSSL:      truthy(useSsl),
	}, nil
}

// passwordConfiguredValue 存量明文算已配置；密文解密失败一律按未配置降级。
func passwordConfiguredValue(stored any, present bool) (bool, error) {
	if !present || stored == nil {
		return false, nil
	}
	s, isStr := stored.(string)
	if !isStr {
		return truthy(stored), nil
	}
	if s == "" {
		return false, nil
	}
	if !secretbox.IsEncrypted(s) {
		return true, nil
	}
	dataDir, err := dataDirResolver()
	if err != nil {
		return false, err
	}
	plain, err := secretbox.DecryptSecretIn(dataDir, s, secretbox.SecretPurpose(smtpPasswordKey))
	if err != nil {
		return false, nil
	}
	return plain != "", nil
}

func maskAccount(user any) string {
	s, ok := user.(string)
	if !ok || s == "" {
		return ""
	}
	name, domain, found := strings.Cut(s, "@")
	if !found {
		return ""
	}
	runes := []rune(name)
	if len(runes) <= 2 {
		return string(runes[:1]) + "***@" + domain
	}
	return string(runes[0]) + "***" + string(runes[len(runes)-1]) + "@" + domain
}

func pyInt(v any, def int64) int64 {
	if !truthy(v) {
		return def
	}
	switch x := v.(type) {
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return int64(math.Trunc(f))
		}
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64); err == nil {
			return n
		}
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
			return int64(math.Trunc(f))
		}
	case bool:
		if x {
			return 1
		}
	}
	return def
}
