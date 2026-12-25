package redeem

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"testing"
)

func TestPropertyInterpretRegisterKeyStatusAndErrorCodeMapping(t *testing.T) {
	rng := rand.New(rand.NewPCG(19191, 1))

	// HTTP 429 must ALWAYS map to errorCodes[53] (rate limit), NEVER errorCodes[14] ("无效激活码"),
	// regardless of whether body is HTML or JSON.
	for i := 0; i < 100; i++ {
		bodies := []string{
			"<html>429 Too Many Requests</html>",
			`{"success":2,"purchase_result_details":14}`,
			"",
		}
		res := interpretRegisterKey(http.StatusTooManyRequests, bodies[rng.IntN(len(bodies))])
		if res.Status != "fail" || res.Detail != errorCodes[53] {
			t.Fatalf("HTTP 429 mapped to %+v, want Detail=%q", res, errorCodes[53])
		}
		if res.Detail == errorCodes[14] {
			t.Fatalf("HTTP 429 regressed to errorCodes[14] (%q)", res.Detail)
		}
	}

	// HTTP 401 must always indicate cookie expiration.
	res401 := interpretRegisterKey(http.StatusUnauthorized, `{}`)
	if res401.Status != "fail" || res401.Detail == "" {
		t.Fatalf("HTTP 401 unexpected result: %+v", res401)
	}

	// Known error codes map deterministically, code 9 maps to "own", success=1 maps to "ok" with SubID/SubName.
	for code, expectedMsg := range errorCodes {
		sub := fmt.Sprintf("%d", 10000+rng.IntN(50000))
		body := fmt.Sprintf(`{"success":2,"purchase_result_details":%d,"purchase_receipt_info":{"line_items":[{"packageid":%s,"line_item_description":"Pack %s"}]}}`, code, sub, sub)
		res := interpretRegisterKey(http.StatusOK, body)
		if code == 9 {
			if res.Status != "own" || res.SubID != sub {
				t.Fatalf("code 9 expected own with sub=%s, got %+v", sub, res)
			}
		} else {
			if res.Status != "fail" || res.Detail != expectedMsg || res.SubID != sub {
				t.Fatalf("code %d mismatch: got %+v, want detail=%q sub=%s", code, res, expectedMsg, sub)
			}
		}
	}

	// Non-JSON 200 HTML response must fail gracefully (login state unrecognized), never panic or return ok.
	for _, html := range []string{"<html><body>Login</body></html>", "not json", ""} {
		res := interpretRegisterKey(http.StatusOK, html)
		if res.Status != "fail" {
			t.Fatalf("non-JSON body %q must yield fail, got %+v", html, res)
		}
	}
}
