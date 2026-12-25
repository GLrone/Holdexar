package httpx

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestWriteJSONPreservesRawHTMLAndRejectsInvalidPayloadBeforeHeader(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteJSON(rec, http.StatusCreated, map[string]string{"url": "https://a.example/x?b=1&c=<2>"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := rec.Body.String(); got != `{"url":"https://a.example/x?b=1&c=<2>"}` {
		t.Fatalf("unexpected body: %s", got)
	}

	bad := httptest.NewRecorder()
	WriteJSON(bad, http.StatusOK, map[string]any{"fn": func() {}})
	if bad.Code != http.StatusInternalServerError {
		t.Fatalf("marshal error status = %d, want 500", bad.Code)
	}
}

func TestWriteValidationErrorAndQueryInt(t *testing.T) {
	ge, le := int64(1), int64(100)
	v, present, err := QueryInt(url.Values{}, "limit", 20, &ge, &le)
	if v != 20 || present || err != nil {
		t.Fatalf("default QueryInt = (%d, %v, %v)", v, present, err)
	}
	if _, _, err := QueryInt(url.Values{"limit": {"abc"}}, "limit", 20, &ge, &le); err == nil || !strings.Contains(err.Error(), "整数") {
		t.Fatalf("expected int error, got %v", err)
	}
	if _, _, err := QueryInt(url.Values{"limit": {"0"}}, "limit", 20, &ge, &le); err == nil || !strings.Contains(err.Error(), "小于") {
		t.Fatalf("expected min bound error, got %v", err)
	}
	_, _, err = QueryInt(url.Values{"limit": {"101"}}, "limit", 20, &ge, &le)
	if err == nil || !strings.Contains(err.Error(), "大于") {
		t.Fatalf("expected max bound error, got %v", err)
	}
	rec := httptest.NewRecorder()
	WriteValidationError(rec, err.Error())
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"detail":"参数 limit 不能大于 100"`) {
		t.Fatalf("422 body = %d %s", rec.Code, rec.Body.String())
	}
	nullBody := httptest.NewRecorder()
	WriteJSON(nullBody, http.StatusInternalServerError, DetailNull())
	if nullBody.Body.String() != `{"detail":null}` {
		t.Fatalf("detail null = %s", nullBody.Body.String())
	}
}

func TestDecodeJSONStrict(t *testing.T) {
	type payload struct {
		ID int `json:"id"`
	}
	var p payload
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"id":7}`))
	if err := DecodeJSON(httptest.NewRecorder(), req, 64, &p); err != nil || p.ID != 7 {
		t.Fatalf("valid payload: p=%+v err=%v", p, err)
	}
	for _, body := range []string{`{"id":7,"extra":1}`, `{"id":7} {}`, ``, `not-json`} {
		var dst payload
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		if err := DecodeJSON(httptest.NewRecorder(), req, 64, &dst); err == nil {
			t.Fatalf("expected error for body %q", body)
		}
	}
}
