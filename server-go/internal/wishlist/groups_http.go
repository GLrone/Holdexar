package wishlist

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"holdexar/server-go/internal/httpx"
)

func groupReply(w http.ResponseWriter, value any, err error) {
	if err == nil {
		httpx.WriteJSON(w, 200, value)
		return
	}
	status := 500
	var input *InputError
	if errors.As(err, &input) {
		status = 400
	}
	if errors.Is(err, errGroupMissing) {
		status = 404
	}
	httpx.WriteJSON(w, status, map[string]any{"detail": err.Error()})
}

func decodeGroupBody(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	decoder := json.NewDecoder(r.Body)
	if e := decoder.Decode(dst); e != nil && !errors.Is(e, io.EOF) {
		httpx.WriteJSON(w, 422, map[string]any{"detail": "请求参数无效"})
		return false
	}
	var extra any
	if e := decoder.Decode(&extra); e != io.EOF {
		httpx.WriteJSON(w, 422, map[string]any{"detail": "请求参数无效"})
		return false
	}
	return true
}

// RegisterGroups 挂载「我的关注」分组、分享导入与捆绑包补充端点。
func (p *Pool) RegisterGroups(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/pool/groups", func(w http.ResponseWriter, r *http.Request) {
		value, err := p.Groups(r.Context())
		groupReply(w, value, err)
	})
	mux.HandleFunc("POST /api/v1/pool/groups/import/preview", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Payload string `json:"payload"`
		}
		if !decodeGroupBody(w, r, &body, (maxShareBytes + 1<<20)) {
			return
		}
		value, err := p.PreviewGroupImport(r.Context(), body.Payload)
		groupReply(w, value, err)
	})
	mux.HandleFunc("POST /api/v1/pool/groups/import", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Payload    string `json:"payload"`
			GroupName  string `json:"groupName"`
			ApplyNames bool   `json:"applyNames"`
		}
		if !decodeGroupBody(w, r, &body, (maxShareBytes + 1<<20)) {
			return
		}
		value, err := p.ImportGroup(r.Context(), body.Payload, body.GroupName, body.ApplyNames)
		groupReply(w, value, err)
	})
	mux.HandleFunc("POST /api/v1/pool/groups", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name   string  `json:"name"`
			AppIDs []int64 `json:"appids"`
		}
		if !decodeGroupBody(w, r, &body, 512<<10) {
			return
		}
		value, err := p.CreateGroupWithItems(r.Context(), body.Name, body.AppIDs)
		groupReply(w, value, err)
	})
	mux.HandleFunc("POST /api/v1/pool/groups/share", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			GroupName  string  `json:"groupName"`
			SharerName string  `json:"sharerName"`
			AppIDs     []int64 `json:"appids"`
		}
		if !decodeGroupBody(w, r, &body, 512<<10) {
			return
		}
		value, err := p.ShareAppIDs(r.Context(), body.GroupName, body.SharerName, body.AppIDs)
		groupReply(w, value, err)
	})
	mux.HandleFunc("POST /api/v1/pool/groups/draft", func(w http.ResponseWriter, r *http.Request) {
		var body groupDraftRequest
		if !decodeGroupBody(w, r, &body, 16<<10) {
			return
		}
		value, err := p.DraftGroup(r.Context(), body)
		groupReply(w, value, err)
	})
	mux.HandleFunc("PUT /api/v1/pool/groups/{id}/items", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			AppIDs []int64 `json:"appids"`
		}
		if !decodeGroupBody(w, r, &body, 512<<10) {
			return
		}
		value, err := p.ReplaceGroupItems(r.Context(), r.PathValue("id"), body.AppIDs)
		groupReply(w, value, err)
	})
	for _, spec := range []struct {
		path string
		run  func(ctx context.Context, key string, ids []int64) (map[string]any, error)
	}{
		{"/items", p.AddGroupItems},
		{"/items/remove", p.RemoveGroupItems},
	} {
		mux.HandleFunc("POST /api/v1/pool/groups/{id}"+spec.path, func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				AppIDs []int64 `json:"appids"`
			}
			if !decodeGroupBody(w, r, &body, 64<<10) {
				return
			}
			if len(body.AppIDs) == 0 || len(body.AppIDs) > 2000 {
				httpx.WriteJSON(w, 422, map[string]any{"detail": "游戏编号列表无效"})
				return
			}
			value, err := spec.run(r.Context(), r.PathValue("id"), body.AppIDs)
			groupReply(w, value, err)
		})
	}
	mux.HandleFunc("POST /api/v1/pool/groups/{id}/items/clear", func(w http.ResponseWriter, r *http.Request) {
		value, err := p.ClearGroupItems(r.Context(), r.PathValue("id"))
		groupReply(w, value, err)
	})
	mux.HandleFunc("GET /api/v1/pool/groups/{id}", func(w http.ResponseWriter, r *http.Request) {
		value, err := p.GroupDetail(r.Context(), r.PathValue("id"))
		groupReply(w, value, err)
	})
	mux.HandleFunc("PATCH /api/v1/pool/groups/{id}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		if !decodeGroupBody(w, r, &body, 8<<10) {
			return
		}
		value, err := p.RenameGroup(r.Context(), r.PathValue("id"), body.Name)
		groupReply(w, value, err)
	})
	mux.HandleFunc("DELETE /api/v1/pool/groups/{id}", func(w http.ResponseWriter, r *http.Request) {
		value, err := p.DeleteGroup(r.Context(), r.PathValue("id"))
		groupReply(w, value, err)
	})
	mux.HandleFunc("POST /api/v1/pool/groups/{id}/share", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			SharerName string `json:"sharerName"`
			GroupName  string `json:"groupName"`
		}
		if !decodeGroupBody(w, r, &body, 8<<10) {
			return
		}
		value, err := p.ShareGroup(r.Context(), r.PathValue("id"), body.SharerName, body.GroupName)
		groupReply(w, value, err)
	})
	mux.HandleFunc("POST /api/v1/pool/bundle-supplement", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			AppIDs []int64 `json:"appids"`
		}
		if !decodeGroupBody(w, r, &body, 64<<10) {
			return
		}
		if len(body.AppIDs) == 0 || len(body.AppIDs) > 500 {
			httpx.WriteJSON(w, 422, map[string]any{"detail": "补充游戏参数无效"})
			return
		}
		value, err := p.SupplementBundle(r.Context(), body.AppIDs)
		groupReply(w, value, err)
	})
}
