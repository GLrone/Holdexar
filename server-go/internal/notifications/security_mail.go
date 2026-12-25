package notifications

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/mail"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"holdexar/server-go/internal/config"
	"holdexar/server-go/internal/store"
)

const (
	SessionExposureCooldown = 10 * time.Minute
	sessionExposureEvent    = "SESSION_EXPOSURE"
	securityRecipient       = "security:smtp"
	sessionExposureKey      = "session_exposure:"
	securityMailTestEvent   = "SECURITY_MAIL_TEST"
	securityMailTestKey     = "security_mail_test:"
	securityMailTestSubject = "Holdexar 安全邮件测试 · 新版"
	securityAuthRetryPrefix = "SecurityMailAuthRetry: "
	sessionExposureSubject  = "Holdexar 安全提醒 · 疑似会话泄露"
	sessionExposureDetail   = "一个仍有效的登录凭据从不同的网络地址出现，访问已被拒绝。设备切换网络也可能触发提醒。如果你不认识这次活动，请完全退出 Holdexar，再打开应用并重新登录。"
)

func SecurityMailFromEnv() (SMTPConfig, error) {
	const prefix = "HOLDEXAR_SECURITY_SMTP_"
	host := strings.TrimSpace(os.Getenv(prefix + "HOST"))
	user := strings.TrimSpace(os.Getenv(prefix + "USER"))
	to := strings.TrimSpace(os.Getenv(prefix + "TO"))
	passwordFile := strings.TrimSpace(os.Getenv(prefix + "PASSWORD_FILE"))
	portText := strings.TrimSpace(os.Getenv(prefix + "PORT"))
	if host == "" && user == "" && to == "" && passwordFile == "" && portText == "" {
		return SMTPConfig{}, nil
	}
	port := 465
	if portText != "" {
		var err error
		port, err = strconv.Atoi(portText)
		if err != nil || port < 1 || port > 65535 {
			return SMTPConfig{}, errors.New("安全邮件端口无效")
		}
	}
	bareAddress := func(value string) bool {
		parsed, err := mail.ParseAddress(value)
		return err == nil && parsed.Address == value && !strings.ContainsAny(value, "\r\n\x00<>")
	}
	if host == "" || strings.ContainsAny(host, " \t\r\n\x00:/\\?#@") || !bareAddress(user) || !bareAddress(to) || !filepath.IsAbs(passwordFile) {
		return SMTPConfig{}, errors.New("安全邮件需要服务器、发件邮箱、收件邮箱和授权码文件的绝对路径")
	}
	const maxCredentialBytes = 16 * 1024
	info, err := os.Stat(passwordFile)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxCredentialBytes {
		return SMTPConfig{}, errors.New("安全邮件授权码文件不可读或格式无效")
	}
	file, err := os.Open(passwordFile)
	if err != nil {
		return SMTPConfig{}, errors.New("安全邮件授权码文件不可读")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxCredentialBytes+1))
	password := strings.TrimRight(string(raw), "\r\n")
	if err != nil || len(raw) > maxCredentialBytes || password == "" || strings.ContainsAny(password, "\r\n\x00") {
		return SMTPConfig{}, errors.New("安全邮件授权码文件必须包含一行授权码")
	}
	return SMTPConfig{Host: host, Port: port, User: user, ToAddr: to, Password: password, UseSSL: true}, nil
}

func (s *DeliveryService) RecordSessionExposure(ctx context.Context) error {
	now := s.options.Now()
	at := deliveryStamp(now)
	data, err := deliveryJSON(map[string]any{"title": sessionExposureSubject, "summary": sessionExposureDetail})
	if err != nil {
		return err
	}
	var id int64
	err = s.gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
		err := conn.QueryRowContext(ctx, `INSERT INTO fact_notices(source,kind,fact_key,data,occurred_at)
			SELECT 'alerts','session_exposure',?,?,? WHERE NOT EXISTS(
				SELECT 1 FROM fact_notices WHERE source='alerts' AND kind='session_exposure' AND occurred_at BETWEEN ? AND ?)
			RETURNING id`, sessionExposureKey+rand.Text(), data, at, deliveryStamp(now.Add(-SessionExposureCooldown)), at).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil || s.options.SecurityMail.Host == "" {
			return err
		}
		_, err = conn.ExecContext(ctx, `INSERT INTO notification_candidates(source_kind,event_id,cycle_id,appid,event_type,category,recipient,status,attempts,created_at,updated_at,due_at)
			VALUES ('fact_notice',?,0,0,?,'system',?,'pending',0,?,?,?)`, id, sessionExposureEvent, securityRecipient, at, at, at)
		return err
	})
	if err == nil && id != 0 {
		s.options.Log("疑似会话泄露，已拒绝访问 │ 提醒事实=%d", id)
	}
	return err
}

