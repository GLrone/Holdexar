package updater

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"holdexar/hostkit"
	"holdexar/server-go/internal/httpx"
)

var releaseNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func validReleaseName(name string) bool {
	return releaseNameRe.MatchString(name) && !strings.Contains(name, "..") && name != "."
}

type Deps struct {
	DataDir     string
	InstallRoot string
	Version     string
	Channels    func() []Channel
	IncludeBeta func() bool
	Log         func(string, ...any)
}

var (
	singleton *Service
	once      sync.Once
)

func New(deps Deps) *Service {
	s := &Service{
		DataDir:     deps.DataDir,
		InstallRoot: deps.InstallRoot,
		Version:     deps.Version,
		Channels:    deps.Channels,
		IncludeBeta: deps.IncludeBeta,
		Log:         deps.Log,
	}
	_ = s.lifetime()
	return s
}

func Get(deps Deps) *Service {
	once.Do(func() {
		singleton = New(deps)
	})
	return singleton
}

func (s *Service) lifetime() context.Context {
	s.lifeOnce.Do(func() {
		s.lifeCtx, s.lifeStop = context.WithCancel(context.Background())
	})
	return s.lifeCtx
}

func (s *Service) startDownload(tag, sha256, asset string, expectedSize int64, notes string) (started bool, closing bool) {
	ctx := s.lifetime()
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return false, true
	}
	if !s.MarkDownloadStarting(tag, 0) {
		s.mu.Unlock()
		return false, false
	}
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		_ = s.Download(ctx, tag, sha256, asset, expectedSize, notes)
	}()
	return true, false
}

// Close 取消进行中的更新下载并等待后台协程退出。
func (s *Service) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	_ = s.lifetime()
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	s.lifeStop()
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	manifestClientGlobal.CloseIdleConnections()
	probeClientGlobal.CloseIdleConnections()
	if ctx == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func Register(mux *http.ServeMux, deps Deps) {
	New(deps).Register(mux)
}

func (service *Service) Register(mux *http.ServeMux) {
	writeJSON := httpx.WriteJSON
	mux.HandleFunc("GET /api/v1/system/update-check", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, service.CheckUpdate(nil))
	})
	mux.HandleFunc("POST /api/v1/system/update-download", func(w http.ResponseWriter, r *http.Request) {
		if !SelfUpdateSupported() {
			writeJSON(w, http.StatusBadRequest, map[string]string{"detail": "当前平台由容器或外部包管理更新，不支持应用内换装"})
			return
		}
		var req struct {
			Tag    string `json:"tag"`
			SHA256 string `json:"sha256"`
			Asset  string `json:"asset"`
			Size   *int64 `json:"size"`
			Notes  string `json:"notes"`
		}
		if r.Body == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"detail": "请求体无效"})
			return
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		if err := dec.Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"detail": "请求体无效"})
			return
		}
		var trailing any
		if err := dec.Decode(&trailing); err != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]string{"detail": "请求体无效"})
			return
		}
		if !validReleaseName(req.Tag) || (req.Asset != "" && !validReleaseName(req.Asset)) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"detail": "更新标识包含非法字符"})
			return
		}
		if req.SHA256 != "" && !hex64Re.MatchString(strings.ToLower(req.SHA256)) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"detail": "校验值格式无效"})
			return
		}
		if !versionGT(hostkit.VersionFromTag(req.Tag), hostkit.VersionFromTag(service.Version)) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"detail": "目标版本不高于当前版本"})
			return
		}
		var expectedSize int64
		if req.Size != nil && *req.Size > 0 {
			expectedSize = *req.Size
		}
		started, closing := service.startDownload(req.Tag, req.SHA256, req.Asset, expectedSize, req.Notes)
		if !started {
			if closing {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"detail": "服务正在关闭"})
				return
			}
			writeJSON(w, http.StatusConflict, map[string]string{"detail": "已有更新下载进行中"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"started": true})
	})
	mux.HandleFunc("GET /api/v1/system/update-progress", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, service.Progress())
	})
	mux.HandleFunc("GET /api/v1/system/update-pending", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, service.PendingStatus())
	})
	mux.HandleFunc("POST /api/v1/system/update-ack", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, service.AcknowledgeUpdate())
	})
	mux.HandleFunc("POST /api/v1/system/update-cancel", func(w http.ResponseWriter, r *http.Request) {
		result := service.CancelDownload()
		if result["detail"] != nil {
			writeJSON(w, http.StatusInternalServerError, result)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
}
