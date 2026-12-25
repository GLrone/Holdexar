package wishlist

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

type groupDraftRequest struct {
	Tags           []int64 `json:"tags"`
	TagMode        string  `json:"tagMode"`
	OnlyDiscounted bool    `json:"onlyDiscounted"`
	MinDiscount    int     `json:"minDiscount"`
	MinRating      int     `json:"minRating"`
	MinReviews     int     `json:"minReviews"`
	MinPriceFen    *int64  `json:"minPriceFen"`
	MaxPriceFen    *int64  `json:"maxPriceFen"`
	ExcludeOwned   bool    `json:"excludeOwned"`
	Sort           string  `json:"sort"`
	Limit          int     `json:"limit"`
}

type groupDraftGame struct {
	AppID            int64    `json:"appid"`
	Name             string   `json:"name"`
	NameEn           string   `json:"nameEn"`
	HeaderImage      string   `json:"headerImage"`
	PriceFen         *int64   `json:"priceFen"`
	OriginalPriceFen *int64   `json:"originalPriceFen"`
	Discount         int      `json:"discount"`
	PositiveRate     *float64 `json:"positiveRate"`
	ReviewCount      int64    `json:"reviewCount"`
	ReleaseDate      string   `json:"releaseDate"`
}

func cleanGroupNameInput(raw string) (string, error) {
	if strings.ContainsAny(raw, "\r\n\t") {
		return "", &InputError{fmt.Sprintf("分组名称需为 1-%d 个字", groupNameMaxRunes)}
	}
	name := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if r := []rune(name); len(r) == 0 || len(r) > groupNameMaxRunes {
		return "", &InputError{fmt.Sprintf("分组名称需为 1-%d 个字", groupNameMaxRunes)}
	}
	return name, nil
}

// CreateGroup 创建一个空的自建分组（仅用于整理与分享，不联动关注池）。
func (p *Pool) CreateGroup(ctx context.Context, rawName string) (map[string]any, error) {
	return p.CreateGroupWithItems(ctx, rawName, nil)
}

func validCatalogAppIDs(ctx context.Context, conn *sql.Conn, ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := conn.QueryContext(ctx, `SELECT appid FROM games WHERE appid IN(SELECT value FROM json_each(?))`, poolJSON(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	valid := make([]int64, 0, len(ids))
	for rows.Next() {
		var appid int64
		if err = rows.Scan(&appid); err != nil {
			return nil, err
		}
		valid = append(valid, appid)
	}
	return valid, rows.Err()
}

// CreateGroupWithItems 创建一个自建分组并在同一事务内批量写入初始游戏列表。
func (p *Pool) CreateGroupWithItems(ctx context.Context, rawName string, input []int64) (map[string]any, error) {
	name, err := cleanGroupNameInput(rawName)
	if err != nil {
		return nil, err
	}
	ids := cleanPoolIDs(input)
	if len(ids) > maxShareGames {
		return nil, &InputError{"分组游戏数量超过上限"}
	}
	var id int64
	added, invalid := 0, 0
	err = p.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		taken, e := p.groupNameTaken(ctx, conn, name, 0)
		if e != nil {
			return e
		}
		if taken {
			return &InputError{"已存在同名分组"}
		}
		now := timeutil.FormatMicro(p.now())
		res, e := conn.ExecContext(ctx, `INSERT INTO follow_groups(kind,name,created_at,updated_at) VALUES('custom',?,?,?)`, name, now, now)
		if e != nil {
			return e
		}
		id, e = res.LastInsertId()
		if e != nil || len(ids) == 0 {
			return e
		}
		valid, e := validCatalogAppIDs(ctx, conn, ids)
		if e != nil {
			return e
		}
		invalid = len(ids) - len(valid)
		if len(valid) == 0 {
			return nil
		}
		ins, e := conn.ExecContext(ctx, `INSERT OR IGNORE INTO follow_group_items(group_id,appid,name_cn,added_at)
 SELECT ?,CAST(value AS INTEGER),'',? FROM json_each(?)`, id, now, poolJSON(valid))
		if e != nil {
			return e
		}
		n, _ := ins.RowsAffected()
		added = int(n)
		return nil
	})
	if err != nil {
		return nil, err
	}
	p.Log("关注分组已创建 │ 分组=%d，名称=%s，初始游戏=%d", id, name, added)
	return map[string]any{"id": strconv.FormatInt(id, 10), "name": name, "kind": groupKindCustom, "added": added, "invalid": invalid}, nil
}

