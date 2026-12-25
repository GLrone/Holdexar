package derived

import (
	"context"
	"database/sql"
	"fmt"
)

// RefreshBundleSortCache 捆绑包排序缓存刷新回调（nil = 空操作），须在调用方事务连接与写闸内执行。
var RefreshBundleSortCache func(ctx context.Context, conn *sql.Conn, bundleIDs []int64) error

func UpdateMemberBundles(ctx context.Context, conn *sql.Conn, appids []int64) error {
	if len(appids) == 0 || RefreshBundleSortCache == nil {
		return nil
	}
	want := make(map[int64]bool, len(appids))
	for _, id := range appids {
		want[id] = true
	}
	rows, err := conn.QueryContext(ctx,
		"SELECT DISTINCT bundle_id, app_ids FROM bundle_region_prices WHERE app_ids IS NOT NULL AND app_ids != '[]'")
	if err != nil {
		return fmt.Errorf("捆绑包关联查询失败: %w", err)
	}
	defer rows.Close()
	seen := map[int64]bool{}
	var ids []int64
	for rows.Next() {
		var id int64
		var raw sql.NullString
		if err := rows.Scan(&id, &raw); err != nil {
			return fmt.Errorf("捆绑包关联行读取失败: %w", err)
		}
		if !seen[id] && raw.Valid && jsonArrayMatchesAny(raw.String, want) {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("捆绑包关联遍历失败: %w", err)
	}
	if len(ids) == 0 {
		return nil
	}
	return RefreshBundleSortCache(ctx, conn, ids)
}

func jsonArrayMatchesAny(raw string, want map[int64]bool) bool {
	var cur int64
	inNum := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c >= '0' && c <= '9' {
			cur = cur*10 + int64(c-'0')
			inNum = true
			continue
		}
		if inNum {
			if want[cur] {
				return true
			}
			cur = 0
			inNum = false
		}
	}
	return inNum && want[cur]
}

func ReviewReleaseChanged(cur, old CatalogRow) bool {
	return !intPtrEqual(cur.PositiveRate, old.PositiveRate) ||
		!intPtrEqual(cur.ReviewCount, old.ReviewCount) ||
		!strEqual(cur.ReleaseDate, old.ReleaseDate)
}

func intPtrEqual(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
