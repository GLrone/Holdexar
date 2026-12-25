package systemx

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"

	"holdexar/server-go/internal/access"
)

var posterName = regexp.MustCompile(`^Holdexar-[0-9]{8}-[0-9]{6}\.[0-9]{3}-p[0-9]{2,4}\.png$`)

func registerPosterDownloads(mux *http.ServeMux, resolveDir func(context.Context) string) {
	local := func(fn func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !access.IsDirectLocalRequest(r) {
				writeData(w, nil, statusError{http.StatusForbidden, "该操作仅限本机直接访问"})
				return
			}
			dir := resolveDir(r.Context())
			if err := os.MkdirAll(dir, 0o700); err != nil {
				writeData(w, nil, errors.New("无法访问导出文件夹"))
				return
			}
			fn(w, r, dir)
		}
	}
	mux.HandleFunc("POST /api/v1/export/poster/save", local(savePosterBatch))
	mux.HandleFunc("POST /api/v1/export/poster/open-folder", local(func(w http.ResponseWriter, _ *http.Request, dir string) {
		if err := openFolderInShell(dir); err != nil {
			writeData(w, nil, errors.New("无法打开导出文件夹"))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
}

func savePosterBatch(w http.ResponseWriter, r *http.Request, dir string) {
	r.Body = http.MaxBytesReader(w, r.Body, 128<<20)
	reader, err := r.MultipartReader()
	if err != nil {
		writeData(w, nil, statusError{http.StatusBadRequest, "请选择榜单图片"})
		return
	}
	var created []string
	// 只回滚本批独占创建的文件，保留用户已有图片。
	defer func() {
		for _, p := range created {
			_ = os.Remove(p)
		}
	}()
	for {
		part, err := reader.NextPart()
		if err == io.EOF && len(created) > 0 {
			break
		}
		if err != nil || !posterName.MatchString(part.FormName()) {
			writeData(w, nil, statusError{http.StatusBadRequest, "榜单文件名或数据无效"})
			return
		}
		data, err := io.ReadAll(part)
		if err != nil {
			writeData(w, nil, statusError{http.StatusBadRequest, "榜单图片不完整，请减少每页数量后重试"})
			return
		}
		if _, err := png.DecodeConfig(bytes.NewReader(data)); err != nil || !bytes.HasSuffix(data, []byte("\x00\x00\x00\x00IEND\xaeB\x60\x82")) {
			writeData(w, nil, statusError{http.StatusBadRequest, "榜单图片不完整，请重新导出"})
			return
		}
		path := filepath.Join(dir, part.FormName())
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, os.ErrExist) {
			writeData(w, nil, statusError{http.StatusConflict, "已有同名榜单，请重新导出"})
			return
		}
		if err == nil {
			created = append(created, path)
			_, err = f.Write(data)
			err = errors.Join(err, f.Close())
		}
		if err != nil {
			writeData(w, nil, errors.New("无法保存榜单，请检查下载文件夹的写入权限和剩余空间"))
			return
		}
	}
	saved := len(created)
	created = nil
	writeData(w, map[string]int{"saved": saved}, nil)
}