func parseGroupNumericKey(key string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(key), 10, 64)
	if err != nil || id <= 0 {
		return 0, errGroupMissing
	}
	return id, nil
}

func (p *Pool) requireCustomGroup(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, key string) (int64, error) {
	id, err := parseGroupNumericKey(key)
	if err != nil {
		return 0, err
	}
	var kind string
	err = q.QueryRowContext(ctx, `SELECT kind FROM follow_groups WHERE id=?`, id).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errGroupMissing
	}
	if err != nil {
		return 0, err
	}
	if kind != groupKindCustom {
		return 0, &InputError{"只有自建分组可以编辑内容"}
	}
	return id, nil
}

// AddGroupItems 批量把目录内游戏加入自建分组；仅接受 games 表已有编号。
func (p *Pool) AddGroupItems(ctx context.Context, key string, input []int64) (map[string]any, error) {
	ids := cleanPoolIDs(input)
	if len(ids) == 0 {
		return nil, &InputError{"没有可加入的游戏"}
	}
	added, exists, invalid := 0, 0, 0
	err := p.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		id, e := p.requireCustomGroup(ctx, conn, key)
		if e != nil {
			return e
		}
		valid, e := validCatalogAppIDs(ctx, conn, ids)
		if e != nil {
			return e
		}
		invalid = len(ids) - len(valid)
		if len(valid) == 0 {
			return nil
		}
		now := timeutil.FormatMicro(p.now())
		res, e := conn.ExecContext(ctx, `INSERT OR IGNORE INTO follow_group_items(group_id,appid,name_cn,added_at)
 SELECT ?,CAST(value AS INTEGER),'',? FROM json_each(?)`, id, now, poolJSON(valid))
		if e != nil {
			return e
		}
		n, _ := res.RowsAffected()
		added = int(n)
		exists = len(valid) - added
		if added > 0 {
			_, e = conn.ExecContext(ctx, `UPDATE follow_groups SET updated_at=? WHERE id=?`, now, id)
		}
		return e
	})
	if err != nil {
		return nil, err
	}
	p.Log("分组批量加入游戏 │ 新增=%d，已有=%d，无效=%d", added, exists, invalid)
	return map[string]any{"added": added, "exists": exists, "invalid": invalid, "total": len(ids)}, nil
}

// ReplaceGroupItems 在同一事务内把自建分组内容同步为指定游戏集合（供榜单编辑器与分组管理互通保存）。
func (p *Pool) ReplaceGroupItems(ctx context.Context, key string, input []int64) (map[string]any, error) {
	ids := cleanPoolIDs(input)
	if len(ids) == 0 {
		return nil, &InputError{"没有可保存的游戏"}
	}
	if len(ids) > maxShareGames {
		return nil, &InputError{"分组游戏数量超过上限"}
	}
	added, removed, invalid, count := 0, 0, 0, 0
	err := p.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		id, e := p.requireCustomGroup(ctx, conn, key)
		if e != nil {
			return e
		}
		valid, e := validCatalogAppIDs(ctx, conn, ids)
		if e != nil {
			return e
		}
		invalid = len(ids) - len(valid)
		if len(valid) == 0 {
			return &InputError{"没有可保存的有效游戏"}
		}
		validJSON := poolJSON(valid)
		delRes, e := conn.ExecContext(ctx, `DELETE FROM follow_group_items WHERE group_id=? AND appid NOT IN(SELECT value FROM json_each(?))`, id, validJSON)
		if e != nil {
			return e
		}
		dn, _ := delRes.RowsAffected()
		removed = int(dn)
		now := timeutil.FormatMicro(p.now())
		insRes, e := conn.ExecContext(ctx, `INSERT OR IGNORE INTO follow_group_items(group_id,appid,name_cn,added_at)
 SELECT ?,CAST(value AS INTEGER),'',? FROM json_each(?)`, id, now, validJSON)
		if e != nil {
			return e
		}
		an, _ := insRes.RowsAffected()
		added = int(an)
		count = len(valid)
		_, e = conn.ExecContext(ctx, `UPDATE follow_groups SET updated_at=? WHERE id=?`, now, id)
		return e
	})
	if err != nil {
		return nil, err
	}
	p.Log("分组清单已同步 │ 保留=%d，新增=%d，移除=%d，无效=%d", count, added, removed, invalid)
	return map[string]any{"count": count, "added": added, "removed": removed, "invalid": invalid}, nil
}

