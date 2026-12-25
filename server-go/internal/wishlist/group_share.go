package wishlist

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/monitoring"
	"holdexar/server-go/internal/store"
	"holdexar/server-go/internal/timeutil"
)

const (
	groupShareFormat        = "holdexar-follow-group"
	groupShareVersion       = 2
	groupShareLegacyVersion = 1
	maxShareGames           = 20000
	maxShareBytes           = 16 << 20
	maxShareNameRune        = 60
	maxShareGameRune        = 200
	maxSteamAppID           = 3000000000
	maxShareFen             = 100000000
	maxShareLowRune         = 24
)

type GroupShareGame struct {
	AppID              int64  `json:"appid"`
	NameCn             string `json:"nameCn,omitempty"`
	PriceFen           *int64 `json:"priceFen,omitempty"`
	Discount           *int64 `json:"discount,omitempty"`
	HistoryLowFen      *int64 `json:"historyLowFen,omitempty"`
	HistoryLowDiscount *int64 `json:"historyLowDiscount,omitempty"`
	HistoryLowAt       string `json:"historyLowAt,omitempty"`
	HistoryLowState    string `json:"historyLowState,omitempty"`
	HlFlag             *int64 `json:"hlFlag,omitempty"`
}

type GroupShareSharer struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	PublicKey string `json:"publicKey"`
	Algorithm string `json:"algorithm"`
}

type GroupShareMeta struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	UpdatedAt string `json:"updatedAt"`
}

type groupShareBody struct {
	Format  string           `json:"format"`
	Version int              `json:"version"`
	Sharer  GroupShareSharer `json:"sharer"`
	Group   GroupShareMeta   `json:"group"`
	Games   []GroupShareGame `json:"games"`
}

type GroupShare struct {
	groupShareBody
	Signature string `json:"signature"`
}

func (s *GroupShare) body() groupShareBody {
	return s.groupShareBody
}

func cleanShareName(raw string, max int) string {
	clean := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	r := []rune(clean)
	if len(r) > max {
		r = r[:max]
	}
	return strings.TrimSpace(string(r))
}

func validShareName(raw string) bool {
	return !strings.ContainsAny(raw, "\r\n\t")
}

// parseGroupShare 解析并校验分享内容：格式、版本、分享者 ID 与公钥一致性、Ed25519 签名、字段边界。
func parseGroupShare(payload string) (*GroupShare, error) {
	payload = strings.TrimSpace(payload)
	if payload == "" {
		return nil, &InputError{"分享内容为空"}
	}
	if len(payload) > maxShareBytes {
		return nil, &InputError{"分享内容过大"}
	}
	var share GroupShare
	if err := json.Unmarshal([]byte(payload), &share); err != nil {
		return nil, &InputError{"分享内容不是有效的 Holdexar 分组分享文件"}
	}
	if share.Format != groupShareFormat {
		return nil, &InputError{"分享内容不是有效的 Holdexar 分组分享文件"}
	}
	if share.Version != groupShareLegacyVersion && share.Version != groupShareVersion {
		return nil, &InputError{"分享文件版本不受支持，请升级程序后重试"}
	}
	if share.Sharer.Algorithm != "ed25519" {
		return nil, &InputError{"分享者签名算法不受支持"}
	}
	pub, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(share.Sharer.PublicKey))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, &InputError{"分享者公钥无效"}
	}
	wantID := sharerIDForPublicKey(pub)
	if strings.TrimSpace(share.Sharer.ID) != wantID {
		return nil, &InputError{"分享者身份校验失败：ID 与公钥不匹配"}
	}
	sig, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(share.Signature))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, &InputError{"分享文件缺少有效签名"}
	}
	bodyBytes, err := json.Marshal(share.body())
	if err != nil {
		return nil, err
	}
	if !ed25519.Verify(ed25519.PublicKey(pub), bodyBytes, sig) {
		return nil, &InputError{"分享文件签名校验失败，内容可能已被修改"}
	}
	share.Sharer.ID = wantID
	share.Sharer.PublicKey = base64.RawURLEncoding.EncodeToString(pub)
	share.Sharer.Name = cleanShareName(share.Sharer.Name, maxShareNameRune)
	if share.Sharer.Name != "" && !validShareName(share.Sharer.Name) {
		return nil, &InputError{"分享者名称包含非法字符"}
	}
	share.Group.Name = cleanShareName(share.Group.Name, maxShareNameRune)
	share.Group.Kind = strings.TrimSpace(share.Group.Kind)
	if len([]rune(share.Group.Kind)) > 20 {
		return nil, &InputError{"分组类型无效"}
	}
	normalizedAt, ok := parseShareTimeValue(share.Group.UpdatedAt)
	if !ok {
		return nil, &InputError{"分享文件更新时间格式无效"}
	}
	share.Group.UpdatedAt = normalizedAt
	if len(share.Games) == 0 {
		return nil, &InputError{"分享内容中没有游戏"}
	}
	if len(share.Games) > maxShareGames {
		return nil, &InputError{"分享内容包含的游戏数量超过上限"}
	}
	seen := map[int64]bool{}
	normalized := make([]GroupShareGame, 0, len(share.Games))
	for _, g := range share.Games {
		if g.AppID <= 0 || g.AppID > maxSteamAppID {
			return nil, &InputError{"分享内容包含无效的游戏编号"}
		}
		if seen[g.AppID] {
			continue
		}
		seen[g.AppID] = true
		if err := validateShareGamePrice(&g); err != nil {
			return nil, err
		}
		name := cleanShareName(g.NameCn, maxShareGameRune)
		if !validShareName(name) {
			return nil, &InputError{"分享内容包含非法字符"}
		}
		g.NameCn = name
		normalized = append(normalized, g)
	}
	sort.Slice(normalized, func(i, j int) bool { return normalized[i].AppID < normalized[j].AppID })
	share.Games = normalized
	share.Signature = base64.RawURLEncoding.EncodeToString(sig)
	return &share, nil
}

