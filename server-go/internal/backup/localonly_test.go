package backup

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
)

// 备份取件与删除仅限本机对端（单元级：直接打 handler 闸）。
func TestBackupDownloadAndDeleteLoopbackOnly(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "holdexar.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE games(id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	s := New(db, path, time.Now, store.NewWriteGate(db, path))
	created, err := s.Create(ctx, "hxtest")
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	s.Register(mux)

	request := func(method, target, remote string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	remote := "192.168.1.25:51234"
	if rec := request(http.MethodGet, "/api/v1/system/backup/"+created.Name+"/download", remote); rec.Code != http.StatusForbidden {
		t.Fatalf("局域网对端备份下载状态码=%d，应为 403; body=%s", rec.Code, rec.Body.String())
	}
	if rec := request(http.MethodDelete, "/api/v1/system/backup/"+created.Name, remote); rec.Code != http.StatusForbidden {
		t.Fatalf("局域网对端备份删除状态码=%d，应为 403; body=%s", rec.Code, rec.Body.String())
	}
	if rec := request(http.MethodGet, "/api/v1/system/backup/"+created.Name+"/download", "127.0.0.1:51234"); rec.Code != http.StatusOK {
		t.Fatalf("回环对端备份下载应照常: %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(http.MethodDelete, "/api/v1/system/backup/"+created.Name, "127.0.0.1:51234"); rec.Code != http.StatusOK {
		t.Fatalf("回环对端备份删除应照常: %d %s", rec.Code, rec.Body.String())
	}
}