func (p *Pool) RemoveGroupItems(ctx context.Context, key string, input []int64) (map[string]any, error) {
	ids := cleanPoolIDs(input)
	if len(ids) == 0 {
		return nil, &InputError{"没有可移除的游戏"}
	}
	removed, missing := 0, 0
	err := p.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		id, e := p.requireCustomGroup(ctx, conn, key)
		if e != nil {
			return e
		}
		res, e := conn.ExecContext(ctx, `DELETE FROM follow_group_items WHERE group_id=? AND appid IN(SELECT value FROM json_each(?))`, id, poolJSON(ids))
		if e != nil {
			return e
		}
		n, _ := res.RowsAffected()
		removed = int(n)
		missing = len(ids) - removed
		if removed > 0 {
			_, e = conn.ExecContext(ctx, `UPDATE follow_groups SET updated_at=? WHERE id=?`, timeutil.FormatMicro(p.now()), id)
		}
		return e
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"removed": removed, "missing": missing}, nil
}

func (p *Pool) ClearGroupItems(ctx context.Context, key string) (map[string]any, error) {
	removed := 0
	err := p.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		id, e := p.requireCustomGroup(ctx, conn, key)
		if e != nil {
			return e
		}
		res, e := conn.ExecContext(ctx, `DELETE FROM follow_group_items WHERE group_id=?`, id)
		if e != nil {
			return e
		}
		n, _ := res.RowsAffected()
		removed = int(n)
		if removed > 0 {
			_, e = conn.ExecContext(ctx, `UPDATE follow_groups SET updated_at=? WHERE id=?`, timeutil.FormatMicro(p.now()), id)
		}
		return e
	})
	if err != nil {
		return nil, err
	}
	p.Log("分组清单已清空 │ 移除=%d", removed)
	return map[string]any{"removed": removed}, nil
}

func (p *Pool) validateDraftRequest(req groupDraftRequest) (groupDraftRequest, error) {
	if req.Limit == 0 {
		req.Limit = 30
	}
	if req.Limit < 1 || req.Limit > 100 {
		return req, &InputError{"生成数量需在 1 到 100 之间"}
	}
	if req.MinDiscount < 0 || req.MinDiscount > 100 || req.MinRating < 0 || req.MinRating > 100 {
		return req, &InputError{"折扣与好评比例需在 0 到 100 之间"}
	}
	if req.MinReviews < 0 {
		return req, &InputError{"最低评测数不能小于 0"}
	}
	if req.MinPriceFen != nil && *req.MinPriceFen < 0 || req.MaxPriceFen != nil && *req.MaxPriceFen < 0 {
		return req, &InputError{"价格区间不能小于 0"}
	}
	if req.MinPriceFen != nil && req.MaxPriceFen != nil && *req.MinPriceFen > *req.MaxPriceFen {
		return req, &InputError{"最低价不能高于最高价"}
	}
	req.TagMode = strings.ToLower(strings.TrimSpace(req.TagMode))
	if req.TagMode == "" {
		req.TagMode = "any"
	}
	if req.TagMode != "any" && req.TagMode != "all" {
		return req, &InputError{"分类匹配方式无效"}
	}
	seen := map[int64]bool{}
	tags := []int64{}
	for _, id := range req.Tags {
		if id <= 0 {
			return req, &InputError{"游戏分类编号无效"}
		}
		if !seen[id] {
			seen[id] = true
			tags = append(tags, id)
		}
	}
	if len(tags) > 8 {
		return req, &InputError{"最多选择 8 个游戏分类"}
	}
	req.Tags = tags
	switch req.Sort {
	case "", "smart", "reviews", "discount", "price", "rating", "release":
	default:
		return req, &InputError{"排序方式无效"}
	}
	return req, nil
}