func validateShareGamePrice(g *GroupShareGame) error {
	if g.PriceFen != nil && (*g.PriceFen <= 0 || *g.PriceFen > maxShareFen) {
		return &InputError{"分享内容包含无效的现价"}
	}
	if g.HistoryLowFen != nil && (*g.HistoryLowFen <= 0 || *g.HistoryLowFen > maxShareFen) {
		return &InputError{"分享内容包含无效的史低价格"}
	}
	if g.Discount != nil && (*g.Discount < 0 || *g.Discount > 100) {
		return &InputError{"分享内容包含无效的折扣信息"}
	}
	if g.HistoryLowDiscount != nil && (*g.HistoryLowDiscount < 0 || *g.HistoryLowDiscount > 100) {
		return &InputError{"分享内容包含无效的史低折扣"}
	}
	if g.HlFlag != nil && (*g.HlFlag < 0 || *g.HlFlag > 3) {
		return &InputError{"分享内容包含无效的史低状态"}
	}
	g.HistoryLowAt = strings.TrimSpace(g.HistoryLowAt)
	if g.HistoryLowAt != "" && sharePriceDate(g.HistoryLowAt) != g.HistoryLowAt {
		return &InputError{"分享内容包含无效的史低时间"}
	}
	g.HistoryLowState = strings.TrimSpace(g.HistoryLowState)
	if g.HistoryLowState != "" && (len([]rune(g.HistoryLowState)) > maxShareLowRune || !validShareName(g.HistoryLowState)) {
		return &InputError{"分享内容包含无效的史低状态"}
	}
	return nil
}

func parseShareTimeValue(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if at, err := time.Parse(layout, raw); err == nil {
			return at.In(timeutil.Beijing).Format(shareUpdatedLayout), true
		}
	}
	return "", false
}

func (p *Pool) shareKeyPair(id *shareIdentity) (ed25519.PublicKey, ed25519.PrivateKey, error) {
	pub, err := base64.RawURLEncoding.DecodeString(id.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, nil, &InputError{"本机分享身份公钥损坏"}
	}
	priv, err := base64.RawURLEncoding.DecodeString(id.PrivateKey)
	if err != nil || len(priv) != ed25519.PrivateKeySize {
		return nil, nil, &InputError{"本机分享身份私钥损坏"}
	}
	return ed25519.PublicKey(pub), ed25519.PrivateKey(priv), nil
}

