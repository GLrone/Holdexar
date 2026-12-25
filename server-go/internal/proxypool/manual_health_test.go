package proxypool

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
)

func TestManualHealthChecksThroughProxyAndDisablesFifthFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "holdexar.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.InitializeFreshDatabase(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "fixture.test" {
			t.Errorf("not a proxied request: %s", r.URL)
		}
		fmt.Fprint(w, "<html>blocked</html>")
	}))
	defer server.Close()
	host, portText, _ := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	port, _ := strconv.Atoi(portText)
	if _, err := db.Exec(`INSERT INTO proxies(id,scheme,host,port,enabled,status,consecutive_failures) VALUES(1,'http',?,?,1,'failed',4)`, host, port); err != nil {
		t.Fatal(err)
	}
	checker := &ManualHealth{DB: db, Gate: store.NewWriteGate(db, path), DataDir: filepath.Dir(path), Target: "http://fixture.test/store"}
	result, err := checker.Check(t.Context(), 0, true)
	if err != nil || len(result) != 1 || !strings.Contains(string(result[0]), `"testError":"非 JSON`) {
		t.Fatalf("result=%s err=%v", result, err)
	}
	var enabled, failures, logs int
	if err := db.QueryRow(`SELECT enabled,consecutive_failures,(SELECT count(*) FROM proxy_events WHERE kind='test') FROM proxies WHERE id=1`).Scan(&enabled, &failures, &logs); err != nil || enabled != 0 || failures != 5 || logs != 1 {
		t.Fatalf("enabled=%d fails=%d events=%d err=%v", enabled, failures, logs, err)
	}
}

func TestHealthSettingPortChangeRunsOutsideWriteGate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "holdexar.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.InitializeFreshDatabase(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	gate := store.NewWriteGate(db, path)
	defer gate.Close()

	var restarted []int
	var failRestart bool
	checker := &ManualHealth{
		DB:      db,
		Gate:    gate,
		DataDir: filepath.Dir(path),
		RestartKernelForPort: func(ctx context.Context, port int) error {
			// 在回调内再申请写闸：若外层持闸调用必然死锁超时。
			writeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if err := gate.WithWrite(writeCtx, store.PriorityBackground, func(conn *sql.Conn) error {
				return settings.WriteValue(writeCtx, conn, "proxy.probe_marker", port)
			}); err != nil {
				return fmt.Errorf("write gate blocked during restart: %w", err)
			}
			restarted = append(restarted, port)
			if failRestart {
				return errors.New("bind failed")
			}
			return nil
		},
	}
	mux := http.NewServeMux()
	checker.Register(mux)

	doPut := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/proxies/strategy", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 非法模式或非法端口在触碰重启与写闸前拦截。
	if rec := doPut(`{"clashPortMode":"invalid"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "auto 或 fixed") {
		t.Fatalf("非法模式应 400：%d %s", rec.Code, rec.Body.String())
	}
	if rec := doPut(`{"clashPortMode":"fixed","clashPort":70000}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "1 到 65535") {
		t.Fatalf("越界端口应 400：%d %s", rec.Code, rec.Body.String())
	}
	if len(restarted) != 0 {
		t.Fatalf("参数校验失败不应触发重启：%v", restarted)
	}

	// 重启失败：不得写库，且返回错误细节。
	failRestart = true
	if rec := doPut(`{"clashPortMode":"fixed","clashPort":18456}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "代理端口切换失败") {
		t.Fatalf("重启失败应 400 且带原因：%d %s", rec.Code, rec.Body.String())
	}
	if mode, port, _ := readKernelPortConfig(t.Context(), db); mode != "auto" || port != nil {
		t.Fatalf("重启失败后不应写库：mode=%q port=%v", mode, port)
	}

	// 重启成功：回调内 WriteGate 不阻塞，随后库内配置落盘。
	failRestart = false
	restarted = nil
	rec := doPut(`{"clashPortMode":"fixed","clashPort":18456}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("合法端口切换应 200：%d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["clashPortMode"] != "fixed" || out["clashPort"] != float64(18456) {
		t.Fatalf("响应策略不符：%v", out)
	}
	if len(restarted) != 1 || restarted[0] != 18456 {
		t.Fatalf("重启回调次数/端口不符：%v", restarted)
	}

	// 相同固定端口幂等，不重复重启。
	if rec := doPut(`{"clashPortMode":"fixed","clashPort":18456}`); rec.Code != http.StatusOK {
		t.Fatalf("同端口幂等应 200：%d %s", rec.Code, rec.Body.String())
	}
	if len(restarted) != 1 {
		t.Fatalf("同端口不应重复重启：%v", restarted)
	}

	// 切回 auto：不触发重启并保留已存端口。
	if rec := doPut(`{"clashPortMode":"auto"}`); rec.Code != http.StatusOK {
		t.Fatalf("切回 auto 应 200：%d %s", rec.Code, rec.Body.String())
	}
	if len(restarted) != 1 {
		t.Fatalf("切回 auto 不应重启：%v", restarted)
	}
	var rawPort int
	if err := db.QueryRow(`SELECT json_extract(value_json,'$') FROM app_settings WHERE key='proxy.clash_port'`).Scan(&rawPort); err != nil || rawPort != 18456 {
		t.Fatalf("切回 auto 应保留原端口：%d %v", rawPort, err)
	}
}
