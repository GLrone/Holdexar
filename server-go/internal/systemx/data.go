package systemx

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"holdexar/server-go/internal/access"
	"holdexar/server-go/internal/backup"
	"holdexar/server-go/internal/dataexport"
	"holdexar/server-go/internal/htmlreport"
	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/occupancy"
	"holdexar/server-go/internal/secretbox"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/xlsxreport"
)

// RestartExitCode 恢复换库后的重启请求退出码（跨进程契约，与 windowhost/devwatch 同值）。
const RestartExitCode = 75

// RegisterData 注册备份恢复、空间收缩、加密导出、分享导出目录与密钥保护端点。
func RegisterData(mux *http.ServeMux, db *sql.DB, gate *store.WriteGate, sessions *access.Gate, dataDir string,
	backups *backup.Service, onRequestRestart func(), cachedTop100 func() []int64, loadUserscript func() string, installRoot ...string) {
	rootDir := ""
	if len(installRoot) > 0 {
		rootDir = installRoot[0]
	}
	shareExportDir := func(ctx context.Context) string {
		dir, _, _ := resolveShareExportDir(ctx, db, rootDir, dataDir)
		return dir
	}
	registerExportDirRoutes(mux, db, gate, rootDir, dataDir)
	mux.HandleFunc("POST /api/v1/system/backup/{name}/restore", func(w http.ResponseWriter, r *http.Request) {
		// 换库属破坏性操作：仅限本机直连，局域网与反代转发会话一律拒绝。
		if !access.IsLocalRequest(r) {
			writeData(w, nil, statusError{http.StatusForbidden, "该操作仅限本机执行"})
			return
		}
		result, err := backups.Restore(r.Context(), r.PathValue("name"))
		writeData(w, result, err)
		if err == nil && result.Restarting || errors.Is(err, backup.ErrRestartPending) {
			// 响应先落定，再交棒重启（窗口宿主/开发监视重启后端并重载页面）
			go func() {
				time.Sleep(300 * time.Millisecond)
				onRequestRestart()
			}()
		}
	})
	mux.HandleFunc("POST /api/v1/system/compact", func(w http.ResponseWriter, r *http.Request) {
		result, err := backups.Compact(r.Context())
		writeData(w, result, busyAsUnavailable(err))
	})
	mux.HandleFunc("POST /api/v1/export", func(w http.ResponseWriter, r *http.Request) {
		// 导出即交出全部凭据明文：仅限本机直连，局域网与反代转发会话一律拒绝。
		if !access.IsLocalRequest(r) {
			writeData(w, nil, statusError{http.StatusForbidden, "该操作仅限本机执行"})
			return
		}
		var req struct {
			Password string `json:"password"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
			writeData(w, nil, statusError{http.StatusBadRequest, "请求体无法读取"})
			return
		}
		result, err := dataexport.Create(r.Context(), db, dataDir, req.Password)
		writeData(w, result, classifyExport(err))
	})
	mux.HandleFunc("GET /api/v1/export/list", func(w http.ResponseWriter, r *http.Request) {
		writeData(w, map[string]any{"items": dataexport.List(dataDir)}, nil)
	})
	mux.HandleFunc("GET /api/v1/export/download/{name}", func(w http.ResponseWriter, r *http.Request) {
		// 导出包内含全部凭据明文：仅限本机直连取件。
		if !access.IsLocalRequest(r) {
			writeData(w, nil, statusError{http.StatusForbidden, "该操作仅限本机执行"})
			return
		}
		name := r.PathValue("name")
		path, err := dataexport.SafeExportPath(dataDir, name)
		if err != nil {
			writeData(w, nil, statusError{http.StatusBadRequest, err.Error()})
			return
		}
		file, err := os.Open(path)
		if err != nil {
			writeData(w, nil, statusError{http.StatusNotFound, "导出文件不存在"})
			return
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			writeData(w, nil, statusError{http.StatusNotFound, "导出文件不存在"})
			return
		}
		w.Header().Set("Content-Disposition", formatContentDisposition("attachment", name))
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, name, info.ModTime(), file)
	})
	mux.HandleFunc("DELETE /api/v1/export/{name}", func(w http.ResponseWriter, r *http.Request) {
		// 删除导出包属本机文件破坏性操作：仅限本机直连。
		if !access.IsLocalRequest(r) {
			writeData(w, nil, statusError{http.StatusForbidden, "该操作仅限本机执行"})
			return
		}
		name := r.PathValue("name")
		path, err := dataexport.SafeExportPath(dataDir, name)
		if err != nil {
			writeData(w, nil, statusError{http.StatusBadRequest, err.Error()})
			return
		}
		if _, err := os.Stat(path); err != nil {
			writeData(w, nil, statusError{http.StatusNotFound, "导出文件不存在"})
			return
		}
		writeData(w, map[string]bool{"removed": os.Remove(path) == nil}, nil)
	})
	mux.HandleFunc("POST /api/v1/export/html", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			FileName       string `json:"fileName"`
			Title          string `json:"title"`
			AuthorLabel    string `json:"authorLabel"`
			AuthorURL      string `json:"authorUrl"`
			IncludeBundles *bool  `json:"includeBundles"`
			OnlyDiscounted bool   `json:"onlyDiscounted"`
			ExcludeDlc     *bool  `json:"excludeDlc"`
		}
		if r.Body != nil {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				writeData(w, nil, statusError{http.StatusBadRequest, "请求体无法读取"})
				return
			}
		}
		includeBundles := true
		if req.IncludeBundles != nil {
			includeBundles = *req.IncludeBundles
		}
		excludeDlc := true
		if req.ExcludeDlc != nil {
			excludeDlc = *req.ExcludeDlc
		}
		var userscript string
		if loadUserscript != nil {
			userscript = loadUserscript()
		}
		result, err := htmlreport.CreateIn(r.Context(), db, shareExportDir(r.Context()), htmlreport.Options{
			Top100:         cachedTop100(),
			Userscript:     userscript,
			FileName:       req.FileName,
			Title:          req.Title,
			AuthorLabel:    req.AuthorLabel,
			AuthorURL:      req.AuthorURL,
			IncludeBundles: includeBundles,
			OnlyDiscounted: req.OnlyDiscounted,
			ExcludeDlc:     excludeDlc,
		})
		if err != nil {
			var vErr htmlreport.ValidationError
			if errors.As(err, &vErr) {
				writeData(w, nil, statusError{http.StatusBadRequest, vErr.Msg})
				return
			}
		}
		writeData(w, result, err)
	})
	mux.HandleFunc("GET /api/v1/export/html/list", func(w http.ResponseWriter, r *http.Request) {
		writeData(w, map[string]any{"items": htmlreport.ListIn(shareExportDir(r.Context()))}, nil)
	})
	mux.HandleFunc("GET /api/v1/export/html/download/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		path, err := htmlreport.SafePathIn(shareExportDir(r.Context()), name)
		if err != nil {
			writeData(w, nil, statusError{http.StatusBadRequest, err.Error()})
			return
		}
		file, err := os.Open(path)
		if err != nil {
			writeData(w, nil, statusError{http.StatusNotFound, "报告文件不存在"})
			return
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			writeData(w, nil, statusError{http.StatusNotFound, "报告文件不存在"})
			return
		}
		disp := "attachment"
		if r.URL.Query().Get("preview") == "1" {
			disp = "inline"
			w.Header().Set("Content-Security-Policy", "default-src 'self' https: data:; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src * data: blob:;")
		}
		w.Header().Set("Content-Disposition", formatContentDisposition(disp, name))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		http.ServeContent(w, r, name, info.ModTime(), file)
	})
	mux.HandleFunc("DELETE /api/v1/export/html/{name}", func(w http.ResponseWriter, r *http.Request) {
		if !access.IsLocalRequest(r) {
			writeData(w, nil, statusError{http.StatusForbidden, "该操作仅限本机执行"})
			return
		}
		name := r.PathValue("name")
		path, err := htmlreport.SafePathIn(shareExportDir(r.Context()), name)
		if err != nil {
			writeData(w, nil, statusError{http.StatusBadRequest, err.Error()})
			return
		}
		if _, err := os.Stat(path); err != nil {
			writeData(w, nil, statusError{http.StatusNotFound, "报告文件不存在"})
			return
		}
		writeData(w, map[string]bool{"removed": os.Remove(path) == nil}, nil)
	})
	mux.HandleFunc("POST /api/v1/export/xlsx", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			FileName             string `json:"fileName"`
			Author               string `json:"author"`
			OnlyGames            *bool  `json:"onlyGames"`
			OnlyDiscounted       bool   `json:"onlyDiscounted"`
			IncludeRegionalSplit bool   `json:"includeRegionalSplit"`
		}
		if r.Body != nil {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				writeData(w, nil, statusError{http.StatusBadRequest, "请求体无法读取"})
				return
			}
		}
		onlyGames := true
		if req.OnlyGames != nil {
			onlyGames = *req.OnlyGames
		}
		result, err := xlsxreport.CreateIn(r.Context(), db, shareExportDir(r.Context()), xlsxreport.Options{
			FileName:             req.FileName,
			Author:               req.Author,
			OnlyGames:            onlyGames,
			OnlyDiscounted:       req.OnlyDiscounted,
			IncludeRegionalSplit: req.IncludeRegionalSplit,
		})
		if err != nil {
			var vErr xlsxreport.ValidationError
			if errors.As(err, &vErr) {
				writeData(w, nil, statusError{http.StatusBadRequest, vErr.Msg})
				return
			}
		}
		writeData(w, result, err)
	})
	mux.HandleFunc("GET /api/v1/export/xlsx/list", func(w http.ResponseWriter, r *http.Request) {
		writeData(w, map[string]any{"items": xlsxreport.ListIn(shareExportDir(r.Context()))}, nil)
	})
	mux.HandleFunc("GET /api/v1/export/xlsx/download/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		path, err := xlsxreport.SafePathIn(shareExportDir(r.Context()), name)
		if err != nil {
			writeData(w, nil, statusError{http.StatusBadRequest, err.Error()})
			return
		}
		file, err := os.Open(path)
		if err != nil {
			writeData(w, nil, statusError{http.StatusNotFound, "表格文件不存在"})
			return
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			writeData(w, nil, statusError{http.StatusNotFound, "表格文件不存在"})
			return
		}
		ct := "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
		if strings.HasSuffix(name, ".zip") {
			ct = "application/zip"
		}
		w.Header().Set("Content-Disposition", formatContentDisposition("attachment", name))
		w.Header().Set("Content-Type", ct)
		http.ServeContent(w, r, name, info.ModTime(), file)
	})
	mux.HandleFunc("DELETE /api/v1/export/xlsx/{name}", func(w http.ResponseWriter, r *http.Request) {
		if !access.IsLocalRequest(r) {
			writeData(w, nil, statusError{http.StatusForbidden, "该操作仅限本机执行"})
			return
		}
		name := r.PathValue("name")
		path, err := xlsxreport.SafePathIn(shareExportDir(r.Context()), name)
		if err != nil {
			writeData(w, nil, statusError{http.StatusBadRequest, err.Error()})
			return
		}
		if _, err := os.Stat(path); err != nil {
			writeData(w, nil, statusError{http.StatusNotFound, "表格文件不存在"})
			return
		}
		writeData(w, map[string]bool{"removed": os.Remove(path) == nil}, nil)
	})
	registerPosterDownloads(mux, shareExportDir)
	mux.HandleFunc("GET /api/v1/export/poster/cover/{appid}", func(w http.ResponseWriter, r *http.Request) {
		appid, err := strconv.ParseInt(r.PathValue("appid"), 10, 64)
		if err != nil || appid <= 0 || appid > 100000000 {
			http.Error(w, "invalid appid", http.StatusBadRequest)
			return
		}
		candidates := make([]string, 0, 4)
		var dbHeader sql.NullString
		if err := db.QueryRowContext(r.Context(), `SELECT header_image FROM games WHERE appid = ?`, appid).Scan(&dbHeader); err == nil && dbHeader.Valid {
			if u, parseErr := url.Parse(strings.TrimSpace(dbHeader.String)); parseErr == nil && u.Scheme == "https" {
				host := strings.ToLower(u.Hostname())
				if strings.HasSuffix(host, ".steamstatic.com") || strings.HasSuffix(host, ".steampowered.com") {
					candidates = append(candidates, u.String())
				}
			}
		}
		for _, fallback := range []string{
			fmt.Sprintf("https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/%d/header.jpg", appid),
			fmt.Sprintf("https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/%d/capsule_231x87.jpg", appid),
			fmt.Sprintf("https://cdn.cloudflare.steamstatic.com/steam/apps/%d/header.jpg", appid),
		} {
			if !strings.Contains(strings.Join(candidates, "|"), fallback) {
				candidates = append(candidates, fallback)
			}
		}

		client := &http.Client{Timeout: 4 * time.Second}
		for _, coverURL := range candidates {
			ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
			req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, coverURL, nil)
			if reqErr != nil {
				cancel()
				continue
			}
			resp, doErr := client.Do(req)
			if doErr != nil {
				cancel()
				continue
			}
			if resp.StatusCode != http.StatusOK {
				_ = resp.Body.Close()
				cancel()
				continue
			}
			ct := resp.Header.Get("Content-Type")
			if !strings.HasPrefix(ct, "image/") {
				_ = resp.Body.Close()
				cancel()
				continue
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
			_ = resp.Body.Close()
			cancel()
			if readErr != nil || len(body) == 0 {
				continue
			}
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Cache-Control", "public, max-age=86400")
			_, _ = w.Write(body)
			return
		}
		http.Error(w, "not found", http.StatusNotFound)
	})
	mux.HandleFunc("GET /api/v1/system/security", func(w http.ResponseWriter, r *http.Request) {
		writeData(w, secretbox.Status(dataDir), nil)
	})
	mux.HandleFunc("POST /api/v1/system/security/mode", func(w http.ResponseWriter, r *http.Request) {
		// 切换主密钥保护模式仅限本机直连，防止局域网会话以自定口令锁死凭据环。
		if !access.IsLocalRequest(r) {
			writeData(w, nil, statusError{http.StatusForbidden, "该操作仅限本机执行"})
			return
		}
		var req struct {
			Mode              string  `json:"mode"`
			Passphrase        *string `json:"passphrase"`
			CurrentPassphrase *string `json:"current_passphrase"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
			writeData(w, nil, statusError{http.StatusBadRequest, "请求体无法读取"})
			return
		}
		result, err := secretbox.SwitchMode(r.Context(), gate, dataDir, req.Mode,
			deref(req.Passphrase), deref(req.CurrentPassphrase))
		if err != nil {
			writeData(w, nil, classifyKeyring(err))
			return
		}
		writeData(w, map[string]any{"ok": true, "counts": result.Counts, "security": secretbox.Status(dataDir)}, nil)
	})
	mux.HandleFunc("POST /api/v1/system/security/unlock", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Passphrase string `json:"passphrase"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
			writeData(w, nil, statusError{http.StatusBadRequest, "请求体无法读取"})
			return
		}
		// 解锁失败限速：与局域网解锁通道共享同一限速器，按来源对端分桶隔离，不回显精确剩余秒。
		peer := access.PeerKey(r.RemoteAddr)
		if access.UnlockLockedSeconds(peer) > 0 {
			writeData(w, nil, statusError{http.StatusTooManyRequests, "尝试过于频繁，请稍后再试"})
			return
		}
		ok, err := secretbox.Unlock(dataDir, req.Passphrase)
		if err != nil {
			writeData(w, nil, classifyKeyring(err))
			return
		}
		if !ok {
			access.RecordUnlockFailureFor(peer)
			writeData(w, nil, statusError{http.StatusBadRequest, "口令不正确"})
			return
		}
		access.RecordUnlockSuccessFor(peer)
		writeData(w, map[string]any{"ok": true, "security": secretbox.Status(dataDir)}, nil)
	})
	mux.HandleFunc("POST /api/v1/system/security/lock", func(w http.ResponseWriter, r *http.Request) {
		secretbox.Lock()
		// 会话随之轮换并给当前请求重签会话 Cookie：旧会话签发于解锁态，锁定后全部失效。
		if sessions != nil {
			sessions.InvalidateSessions()
			sessions.Issue(w, r)
		}
		writeData(w, map[string]any{"ok": true, "security": secretbox.Status(dataDir)}, nil)
	})
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// formatContentDisposition 生成兼容 RFC 6266 的下载头（ASCII 回退 + UTF-8 filename*）。
func formatContentDisposition(disp, name string) string {
	ascii := true
	var fallback strings.Builder
	for _, r := range name {
		if r >= 0x20 && r <= 0x7e && r != '"' && r != '\\' {
			fallback.WriteRune(r)
		} else {
			ascii = false
			if r == '.' || r == '-' || r == '_' {
				fallback.WriteRune(r)
			}
		}
	}
	if ascii {
		return fmt.Sprintf(`%s; filename="%s"`, disp, name)
	}
	fb := strings.Trim(strings.TrimSpace(fallback.String()), ".")
	ext := filepath.Ext(name)
	if fb == "" || fb == ext {
		fb = "download" + ext
	} else if !strings.HasSuffix(fb, ext) {
		fb += ext
	}
	encoded := encodeRFC5987(name)
	return fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`, disp, fb, encoded)
}

