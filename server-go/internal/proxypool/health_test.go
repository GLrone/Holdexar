package proxypool

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

type stubTarget struct {
	server    *httptest.Server
	browseOK  atomic.Bool
	closeHard func()
}

func newStubTarget(t *testing.T) *stubTarget {
	t.Helper()
	st := &stubTarget{}
	mux := http.NewServeMux()
	mux.HandleFunc("/generate_204", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/IStoreBrowseService/GetItems/v1/", func(w http.ResponseWriter, r *http.Request) {
		if !st.browseOK.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("steam down"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"response":{"store_items":[{"appid":220,"success":1,
			"best_purchase_option":{"final_price_in_cents":"999"}}]}}`))
	})
	mux.HandleFunc("/ip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("127.0.0.1"))
	})
	st.server = httptest.NewServer(mux)
	st.closeHard = st.server.Close
	t.Cleanup(st.server.Close)
	return st
}

func liveProxyHandler(client *http.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		target := r.URL.String()
		if r.URL.Host == "" {
			target = "http://" + r.Host + r.URL.RequestURI()
		}
		upstream, err := client.Get(target)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer upstream.Body.Close()
		w.WriteHeader(upstream.StatusCode)
		buf := make([]byte, 4096)
		for {
			n, rerr := upstream.Body.Read(buf)
			if n > 0 {
				_, _ = w.Write(buf[:n])
			}
			if rerr != nil {
				break
			}
		}
	}
}

func newStubProxy(t *testing.T) *httptest.Server {
	t.Helper()
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	server := httptest.NewServer(liveProxyHandler(client))
	t.Cleanup(server.Close)
	return server
}

type stubController struct {
	server    *httptest.Server
	mu        sync.Mutex
	now       map[string]string
	delayFail atomic.Int32
}

func newStubController(t *testing.T) *stubController {
	t.Helper()
	sc := &stubController{now: map[string]string{}}
	proxies := func(name string) map[string]any {
		sc.mu.Lock()
		got, ok := sc.now[name]
		sc.mu.Unlock()
		if ok {
			return map[string]any{"now": got}
		}
		return map[string]any{"now": ""}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/proxies/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/proxies/")
		switch {
		case strings.HasSuffix(rest, "/delay"):
			if code := sc.delayFail.Load(); code != 0 {
				w.WriteHeader(int(code))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"delay": 42}`))
		case r.Method == http.MethodPut:
			var body struct {
				Name string `json:"name"`
			}
			_ = jsonUnmarshalUseNumber([]byte(readAllBody(r)), &body)
			sc.mu.Lock()
			sc.now[rest] = body.Name
			sc.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(proxies(rest))
		}
	})
	sc.server = httptest.NewServer(mux)
	t.Cleanup(sc.server.Close)
	return sc
}

func readAllBody(r *http.Request) string {
	buf := make([]byte, 0, 256)
	tmp := make([]byte, 128)
	for {
		n, err := r.Body.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			break
		}
	}
	return string(buf)
}

func newHealthChecker(t *testing.T, lanes int) (*HealthChecker, *stubController, *stubTarget, []*httptest.Server) {
	t.Helper()
	db, gate, dir := newTestDB(t)
	if err := EnsureSchema(context.Background(), mustConn(t, db)); err != nil {
		t.Fatal(err)
	}
	controller := newStubController(t)
	target := newStubTarget(t)
	proxies := make([]*httptest.Server, 0, lanes)
	var laneLines strings.Builder
	for i := 0; i < lanes; i++ {
		proxy := newStubProxy(t)
		proxies = append(proxies, proxy)
		port := portOf(t, proxy)
		laneLines.WriteString(fmt.Sprintf("  - name: HlProbeLane-%d-in\n    type: mixed\n    port: %d\n    listen: 127.0.0.1\n    proxy: HlProbeLane-%d\n", i+1, port, i+1))
	}
	var groupLines strings.Builder
	if lanes > 0 {
		groupLines.WriteString("proxy-groups:\n")
	}
	for i := 0; i < lanes; i++ {
		groupLines.WriteString(fmt.Sprintf("  - name: HlProbeLane-%d\n    type: select\n    include-all: true\n", i+1))
	}
	mixedPort := 0
	if lanes == 0 {
		mixedProxy := newStubProxy(t)
		proxies = append(proxies, mixedProxy)
		mixedPort = portOf(t, mixedProxy)
	}
	configPath := filepath.Join(dir, "runtime.yaml")
	configText := fmt.Sprintf("mixed-port: %d\n", mixedPort) +
		groupLines.String() + "listeners:\n" + laneLines.String()
	if err := os.WriteFile(configPath, []byte(configText), 0o644); err != nil {
		t.Fatal(err)
	}
	h := &HealthChecker{
		DB: db, Gate: gate, DataDir: dir,
		ControllerURL: controller.server.URL, Secret: "test-secret",
		ConfigPath: configPath, Now: func() time.Time { return time.Date(2026, 10, 31, 12, 0, 0, 0, timeutil.Beijing) },
	}
	return h, controller, target, proxies
}

