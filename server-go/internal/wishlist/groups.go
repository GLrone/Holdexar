package wishlist

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"holdexar/server-go/internal/monitoring"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

const (
	groupKindSniff      = "sniff"
	groupKindBundle     = "bundle"
	groupKindShared     = "shared"
	groupKindCustom     = "custom"
	groupSniffName      = "自动嗅探"
	groupBundleName     = "捆绑包补充"
	groupDefaultName    = "分享分组"
	groupSharerFallback = "Holdexar 用户"
	groupNameMaxRunes   = 60
	shareSourcePrefix   = "share:"
	bundleSourceName    = "bundle"
	shareUpdatedLayout  = "2006-01-02T15:04:05Z07:00"

	groupSniffSourcesSQL = "ms.source IN ('discovery','board','anticipated')"
)

var errGroupMissing = errors.New("分组不存在")

var crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

type shareIdentity struct {
	SharerID    string
	PublicKey   string
	PrivateKey  string
	DisplayName string
	CreatedAt   string
}

type groupQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func crockfordEncode(data []byte, chars int) string {
	out := make([]byte, 0, chars)
	var buf uint32
	bits := 0
	for _, b := range data {
		buf = buf<<8 | uint32(b)
		bits += 8
		for bits >= 5 && len(out) < chars {
			bits -= 5
			out = append(out, crockfordAlphabet[(buf>>uint(bits))&31])
		}
	}
	return string(out)
}

func sharerIDForPublicKey(pub []byte) string {
	sum := sha256.Sum256(append([]byte("holdexar-sharer-id:v1:"), pub...))
	code := crockfordEncode(sum[:10], 16)
	return "HX-" + code[0:4] + "-" + code[4:8] + "-" + code[8:12] + "-" + code[12:16]
}

func (p *Pool) loadIdentity(ctx context.Context, q groupQueryer) (*shareIdentity, error) {
	var id shareIdentity
	err := q.QueryRowContext(ctx, `SELECT sharer_id,public_key,private_key,display_name,CAST(created_at AS TEXT) FROM share_identity WHERE id=1`).
		Scan(&id.SharerID, &id.PublicKey, &id.PrivateKey, &id.DisplayName, &id.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// ensureIdentity 首次需要分享身份时生成 Ed25519 密钥对并落库；此后永久复用同一行。
func (p *Pool) ensureIdentity(ctx context.Context) (*shareIdentity, error) {
	if id, err := p.loadIdentity(ctx, p.DB); err != nil || id != nil {
		return id, err
	}
	seed, err := func() (*shareIdentity, error) {
		pub, priv, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			return nil, e
		}
		privBytes := []byte(priv)
		pubKey := base64.RawURLEncoding.EncodeToString(pub)
		privKey := base64.RawURLEncoding.EncodeToString(privBytes)
		return &shareIdentity{SharerID: sharerIDForPublicKey(pub), PublicKey: pubKey, PrivateKey: privKey}, nil
	}()
	if err != nil {
		return nil, err
	}
	var result *shareIdentity
	err = p.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		existing, e := p.loadIdentity(ctx, conn)
		if e != nil {
			return e
		}
		if existing != nil {
			result = existing
			return nil
		}
		now := timeutil.FormatMicro(p.now())
		seed.CreatedAt = now
		if _, e = conn.ExecContext(ctx, `INSERT INTO share_identity(id,sharer_id,public_key,private_key,display_name,created_at,updated_at) VALUES(1,?,?,?,'',?,?)`,
			seed.SharerID, seed.PublicKey, seed.PrivateKey, now, now); e != nil {
			return e
		}
		result = seed
		return nil
	})
	if err != nil {
		return nil, err
	}
	p.Log("分享身份已生成 │ 分享者ID=%s", result.SharerID)
	return result, nil
}

