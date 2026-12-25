package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"holdexar/server-go/internal/boards"
	"holdexar/server-go/internal/bundles"
	"holdexar/server-go/internal/rates"
	"holdexar/server-go/internal/ratings"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/storebrowse"
)

func TestServerProcessHelper(t *testing.T) {
	if os.Getenv("HOLDEXAR_SERVER_TEST") != "1" {
		return
	}
	if base := strings.TrimSuffix(os.Getenv("HOLDEXAR_TEST_UPSTREAM"), "/"); base != "" {
		storebrowse.BrowseURL = base + "/IStoreBrowseService/GetItems/v1/"
		boards.SearchURL = base + "/search/results"
		boards.FeaturedURL = base + "/api/featuredcategories/"
		boards.StoreQueryURL = ""
		boards.ChartsURL = ""
		rates.AugmentedURL = base + "/rates/augmented"
		rates.ExchangeURL = base + "/rates/exchange"
		rates.HistoryURL = base + "/rates/history"
		bundles.CountsURL = base + "/bartervg/bundles/json/"
		bundles.AppdetailsURL = base + "/api/appdetails"
		ratings.DetailsURL = base + "/api/appdetails"
		ratings.AugmentedURL = base
	}
	if gatePath := os.Getenv("HOLDEXAR_TEST_TAIL_GATE"); gatePath != "" {
		beforeStartupTail = func(ctx context.Context) {
			for ctx.Err() == nil {
				if _, err := os.Stat(gatePath); os.IsNotExist(err) {
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(10 * time.Millisecond):
				}
			}
		}
	}
	flag.CommandLine = flag.NewFlagSet("serverd", flag.ExitOnError)
	os.Args = []string{os.Args[0], "-addr", os.Getenv("HOLDEXAR_TEST_ADDR"), "-data-dir", os.Getenv("HOLDEXAR_TEST_DATA"), "-dev-session"}
	main()
}

func startServerProcess(t *testing.T, root, dataDir string, extraEnv ...string) (string, io.WriteCloser, <-chan struct{}, *error, *bytes.Buffer) {
	t.Helper()
	_, addr, input, done, exit, output := startServerCmd(t, root, dataDir, extraEnv...)
	return addr, input, done, exit, output
}

func startServerCmd(t *testing.T, root, dataDir string, extraEnv ...string) (*exec.Cmd, string, io.WriteCloser, <-chan struct{}, *error, *bytes.Buffer) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestServerProcessHelper$")
	for _, env := range os.Environ() {
		key, _, _ := strings.Cut(env, "=")
		upper := strings.ToUpper(key)
		if !strings.EqualFold(key, "HOLDEXAR_DEV_WATCH") && !strings.EqualFold(key, "HOLDEXAR_DEV_CHILD") &&
			!strings.EqualFold(key, "HOLDEXAR_UPDATE_ATTEMPT_ID") && !strings.EqualFold(key, "HOLDEXAR_UPDATE_DATA_TOKEN") &&
			!strings.HasPrefix(upper, "HOLDEXAR_TEST_") {
			cmd.Env = append(cmd.Env, env)
		}
	}
	cmd.Env = append(cmd.Env,
		"HOLDEXAR_SERVER_TEST=1",
		"HOLDEXAR_DEV_CHILD=1",
		"HOLDEXAR_INSTALL_ROOT="+root,
		"HOLDEXAR_TEST_ADDR="+addr,
		"HOLDEXAR_TEST_DATA="+dataDir,
	)
	cmd.Env = append(cmd.Env, extraEnv...)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var exit error
	go func() { exit = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		input.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	})
	return cmd, addr, input, done, &exit, &output
}

