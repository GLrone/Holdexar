package notifications

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSecurityMailResumesAfterProlongedOutboundFailure(t *testing.T) {
	ctx := context.Background()
	blocked := true
	sends := 0
	s, db := deliveryFixture(t, func(context.Context, SMTPConfig, string, string) (bool, string) {
		sends++
		if blocked {
			return false, "SMTPConnectError: outbound connection unavailable"
		}
		return true, ""
	})
	now := s.options.Now()
	s.options.Now = func() time.Time { return now }
	s.options.SecurityMail = SMTPConfig{Host: "trusted.example.test"}
	if err := s.RecordSessionExposure(ctx); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		result, err := s.DispatchSecurity(ctx)
		if err != nil || result.Failed != 1 || !result.Retryable {
			t.Fatalf("outbound outage: %+v %v", result, err)
		}
		now = now.Add(time.Hour)
	}
	now = now.AddDate(1, 0, 2)
	if report, err := s.PruneCandidates(ctx); err != nil || report.Deleted != 0 {
		t.Fatalf("retention dropped a retryable security alert: %+v %v", report, err)
	}
	blocked = false
	restarted := NewDelivery(db, s.gate, s.options)
	if result, err := restarted.DispatchSecurity(ctx); err != nil || result.Sent != 1 || sends != 4 {
		t.Fatalf("route recovered after three failures: sent=%d attempts=%d err=%v", result.Sent, sends, err)
	}
	var facts, delivered int
	if err := db.QueryRow(`SELECT (SELECT COUNT(*) FROM fact_notices WHERE kind='session_exposure'), (SELECT COUNT(*) FROM notification_candidates WHERE event_type='SESSION_EXPOSURE' AND status='delivered' AND attempts=4)`).Scan(&facts, &delivered); err != nil || facts != 1 || delivered != 1 {
		t.Fatalf("recovered delivery did not reuse its original fact: %d %d %v", facts, delivered, err)
	}
}