// signGroupShare 对一组已组装好的游戏条目签名并输出标准分享载荷；sharerName 非空时更新本机永久分享者名称。
func (p *Pool) signGroupShare(ctx context.Context, groupName, kind string, games []GroupShareGame, rawSharerName string) (map[string]any, error) {
	if len(games) == 0 {
		return nil, &InputError{"分组里还没有游戏，无法分享"}
	}
	identity, err := p.ensureIdentity(ctx)
	if err != nil {
		return nil, err
	}
	sharerName := cleanShareName(rawSharerName, maxShareNameRune)
	if sharerName != "" && !validShareName(sharerName) {
		return nil, &InputError{"分享者名称包含非法字符"}
	}
	if sharerName != "" && sharerName != strings.TrimSpace(identity.DisplayName) {
		if err = p.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
			_, e := conn.ExecContext(ctx, `UPDATE share_identity SET display_name=?,updated_at=? WHERE id=1`, sharerName, timeutil.FormatMicro(p.now()))
			if e != nil {
				return e
			}
			identity.DisplayName = sharerName
			return nil
		}); err != nil {
			return nil, err
		}
	}
	displayName := sharerName
	if displayName == "" {
		displayName = strings.TrimSpace(identity.DisplayName)
	}
	if displayName == "" {
		defaultName, e := p.defaultSharerName(ctx)
		if e != nil {
			return nil, e
		}
		displayName = cleanShareName(defaultName, maxShareNameRune)
	}
	if displayName == "" {
		displayName = groupSharerFallback
	}
	now := p.now()
	body := groupShareBody{
		Format:  groupShareFormat,
		Version: groupShareVersion,
		Sharer: GroupShareSharer{
			ID:        identity.SharerID,
			Name:      displayName,
			PublicKey: identity.PublicKey,
			Algorithm: "ed25519",
		},
		Group: GroupShareMeta{Name: groupName, Kind: kind, UpdatedAt: p.formatShareTime(now)},
		Games: games,
	}
	_, priv, err := p.shareKeyPair(identity)
	if err != nil {
		return nil, err
	}
	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(priv, bodyBytes)
	share := GroupShare{groupShareBody: body, Signature: base64.RawURLEncoding.EncodeToString(sig)}
	payload, err := json.Marshal(share)
	if err != nil {
		return nil, err
	}
	fileName := "holdexar-group-" + now.Format("20060102-150405") + ".hxgroup.json"
	lowCount, newLowCount := 0, 0
	for _, g := range games {
		if g.HistoryLowFen != nil {
			lowCount++
		}
		if shareGameIsNewLow(g) {
			newLowCount++
		}
	}
	p.Log("关注分组已生成分享内容 │ 分组=%s，游戏数=%d，含史低=%d，新史低=%d，分享者ID=%s", groupName, len(games), lowCount, newLowCount, identity.SharerID)
	return map[string]any{
		"fileName": fileName, "payload": string(payload), "groupName": groupName,
		"sharerId": identity.SharerID, "sharerName": displayName,
		"gameCount": len(games), "lowCount": lowCount, "newLowCount": newLowCount,
	}, nil
}

// ShareGroup 导出指定分组的签名分享载荷；可选覆盖分组名，sharerName 非空时更新本机永久分享者名称。
func (p *Pool) ShareGroup(ctx context.Context, key, rawSharerName string, customGroupName ...string) (map[string]any, error) {
	kind, groupID, groupName, err := p.resolveGroup(ctx, key)
	if err != nil {
		return nil, err
	}
	if len(customGroupName) > 0 && strings.TrimSpace(customGroupName[0]) != "" {
		override, e := cleanGroupNameInput(customGroupName[0])
		if e != nil {
			return nil, e
		}
		groupName = override
	}
	games, err := p.groupShareRows(ctx, kind, groupID)
	if err != nil {
		return nil, err
	}
	return p.signGroupShare(ctx, groupName, kind, games, rawSharerName)
}

