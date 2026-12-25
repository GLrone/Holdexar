package rates

import (
	"context"
	"database/sql"
	"maps"
	"math"
	"slices"
	"time"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/store"
)

const (
	recomputeAppChunkSize    = 1000
	recomputeBundleChunkSize = 4000
)

func RecomputeCNYPrices(ctx context.Context, conn *sql.Conn) error {
	_, err := recomputeCNY(ctx, conn, nil)
	return err
}

func recomputeCNY(ctx context.Context, conn *sql.Conn, changedGames map[int64]struct{}) (map[string]int64, error) {
	counts := map[string]int64{}
	for key, table := range map[string]string{"games": "game_current_prices", "bundles": "bundle_region_prices"} {
		query := "UPDATE " + table + " AS p SET cny_fen=price_cny_fen(p.price,r.rate_to_cny)" +
			" FROM fx_rates AS r WHERE r.currency_code=UPPER(p.currency) AND p.price>0" +
			" AND p.cny_fen IS NOT price_cny_fen(p.price,r.rate_to_cny)"
		if key == "games" && changedGames != nil {
			rows, err := conn.QueryContext(ctx, query+" RETURNING appid")
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var appid int64
				if err := rows.Scan(&appid); err != nil {
					rows.Close()
					return nil, err
				}
				changedGames[appid] = struct{}{}
				counts[key]++
			}
			if err := rows.Err(); err != nil {
				return nil, err
			}
			continue
		}
		result, err := conn.ExecContext(ctx, query)
		if err != nil {
			return nil, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return nil, err
		}
		counts[key] = count
	}
	return counts, nil
}

// 按主键分段重算折合价与派生字段，避免单笔大事务长时占用写闸。
func (s *Service) recomputeCNYChunked(ctx context.Context, ratesJSON string, now time.Time) (map[string]int64, error) {
	counts := map[string]int64{}
	afterApp := int64(math.MinInt64)
	for {
		var first, last int64
		var batchCount int
		err := s.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
			rows, err := conn.QueryContext(ctx,
				"SELECT appid FROM game_current_prices WHERE appid>? GROUP BY appid ORDER BY appid LIMIT ?",
				afterApp, recomputeAppChunkSize)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return err
				}
				if batchCount == 0 {
					first = id
				}
				last = id
				batchCount++
			}
			err = rows.Err()
			rows.Close()
			if err != nil || batchCount == 0 {
				return err
			}
			changed := map[int64]struct{}{}
			urows, err := conn.QueryContext(ctx,
				`WITH rates(code, rate) AS (
					SELECT json_extract(value,'$.code'), json_extract(value,'$.rate') FROM json_each(?)
				)
				UPDATE game_current_prices AS p SET cny_fen=price_cny_fen(p.price,r.rate)
				FROM rates AS r
				WHERE p.appid BETWEEN ? AND ? AND r.code=UPPER(p.currency) AND p.price>0
				  AND p.cny_fen IS NOT price_cny_fen(p.price,r.rate)
				RETURNING appid`,
				ratesJSON, first, last)
			if err != nil {
				return err
			}
			for urows.Next() {
				var appid int64
				if err := urows.Scan(&appid); err != nil {
					urows.Close()
					return err
				}
				changed[appid] = struct{}{}
				counts["games"]++
			}
			err = urows.Err()
			urows.Close()
			if err != nil {
				return err
			}
			if len(changed) > 0 {
				_, err = derived.UpdatePriceDerived(ctx, conn, slices.Sorted(maps.Keys(changed)), derived.Options{Now: now})
			}
			return err
		})
		if err != nil {
			return nil, err
		}
		if batchCount < recomputeAppChunkSize {
			break
		}
		afterApp = last
	}

	afterBundle := int64(math.MinInt64)
	for {
		var first, last int64
		var batchCount int
		err := s.Gate.WithWrite(ctx, store.PriorityBackground, func(conn *sql.Conn) error {
			rows, err := conn.QueryContext(ctx,
				"SELECT id FROM bundle_region_prices WHERE id>? ORDER BY id LIMIT ?",
				afterBundle, recomputeBundleChunkSize)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return err
				}
				if batchCount == 0 {
					first = id
				}
				last = id
				batchCount++
			}
			err = rows.Err()
			rows.Close()
			if err != nil || batchCount == 0 {
				return err
			}
			res, err := conn.ExecContext(ctx,
				`WITH rates(code, rate) AS (
					SELECT json_extract(value,'$.code'), json_extract(value,'$.rate') FROM json_each(?)
				)
				UPDATE bundle_region_prices AS p SET cny_fen=price_cny_fen(p.price,r.rate)
				FROM rates AS r
				WHERE p.id BETWEEN ? AND ? AND r.code=UPPER(p.currency) AND p.price>0
				  AND p.cny_fen IS NOT price_cny_fen(p.price,r.rate)`,
				ratesJSON, first, last)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			counts["bundles"] += n
			return nil
		})
		if err != nil {
			return nil, err
		}
		if batchCount < recomputeBundleChunkSize {
			break
		}
		afterBundle = last
	}
	return counts, nil
}