func (s *DeliveryService) DispatchSecurity(ctx context.Context) (DispatchResult, error) {
	if s.options.SecurityMail.Host == "" {
		return DispatchResult{}, nil
	}
	return s.dispatch(ctx, nil, true)
}

func sessionExposureCode(key string) string {
	code, ok := strings.CutPrefix(key, sessionExposureKey)
	if !ok {
		code, ok = strings.CutPrefix(key, securityMailTestKey)
	}
	if !ok || len(code) < 26 || len(code) > 64 || strings.IndexFunc(code, func(ch rune) bool {
		return !(ch >= 'A' && ch <= 'Z' || ch >= '2' && ch <= '7')
	}) >= 0 {
		return ""
	}
	return code
}

type securityMailIncident struct{ When, Code string }

func (s *DeliveryService) renderSessionExposure(ctx context.Context, candidates []DeliveryCandidate) (string, error) {
	ids := make([]int64, len(candidates))
	for i, candidate := range candidates {
		ids[i] = candidate.EventID
	}
	encoded, err := deliveryJSON(ids)
	if err != nil {
		return "", err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT fact_key, CAST(occurred_at AS TEXT) FROM fact_notices
		WHERE source='alerts' AND kind='session_exposure' AND id IN (SELECT value FROM json_each(?)) ORDER BY id DESC`, encoded)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	events := make([]securityMailIncident, 0, len(candidates))
	for rows.Next() {
		var key, rawTime string
		if err := rows.Scan(&key, &rawTime); err != nil {
			return "", err
		}
		at, err := parseFactTime(rawTime)
		if err != nil {
			return "", err
		}
		events = append(events, securityMailIncident{When: at.Format("2006-01-02 15:04:05 UTC-07:00"), Code: sessionExposureCode(key)})
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(events) != len(candidates) {
		return "", fmt.Errorf("安全提醒依据已变化")
	}
	return renderSecurityMail(false, events)
}

func renderSecurityMail(test bool, events []securityMailIncident) (string, error) {
	preheader := sessionExposureSubject
	if test {
		preheader = securityMailTestSubject
	}
	card, err := mailPart("security-message", map[string]any{
		"Detail": sessionExposureDetail,
		"Events": events,
		"Test":   test,
	})
	if err != nil {
		return "", err
	}
	return mailPart("page", map[string]any{
		"App": config.AppName(), "Card": template.HTML(card), "Preheader": preheader,
		"BrandSubtitle": "会话安全", "FooterNote": "请直接打开本机 Holdexar 核验提醒。",
	})
}

func (s *DeliveryService) sendSessionExposure(ctx context.Context, body string) (bool, string) {
	cfg := s.options.SecurityMail
	cfg.UseSSL = true
	ok, problem := s.options.Send(ctx, cfg, sessionExposureSubject, body)
	switch {
	case ok:
		return true, ""
	case deliveryUnknown(problem):
		return false, "SMTPDeliveryUnknown: 安全邮件是否送达无法确认"
	case strings.HasPrefix(problem, "TLSCertificateError:"):
		return false, "SMTPConnectError: 安全邮件服务器证书校验未通过，将自动重试"
	case isRetryable(problem):
		if rejection, ok := strings.CutPrefix(problem, "SMTPRejected: "); ok {
			_, phase, _ := strings.Cut(rejection, " ")
			if strings.HasPrefix(phase, "SMTPAuthenticationError:") {
				return false, securityAuthRetryPrefix + "邮箱暂时拒绝安全邮件登录，请检查邮箱授权状态"
			}
		}
		return false, "SMTPConnectError: 安全邮件暂未送达，将自动重试"
	default:
		return false, "安全邮件未送达，请检查服务器配置与证书"
	}
}
