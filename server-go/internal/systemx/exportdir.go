package systemx

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"holdexar/hostkit"
	"holdexar/server-go/internal/access"
	"holdexar/server-go/internal/settings"
	"holdexar/server-go/internal/store"
)

const keyExportDir = "export.dir"

type exportDirState struct {
	Dir        string `json:"dir"`
	DefaultDir string `json:"defaultDir"`
	IsCustom   bool   `json:"isCustom"`
	CanOpen    bool   `json:"canOpen"`
	CanPick    bool   `json:"canPick"`
}

func defaultShareExportDir(installRoot, dataDir string) string {
	base := strings.TrimSpace(installRoot)
	if base == "" {
		base = strings.TrimSpace(dataDir)
	}
	return filepath.Join(filepath.Clean(base), "exports")
}

func resolveShareExportDir(ctx context.Context, db *sql.DB, installRoot, dataDir string) (dir string, defaultDir string, isCustom bool) {
	defaultDir = defaultShareExportDir(installRoot, dataDir)
	if db != nil {
		if raw, err := settings.ReadValue(ctx, db, keyExportDir); err == nil {
			trimmed := strings.TrimSpace(raw)
			if trimmed != "" && filepath.IsAbs(trimmed) {
				return filepath.Clean(trimmed), defaultDir, true
			}
		}
	}
	return defaultDir, defaultDir, false
}

func validateWritableExportDir(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", statusError{http.StatusBadRequest, "导出目录路径包含无效字符"}
		}
	}
	if !filepath.IsAbs(trimmed) {
		return "", statusError{http.StatusBadRequest, "请填写完整的绝对路径（例如 D:\\HoldexarExports）"}
	}
	clean := filepath.Clean(trimmed)
	if strings.Contains(clean, "..") {
		return "", statusError{http.StatusBadRequest, "导出目录路径不能包含上级目录跳转"}
	}
	canonical := hostkit.CanonicalPath(clean)
	if info, err := os.Stat(canonical); err == nil {
		if !info.IsDir() {
			return "", statusError{http.StatusBadRequest, "该路径是文件而不是文件夹"}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", statusError{http.StatusBadRequest, "无法访问该目录，请检查盘符或权限"}
	}
	if err := os.MkdirAll(canonical, 0o700); err != nil {
		return "", statusError{http.StatusBadRequest, "无法创建该目录，请检查路径和磁盘权限"}
	}
	probe, err := os.CreateTemp(canonical, ".holdexar-write-probe-*")
	if err != nil {
		return "", statusError{http.StatusBadRequest, "该目录不可写，请选择有写入权限的文件夹"}
	}
	probePath := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probePath)
	return canonical, nil
}

func registerExportDirRoutes(mux *http.ServeMux, db *sql.DB, gate *store.WriteGate, installRoot, dataDir string) {
	buildState := func(r *http.Request) exportDirState {
		dir, defDir, isCustom := resolveShareExportDir(r.Context(), db, installRoot, dataDir)
		// 非本机直连会话不回显宿主机真实目录路径，也关闭本机打开/浏览能力。
		if !access.IsDirectLocalRequest(r) {
			return exportDirState{IsCustom: isCustom}
		}
		return exportDirState{
			Dir:        dir,
			DefaultDir: defDir,
			IsCustom:   isCustom,
			CanOpen:    supportsOpenFolder,
			CanPick:    supportsPickFolder,
		}
	}

	mux.HandleFunc("GET /api/v1/export/dir", func(w http.ResponseWriter, r *http.Request) {
		writeData(w, buildState(r), nil)
	})

	mux.HandleFunc("PUT /api/v1/export/dir", func(w http.ResponseWriter, r *http.Request) {
		if !access.IsDirectLocalRequest(r) {
			writeData(w, nil, statusError{http.StatusForbidden, "该操作仅限本机直接访问"})
			return
		}
		var req struct {
			Dir string `json:"dir"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			writeData(w, nil, statusError{http.StatusBadRequest, "请求体无法读取"})
			return
		}
		cleanDir, err := validateWritableExportDir(req.Dir)
		if err != nil {
			writeData(w, nil, err)
			return
		}
		err = gate.WithWrite(r.Context(), store.PriorityInteractive, func(conn *sql.Conn) error {
			if cleanDir == "" {
				return settings.DeleteValue(r.Context(), conn, keyExportDir)
			}
			return settings.WriteValue(r.Context(), conn, keyExportDir, cleanDir)
		})
		if err != nil {
			writeData(w, nil, fmt.Errorf("保存导出目录失败: %w", err))
			return
		}
		writeData(w, buildState(r), nil)
	})

	mux.HandleFunc("POST /api/v1/export/dir/open", func(w http.ResponseWriter, r *http.Request) {
		if !access.IsDirectLocalRequest(r) {
			writeData(w, nil, statusError{http.StatusForbidden, "该操作仅限本机直接访问"})
			return
		}
		if !supportsOpenFolder {
			writeData(w, nil, statusError{http.StatusNotImplemented, "当前系统不支持直接打开文件夹"})
			return
		}
		dir, _, _ := resolveShareExportDir(r.Context(), db, installRoot, dataDir)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			writeData(w, nil, statusError{http.StatusInternalServerError, "无法访问导出文件夹"})
			return
		}
		if err := openFolderInShell(dir); err != nil {
			writeData(w, nil, statusError{http.StatusInternalServerError, "无法打开导出文件夹"})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /api/v1/export/dir/pick", func(w http.ResponseWriter, r *http.Request) {
		if !access.IsDirectLocalRequest(r) {
			writeData(w, nil, statusError{http.StatusForbidden, "该操作仅限本机直接访问"})
			return
		}
		if !supportsPickFolder {
			writeData(w, nil, statusError{http.StatusNotImplemented, "当前系统不支持文件夹选择窗口"})
			return
		}
		picked, cancelled, err := pickFolderDialog("选择 Holdexar 导出存储文件夹")
		if err != nil {
			writeData(w, nil, statusError{http.StatusInternalServerError, "无法打开文件夹选择窗口"})
			return
		}
		writeData(w, map[string]any{"dir": picked, "cancelled": cancelled}, nil)
	})
}