func TestSecurityMailRetainsIndividualBackoffInOneBatch(t *testing.T) {
	ctx := context.Background()
	s, db := deliveryFixture(t, func(context.Context, SMTPConfig, string, string) (bool, string) {
		return false, "SMTPConnectError: outbound connection unavailable"
	})
	now := s.options.Now()
	s.options.Now = func() time.Time { return now }
	s.options.SecurityMail = SMTPConfig{Host: "trusted.example.test"}
	if err := s.RecordSessionExposure(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE notification_candidates SET attempts=6 WHERE event_type='SESSION_EXPOSURE'`); err != nil {
		t.Fatal(err)
	}
	now = now.Add(SessionExposureCooldown + time.Minute)
	if err := s.RecordSessionExposure(ctx); err != nil {
		t.Fatal(err)
	}
	if result, err := s.DispatchSecurity(ctx); err != nil || result.Failed != 2 {
		t.Fatalf("batched security delivery: %+v %v", result, err)
	}
	var oldDue, newDue string
	if err := db.QueryRow(`SELECT MAX(due_at),MIN(due_at) FROM notification_candidates WHERE event_type='SESSION_EXPOSURE'`).Scan(&oldDue, &newDue); err != nil {
		t.Fatal(err)
	}
	if oldDue != deliveryStamp(now.Add(30*time.Minute)) || newDue != deliveryStamp(now.Add(time.Minute)) {
		t.Fatalf("expected distinct retry times, got %s and %s", oldDue, newDue)
	}
}

func TestSecurityMailTemporaryAuthenticationRejectionRemainsBounded(t *testing.T) {
	ctx := context.Background()
	sends := 0
	s, _ := deliveryFixture(t, func(context.Context, SMTPConfig, string, string) (bool, string) {
		sends++
		return false, "SMTPRejected: 454 SMTPAuthenticationError: temporary authentication failure"
	})
	now := s.options.Now()
	s.options.Now = func() time.Time { return now }
	s.options.SecurityMail = SMTPConfig{Host: "trusted.example.test"}
	if err := s.RecordSessionExposure(ctx); err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		result, err := s.DispatchSecurity(ctx)
		if err != nil || result.Failed != 1 || result.Retryable != (attempt < maxAttempts) {
			t.Fatalf("authentication attempt %d: %+v %v", attempt, result, err)
		}
		now = now.Add(time.Hour)
	}
	if _, err := s.DispatchSecurity(ctx); err != nil || sends != maxAttempts {
		t.Fatalf("provider authentication retries were not bounded: attempts=%d error=%v", sends, err)
	}
}

func TestSessionExposureIsVisibleInSystemInboxWithoutEmail(t *testing.T) {
	s, db := deliveryFixture(t, nil)
	if err := s.RecordSessionExposure(context.Background()); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM notification_candidates WHERE event_type='SESSION_EXPOSURE'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unconfigured safety mail: %d candidates, error %v", count, err)
	}
	mux := http.NewServeMux()
	Register(mux, db, Options{Gate: s.gate, Delivery: s})
	rec := doGet(t, mux, "/api/v1/inbox?category=system_error")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), sessionExposureEvent) || !strings.Contains(rec.Body.String(), "/settings?s=security") {
		t.Fatalf("inbox: %d %s", rec.Code, rec.Body.String())
	}
}

func TestSecurityMailTestLayoutUsesClearlyLabeledReference(t *testing.T) {
	const reference = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	if sessionExposureCode("security_mail_test:"+reference) != reference {
		t.Fatal("test reference is unavailable")
	}
	body, err := renderSecurityMail(true, []securityMailIncident{{When: "2026-12-02 20:44:30 UTC+08:00", Code: reference}})
	if err != nil || !strings.Contains(body, "安全邮件测试") || !strings.Contains(body, reference) || strings.Contains(body, "疑似会话泄露") || strings.Contains(body, "href=") {
		t.Fatalf("incorrect test mail layout: %v", err)
	}
}

func TestSessionExposureUsesProtectedMailAndSharedLedger(t *testing.T) {
	ctx := context.Background()
	var sent int
	var code string
	cfg := SMTPConfig{Host: "trusted.example.test", Port: 465, User: "security@example.test", Password: "test-only-credential", ToAddr: "owner@example.test", UseSSL: true}
	s, db := deliveryFixture(t, func(_ context.Context, got SMTPConfig, subject, body string) (bool, string) {
		sent++
		if got != cfg || !strings.Contains(subject, "疑似会话泄露") || strings.Contains(body, "untrusted-content") || strings.Contains(body, cfg.Password) {
			t.Fatal("security envelope or content changed")
		}
		if len(code) != 26 || !strings.Contains(body, "<!DOCTYPE html>") || !strings.Contains(body, code) || !strings.Contains(body, "通知记录") || strings.Contains(body, "href=") || !strings.Contains(MailText(body), code) {
			t.Fatal("missing trusted incident reference or unsafe mail layout")
		}
		if sent == 1 {
			return false, "SMTPRejected: 451 untrusted-content"
		}
		return true, ""
	})
	s.options.SecurityMail = cfg
	now := s.options.Now()
	s.options.Now = func() time.Time { return now }
	for range 2 {
		if err := s.RecordSessionExposure(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.QueryRow(`SELECT substr(fact_key, length('session_exposure:') + 1) FROM fact_notices WHERE kind='session_exposure'`).Scan(&code); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSMTP(ctx, SMTPConfig{Host: "untrusted-host", User: "sender@example.test", ToAddr: "other@example.test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE app_settings SET value_json='{"enabled":false,"quietEnabled":true}' WHERE key='notifications.prefs'; UPDATE notification_candidates SET payload_json='{"summary":"untrusted-content"}' WHERE event_type='SESSION_EXPOSURE'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Dispatch(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if sent != 0 {
		t.Fatal("ordinary delivery sent a security alert")
	}
	if result, err := s.DispatchSecurity(ctx); err != nil || result.Failed != 1 || !result.Retryable {
		t.Fatalf("first delivery: %+v %v", result, err)
	}
	var problem string
	if err := db.QueryRow(`SELECT last_error FROM notification_candidates WHERE event_type='SESSION_EXPOSURE'`).Scan(&problem); err != nil || strings.Contains(problem, "untrusted-content") {
		t.Fatalf("unsafe stored SMTP response: %q %v", problem, err)
	}
	if result, err := s.DispatchSecurity(ctx); err != nil || result.Sent != 0 || sent != 1 {
		t.Fatalf("failed security mail retried before its stored due time: %+v %v", result, err)
	}
	now = now.Add(time.Minute)
	if result, err := s.DispatchSecurity(ctx); err != nil || result.Sent != 1 {
		t.Fatalf("retry: %+v %v", result, err)
	}
	if result, err := s.DispatchSecurity(ctx); err != nil || result.Sent != 0 || sent != 2 {
		t.Fatalf("duplicate delivery: %+v %v %d", result, err, sent)
	}
	var facts, delivered int
	if err := db.QueryRow(`SELECT (SELECT COUNT(*) FROM fact_notices WHERE kind='session_exposure'), (SELECT COUNT(*) FROM notification_candidates WHERE event_type='SESSION_EXPOSURE' AND status='delivered' AND attempts=2 AND recipient='security:smtp')`).Scan(&facts, &delivered); err != nil || facts != 1 || delivered != 1 {
		t.Fatalf("ledger did not match delivery: %d %d %v", facts, delivered, err)
	}
	mux := http.NewServeMux()
	Register(mux, db, Options{Gate: s.gate, Delivery: s})
	for _, test := range []struct {
		addr, forwarded, path string
		want                  bool
	}{
		{"127.0.0.1:1234", "", "/api/v1/notifications/candidates", true},
		{"192.0.2.1:1234", "", "/api/v1/notifications/candidates", false},
		{"127.0.0.1:1234", "192.0.2.1", "/api/v1/notifications/candidates", false},
		{"127.0.0.1:1234", "", "/api/v1/notifications/facts?afterId=0", false},
	} {
		request := httptest.NewRequest(http.MethodGet, test.path, nil)
		request.RemoteAddr = test.addr
		request.Host = "127.0.0.1"
		if test.forwarded != "" {
			request.Header.Set("X-Forwarded-For", test.forwarded)
		}
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		if response.Code != 200 || strings.Contains(response.Body.String(), code) != test.want {
			t.Fatalf("incorrect verification code disclosure: %s with forwarding=%t %s status=%d", test.addr, test.forwarded != "", test.path, response.Code)
		}
	}
}
