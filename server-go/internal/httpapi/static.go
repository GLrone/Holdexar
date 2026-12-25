package httpapi

import (
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"holdexar/server-go/internal/httpx"
)

// missingDistHTML 前端产物缺失时的人读提示（裸跑/开发态未指定资源根的兜底，不再是 JSON null）。
const missingDistHTML = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Holdexar</title><style>
body{display:flex;min-height:100vh;align-items:center;justify-content:center;margin:0;background:#131c27;color:#c7d5e0;
font:15px/1.8 'Segoe UI',system-ui,sans-serif}.card{max-width:440px;padding:30px;background:#1b2838;border-radius:14px}
h1{font-size:17px;margin:0 0 10px;color:#e8eef5}p{margin:0;font-size:13px;color:#8fa3b8}
code{background:#0f1721;padding:2px 6px;border-radius:4px;font-size:12px;color:#66c0f4}
</style></head><body><div class="card"><h1>前端界面资源未就绪</h1>
<p>服务已在运行，但未找到界面文件。桌面版请通过 Holdexar.exe 启动；裸跑服务时请用环境变量
<code>HOLDEXAR_WEB_DIST</code> 指向前端构建产物目录（web/dist）后重启。</p>
<p style="margin-top:10px">Frontend assets not found. Launch via Holdexar.exe, or set <code>HOLDEXAR_WEB_DIST</code> to your web/dist directory.</p>
</div></body></html>
`

// handleStatic SPA 静态托管（/assets 直出、其余非 API 回退 index.html，产物缺失时回人读提示页）。
func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	index := filepath.Join(s.DistDir, "index.html")
	if s.DistDir == "" || !fileExists(index) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(missingDistHTML))
		return
	}
	// Clean 以 "/" 为根：结果不含 ".." 段；反斜杠伪段与符号链接由 insideDir 兜住
	rel := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	target := filepath.Join(s.DistDir, filepath.FromSlash(rel))
	if s.assetsReady() && (rel == "assets" || strings.HasPrefix(rel, "assets/")) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			httpx.WriteJSON(w, http.StatusMethodNotAllowed, httpx.DetailNull())
			return
		}
		if !insideDir(target, s.DistDir) {
			httpx.WriteJSON(w, http.StatusNotFound, httpx.DetailNull())
			return
		}
		s.serveFile(w, r, target)
		return
	}
	if rel != "" && fileExists(target) && insideDir(target, s.DistDir) {
		s.serveFile(w, r, target)
		return
	}
	s.serveFile(w, r, index)
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func (s *Server) assetsReady() bool {
	info, err := os.Stat(filepath.Join(s.DistDir, "assets"))
	return err == nil && info.IsDir()
}

func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, target string) {
	f, err := os.Open(target)
	if err != nil {
		httpx.WriteJSON(w, http.StatusNotFound, httpx.DetailNull())
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		httpx.WriteJSON(w, http.StatusNotFound, httpx.DetailNull())
		return
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

// insideDir 判定 path 是否位于 dir 内（含相等路径）；先解析已存在路径的符号链接与 .. 段。
func insideDir(path, dir string) bool {
	inner, err := canonicalPath(path)
	if err != nil {
		return false
	}
	outer, err := canonicalPath(dir)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(outer, inner)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// canonicalPath 绝对真实路径；不存在时对已存在的最深父级解析后回拼。
func canonicalPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		return resolved, nil
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	parent := filepath.Dir(abs)
	if parent == abs {
		return "", err
	}
	resolvedParent, err := canonicalPath(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolvedParent, filepath.Base(abs)), nil
}