func (p *Pool) defaultSharerName(ctx context.Context) (string, error) {
	queries := []string{
		`SELECT persona_name FROM steam_accounts WHERE TRIM(COALESCE(persona_name,''))<>'' ORDER BY COALESCE(bound_at,''),steam_id LIMIT 1`,
		`SELECT persona_name FROM tracked_accounts WHERE platform='community' AND TRIM(COALESCE(persona_name,''))<>'' ORDER BY COALESCE(created_at,''),steamid LIMIT 1`,
		`SELECT persona_name FROM tracked_accounts WHERE TRIM(COALESCE(persona_name,''))<>'' ORDER BY COALESCE(created_at,''),steamid LIMIT 1`,
	}
	for _, query := range queries {
		var name string
		err := p.DB.QueryRowContext(ctx, query).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return "", err
		}
		if clean := strings.TrimSpace(name); clean != "" {
			return clean, nil
		}
	}
	return groupSharerFallback, nil
}

func (p *Pool) identityView(ctx context.Context) (map[string]any, error) {
	id, err := p.ensureIdentity(ctx)
	if err != nil {
		return nil, err
	}
	def, err := p.defaultSharerName(ctx)
	if err != nil {
		return nil, err
	}
	custom := strings.TrimSpace(id.DisplayName)
	name := custom
	if name == "" {
		name = def
	}
	return map[string]any{"sharerId": id.SharerID, "name": name, "defaultName": def, "customName": optionalText(custom)}, nil
}

func (p *Pool) resolveGroup(ctx context.Context, key string) (kind string, groupID int64, name string, err error) {
	switch key {
	case groupKindSniff:
		return groupKindSniff, 0, groupSniffName, nil
	case groupKindBundle:
		return groupKindBundle, 0, groupBundleName, nil
	}
	id, parseErr := strconv.ParseInt(key, 10, 64)
	if parseErr != nil || id <= 0 {
		return "", 0, "", errGroupMissing
	}
	var storedKind string
	err = p.DB.QueryRowContext(ctx, `SELECT kind,name FROM follow_groups WHERE id=?`, id).Scan(&storedKind, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, "", errGroupMissing
	}
	if err != nil {
		return "", 0, "", err
	}
	if storedKind == groupKindCustom {
		return groupKindCustom, id, name, nil
	}
	return groupKindShared, id, name, nil
}

func shareSourceName(groupID int64) string {
	return shareSourcePrefix + strconv.FormatInt(groupID, 10)
}

func (p *Pool) sourceGroupStats(ctx context.Context, sourceExpr string, args ...any) (int, any, error) {
	query := `SELECT COUNT(DISTINCT t.target_id),CAST(MAX(ms.updated_at) AS TEXT)
 FROM monitor_targets t JOIN monitor_sources ms ON ms.target_type='game' AND ms.target_id=t.target_id AND ms.active=1
 WHERE t.target_type='game' AND ` + monitoring.StateExpression + `='active' AND ` + sourceExpr
	var count int
	var updated sql.NullString
	if err := p.DB.QueryRowContext(ctx, query, args...).Scan(&count, &updated); err != nil {
		return 0, nil, err
	}
	at, err := poolISO(updated)
	if err != nil {
		return 0, nil, err
	}
	return count, at, nil
}

