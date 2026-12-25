package wishlist

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"holdexar/server-go/internal/httpx"
)

type importRequest struct {
	Source string  `json:"source"`
	AppIDs []int64 `json:"appids"`
	run    *importRun
	jobID  string
}

type importResult struct {
	Added    []int64 `json:"added"`
	Skipped  []int64 `json:"skipped"`
	Pending  []int64 `json:"pending"`
	Verified bool    `json:"verified"`
	Saved    bool    `json:"saved"`
}

func (s *Service) registerWishlistImport(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/accounts/{steamid}/wishlist/following", func(w http.ResponseWriter, r *http.Request) {
		ctx, done, err := s.work(r.Context())
		if err != nil {
			trackingReply(w, nil, err, 404)
			return
		}
		defer done()
		row, err := s.tracked(ctx, s.pool.DB, r.PathValue("steamid"))
		if err != nil {
			trackingReply(w, nil, err, 404)
			return
		}
		if row.Platform != platformCommunity || !syncKinds(row.Kinds)["wishlist"] {
			trackingReply(w, nil, &InputError{"请选择已开启追踪的外部账号"}, 404)
			return
		}
		result, err := s.communityList(ctx, row, "following")
		if err != nil {
			trackingReply(w, nil, err, 404)
			return
		}
		ids := make([]int64, 0, len(result.Items))
		for _, item := range result.Items {
			if item.AppID > 0 {
				ids = append(ids, item.AppID)
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		poolReply(w, 200, map[string]any{"appids": ids})
	})
	mux.HandleFunc("POST /api/v1/accounts/{steamid}/wishlist/import", func(w http.ResponseWriter, r *http.Request) {
		var req importRequest
		if httpx.DecodeJSON(w, r, 1<<20, &req) != nil || req.Source == "" || len(req.AppIDs) == 0 {
			poolReply(w, 422, map[string]any{"detail": "请选择账号与要添加的游戏"})
			return
		}
		result, err := s.changeImport(r.Context(), r.PathValue("steamid"), "start", req)
		trackingReply(w, result, err, 404)
	})
	mux.HandleFunc("GET /api/v1/accounts/{steamid}/wishlist/import", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		job, err := s.loadImport(r.Context(), r.PathValue("steamid"))
		if err != nil || job == nil {
			trackingReply(w, nil, err, 404)
			return
		}
		poolReply(w, 200, job.importProgress)
	})
	for _, action := range []string{"resume", "cancel"} {
		mux.HandleFunc("POST /api/v1/accounts/{steamid}/wishlist/import/"+action, func(w http.ResponseWriter, r *http.Request) {
			result, err := s.changeImport(r.Context(), r.PathValue("steamid"), action, importRequest{jobID: r.URL.Query().Get("jobId")})
			trackingReply(w, result, err, 404)
		})
	}
}