func TestParentPipeShutdownDrainsOpenEventStreams(t *testing.T) {
	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	addr, input, done, exit, output := startServerProcess(t, root, filepath.Join(root, "data"))

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: time.Second}
	base := "http://" + addr + "/api/v1"
	deadline := time.Now().Add(10 * time.Second)
	for {
		res, e := client.Get(base + "/health")
		if e == nil {
			res.Body.Close()
			if res.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("service not ready: %s", output.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	res, err := client.Get(base + "/session/dev")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	var readiness struct {
		SchedulerReady   bool `json:"schedulerReady"`
		AutomaticEnabled bool `json:"automaticEnabled"`
	}
	var lastStatus int
	readyDeadline := time.Now().Add(10 * time.Second)
	for {
		res, err = client.Get(base + "/system/readiness")
		if err == nil {
			lastStatus = res.StatusCode
			err = json.NewDecoder(res.Body).Decode(&readiness)
			res.Body.Close()
			if err == nil && lastStatus == http.StatusOK && readiness.SchedulerReady && readiness.AutomaticEnabled {
				break
			}
		}
		if time.Now().After(readyDeadline) {
			t.Fatalf("running server reported readiness %+v, status=%d, err=%v, log=%s", readiness, lastStatus, err, output.String())
		}
		time.Sleep(20 * time.Millisecond)
	}

	streamClient := &http.Client{Jar: jar, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: 5 * time.Second}
	for _, path := range []string{"/events/stream", "/system/logs/stream"} {
		res, err := streamClient.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatal(res.StatusCode)
		}
		first := make([]byte, 1)
		if _, err = io.ReadFull(res.Body, first); err != nil {
			t.Fatal(err)
		}
	}
	input.Close()
	select {
	case <-done:
		if *exit != nil {
			t.Fatalf("exit=%v log=%s", *exit, output.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("live SSE connections blocked parent-pipe shutdown")
	}
}

func TestStartupOpensHTTPBeforeTailCompletes(t *testing.T) {
	t.Run("post_listen_tail", func(t *testing.T) {
		root := t.TempDir()
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			root = resolved
		}
		gateFile := filepath.Join(root, "tail.gate")
		if err := os.WriteFile(gateFile, []byte("hold"), 0o600); err != nil {
			t.Fatal(err)
		}
		addr, _, _, _, output := startServerProcess(t, root, filepath.Join(root, "data"), "HOLDEXAR_TEST_TAIL_GATE="+gateFile)
		jar, _ := cookiejar.New(nil)
		client := &http.Client{Jar: jar, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: time.Second}
		base := "http://" + addr + "/api/v1"

		type healthPayload struct {
			Status         string `json:"status"`
			SchedulerReady *bool  `json:"schedulerReady"`
		}
		var initial healthPayload
		deadline := time.Now().Add(10 * time.Second)
		for {
			res, err := client.Get(base + "/health")
			if err == nil {
				decodeErr := json.NewDecoder(res.Body).Decode(&initial)
				res.Body.Close()
				if res.StatusCode == http.StatusOK && decodeErr == nil {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("health did not respond 200 before tail completion: %s", output.String())
			}
			time.Sleep(20 * time.Millisecond)
		}
		if initial.Status != "ok" || initial.SchedulerReady == nil || *initial.SchedulerReady {
			t.Fatalf("expected initial health ok with schedulerReady=false while tail gated, got %+v", initial)
		}

		if err := os.Remove(gateFile); err != nil {
			t.Fatal(err)
		}
		readyDeadline := time.Now().Add(10 * time.Second)
		for {
			res, err := client.Get(base + "/health")
			if err == nil {
				var current healthPayload
				decodeErr := json.NewDecoder(res.Body).Decode(&current)
				res.Body.Close()
				if res.StatusCode == http.StatusOK && decodeErr == nil && current.SchedulerReady != nil && *current.SchedulerReady {
					break
				}
			}
			if time.Now().After(readyDeadline) {
				t.Fatalf("schedulerReady did not become true after tail release: %s", output.String())
			}
			time.Sleep(20 * time.Millisecond)
		}
	})

	t.Run("updateguard_tx_clear_starts_tail", func(t *testing.T) {
		root := t.TempDir()
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			root = resolved
		}
		root = filepath.Clean(root)
		dataDir := filepath.Join(root, "data")
		dbPath := filepath.Join(dataDir, "holdexar.db")
		if err := os.MkdirAll(filepath.Join(dataDir, "backups"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "state"), 0o755); err != nil {
			t.Fatal(err)
		}
		markerRaw, _ := json.Marshal(map[string]any{
			"purpose":     "update",
			"token":       "tok-verify",
			"attemptId":   "att-verify",
			"installRoot": root,
			"pid":         os.Getpid(),
		})
		if err := os.WriteFile(filepath.Join(dataDir, "backups", ".restore.lock"), markerRaw, 0o600); err != nil {
			t.Fatal(err)
		}
		txPath := filepath.Join(root, "state", "transaction.json")
		txRaw, _ := json.Marshal(map[string]any{
			"attemptId":                     "att-verify",
			"dataToken":                     "tok-verify",
			"dataDir":                       dataDir,
			"dataDbPath":                    dbPath,
			"dataPrepared":                  true,
			"dataAccepted":                  false,
			"dataRecoveryPhase":             "prepared",
			"dataProbeRegistrationRequired": false,
		})
		if err := os.WriteFile(txPath, txRaw, 0o600); err != nil {
			t.Fatal(err)
		}

		addr, _, _, _, output := startServerProcess(t, root, dataDir,
			"HOLDEXAR_UPDATE_ATTEMPT_ID=att-verify",
			"HOLDEXAR_UPDATE_DATA_TOKEN=tok-verify",
		)
		jar, _ := cookiejar.New(nil)
		client := &http.Client{Jar: jar, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: time.Second}
		base := "http://" + addr + "/api/v1"

		type updateHealth struct {
			Status         string `json:"status"`
			SchedulerReady *bool  `json:"schedulerReady"`
			WriteProtected *bool  `json:"writeProtected"`
		}
		var initial updateHealth
		deadline := time.Now().Add(10 * time.Second)
		for {
			res, err := client.Get(base + "/health")
			if err == nil {
				decodeErr := json.NewDecoder(res.Body).Decode(&initial)
				res.Body.Close()
				if res.StatusCode == http.StatusOK && decodeErr == nil {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("updateguard health did not respond 200: %s", output.String())
			}
			time.Sleep(20 * time.Millisecond)
		}
		if initial.WriteProtected == nil || !*initial.WriteProtected || initial.SchedulerReady == nil || *initial.SchedulerReady {
			t.Fatalf("expected writeProtected=true and schedulerReady=false during verification, got %+v", initial)
		}

		// 验证保护期内 readiness 同样标示 writeProtected=true 且拦截写入的 503 响应带有安全响应头。
		if sres, err := client.Get(base + "/session/dev"); err != nil {
			t.Fatal(err)
		} else {
			sres.Body.Close()
			if sres.StatusCode != http.StatusOK {
				t.Fatalf("dev-session status=%d", sres.StatusCode)
			}
		}
		if rres, err := client.Get(base + "/system/readiness"); err != nil {
			t.Fatal(err)
		} else {
			var rbody struct {
				WriteProtected bool `json:"writeProtected"`
			}
			_ = json.NewDecoder(rres.Body).Decode(&rbody)
			rres.Body.Close()
			if rres.StatusCode != http.StatusOK || !rbody.WriteProtected {
				t.Fatalf("expected readiness writeProtected=true during verification, status=%d body=%+v", rres.StatusCode, rbody)
			}
		}
		if wres, err := client.Post(base+"/settings", "application/json", strings.NewReader(`{}`)); err != nil {
			t.Fatal(err)
		} else {
			wres.Body.Close()
			if wres.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("expected 503 for write during update protection, got %d", wres.StatusCode)
			}
			if wres.Header.Get("X-Content-Type-Options") != "nosniff" {
				t.Fatalf("expected X-Content-Type-Options header on 503 response, got %v", wres.Header)
			}
		}

		if err := os.Remove(txPath); err != nil {
			t.Fatal(err)
		}
		clearDeadline := time.Now().Add(10 * time.Second)
		for {
			res, err := client.Get(base + "/health")
			if err == nil {
				var current updateHealth
				decodeErr := json.NewDecoder(res.Body).Decode(&current)
				res.Body.Close()
				if res.StatusCode == http.StatusOK && decodeErr == nil &&
					current.WriteProtected != nil && !*current.WriteProtected &&
					current.SchedulerReady != nil && *current.SchedulerReady {
					break
				}
			}
			if time.Now().After(clearDeadline) {
				t.Fatalf("removing transaction.json did not clear write protection and start tail: %s", output.String())
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
}

func TestAfterCycleSkipsBundlesOnFailedOrCancelled(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "after_cycle.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.InitializeFreshDatabase(ctx, db); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		id     int64
		status string
	}{
		{1, "failed"},
		{2, "cancelled"},
		{3, "completed"},
	} {
		if _, err := db.Exec(`INSERT INTO price_cycles(id,kind,status,scope) VALUES(?,'manual',?,'pool')`, row.id, row.status); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		id         int64
		wantBundle bool
	}{
		{1, false},
		{2, false},
		{3, true},
	} {
		var dispatchCalls, featuredCalls, bundleCalls, dealCalls, scoreCalls int
		var scoreID int64
		err := runAfterCycle(ctx, db, tc.id, cycleEndHooks{
			Dispatch:         func(context.Context, *int64) error { dispatchCalls++; return nil },
			CheckFeatured:    func(context.Context, []int64) error { featuredCalls++; return nil },
			RefreshBundles:   func(context.Context) error { bundleCalls++; return nil },
			CheckBundleDeals: func(context.Context) error { dealCalls++; return nil },
			RefreshScores: func(_ context.Context, id int64) error {
				scoreCalls++
				scoreID = id
				return nil
			},
		})
		if err != nil {
			t.Fatalf("cycle %d runAfterCycle err=%v", tc.id, err)
		}
		if dispatchCalls != 1 || featuredCalls != 1 {
			t.Fatalf("cycle %d expected Dispatch/CheckFeatured=1, got %d/%d", tc.id, dispatchCalls, featuredCalls)
		}
		want := 0
		if tc.wantBundle {
			want = 1
		}
		if bundleCalls != want || dealCalls != want || scoreCalls != want {
			t.Fatalf("cycle %d bundleCalls=%d dealCalls=%d scoreCalls=%d, want %d", tc.id, bundleCalls, dealCalls, scoreCalls, want)
		}
		if want == 1 && scoreID != tc.id {
			t.Fatalf("cycle %d score hook got id=%d", tc.id, scoreID)
		}
	}
}

func TestAfterCycleScoreHookFailureOnlyLogs(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "after_cycle_scores.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.InitializeFreshDatabase(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO price_cycles(id,kind,status,scope) VALUES(7,'manual','completed','pool')`); err != nil {
		t.Fatal(err)
	}
	var logs []string
	err = runAfterCycle(ctx, db, 7, cycleEndHooks{
		RefreshScores: func(context.Context, int64) error { return errors.New("boom") },
		Log:           func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) },
	})
	if err != nil {
		t.Fatalf("score hook failure must not fail after-cycle: %v", err)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "评分链尾刷新未完成") || !strings.Contains(logs[0], "boom") {
		t.Fatalf("unexpected logs: %v", logs)
	}
}