// DraftGroup 按分类与统计条件生成分享底稿候选（不写库，由作者预览后加入分组）。
func (p *Pool) DraftGroup(ctx context.Context, req groupDraftRequest) (map[string]any, error) {
	req, err := p.validateDraftRequest(req)
	if err != nil {
		return nil, err
	}
	conds := []string{
		"g.name IS NOT NULL", "g.name != ''", "g.removed_at IS NULL",
		"COALESCE(g.is_adult,0)=0",
		"(g.type IS NULL OR g.type != 'DLC' OR g.appid = 2778580)",
		"NOT EXISTS (SELECT 1 FROM catalog_removals cr WHERE cr.appid = g.appid)",
		"cp.price IS NOT NULL", "cp.price > 0",
	}
	args := []any{}
	if len(req.Tags) > 0 {
		if req.TagMode == "all" {
			conds = append(conds, "(SELECT COUNT(DISTINCT gt.tagid) FROM game_tags gt WHERE gt.appid=g.appid AND gt.tagid IN(SELECT value FROM json_each(?)))=?")
			args = append(args, poolJSON(req.Tags), len(req.Tags))
		} else {
			conds = append(conds, "EXISTS (SELECT 1 FROM game_tags gt WHERE gt.appid=g.appid AND gt.tagid IN(SELECT value FROM json_each(?)))")
			args = append(args, poolJSON(req.Tags))
		}
	}
	minDiscount := req.MinDiscount
	if req.OnlyDiscounted && minDiscount < 1 {
		minDiscount = 1
	}
	if minDiscount > 0 {
		conds = append(conds, "COALESCE(cp.discount_percent,0) >= ?")
		args = append(args, minDiscount)
	}
	if req.MinRating > 0 {
		conds = append(conds, "COALESCE(g.positive_rate,0) >= ?")
		args = append(args, req.MinRating*100)
	}
	if req.MinReviews > 0 {
		conds = append(conds, "COALESCE(g.review_count,0) >= ?")
		args = append(args, req.MinReviews)
	}
	if req.MinPriceFen != nil {
		conds = append(conds, "cp.price >= ?")
		args = append(args, *req.MinPriceFen)
	}
	if req.MaxPriceFen != nil {
		conds = append(conds, "cp.price <= ?")
		args = append(args, *req.MaxPriceFen)
	}
	if req.ExcludeOwned {
		conds = append(conds, "NOT EXISTS (SELECT 1 FROM wishlist_items w WHERE w.appid=g.appid AND w.active=1 AND w.owned=1)")
	}
	where := strings.Join(conds, " AND ")
	from := ` FROM games g JOIN game_current_prices cp ON cp.appid=g.appid AND cp.region_code='CN' AND cp.price_status='ok' WHERE ` + where
	var total int64
	if err := p.DB.QueryRowContext(ctx, "SELECT COUNT(*) "+from, args...).Scan(&total); err != nil {
		return nil, err
	}
	order := "COALESCE(g.smart_score,0) DESC, g.review_count DESC, g.appid DESC"
	switch req.Sort {
	case "reviews":
		order = "COALESCE(g.review_count,0) DESC, COALESCE(g.positive_rate,0) DESC, g.appid DESC"
	case "discount":
		order = "COALESCE(cp.discount_percent,0) DESC, COALESCE(g.review_count,0) DESC, g.appid DESC"
	case "price":
		order = "cp.price ASC, COALESCE(g.review_count,0) DESC, g.appid DESC"
	case "rating":
		order = "COALESCE(g.positive_rate,0) DESC, COALESCE(g.review_count,0) DESC, g.appid DESC"
	case "release":
		order = "COALESCE(g.release_date,'') DESC, g.appid DESC"
	}
	query := `SELECT g.appid,
 COALESCE(NULLIF(g.name_cn,''),NULLIF(g.name,''),'AppID '||CAST(g.appid AS TEXT)),
 COALESCE(g.name_en,''),
 COALESCE(NULLIF(g.header_image,''),'https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/'||CAST(g.appid AS TEXT)||'/header.jpg'),
 cp.price, cp.original_price, COALESCE(cp.discount_percent,0), g.positive_rate, COALESCE(g.review_count,0), COALESCE(g.release_date,'')` + from + ` ORDER BY ` + order + ` LIMIT ?`
	args = append(args, req.Limit)
	rows, err := p.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]groupDraftGame, 0, req.Limit)
	for rows.Next() {
		var g groupDraftGame
		var price, original, positive sql.NullInt64
		if err = rows.Scan(&g.AppID, &g.Name, &g.NameEn, &g.HeaderImage, &price, &original, &g.Discount, &positive, &g.ReviewCount, &g.ReleaseDate); err != nil {
			return nil, err
		}
		if price.Valid {
			v := price.Int64
			g.PriceFen = &v
		}
		if original.Valid {
			v := original.Int64
			g.OriginalPriceFen = &v
		}
		if positive.Valid {
			v := float64(positive.Int64) / 100
			g.PositiveRate = &v
		}
		items = append(items, g)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"items": items, "total": total}, nil
}