// ShareAppIDs 直接为一组 AppID 生成带自定义分组名称的签名分享载荷（供榜单编辑器与分享导出直出）。
func (p *Pool) ShareAppIDs(ctx context.Context, rawGroupName, rawSharerName string, input []int64) (map[string]any, error) {
	groupName, err := cleanGroupNameInput(rawGroupName)
	if err != nil {
		return nil, err
	}
	ids := cleanPoolIDs(input)
	if len(ids) == 0 {
		return nil, &InputError{"分组里还没有游戏，无法分享"}
	}
	if len(ids) > maxShareGames {
		return nil, &InputError{"分享内容包含的游戏数量超过上限"}
	}
	for _, id := range ids {
		if id > maxSteamAppID {
			return nil, &InputError{"分享内容包含无效的游戏编号"}
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	local, err := localGameNames(ctx, p.DB, ids)
	if err != nil {
		return nil, err
	}
	prices, err := p.sharePrices(ctx, ids)
	if err != nil {
		return nil, err
	}
	games := make([]GroupShareGame, 0, len(ids))
	for _, id := range ids {
		g := GroupShareGame{AppID: id, NameCn: cleanShareName(local[id].Name, maxShareGameRune)}
		if info, ok := prices[id]; ok {
			g.applySharePrice(info)
		}
		games = append(games, g)
	}
	return p.signGroupShare(ctx, groupName, groupKindCustom, games, rawSharerName)
}

type localGameName struct {
	AppID   int64
	Name    string
	Display string
}

func localGameNames(ctx context.Context, q groupQueryer, ids []int64) (map[int64]localGameName, error) {
	out := map[int64]localGameName{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT appid,COALESCE(name_cn,''),COALESCE(NULLIF(name_cn,''),name,'') FROM games WHERE appid IN (SELECT value FROM json_each(?))`, poolJSON(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item localGameName
		if err = rows.Scan(&item.AppID, &item.Name, &item.Display); err != nil {
			return nil, err
		}
		out[item.AppID] = item
	}
	return out, rows.Err()
}

func shareGameIDs(games []GroupShareGame) []int64 {
	ids := make([]int64, 0, len(games))
	for _, g := range games {
		ids = append(ids, g.AppID)
	}
	return ids
}

func shareNameChanges(games []GroupShareGame, local map[int64]localGameName) []map[string]any {
	changes := []map[string]any{}
	for _, g := range games {
		if g.NameCn == "" {
			continue
		}
		item, ok := local[g.AppID]
		if !ok || item.Display == g.NameCn {
			continue
		}
		changes = append(changes, map[string]any{"appid": g.AppID, "oldName": item.Display, "newName": g.NameCn})
	}
	return changes
}

func (p *Pool) PreviewGroupImport(ctx context.Context, payload string) (map[string]any, error) {
	share, err := parseGroupShare(payload)
	if err != nil {
		return nil, err
	}
	sharerName := share.Sharer.Name
	if sharerName == "" {
		sharerName = groupSharerFallback
	}
	baseName := share.Group.Name
	if baseName == "" {
		baseName = sharerName
	}
	proposedName, err := p.uniqueGroupName(ctx, p.DB, baseName, 0)
	if err != nil {
		return nil, err
	}
	ids := shareGameIDs(share.Games)
	local, err := localGameNames(ctx, p.DB, ids)
	if err != nil {
		return nil, err
	}
	states, err := p.Monitor.States(ctx, "game", ids)
	if err != nil {
		return nil, err
	}
	existing := 0
	for _, id := range ids {
		if states[id] == "active" {
			existing++
		}
	}
	changes := shareNameChanges(share.Games, local)
	lowCount, newLowCount := 0, 0
	for _, g := range share.Games {
		if g.HistoryLowFen != nil {
			lowCount++
		}
		if shareGameIsNewLow(g) {
			newLowCount++
		}
	}
	return map[string]any{
		"sharer":          map[string]any{"id": share.Sharer.ID, "name": sharerName, "verified": true},
		"groupName":       proposedName,
		"sourceGroup":     map[string]any{"name": share.Group.Name, "kind": share.Group.Kind, "updatedAt": share.Group.UpdatedAt},
		"gameCount":       len(share.Games),
		"existingCount":   existing,
		"newCount":        len(share.Games) - existing,
		"lowCount":        lowCount,
		"newLowCount":     newLowCount,
		"nameChanges":     changes,
		"nameChangeCount": len(changes),
	}, nil
}

func (p *Pool) ImportGroup(ctx context.Context, payload, rawGroupName string, applyNames bool) (map[string]any, error) {
	share, err := parseGroupShare(payload)
	if err != nil {
		return nil, err
	}
	base := cleanShareName(rawGroupName, groupNameMaxRunes)
	if base != "" && !validShareName(rawGroupName) {
		return nil, &InputError{"分组名称包含非法字符"}
	}
	if base == "" {
		base = cleanShareName(share.Group.Name, groupNameMaxRunes)
	}
	if base == "" {
		base = share.Sharer.Name
	}
	if base == "" {
		base = groupDefaultName
	}
	sharerName := share.Sharer.Name
	if sharerName == "" {
		sharerName = groupSharerFallback
	}
	ids := shareGameIDs(share.Games)
	var (
		groupID   int64
		groupName string
		added     int
		restored  int
		existed   int
		applied   int
		changes   = []map[string]any{}
		touched   = []int64{}
	)
	err = p.Gate.WithWrite(ctx, store.PriorityInteractive, func(conn *sql.Conn) error {
		name, e := p.uniqueGroupName(ctx, conn, base, 0)
		if e != nil {
			return e
		}
		now := p.now()
		nowText := timeutil.FormatMicro(now)
		res, e := conn.ExecContext(ctx, `INSERT INTO follow_groups(kind,name,sharer_id,sharer_name,sharer_key,share_updated_at,share_signature,created_at,updated_at) VALUES('shared',?,?,?,?,?,?,?,?)`,
			name, share.Sharer.ID, sharerName, share.Sharer.PublicKey, share.Group.UpdatedAt, share.Signature, nowText, nowText)
		if e != nil {
			return e
		}
		gid, e := res.LastInsertId()
		if e != nil {
			return e
		}
		groupID, groupName = gid, name
		stmt, e := conn.PrepareContext(ctx, `INSERT INTO follow_group_items(group_id,appid,name_cn,added_at,price_fen,discount,history_low_fen,history_low_discount,history_low_at,hl_flag,history_low_state) VALUES(?,?,?,?,?,?,?,?,?,?,?)`)
		if e != nil {
			return e
		}
		for _, g := range share.Games {
			if _, e = stmt.ExecContext(ctx, gid, g.AppID, g.NameCn, nowText,
				optionalShareInt(g.PriceFen), optionalShareInt(g.Discount),
				optionalShareInt(g.HistoryLowFen), optionalShareInt(g.HistoryLowDiscount),
				optionalText(g.HistoryLowAt), optionalShareInt(g.HlFlag), optionalText(g.HistoryLowState)); e != nil {
				stmt.Close()
				return e
			}
		}
		stmt.Close()
		before, e := p.Monitor.StatesTx(ctx, conn, "game", ids)
		if e != nil {
			return e
		}
		desired := make(map[int64][]string, len(ids))
		for _, id := range ids {
			desired[id] = []string{shareSourceName(gid)}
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
				existed++
			default:
				added++
				touched = append(touched, id)
			}
		}
		if applyNames {
			local, e := localGameNames(ctx, conn, ids)
			if e != nil {
				return e
			}
			update, e := conn.PrepareContext(ctx, `UPDATE games SET name_cn=?,name_cn_source='share',
				name=CASE WHEN TRIM(COALESCE(name,''))='' OR name=('App '||CAST(appid AS TEXT)) OR name=('AppID_'||CAST(appid AS TEXT)) THEN ? ELSE name END
				WHERE appid=?`)
			if e != nil {
				return e
			}
			defer update.Close()
			named := make([]int64, 0, len(share.Games))
			for _, g := range share.Games {
				if g.NameCn == "" {
					continue
				}
				item, ok := local[g.AppID]
				if !ok || item.Display == g.NameCn {
					continue
				}
				result, e := update.ExecContext(ctx, g.NameCn, g.NameCn, g.AppID)
				if e != nil {
					return e
				}
				if n, _ := result.RowsAffected(); n > 0 {
					applied++
					named = append(named, g.AppID)
					changes = append(changes, map[string]any{"appid": g.AppID, "oldName": item.Display, "newName": g.NameCn})
				}
			}
			if len(named) > 0 {
				if _, e := derived.UpdatePriceDerived(ctx, conn, named, derived.Options{Now: timeutil.Now(), History: false}); e != nil {
					return e
				}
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
			p.Log("分享分组已导入，首次价格更新将由后续自动更新接续 │ 分组=%s，原因=%v", groupName, e)
		}
	}
	p.Log("关注分组已导入 │ 分组=%s，游戏=%d，新增=%d，恢复=%d，已有=%d，中文名更新=%d", groupName, len(ids), added, restored, existed, applied)
	return map[string]any{
		"groupId": groupID, "groupName": groupName, "gameCount": len(ids),
		"added": added, "restored": restored, "existed": existed,
		"namesApplied": applied, "nameChanges": changes, "crawlTriggered": triggered,
	}, nil
}