func (p *Pool) systemGroupGames(ctx context.Context, sourceExpr string, args ...any) ([]map[string]any, error) {
	query := `SELECT t.target_id,
 COALESCE(NULLIF(g.name_cn,''),NULLIF(g.name,''),'AppID '||CAST(t.target_id AS TEXT)),
 COALESCE(g.name_en,''),
 COALESCE(NULLIF(g.header_image,''),'https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/'||CAST(t.target_id AS TEXT)||'/header.jpg'),
 CAST(MAX(ms.created_at) AS TEXT)
 FROM monitor_targets t
 JOIN monitor_sources ms ON ms.target_type='game' AND ms.target_id=t.target_id AND ms.active=1
 LEFT JOIN games g ON g.appid=t.target_id
 WHERE t.target_type='game' AND ` + monitoring.StateExpression + `='active' AND ` + sourceExpr + `
 GROUP BY t.target_id ORDER BY MAX(ms.created_at) DESC,t.target_id ASC`
	rows, err := p.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	games := []map[string]any{}
	for rows.Next() {
		var appid int64
		var name, nameEn, header string
		var added sql.NullString
		if err = rows.Scan(&appid, &name, &nameEn, &header, &added); err != nil {
			return nil, err
		}
		at, err := poolISO(added)
		if err != nil {
			return nil, err
		}
		games = append(games, map[string]any{"appid": appid, "name": name, "nameEn": nameEn, "headerImage": header, "addedAt": at})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err = p.attachLiveGroupPrices(ctx, games); err != nil {
		return nil, err
	}
	return games, nil
}

func (p *Pool) sharedGroupGames(ctx context.Context, groupID int64) ([]map[string]any, error) {
	query := `SELECT t.target_id,
 COALESCE(NULLIF(g.name_cn,''),NULLIF(g.name,''),NULLIF(fi.name_cn,''),'AppID '||CAST(t.target_id AS TEXT)),
 COALESCE(g.name_en,''),
 COALESCE(NULLIF(g.header_image,''),'https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/'||CAST(t.target_id AS TEXT)||'/header.jpg'),
 CAST(COALESCE(fi.added_at,MIN(ms.created_at)) AS TEXT)
 FROM monitor_targets t
 JOIN monitor_sources ms ON ms.target_type='game' AND ms.target_id=t.target_id AND ms.active=1 AND ms.source=?
 LEFT JOIN games g ON g.appid=t.target_id
 LEFT JOIN follow_group_items fi ON fi.group_id=? AND fi.appid=t.target_id
 WHERE t.target_type='game' AND ` + monitoring.StateExpression + `='active'
 GROUP BY t.target_id ORDER BY COALESCE(fi.added_at,MIN(ms.created_at)) DESC,t.target_id ASC`
	rows, err := p.DB.QueryContext(ctx, query, shareSourceName(groupID), groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	games := []map[string]any{}
	for rows.Next() {
		var appid int64
		var name, nameEn, header string
		var added sql.NullString
		if err = rows.Scan(&appid, &name, &nameEn, &header, &added); err != nil {
			return nil, err
		}
		at, err := poolISO(added)
		if err != nil {
			return nil, err
		}
		games = append(games, map[string]any{"appid": appid, "name": name, "nameEn": nameEn, "headerImage": header, "addedAt": at})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err = p.applySharedSnapshots(ctx, groupID, games); err != nil {
		return nil, err
	}
	return games, nil
}

func (p *Pool) customGroupGames(ctx context.Context, groupID int64) ([]map[string]any, error) {
	query := `SELECT fi.appid,
 COALESCE(NULLIF(g.name_cn,''),NULLIF(g.name,''),NULLIF(fi.name_cn,''),'AppID '||CAST(fi.appid AS TEXT)),
 COALESCE(g.name_en,''),
 COALESCE(NULLIF(g.header_image,''),'https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/'||CAST(fi.appid AS TEXT)||'/header.jpg'),
 CAST(fi.added_at AS TEXT)
 FROM follow_group_items fi
 LEFT JOIN games g ON g.appid=fi.appid
 WHERE fi.group_id=?
 ORDER BY fi.added_at DESC,fi.appid ASC`
	rows, err := p.DB.QueryContext(ctx, query, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	games := []map[string]any{}
	for rows.Next() {
		var appid int64
		var name, nameEn, header string
		var added sql.NullString
		if err = rows.Scan(&appid, &name, &nameEn, &header, &added); err != nil {
			return nil, err
		}
		at, err := poolISO(added)
		if err != nil {
			return nil, err
		}
		games = append(games, map[string]any{"appid": appid, "name": name, "nameEn": nameEn, "headerImage": header, "addedAt": at})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err = p.attachLiveGroupPrices(ctx, games); err != nil {
		return nil, err
	}
	return games, nil
}

func (p *Pool) groupShareRows(ctx context.Context, kind string, groupID int64) ([]GroupShareGame, error) {
	var query string
	args := []any{}
	if kind == groupKindCustom {
		query = `SELECT fi.appid,COALESCE(NULLIF(g.name_cn,''),NULLIF(fi.name_cn,''),'')
 FROM follow_group_items fi
 LEFT JOIN games g ON g.appid=fi.appid
 WHERE fi.group_id=?
 ORDER BY fi.appid ASC`
		args = append(args, groupID)
	} else if kind == groupKindShared {
		query = `SELECT t.target_id,COALESCE(NULLIF(g.name_cn,''),NULLIF(fi.name_cn,''),'')
 FROM monitor_targets t
 JOIN monitor_sources ms ON ms.target_type='game' AND ms.target_id=t.target_id AND ms.active=1 AND ms.source=?
 LEFT JOIN games g ON g.appid=t.target_id
 LEFT JOIN follow_group_items fi ON fi.group_id=? AND fi.appid=t.target_id
 WHERE t.target_type='game' AND ` + monitoring.StateExpression + `='active'
 GROUP BY t.target_id ORDER BY t.target_id ASC`
		args = append(args, shareSourceName(groupID), groupID)
	} else {
		sourceExpr := "ms.source=?"
		if kind == groupKindSniff {
			sourceExpr = groupSniffSourcesSQL
		} else {
			args = append(args, bundleSourceName)
		}
		query = `SELECT t.target_id,COALESCE(NULLIF(g.name_cn,''),'')
 FROM monitor_targets t
 JOIN monitor_sources ms ON ms.target_type='game' AND ms.target_id=t.target_id AND ms.active=1
 LEFT JOIN games g ON g.appid=t.target_id
 WHERE t.target_type='game' AND ` + monitoring.StateExpression + `='active' AND ` + sourceExpr + `
 GROUP BY t.target_id ORDER BY t.target_id ASC`
	}
	rows, err := p.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	games := []GroupShareGame{}
	for rows.Next() {
		var appid int64
		var nameCn string
		if err = rows.Scan(&appid, &nameCn); err != nil {
			return nil, err
		}
		games = append(games, GroupShareGame{AppID: appid, NameCn: strings.TrimSpace(nameCn)})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if len(games) == 0 {
		return games, nil
	}
	ids := shareGameIDs(games)
	prices, err := p.sharePrices(ctx, ids)
	if err != nil {
		return nil, err
	}
	if kind == groupKindShared {
		snapshots, e := p.itemSharePrices(ctx, groupID, ids)
		if e != nil {
			return nil, e
		}
		for appid, info := range snapshots {
			if !info.empty() {
				prices[appid] = info
			}
		}
	}
	for i := range games {
		games[i].applySharePrice(prices[games[i].AppID])
	}
	return games, nil
}

func (p *Pool) Groups(ctx context.Context) (map[string]any, error) {
	identity, err := p.identityView(ctx)
	if err != nil {
		return nil, err
	}
	groups := []map[string]any{}
	sniffCount, sniffUpdated, err := p.sourceGroupStats(ctx, groupSniffSourcesSQL)
	if err != nil {
		return nil, err
	}
	bundleCount, bundleUpdated, err := p.sourceGroupStats(ctx, "ms.source=?", bundleSourceName)
	if err != nil {
		return nil, err
	}
	groups = append(groups,
		map[string]any{"id": groupKindSniff, "kind": groupKindSniff, "name": groupSniffName, "system": true, "count": sniffCount, "updatedAt": sniffUpdated},
		map[string]any{"id": groupKindBundle, "kind": groupKindBundle, "name": groupBundleName, "system": true, "count": bundleCount, "updatedAt": bundleUpdated},
	)
	customRows, err := p.DB.QueryContext(ctx, `SELECT g.id,g.name,COUNT(i.appid),CAST(g.created_at AS TEXT),CAST(g.updated_at AS TEXT)
 FROM follow_groups g LEFT JOIN follow_group_items i ON i.group_id=g.id
 WHERE g.kind='custom' GROUP BY g.id ORDER BY g.updated_at DESC,g.id DESC`)
	if err != nil {
		return nil, err
	}
	for customRows.Next() {
		var id int64
		var name string
		var count int
		var created, updated sql.NullString
		if err = customRows.Scan(&id, &name, &count, &created, &updated); err != nil {
			customRows.Close()
			return nil, err
		}
		createdAt, err := poolISO(created)
		if err != nil {
			customRows.Close()
			return nil, err
		}
		updatedAt, err := poolISO(updated)
		if err != nil {
			customRows.Close()
			return nil, err
		}
		groups = append(groups, map[string]any{
			"id": strconv.FormatInt(id, 10), "kind": groupKindCustom, "name": name, "system": false, "count": count,
			"importedAt": createdAt, "updatedAt": updatedAt,
		})
	}
	if err = customRows.Err(); err != nil {
		customRows.Close()
		return nil, err
	}
	customRows.Close()
	countQuery := `SELECT COUNT(DISTINCT ms.target_id) FROM monitor_sources ms
 JOIN monitor_targets t ON t.target_type=ms.target_type AND t.target_id=ms.target_id
 WHERE ms.target_type='game' AND ms.active=1 AND ms.source='share:'||g.id AND ` + monitoring.StateExpression + `='active'`
	rows, err := p.DB.QueryContext(ctx, `SELECT g.id,g.name,g.sharer_id,g.sharer_name,g.share_updated_at,CAST(g.created_at AS TEXT),CAST(g.updated_at AS TEXT),(`+countQuery+`) FROM follow_groups g WHERE g.kind<>'custom' ORDER BY g.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name, sharerID, sharerName string
		var shareUpdated, created, updated sql.NullString
		var count int
		if err = rows.Scan(&id, &name, &sharerID, &sharerName, &shareUpdated, &created, &updated, &count); err != nil {
			return nil, err
		}
		shareAt, err := poolISO(shareUpdated)
		if err != nil {
			return nil, err
		}
		createdAt, err := poolISO(created)
		if err != nil {
			return nil, err
		}
		updatedAt, err := poolISO(updated)
		if err != nil {
			return nil, err
		}
		groups = append(groups, map[string]any{
			"id": strconv.FormatInt(id, 10), "kind": groupKindShared, "name": name, "system": false, "count": count,
			"sharerId": sharerID, "sharerName": sharerName, "verified": sharerID != "", "shareUpdatedAt": shareAt,
			"importedAt": createdAt, "updatedAt": updatedAt,
		})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"groups": groups, "identity": identity}, nil
}

func (p *Pool) GroupDetail(ctx context.Context, key string) (map[string]any, error) {
	kind, groupID, name, err := p.resolveGroup(ctx, key)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"id": key, "kind": kind, "name": name, "system": kind == groupKindSniff || kind == groupKindBundle}
	var games []map[string]any
	switch kind {
	case groupKindSniff:
		_, updated, err := p.sourceGroupStats(ctx, groupSniffSourcesSQL)
		if err != nil {
			return nil, err
		}
		result["updatedAt"] = updated
		games, err = p.systemGroupGames(ctx, groupSniffSourcesSQL)
		if err != nil {
			return nil, err
		}
	case groupKindBundle:
		_, updated, err := p.sourceGroupStats(ctx, "ms.source=?", bundleSourceName)
		if err != nil {
			return nil, err
		}
		result["updatedAt"] = updated
		games, err = p.systemGroupGames(ctx, "ms.source=?", bundleSourceName)
		if err != nil {
			return nil, err
		}
	case groupKindCustom:
		var created, updated sql.NullString
		err := p.DB.QueryRowContext(ctx, `SELECT CAST(created_at AS TEXT),CAST(updated_at AS TEXT) FROM follow_groups WHERE id=?`, groupID).Scan(&created, &updated)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errGroupMissing
		}
		if err != nil {
			return nil, err
		}
		createdAt, err := poolISO(created)
		if err != nil {
			return nil, err
		}
		updatedAt, err := poolISO(updated)
		if err != nil {
			return nil, err
		}
		result["importedAt"] = createdAt
		result["updatedAt"] = updatedAt
		games, err = p.customGroupGames(ctx, groupID)
		if err != nil {
			return nil, err
		}
	default:
		var sharerID, sharerName, sharerKey, signature string
		var shareUpdated, created, updated sql.NullString
		err := p.DB.QueryRowContext(ctx, `SELECT sharer_id,sharer_name,sharer_key,share_signature,share_updated_at,CAST(created_at AS TEXT),CAST(updated_at AS TEXT) FROM follow_groups WHERE id=?`, groupID).
			Scan(&sharerID, &sharerName, &sharerKey, &signature, &shareUpdated, &created, &updated)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errGroupMissing
		}
		if err != nil {
			return nil, err
		}
		shareAt, err := poolISO(shareUpdated)
		if err != nil {
			return nil, err
		}
		createdAt, err := poolISO(created)
		if err != nil {
			return nil, err
		}
		updatedAt, err := poolISO(updated)
		if err != nil {
			return nil, err
		}
		result["sharerId"] = sharerID
		result["sharerName"] = sharerName
		result["verified"] = sharerKey != "" && signature != ""
		result["shareUpdatedAt"] = shareAt
		result["importedAt"] = createdAt
		result["updatedAt"] = updatedAt
		games, err = p.sharedGroupGames(ctx, groupID)
		if err != nil {
			return nil, err
		}
	}
	if games == nil {
		games = []map[string]any{}
	}
	result["games"] = games
	result["count"] = len(games)
	return result, nil
}

func (p *Pool) RenameGroup(ctx context.Context, key, rawName string) (map[string]any, error) {
	if key == groupKindSniff || key == groupKindBundle {
		return nil, &InputError{"系统分组不支持改名"}
	}
	id, err := strconv.ParseInt(key, 10, 64)
	if err != nil || id <= 0 {
		return nil, errGroupMissing
	}
	name := strings.TrimSpace(rawName)
	if r := []rune(name); len(r) == 0 || len(r) > groupNameMaxRunes || strings.ContainsAny(name, "\r\n\t") {
		return nil, &InputError{fmt.Sprintf("分组名称需为 1-%d 个字", groupNameMaxRunes)}
	}
	err = p.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		var exists bool
		if e := conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM follow_groups WHERE id=?)`, id).Scan(&exists); e != nil {
			return e
		}
		if !exists {
			return errGroupMissing
		}
		taken, e := p.groupNameTaken(ctx, conn, name, id)
		if e != nil {
			return e
		}
		if taken {
			return &InputError{"已存在同名分组"}
		}
		_, e = conn.ExecContext(ctx, `UPDATE follow_groups SET name=?,updated_at=? WHERE id=?`, name, timeutil.FormatMicro(p.now()), id)
		return e
	})
	if err != nil {
		return nil, err
	}
	p.Log("关注分组已改名 │ 分组=%d，名称=%s", id, name)
	return map[string]any{"id": key, "name": name}, nil
}

func (p *Pool) DeleteGroup(ctx context.Context, key string) (map[string]any, error) {
	if key == groupKindSniff || key == groupKindBundle {
		return nil, &InputError{"系统分组不支持移除"}
	}
	id, err := strconv.ParseInt(key, 10, 64)
	if err != nil || id <= 0 {
		return nil, errGroupMissing
	}
	released := 0
	source := shareSourceName(id)
	err = p.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		var exists bool
		if e := conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM follow_groups WHERE id=?)`, id).Scan(&exists); e != nil {
			return e
		}
		if !exists {
			return errGroupMissing
		}
		rows, e := conn.QueryContext(ctx, `SELECT target_id FROM monitor_sources WHERE target_type='game' AND source=? AND active=1 ORDER BY target_id`, source)
		if e != nil {
			return e
		}
		ids := []int64{}
		for rows.Next() {
			var appid int64
			if e = rows.Scan(&appid); e != nil {
				rows.Close()
				return e
			}
			ids = append(ids, appid)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		if len(ids) > 0 {
			if _, e = p.Monitor.ApplyTx(ctx, conn, "game", ids, monitoring.Change{Sources: map[int64][]string{}, Managed: []string{source}}); e != nil {
				return e
			}
			released = len(ids)
		}
		if _, e = conn.ExecContext(ctx, `DELETE FROM follow_group_items WHERE group_id=?`, id); e != nil {
			return e
		}
		_, e = conn.ExecContext(ctx, `DELETE FROM follow_groups WHERE id=?`, id)
		return e
	})
	if err != nil {
		return nil, err
	}
	p.Log("分享分组已移除 │ 分组=%d，关联游戏=%d", id, released)
	return map[string]any{"removed": true, "released": released}, nil
}

// SupplementBundle 将捆绑包内游戏以 bundle 来源并入关注池，进入「捆绑包补充」分组。
func (p *Pool) SupplementBundle(ctx context.Context, input []int64) (map[string]any, error) {
	ids := cleanPoolIDs(input)
	if len(ids) == 0 {
		return nil, &InputError{"没有可补充的游戏"}
	}
	added, restored, exists := 0, 0, 0
	touched := []int64{}
	err := p.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		before, e := p.Monitor.StatesTx(ctx, conn, "game", ids)
		if e != nil {
			return e
		}
		desired := map[int64][]string{}
		for _, id := range ids {
			desired[id] = []string{bundleSourceName}
		}
		off := false
		if _, e = p.Monitor.ApplyTx(ctx, conn, "game", ids, monitoring.Change{Sources: desired, AddOnly: true, Excluded: &off}); e != nil {
			return e
		}
		for _, id := range ids {
			switch before[id] {
			case "excluded":
				restored++
				touched = append(touched, id)
			case "active":
				exists++
			default:
				added++
				touched = append(touched, id)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	triggered := false
	if len(touched) > 0 && p.OnAdded != nil {
		var e error
		triggered, e = p.OnAdded(ctx, touched)
		if e != nil {
			p.Log("捆绑包补充已保存，首次价格更新将由后续自动更新接续 │ AppID=%s，原因=%v", poolJSON(touched), e)
		}
	}
	p.Log("捆绑包游戏已补充到关注 │ 数量=%d，新增=%d，恢复=%d，已在关注=%d", len(ids), added, restored, exists)
	return map[string]any{"added": added, "restored": restored, "exists": exists, "fail": 0, "total": len(ids), "crawlTriggered": triggered}, nil
}

func (p *Pool) groupNameTaken(ctx context.Context, q groupQueryer, name string, excludeID int64) (bool, error) {
	if name == groupSniffName || name == groupBundleName {
		return true, nil
	}
	var exists bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM follow_groups WHERE name=? AND id<>?)`, name, excludeID).Scan(&exists)
	return exists, err
}

func (p *Pool) uniqueGroupName(ctx context.Context, q groupQueryer, base string, excludeID int64) (string, error) {
	base = strings.TrimSpace(base)
	base = strings.Join(strings.Fields(base), " ")
	if base == "" {
		base = groupDefaultName
	}
	trimTo := func(s string, max int) string {
		r := []rune(s)
		if len(r) > max {
			r = r[:max]
		}
		return strings.TrimSpace(string(r))
	}
	base = trimTo(base, groupNameMaxRunes)
	candidate := base
	for i := 2; ; i++ {
		taken, err := p.groupNameTaken(ctx, q, candidate, excludeID)
		if err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
		suffix := fmt.Sprintf(" (%d)", i)
		prefix := trimTo(base, groupNameMaxRunes-len([]rune(suffix)))
		candidate = prefix + suffix
		if i > 999 {
			return "", &InputError{"分组名称冲突过多，请换一个名称"}
		}
	}
}

func (p *Pool) formatShareTime(t time.Time) string {
	return t.In(timeutil.Beijing).Format(shareUpdatedLayout)
}
