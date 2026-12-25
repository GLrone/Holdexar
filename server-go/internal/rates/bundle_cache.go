package rates

import (
	"context"
	"database/sql"
	"math"

	"holdexar/server-go/internal/bundles"
	"holdexar/server-go/internal/store"
)

const bundleCachePendingKey = "rates.bundle_sort_pending"
const bundleCacheBatchSize = 128

func (s *Service) refreshBundleCache(ctx context.Context) error {
	after := int64(math.MinInt64)
	for {
		ids := make([]int64, 0, bundleCacheBatchSize)
		err := s.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
			rows, err := conn.QueryContext(ctx, "SELECT bundle_id FROM bundles WHERE bundle_id>? ORDER BY bundle_id LIMIT ?", after, bundleCacheBatchSize)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return err
				}
				ids = append(ids, id)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			if len(ids) > 0 {
				if err := bundles.RefreshEnabledSortCache(ctx, conn, ids); err != nil {
					return err
				}
			}
			if len(ids) < bundleCacheBatchSize {
				_, err = conn.ExecContext(ctx, "DELETE FROM app_settings WHERE key=?", bundleCachePendingKey)
			}
			return err
		})
		if err != nil || len(ids) < bundleCacheBatchSize {
			return err
		}
		after = ids[len(ids)-1]
	}
}