func encodeRFC5987(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(s) * 2)
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAttr := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '!' || c == '#' || c == '$' || c == '&' || c == '+' || c == '-' || c == '.' ||
			c == '^' || c == '_' || c == '`' || c == '|' || c == '~'
		if isAttr {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0x0f])
		}
	}
	return b.String()
}

type statusError struct {
	status int
	msg    string
}

func (e statusError) Error() string { return e.msg }

func busyAsUnavailable(err error) error {
	if err == nil {
		return nil
	}
	var busy *occupancy.BusyError
	if errors.As(err, &busy) || errors.Is(err, store.ErrWritesPaused) || errors.Is(err, store.ErrWritesBusy) {
		return statusError{http.StatusServiceUnavailable, err.Error()}
	}
	return err
}

func classifyExport(err error) error {
	if err == nil {
		return nil
	}
	var boxErr *secretbox.SecretBoxError
	if errors.As(err, &boxErr) {
		return statusError{http.StatusConflict, err.Error()}
	}
	var inputErr dataexport.ValidationError
	if errors.As(err, &inputErr) {
		return statusError{http.StatusBadRequest, inputErr.Error()}
	}
	return err
}

func classifyKeyring(err error) error {
	if err == nil {
		return nil
	}
	var keyringErr *secretbox.KeyringError
	if errors.As(err, &keyringErr) {
		return statusError{http.StatusBadRequest, err.Error()}
	}
	return err
}

func writeData(w http.ResponseWriter, value any, err error) {
	status := http.StatusOK
	if err != nil {
		status = http.StatusInternalServerError
		detail := err.Error()
		var se statusError
		switch {
		case errors.As(err, &se):
			status, detail = se.status, se.msg
		case errors.Is(err, os.ErrNotExist):
			status = http.StatusNotFound
		case errors.Is(err, store.ErrWritesPaused) || errors.Is(err, store.ErrWritesBusy):
			status = http.StatusServiceUnavailable
			detail = "有写入正在进行，请稍后重试"
		case errors.Is(err, store.ErrMaintenanceProtected):
			detail = store.ErrMaintenanceProtected.Error()
		}
		value = map[string]string{"detail": detail}
	}
	httpx.WriteJSON(w, status, value)
}
