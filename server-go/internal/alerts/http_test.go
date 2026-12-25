package alerts

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func ruleEndpoint(t *testing.T) func(string, string, string) (int, any) {
	s, db := fixture(t)
	observed(t, db)
	mux := http.NewServeMux()
	s.Register(mux)
	return func(method, path, body string) (int, any) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		mux.ServeHTTP(w, r)
		var v any
		if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
			t.Fatal(w.Body.String())
		}
		return w.Code, v
	}
}

func TestHTTPRuleRejectsInvalidGameBeforePreviewAndAdd(t *testing.T) {
	request := ruleEndpoint(t)
	const path = "/api/v1/alerts"
	for _, appid := range []string{"620.1", "620.00000000000000001", "9007199254740992", "0", "-1", "null"} {
		body := `{"appid":` + appid + `,"region":"US","targetType":"price","targetValue":999,"config":{"currency":"USD"}}`
		for _, endpoint := range []string{path + "/preview", path} {
			if code, _ := request("POST", endpoint, body); code != 400 {
				t.Errorf("%s appid=%s: %d", endpoint, appid, code)
			}
		}
	}
	for _, endpoint := range []string{path, path + "/events"} {
		if code, v := request("GET", endpoint, ""); code != 200 || len(v.([]any)) != 0 {
			t.Errorf("%s: unexpected records after rejected requests", endpoint)
		}
	}
}

func TestHTTPRuleRejectsChangedGameBeforeEvaluation(t *testing.T) {
	request := ruleEndpoint(t)
	const path = "/api/v1/alerts"
	code, _ := request("POST", path, `{"appid":620,"region":"US","targetType":"price","targetValue":100,"config":{"currency":"USD"}}`)
	if code != 200 {
		t.Fatal(code)
	}
	for _, appid := range []string{"621", "null", "620.1"} {
		if code, v := request("PUT", path+"/1", `{"appid":`+appid+`,"targetValue":999}`); code != 400 {
			t.Errorf("appid=%s: %d %#v", appid, code, v)
		}
	}
	_, saved := request("GET", path, "")
	_, events := request("GET", path+"/events", "")
	rule := saved.([]any)[0].(map[string]any)
	if rule["appid"] != float64(620) || rule["targetValue"] != float64(100) || rule["active"] != true || rule["lastTriggeredAt"] != nil || len(events.([]any)) != 0 {
		t.Fatalf("rule=%#v events=%#v", rule, events)
	}
	if code, v := request("PUT", path+"/1", `{"appid":620,"targetValue":999}`); code != 200 || v.(map[string]any)["active"] != false {
		t.Fatalf("same game: %d %#v", code, v)
	}
}

func TestHTTPRuleWritesKeepListFields(t *testing.T) {
	request := ruleEndpoint(t)
	const path = "/api/v1/alerts"
	for _, step := range []struct{ method, url, body string }{
		{"POST", path, `{"appid":620,"region":"US","targetType":"price","targetValue":100,"config":{"currency":"USD"}}`},
		{"PUT", path + "/1", `{"active":false}`},
	} {
		code, saved := request(step.method, step.url, step.body)
		if code != 200 {
			t.Fatalf("%s: %d %#v", step.method, code, saved)
		}
		_, list := request("GET", path, "")
		row := list.([]any)[0].(map[string]any)
		if row["gameName"] != "传送门2" || !strings.HasSuffix(row["gameHeader"].(string), "/620/header.jpg") || !reflect.DeepEqual(saved, row) {
			t.Errorf("%s: saved=%#v list=%#v", step.method, saved, row)
		}
	}
}

func TestHTTPRuleWriteAndVisibleHistory(t *testing.T) {
	request := ruleEndpoint(t)
	code, _ := request("POST", "/api/v1/alerts", `{"appid":620,"region":"US","targetType":"price","targetValue":999,"config":{"currency":"USD"}}`)
	if code != 200 {
		t.Fatal(code)
	}
	code, value := request("GET", "/api/v1/alerts/events", "")
	if code != 200 || len(value.([]any)) != 1 {
		t.Fatalf("%d %#v", code, value)
	}
	event := value.([]any)[0].(map[string]any)
	if event["price"] != float64(999) || event["priceText"] != "$9.99" || event["notified"] != false {
		t.Fatal(event)
	}
	if code, _ = request("DELETE", "/api/v1/alerts/events/1", ""); code != 409 {
		t.Fatal(code)
	}
	if code, _ = request("POST", "/api/v1/alerts", `{"appid":620,"region":"US","targetType":"price","targetValue":1.5}`); code != 400 {
		t.Fatal(code)
	}
	if code, _ = request("POST", "/api/v1/alerts/preview", `{"appid":620,"region":"US","targetType":"pct","targetValue":50}`); code != 200 {
		t.Fatal(code)
	}
	if code, _ = request("PUT", "/api/v1/alerts/999", `{"active":false}`); code != 404 {
		t.Fatal(code)
	}
}

func TestHTTPSearchPunctuationOnlyQuery(t *testing.T) {
	request := ruleEndpoint(t)
	code, v := request("GET", "/api/v1/alerts/search?q=!!!", "")
	if code != 200 {
		t.Fatalf("status=%d body=%#v", code, v)
	}
	payload, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("unexpected payload=%#v", v)
	}
	items, ok := payload["items"].([]any)
	if !ok || len(items) != 0 {
		t.Fatalf("items=%#v", payload["items"])
	}
}
