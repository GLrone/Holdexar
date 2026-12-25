package notifications

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"holdexar/server-go/internal/httpx"
)

func decodeSMTP(w http.ResponseWriter, r *http.Request) (*SMTPConfig, bool) {
	cfg := &SMTPConfig{Port: 465, UseSSL: true}
	if e := json.NewDecoder(r.Body).Decode(&cfg); e != nil || cfg == nil {
		httpx.WriteJSON(w, 422, map[string]any{"detail": "邮件配置必须是有效对象"})
		return nil, false
	}
	return cfg, true
}
func (h *handler) registerSMTP(mux *http.ServeMux) {
	service := h.options.Delivery
	mux.HandleFunc("GET /api/v1/alerts/smtp", func(w http.ResponseWriter, r *http.Request) {
		v, e := service.SMTPView(r.Context())
		if e != nil {
			httpx.WriteJSON(w, 500, map[string]any{"detail": e.Error()})
			return
		}
		httpx.WriteJSON(w, 200, v)
	})
	mux.HandleFunc("PUT /api/v1/alerts/smtp", func(w http.ResponseWriter, r *http.Request) {
		cfg, ok := decodeSMTP(w, r)
		if !ok {
			return
		}
		if e := service.SaveSMTP(r.Context(), *cfg); e != nil {
			httpx.WriteJSON(w, 500, map[string]any{"detail": e.Error()})
			return
		}
		v, e := service.SMTPView(r.Context())
		if e != nil {
			httpx.WriteJSON(w, 500, map[string]any{"detail": e.Error()})
			return
		}
		service.options.Log("邮件配置已更新")
		httpx.WriteJSON(w, 200, v)
	})
	mux.HandleFunc("POST /api/v1/alerts/smtp/test", func(w http.ResponseWriter, r *http.Request) {
		cfg, ok := decodeSMTP(w, r)
		if !ok {
			return
		}
		if e := service.TestMail(r.Context(), *cfg); e != nil {
			httpx.WriteJSON(w, 400, map[string]any{"detail": e.Error()})
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /api/v1/notifications/test", func(w http.ResponseWriter, r *http.Request) {
		cfg, e := service.ReadSMTP(r.Context())
		if e == nil {
			e = service.TestMail(r.Context(), cfg)
		}
		if e != nil {
			httpx.WriteJSON(w, 400, map[string]any{"detail": e.Error()})
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{"ok": true})
	})
}
func (s *DeliveryService) TestMail(ctx context.Context, cfg SMTPConfig) error {
	if cfg.Password == "" {
		saved, e := s.ReadSMTP(ctx)
		if e != nil {
			return e
		}
		cfg.Password = saved.Password
	}
	missing := []string{}
	for _, field := range []struct{ name, value string }{{"SMTP 服务器", cfg.Host}, {"发件账户", cfg.User}, {"授权码/密码", cfg.Password}, {"收件邮箱", cfg.ToAddr}} {
		if field.value == "" {
			missing = append(missing, field.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("请先填写：%s", strings.Join(missing, "、"))
	}
	body, e := s.testMailHTML(cfg)
	if e != nil {
		return e
	}
	ok, problem := s.options.Send(ctx, cfg, "欢迎使用 Holdexar · 邮箱连通性测试", body)
	if ok {
		s.options.Log("邮箱连通性测试成功")
		return nil
	}
	s.options.Log("邮箱连通性测试失败 │ detail=%s", problem)
	return fmt.Errorf("%s", friendlySMTPError(problem))
}

func friendlySMTPError(problem string) string {
	if deliveryUnknown(problem) {
		return "邮件发送结果无法确认，请先检查收件箱再决定是否重新测试"
	}
	lower := strings.ToLower(problem)
	switch {
	case strings.Contains(problem, "SMTPAddressError"):
		return "发件或收件邮箱地址格式不正确，请核对后重试"
	case strings.Contains(lower, "535") || strings.Contains(lower, "534") || strings.Contains(lower, "530") ||
		strings.Contains(lower, "smtpauth") || strings.Contains(lower, "authentication") ||
		strings.Contains(lower, "no suitable authentication"):
		return "发件邮箱认证失败：请确认填写的是邮箱授权码而非登录密码（QQ/163/Gmail 等需先开启 SMTP 服务并生成授权码）"
	case strings.Contains(problem, "TLSCertificateError") || strings.Contains(lower, "tls:") ||
		strings.Contains(lower, "x509") || strings.Contains(lower, "wrong version number") ||
		strings.Contains(lower, "first record does not look like a tls"):
		return "加密握手失败：请核对加密方式与端口是否匹配（SSL 通常为 465，STARTTLS 通常为 587）"
	case strings.Contains(problem, "TimeoutError") || strings.Contains(lower, "i/o timeout") ||
		strings.Contains(lower, "deadline exceeded"):
		return "连接邮件服务器超时：请检查服务器地址、端口及本机网络"
	default:
		return "无法连接到邮件服务器，请检查服务器地址、端口与加密方式"
	}
}