// 只写入已确认的差集，重新读取两端避免把后来新增或已取消关注的游戏带入。
func (s *Service) importWishlist(parent context.Context, sid string, req importRequest) (importResult, error) {
	out := importResult{Added: []int64{}, Skipped: []int64{}, Pending: []int64{}}
	ctx, done, err := s.work(parent)
	if err != nil {
		return out, err
	}
	defer done()
	for _, id := range []string{sid, req.Source} {
		if !s.beginSync(id) {
			return out, errImportBusy
		}
		defer s.finishSync(id)
	}
	target, err := s.tracked(ctx, s.pool.DB, sid)
	if err != nil {
		return out, err
	}
	source, err := s.tracked(ctx, s.pool.DB, req.Source)
	if err != nil {
		return out, err
	}
	if err = validateImportPair(target, source); err != nil {
		return out, err
	}
	if req.run != nil && req.run.job.Identity != importPair(target, source) {
		return out, errImportChanged
	}
	steam := s.opts.Steam
	token, err := steam.importToken(ctx, sid)
	if err != nil {
		return out, err
	}
	from, err := s.communityList(ctx, source, "following")
	if err != nil {
		if _, invalid := err.(*InputError); invalid {
			return out, errImportChanged
		}
		return out, err
	}
	current, err := steam.wishlist(ctx, sid, token)
	if err != nil {
		return out, err
	}
	eligible := make(map[int64]bool, len(from.Items))
	for _, item := range from.Items {
		eligible[item.AppID] = true
	}
	recovered := make(map[int64]bool)
	if req.run != nil {
		for _, id := range req.run.job.InFlight {
			recovered[id] = false
		}
	}
	for _, item := range current {
		if _, ok := recovered[item.AppID]; ok {
			recovered[item.AppID] = true
		}
		delete(eligible, item.AppID)
	}
	rows, err := s.pool.DB.QueryContext(ctx, "SELECT appid FROM wishlist_items WHERE steamid=? AND owned=1", sid)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return out, err
		}
		delete(eligible, id)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	for _, id := range req.AppIDs {
		if eligible[id] {
			owned, err := steam.OwnedWithToken(ctx, sid, token)
			if err != nil {
				return out, err
			}
			for _, game := range owned {
				delete(eligible, game.AppID)
			}
			break
		}
	}
	seen := map[int64]bool{}
	attempts := []int64{}
	for _, id := range req.AppIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		if recovered[id] {
			out.Added = append(out.Added, id)
			continue
		}
		if !eligible[id] || id <= 0 || id > 1<<32-1 {
			out.Skipped = append(out.Skipped, id)
			continue
		}
		attempts = append(attempts, id)
	}
	if req.run != nil && len(attempts) != 0 {
		req.run.job.InFlight = append(attempts, out.Added...)
		if err := s.checkpointImport(ctx, sid, req.run); err != nil {
			return out, err
		}
	}
	sent := 0
	for _, id := range attempts {
		if !s.importStillAllowed(ctx, source, target) {
			break
		}
		sent++
		if !steam.addWish(ctx, token, id) {
			break
		}
	}
	if len(attempts) > 0 {
		// 停止后仍需回读已提交的游戏。
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(s.life, 30*time.Second)
		defer cancel()
		if sent == 0 || !s.importStillAllowed(ctx, source, target) {
			out.Pending = attempts
			return out, errImportChanged
		}
		current, err = steam.wishlist(ctx, sid, token)
		if err != nil {
			out.Pending = attempts
			return out, nil
		}
	}
	out.Verified = true
	verified := make(map[int64]bool, len(current))
	for _, item := range current {
		verified[item.AppID] = true
	}
	for i, id := range attempts {
		if i < sent && verified[id] {
			out.Added = append(out.Added, id)
		} else {
			out.Pending = append(out.Pending, id)
		}
	}
	_, err = s.syncVerifiedWishlist(ctx, target, current)
	out.Saved = err == nil
	return out, nil
}

func (s *Steam) importToken(ctx context.Context, sid string) (string, error) {
	if s.opts.BoundToken != nil {
		if token, err := s.opts.BoundToken(ctx, sid); err == nil && token != "" {
			return token, nil
		}
	}
	return "", errImportLogin
}

func (s *Service) importStillAllowed(ctx context.Context, source, target trackedRow) bool {
	for _, before := range []trackedRow{source, target} {
		row, err := s.tracked(ctx, s.pool.DB, before.ID)
		if err != nil || row.Created != before.Created || row.Platform != before.Platform || row.ExternalID != before.ExternalID || row.AuthMode != before.AuthMode || !syncKinds(row.Kinds)["wishlist"] {
			return false
		}
	}
	return true
}

// Steam 的写入接口每次接受一个游戏，最终结果统一以回读为准。
func (s *Steam) addWish(ctx context.Context, token string, appid int64) bool {
	endpoint := s.opts.AddWishlistURL
	if endpoint == "" {
		endpoint = "https://api.steampowered.com/IWishlistService/AddToWishlist/v1/"
	}
	client, err := s.client(ctx)
	if err != nil {
		return false
	}
	c := *client
	c.Timeout = 20 * time.Second
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	form := url.Values{"appid": {strconv.FormatInt(appid, 10)}, "access_token": {token}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch resp.Header.Get("X-EResult") {
	case "15", "25", "84":
		return false
	}
	return resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusBadRequest
}