func portOf(t *testing.T, server *httptest.Server) int {
	t.Helper()
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	var port int
	if _, err := fmt.Sscanf(u.Port(), "%d", &port); err != nil {
		t.Fatalf("桩端口解析失败：%v", err)
	}
	return port
}

func mustConn(t *testing.T, db *sql.DB) *sql.Conn {
	t.Helper()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func seedNode(t *testing.T, db *sql.DB, runtimeName string, state string, failures int64, subID any) int64 {
	t.Helper()
	res, err := db.Exec(`INSERT INTO proxy_nodes
		(node_id, runtime_name, proxy_type, state, subscription_id, consecutive_failures)
		VALUES (?, ?, 'ss', ?, ?, ?)`,
		"fp-"+runtimeName, runtimeName, state, subID, failures)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func queryInt(t *testing.T, db *sql.DB, query string, args ...any) int64 {
	t.Helper()
	var out sql.NullInt64
	if err := db.QueryRow(query, args...).Scan(&out); err != nil {
		t.Fatalf("查询 %s 失败：%v", query, err)
	}
	if !out.Valid {
		return -1
	}
	return out.Int64
}

func queryString(t *testing.T, db *sql.DB, query string, args ...any) sql.NullString {
	t.Helper()
	var out sql.NullString
	if err := db.QueryRow(query, args...).Scan(&out); err != nil {
		t.Fatalf("查询 %s 失败：%v", query, err)
	}
	return out
}

func countRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestL0CheckPoolWriteBack(t *testing.T) {
	h, _, _, _ := newHealthChecker(t, 0)
	for _, name := range []string{"n1", "n2", "n3"} {
		seedNode(t, h.DB, name, NodeNew, 0, int64(1))
	}
	outcomes, err := h.L0CheckPool(context.Background(), []string{"n1", "n2", "n3"}, ProbeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(outcomes) != 3 {
		t.Fatalf("应有 3 条 L0 结论，实际 %d", len(outcomes))
	}
	for _, o := range outcomes {
		if !o.OK || o.DelayMS != 42 {
			t.Fatalf("L0 应全部成功： %+v", o)
		}
	}
	if got := queryInt(t, h.DB, `SELECT l0_delay_ms FROM proxy_nodes WHERE runtime_name = 'n1'`); got != 42 {
		t.Fatalf("延迟应挂到节点行，实际 %v", got)
	}
	if n := countRows(t, h.DB, `SELECT COUNT(*) FROM health_observations`); n != 0 {
		t.Fatalf("L0 成功不落观测行，实际 %d 行", n)
	}
}

func TestL0CheckPoolFailureObservationOnly(t *testing.T) {
	h, controller, _, _ := newHealthChecker(t, 0)
	controller.delayFail.Store(500)
	for _, name := range []string{"n1", "n2"} {
		seedNode(t, h.DB, name, NodeActive, 0, int64(1))
	}
	outcomes, err := h.L0CheckPool(context.Background(), []string{"n1", "n2"}, ProbeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(outcomes) != 2 || outcomes[0].OK {
		t.Fatalf("L0 应失败：%+v", outcomes)
	}
	if n := countRows(t, h.DB, `SELECT COUNT(*) FROM health_observations WHERE level = 'L0'`); n != 2 {
		t.Fatalf("失败应落 L0 观测，实际 %d 行", n)
	}
	if state := queryString(t, h.DB, `SELECT state FROM proxy_nodes WHERE runtime_name = 'n1'`); state.String != NodeActive {
		t.Fatalf("L0 失败不得推进状态，实际 %s", state.String)
	}
	if failures := queryInt(t, h.DB, `SELECT consecutive_failures FROM proxy_nodes WHERE runtime_name = 'n1'`); failures != 0 {
		t.Fatalf("L0 失败不得累加计数，实际 %d", failures)
	}
}

func TestExitIPCheckPoolLanePath(t *testing.T) {
	h, _, _, proxies := newHealthChecker(t, 2)
	if got := len(h.Lanes()); got != 2 {
		t.Fatalf("应读到 2 条在听 lane，实际 %d", got)
	}
	for _, name := range []string{"n1", "n2", "n3", "n4"} {
		seedNode(t, h.DB, name, NodeNew, 0, int64(1))
	}
	echoURL := newStubTarget(t).server.URL + "/ip"
	outcomes, err := h.ExitIPCheckPool(context.Background(), []string{"n1", "n2", "n3", "n4"},
		ExitProbeOptions{URL: echoURL, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range outcomes {
		if !o.OK || o.ExitIP != "127.0.0.1" {
			t.Fatalf("回环拓扑下出口身份应为 127.0.0.1：%+v", o)
		}
	}
	if got := queryString(t, h.DB, `SELECT exit_ip FROM proxy_nodes WHERE runtime_name = 'n4'`); got.String != "127.0.0.1" {
		t.Fatalf("exit_ip 未落节点行：%v", got)
	}
	if n := countRows(t, h.DB, `SELECT COUNT(*) FROM health_observations WHERE level = 'L1' AND ok = 1`); n != 4 {
		t.Fatalf("L1 观测应 4 行，实际 %d", n)
	}
	_ = proxies
}

func TestExitIPCheckPoolFailureKeepsExitIP(t *testing.T) {
	h, _, _, _ := newHealthChecker(t, 0)
	seedNode(t, h.DB, "n1", NodeActive, 0, int64(1))
	if _, err := h.DB.Exec(`UPDATE proxy_nodes SET exit_ip = '9.9.9.9' WHERE runtime_name = 'n1'`); err != nil {
		t.Fatal(err)
	}
	outcomes, err := h.ExitIPCheckPool(context.Background(), []string{"n1"}, ExitProbeOptions{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if outcomes[0].OK || outcomes[0].ExitIP != "" {
		t.Fatalf("应失败：%+v", outcomes[0])
	}
	if got := queryString(t, h.DB, `SELECT exit_ip FROM proxy_nodes WHERE runtime_name = 'n1'`); got.String != "9.9.9.9" {
		t.Fatalf("目标服务故障不得擦出口身份，实际 %v", got)
	}
	if state := queryString(t, h.DB, `SELECT state FROM proxy_nodes WHERE runtime_name = 'n1'`); state.String != NodeActive {
		t.Fatalf("L1 失败不得推进状态，实际 %s", state.String)
	}
}

func TestBusinessCheckPoolLanePathPromotes(t *testing.T) {
	h, _, target, _ := newHealthChecker(t, 3)
	target.browseOK.Store(true)
	names := []string{"n1", "n2", "n3", "n4"}
	for _, name := range names {
		seedNode(t, h.DB, name, NodeNew, 0, int64(1))
	}
	outcomes, err := h.BusinessCheckPool(context.Background(), names,
		BusinessProbeOptions{URL: target.server.URL + "/IStoreBrowseService/GetItems/v1/", Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if len(outcomes) != 4 {
		t.Fatalf("应有 4 条 L2 结论，实际 %d", len(outcomes))
	}
	for _, o := range outcomes {
		if !o.OK || o.FinalPriceCents != 999 || o.State != NodeActive {
			t.Fatalf("业务成功应晋升 ACTIVE：%+v", o)
		}
	}
	if state := queryString(t, h.DB, `SELECT state FROM proxy_nodes WHERE runtime_name = 'n2'`); state.String != NodeActive {
		t.Fatalf("节点未晋升：%v", state)
	}
	if n := countRows(t, h.DB, `SELECT COUNT(*) FROM health_observations WHERE level = 'L2' AND ok = 1`); n != 4 {
		t.Fatalf("L2 观测应 4 行，实际 %d", n)
	}
}

func TestBusinessCommitTargetFailureNoPenalty(t *testing.T) {
	h, _, target, _ := newHealthChecker(t, 0)
	seedNode(t, h.DB, "n1", NodeActive, 2, int64(1))
	outcomes, err := h.BusinessCheckPool(context.Background(), []string{"n1"},
		BusinessProbeOptions{URL: target.server.URL + "/IStoreBrowseService/GetItems/v1/", Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	o := outcomes[0]
	if o.OK || o.Attribution != "target" {
		t.Fatalf("应为 target 归因失败：%+v", o)
	}
	if state := queryString(t, h.DB, `SELECT state FROM proxy_nodes WHERE runtime_name = 'n1'`); state.String != NodeActive {
		t.Fatalf("目标服务故障不得罚节点，实际 %s", state.String)
	}
	if failures := queryInt(t, h.DB, `SELECT consecutive_failures FROM proxy_nodes WHERE runtime_name = 'n1'`); failures != 2 {
		t.Fatalf("失败计数不得累加，实际 %d", failures)
	}
}

func TestBusinessCommitTransportFailureFailsFast(t *testing.T) {
	h, _, _, _ := newHealthChecker(t, 0)
	seedNode(t, h.DB, "n1", NodeActive, 0, int64(1))
	result := BusinessResult{RuntimeName: "n1",
		Detail: fmt.Sprintf("%s: ConnectTimeout", TargetServiceFail)}
	if _, err := h.commitBusinessWave(context.Background(), []struct {
		row    nodeRow
		result BusinessResult
	}{{row: nodeRow{ID: 1, NodeID: "fp-n1", State: NodeActive, SubscriptionID: sql.NullInt64{Int64: 1, Valid: true}}, result: result}}, time.Now(), "target", 0); err != nil {
		t.Fatal(err)
	}
	if state := queryString(t, h.DB, `SELECT state FROM proxy_nodes WHERE runtime_name = 'n1'`); state.String != NodeDead {
		t.Fatalf("传输失败应 fail-fast 判死，实际 %s", state.String)
	}
	if failures := queryInt(t, h.DB, `SELECT consecutive_failures FROM proxy_nodes WHERE runtime_name = 'n1'`); failures != 1 {
		t.Fatalf("失败计数应 +1，实际 %d", failures)
	}
}

func TestBusinessCommitRollbackAll(t *testing.T) {
	db, gate, dir := newTestDB(t)
	if err := EnsureSchema(context.Background(), mustConn(t, db)); err != nil {
		t.Fatal(err)
	}
	conn := mustConn(t, db)
	if err := EnsureHealthSchema(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER boom_on_obs BEFORE INSERT ON health_observations
		WHEN NEW.detail = 'BOOM' BEGIN SELECT RAISE(ABORT, '写入失败注入'); END`); err != nil {
		t.Fatal(err)
	}
	seedNode(t, db, "n1", NodeNew, 0, int64(1))
	seedNode(t, db, "n2", NodeNew, 0, int64(1))
	h := &HealthChecker{
		DB: db, Gate: gate, DataDir: dir,
		ControllerURL: "http://127.0.0.1:1", ConfigPath: filepath.Join(dir, "none.yaml"),
		Now: func() time.Time { return time.Now() },
	}
	probed := []struct {
		row    nodeRow
		result BusinessResult
	}{
		{row: nodeRow{ID: 1, NodeID: "fp-n1", State: NodeNew, SubscriptionID: sql.NullInt64{Int64: 1, Valid: true}},
			result: BusinessResult{RuntimeName: "n1", OK: true, Detail: "BUSINESS_OK"}},
		{row: nodeRow{ID: 2, NodeID: "fp-n2", State: NodeNew, SubscriptionID: sql.NullInt64{Int64: 1, Valid: true}},
			result: BusinessResult{RuntimeName: "n2", Detail: "BOOM"}},
	}
	if _, err := h.commitBusinessWave(context.Background(), probed, time.Now(), "target", 0); err == nil {
		t.Fatalf("注入的写入失败必须浮出")
	}
	if state := queryString(t, db, `SELECT state FROM proxy_nodes WHERE runtime_name = 'n1'`); state.String != NodeNew {
		t.Fatalf("回滚后 n1 应保持 NEW，实际 %s", state.String)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM health_observations`); n != 0 {
		t.Fatalf("回滚后不应有观测行，实际 %d", n)
	}
	if err := gate.WithWrite(context.Background(), store.PriorityBackground, func(c *sql.Conn) error {
		_, err := c.ExecContext(context.Background(), `SELECT 1`)
		return err
	}); err != nil {
		t.Fatalf("回滚后写闸应可用：%v", err)
	}
}

func TestIngestNodeCheckSuccessClearsCooldown(t *testing.T) {
	db, _, _ := newTestDB(t)
	conn := mustConn(t, db)
	if err := EnsureSchema(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	if err := EnsureHealthSchema(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	seedNode(t, db, "n1", NodeDead, 3, int64(1))
	if _, err := db.Exec(`UPDATE proxy_nodes SET cooldown_until = '2026-10-31 23:00:00.000000' WHERE runtime_name = 'n1'`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, timeutil.Beijing)
	result, err := IngestNodeCheck(context.Background(), conn, 1, []CheckRow{{
		Name: "n1", Alive: true, ExitIP: "1.2.3.4", MS: 88, Probed: true,
	}}, map[string]string{"n1": "fp-n1"}, now, 7, "")
	if err != nil {
		t.Fatal(err)
	}
	if result.Matched != 1 || result.Activated != 1 || result.ExitIPsAdded != 1 || !result.Changed() {
		t.Fatalf("账目不符：%+v", result)
	}
	var state string
	var failures int64
	var cooldown sql.NullString
	if err := db.QueryRow(`SELECT state, consecutive_failures, CAST(cooldown_until AS TEXT)
		FROM proxy_nodes WHERE runtime_name = 'n1'`).Scan(&state, &failures, &cooldown); err != nil {
		t.Fatal(err)
	}
	if state != NodeActive || failures != 0 || cooldown.Valid {
		t.Fatalf("成功证据应复活并清冷却：state=%s failures=%d cooldown=%v", state, failures, cooldown)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM health_observations WHERE level='L2' AND ok=1 AND run_id=7`); n != 1 {
		t.Fatalf("应落 L2 成功观测，实际 %d", n)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM health_observations WHERE level='L1' AND ok=1`); n != 1 {
		t.Fatalf("有出口 IP 应落 L1 观测，实际 %d", n)
	}
}

func TestIngestNodeCheckTransportFailureCooldownTiers(t *testing.T) {
	db, _, _ := newTestDB(t)
	conn := mustConn(t, db)
	if err := EnsureSchema(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	if err := EnsureHealthSchema(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	seedNode(t, db, "n1", NodeActive, 0, int64(1))
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, timeutil.Beijing)
	if _, err := IngestNodeCheck(context.Background(), conn, 1, []CheckRow{{
		Name: "n1", Alive: false, Probed: true,
	}}, map[string]string{"n1": "fp-n1"}, now, 0, ""); err != nil {
		t.Fatal(err)
	}
	var state string
	var failures int64
	var cooldown sql.NullString
	if err := db.QueryRow(`SELECT state, consecutive_failures, CAST(cooldown_until AS TEXT)
		FROM proxy_nodes WHERE runtime_name = 'n1'`).Scan(&state, &failures, &cooldown); err != nil {
		t.Fatal(err)
	}
	if state != NodeDead || failures != 1 {
		t.Fatalf("传输失败应判死并计 1 次：state=%s failures=%d", state, failures)
	}
	if !cooldown.Valid || !strings.HasPrefix(cooldown.String, "2026-10-31 12:30") {
		t.Fatalf("第 1 次失败应冷却 30 分钟，实际 %v", cooldown)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM health_observations WHERE detail='CLASH_STEAM_TRANSPORT_FAILURE'`); n != 1 {
		t.Fatalf("应落传输失败观测，实际 %d", n)
	}
	if _, err := IngestNodeCheck(context.Background(), conn, 1, []CheckRow{{
		Name: "n1", Alive: false, Probed: true,
	}}, map[string]string{"n1": "fp-n1"}, now, 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT CAST(cooldown_until AS TEXT) FROM proxy_nodes
		WHERE runtime_name = 'n1'`).Scan(&cooldown); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cooldown.String, "2026-10-31 13:00") {
		t.Fatalf("第 2 次失败应冷却 60 分钟，实际 %v", cooldown)
	}
}

func TestIngestNodeCheckSteamResponseNoPenalty(t *testing.T) {
	db, _, _ := newTestDB(t)
	conn := mustConn(t, db)
	if err := EnsureSchema(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	if err := EnsureHealthSchema(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	seedNode(t, db, "n1", NodeActive, 2, int64(1))
	if _, err := db.Exec(`UPDATE proxy_nodes SET cooldown_until = '2026-10-31 23:00:00.000000' WHERE runtime_name = 'n1'`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, timeutil.Beijing)
	result, err := IngestNodeCheck(context.Background(), conn, 1, []CheckRow{{
		Name: "n1", Alive: false, SteamStatus: 503, HasSteam: true, Probed: true,
	}}, map[string]string{"n1": "fp-n1"}, now, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if result.Deactivated != 0 {
		t.Fatalf("Steam 响应在场不得罚节点：%+v", result)
	}
	var state string
	var failures int64
	var cooldown sql.NullString
	if err := db.QueryRow(`SELECT state, consecutive_failures, CAST(cooldown_until AS TEXT)
		FROM proxy_nodes WHERE runtime_name = 'n1'`).Scan(&state, &failures, &cooldown); err != nil {
		t.Fatal(err)
	}
	if state != NodeActive || failures != 2 || cooldown.Valid {
		t.Fatalf("HTTP 错误响应应只清冷却不罚：state=%s failures=%d cooldown=%v", state, failures, cooldown)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM health_observations WHERE detail='CLASH_STEAM_HTTP_ERROR'`); n != 1 {
		t.Fatalf("应落 HTTP 错误观测，实际 %d", n)
	}
}

func TestIngestNodeCheckValidationAndSkip(t *testing.T) {
	db, _, _ := newTestDB(t)
	conn := mustConn(t, db)
	if err := EnsureSchema(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	if err := EnsureHealthSchema(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	seedNode(t, db, "n1", NodeActive, 0, int64(1))
	seedNode(t, db, "foreign", NodeActive, 0, int64(2))
	now := time.Now()
	if _, err := IngestNodeCheck(context.Background(), conn, 1, []CheckRow{{
		Name: "ghost", Alive: true, Probed: true,
	}}, map[string]string{"ghost": "fp-missing"}, now, 0, ""); err == nil {
		t.Fatalf("未登记身份必须报错")
	}
	if _, err := IngestNodeCheck(context.Background(), conn, 1, []CheckRow{{
		Name: "foreign", Alive: true, Probed: true,
	}}, map[string]string{"foreign": "fp-foreign"}, now, 0, ""); err == nil {
		t.Fatalf("跨订阅归属必须报错")
	}
	if _, err := IngestNodeCheck(context.Background(), conn, 1, []CheckRow{{
		Name: "n1", Alive: false, Probed: false,
	}}, map[string]string{"n1": "fp-n1"}, now, 0, ""); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM health_observations`); n != 0 {
		t.Fatalf("未探到的行不得落账，实际 %d 行", n)
	}
	if failures := queryInt(t, db, `SELECT consecutive_failures FROM proxy_nodes WHERE runtime_name='n1'`); failures != 0 {
		t.Fatalf("未探到的行不得累加失败，实际 %d", failures)
	}
}

func TestAttributeGateway502(t *testing.T) {
	ctx := context.Background()
	detail, attr := AttributeGateway502(ctx, "http://127.0.0.1:1", "", "n1", "http://t", "upstream says no", time.Second)
	if attr != "target" || !strings.HasPrefix(detail, TargetServiceFail) {
		t.Fatalf("有响应体应归因目标服务：%s %s", attr, detail)
	}
	controller := newStubController(t)
	detail, attr = AttributeGateway502(ctx, controller.server.URL, "", "n1", "http://t", "", time.Second)
	if attr != "target" {
		t.Fatalf("通道通时应归因目标服务：%s %s", attr, detail)
	}
	controller.delayFail.Store(500)
	detail, attr = AttributeGateway502(ctx, controller.server.URL, "", "n1", "http://t", "", time.Second)
	if attr != "node" || !strings.HasPrefix(detail, NodeTunnelFailed) {
		t.Fatalf("通道断应归因节点隧道：%s %s", attr, detail)
	}
	detail, attr = AttributeGateway502(ctx, "http://127.0.0.1:1", "", "n1", "http://t", "", time.Second)
	if attr != "uncertain" || !strings.HasPrefix(detail, UncertainFailure) {
		t.Fatalf("控制器不可达应归因不确定：%s %s", attr, detail)
	}
}

func TestRequestViaPortDisablesKeepAlivesAndBoundsBody(t *testing.T) {
	var addrs []string
	var mu sync.Mutex
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		addrs = append(addrs, r.RemoteAddr)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		chunk := strings.Repeat("a", 4096)
		for range (4<<20)/4096 + 4 {
			_, _ = w.Write([]byte(chunk))
		}
	}))
	defer proxy.Close()

	u, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	var port int
	if _, err := fmt.Sscanf(u.Port(), "%d", &port); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	code, body, _, errType := requestViaPort(ctx, port, "http://example.invalid/big", 5*time.Second)
	if code != 200 || errType != "" || len(body) != 4<<20 {
		t.Fatalf("bounded read mismatch: code=%d len=%d errType=%q", code, len(body), errType)
	}
	code2, _, _, errType2 := requestViaPort(ctx, port, "http://example.invalid/big", 5*time.Second)
	if code2 != 200 || errType2 != "" {
		t.Fatalf("second request failed: code=%d errType=%q", code2, errType2)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(addrs) != 2 || addrs[0] == addrs[1] {
		t.Fatalf("expected distinct connections with DisableKeepAlives=true, got %v", addrs)
	}
}

func TestHealthBatchCommitAndIngestOverChunk(t *testing.T) {
	db, gate, dir := newTestDB(t)
	ctx := context.Background()
	conn := mustConn(t, db)
	if err := EnsureSchema(ctx, conn); err != nil {
		t.Fatal(err)
	}
	if err := EnsureHealthSchema(ctx, conn); err != nil {
		t.Fatal(err)
	}
	const n = 450
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO proxy_nodes(node_id, runtime_name, proxy_type, state, subscription_id, consecutive_failures) VALUES (?, ?, 'ss', ?, 1, 0)`)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, n)
	nodeIDs := make(map[string]string, n)
	for i := 0; i < n; i++ {
		names[i] = fmt.Sprintf("batch-%03d", i)
		nodeIDs[names[i]] = "fp-" + names[i]
		if _, err := stmt.ExecContext(ctx, nodeIDs[names[i]], names[i], NodeNew); err != nil {
			t.Fatal(err)
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	h := &HealthChecker{
		DB: db, Gate: gate, DataDir: dir,
		ControllerURL: "http://127.0.0.1:1", ConfigPath: filepath.Join(dir, "none.yaml"),
		Now: func() time.Time { return time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC) },
	}
	byName, err := loadNodeRowsByRuntime(ctx, db, names)
	if err != nil || len(byName) != n {
		t.Fatalf("loadNodeRowsByRuntime=%d err=%v", len(byName), err)
	}

	exitProbed := make([]struct {
		row    nodeRow
		result ExitIPResult
	}, n)
	for i, name := range names {
		res := ExitIPResult{RuntimeName: name, OK: i < 405, ExitIP: "10.0.0.1", LatencyMS: 12}
		if i >= 405 {
			res = ExitIPResult{RuntimeName: name, OK: false, Detail: "fail"}
		}
		exitProbed[i] = struct {
			row    nodeRow
			result ExitIPResult
		}{row: byName[name], result: res}
	}
	if err := h.commitExitIPWave(ctx, exitProbed, h.now(), ExitIPTargetURL, 1); err != nil {
		t.Fatal(err)
	}
	if got := queryInt(t, db, `SELECT COUNT(*) FROM proxy_nodes WHERE exit_ip = '10.0.0.1'`); got != 405 {
		t.Fatalf("exit_ip batch count=%d, want 405", got)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM health_observations WHERE level = 'L1'`); got != n {
		t.Fatalf("L1 obs count=%d, want %d", got, n)
	}

	bizProbed := make([]struct {
		row    nodeRow
		result BusinessResult
	}, n)
	for i, name := range names {
		res := BusinessResult{RuntimeName: name, OK: i%2 == 0, Detail: BusinessOK}
		if i%2 != 0 {
			res = BusinessResult{RuntimeName: name, Detail: TargetServiceFail + ": ConnectTimeout"}
		}
		bizProbed[i] = struct {
			row    nodeRow
			result BusinessResult
		}{row: byName[name], result: res}
	}
	outcomes, err := h.commitBusinessWave(ctx, bizProbed, h.now(), "target", 2)
	if err != nil || len(outcomes) != n {
		t.Fatalf("commitBusinessWave=%d err=%v", len(outcomes), err)
	}
	if got := queryInt(t, db, `SELECT COUNT(*) FROM proxy_nodes WHERE state = 'ACTIVE'`); got != n/2 {
		t.Fatalf("ACTIVE count=%d, want %d", got, n/2)
	}
	if got := queryInt(t, db, `SELECT COUNT(*) FROM proxy_nodes WHERE state = 'DEAD' AND consecutive_failures = 1`); got != n/2 {
		t.Fatalf("DEAD count=%d, want %d", got, n/2)
	}

	checks := make([]CheckRow, n)
	for i, name := range names {
		switch i % 4 {
		case 0:
			checks[i] = CheckRow{Name: name, Alive: true, ExitIP: "10.0.0.2", MS: 50, Probed: true}
		case 1:
			checks[i] = CheckRow{Name: name, Alive: true, MS: 0, Probed: true}
		case 2:
			checks[i] = CheckRow{Name: name, Alive: false, ExitIP: "10.0.0.3", HasSteam: true, SteamStatus: 502, Probed: true}
		case 3:
			checks[i] = CheckRow{Name: name, Alive: false, Probed: true}
		}
	}
	var ingest IngestionResult
	if err := gate.WithWrite(ctx, store.PriorityBackground, func(c *sql.Conn) error {
		var ierr error
		ingest, ierr = IngestNodeCheck(ctx, c, 1, checks, nodeIDs, h.now(), 3, DefaultIngestChannel)
		return ierr
	}); err != nil {
		t.Fatal(err)
	}
	if ingest.Matched != n {
		t.Fatalf("ingest.Matched=%d, want %d", ingest.Matched, n)
	}
}

func TestL0CheckPoolBatchCommit(t *testing.T) {
	db, gate, dir := newTestDB(t)
	ctx := context.Background()
	conn := mustConn(t, db)
	if err := EnsureSchema(ctx, conn); err != nil {
		t.Fatal(err)
	}
	if err := EnsureHealthSchema(ctx, conn); err != nil {
		t.Fatal(err)
	}
	ctrl := newStubController(t)
	const n = 25
	names := make([]string, n)
	for i := 0; i < n; i++ {
		names[i] = fmt.Sprintf("l0-%02d", i)
		seedNode(t, db, names[i], NodeNew, 0, int64(1))
	}
	h := &HealthChecker{
		DB: db, Gate: gate, DataDir: dir,
		ControllerURL: ctrl.server.URL, ConfigPath: filepath.Join(dir, "none.yaml"),
		Now: func() time.Time { return time.Date(2026, 11, 24, 11, 0, 0, 0, time.UTC) },
	}
	outcomes, err := h.L0CheckPool(ctx, names, ProbeOptions{TimeoutMS: 500})
	if err != nil || len(outcomes) != n {
		t.Fatalf("L0CheckPool ok batch=%d err=%v", len(outcomes), err)
	}
	if got := queryInt(t, db, `SELECT COUNT(*) FROM proxy_nodes WHERE l0_delay_ms = 42 AND last_l0_at IS NOT NULL`); got != n {
		t.Fatalf("expected %d nodes with l0_delay_ms=42, got %d", n, got)
	}

	ctrl.delayFail.Store(500)
	outcomes, err = h.L0CheckPool(ctx, names, ProbeOptions{TimeoutMS: 500})
	if err != nil || len(outcomes) != n {
		t.Fatalf("L0CheckPool fail batch=%d err=%v", len(outcomes), err)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM health_observations WHERE level = 'L0' AND ok = 0`); got != n {
		t.Fatalf("expected %d failed L0 observations, got %d", n, got)
	}
}
