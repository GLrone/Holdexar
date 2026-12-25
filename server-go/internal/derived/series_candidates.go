package derived

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"holdexar/server-go/internal/serieskey"
)

const jsonValuesSQL = "SELECT value FROM json_each(?)"

const seriesRowsSQL = "SELECT rowid, CASE WHEN type='GAME' THEN 0 WHEN type IS NULL THEN 1 ELSE 2 END," +
	" appid, name, name_en, series_id FROM games WHERE "

func seriesAppIDsJSON[V any](ids map[int64]V) string {
	values := make([]any, 0, len(ids))
	for id := range ids {
		values = append(values, id)
	}
	return pyJSONSorted(values)
}

func seriesOverrideIDs(overrides map[string][]int64) map[int64]bool {
	ids := map[int64]bool{}
	for _, members := range overrides {
		for _, id := range members {
			ids[id] = true
		}
	}
	return ids
}

func loadAllSeriesRows(ctx context.Context, conn *sql.Conn, overrideIDs map[int64]bool) ([]SeriesRow, error) {
	rows, err := querySeriesRows(ctx, conn, clusterableCond)
	if err != nil || len(overrideIDs) == 0 {
		return rows, err
	}
	extra, err := querySeriesRows(ctx, conn, "NOT "+clusterableCond+" AND appid IN ("+jsonValuesSQL+") ORDER BY appid",
		seriesAppIDsJSON(overrideIDs))
	return append(rows, extra...), err
}

func loadAffectedSeriesRows(ctx context.Context, conn *sql.Conn, changed map[int64]string,
	overrides map[string][]int64, overrideIDs map[int64]bool,
) ([]SeriesRow, error) {
	if len(changed) == 0 {
		return nil, nil
	}
	seedIDs := map[int64]bool{}
	groupIDs := map[string]bool{}
	for id, sid := range changed {
		seedIDs[id] = true
		if sid != "" {
			groupIDs[sid] = true
		}
	}
	linkedOverrides := map[int64]bool{}
	for _, ids := range overrides {
		if slices.ContainsFunc(ids, func(id int64) bool { _, ok := changed[id]; return ok }) {
			for _, id := range ids {
				seedIDs[id] = true
				linkedOverrides[id] = true
			}
		}
	}
	seeds, err := querySeriesRows(ctx, conn, "appid IN ("+jsonValuesSQL+")", seriesAppIDsJSON(seedIDs))
	if err != nil {
		return nil, err
	}
	eligible := func(row SeriesRow) bool {
		return row.typeRank < 2 || overrideIDs[row.AppID]
	}
	affected := map[int64]SeriesRow{}
	buckets := map[seriesBucket][]SeriesRow{}
	for _, row := range seeds {
		if !eligible(row) {
			continue
		}
		affected[row.AppID] = row
		if sid := derefStrOr(row.SeriesID, ""); linkedOverrides[row.AppID] && sid != "" {
			groupIDs[sid] = true
		}
		if _, ok := changed[row.AppID]; ok {
			member := newSeriesMember(row.AppID, derefStrOr(row.Name, ""), row.NameEn)
			for kind, key := range member.bucketKeys() {
				if key != "" {
					bucket := seriesBucket{kind, key}
					buckets[bucket] = append(buckets[bucket], row)
				}
			}
		}
	}
	if len(buckets) > 0 {
		cond, args := seriesBucketCondition(buckets)
		neighbors, err := querySeriesRows(ctx, conn, cond, args...)
		if err != nil {
			return nil, err
		}
		for _, row := range neighbors {
			if !eligible(row) {
				continue
			}
			member := newSeriesMember(row.AppID, derefStrOr(row.Name, ""), row.NameEn)
			if matchesSeriesSeed(member, buckets) {
				affected[row.AppID] = row
				if sid := derefStrOr(row.SeriesID, ""); sid != "" {
					groupIDs[sid] = true
				}
			}
		}
	}
	if len(groupIDs) > 0 {
		groupMembers := make([]string, 0, len(groupIDs))
		for sid := range groupIDs {
			groupMembers = append(groupMembers, sid)
		}
		rows, err := querySeriesRows(ctx, conn, "series_id IN ("+jsonValuesSQL+")", pyJSONSorted(groupMembers))
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if eligible(row) {
				affected[row.AppID] = row
			}
		}
	}
	return orderedAffectedRows(ctx, conn, affected)
}

func matchesSeriesSeed(member seriesMember, buckets map[seriesBucket][]SeriesRow) bool {
	for kind, key := range member.bucketKeys() {
		for _, seed := range buckets[seriesBucket{kind, key}] {
			if isSameSeries(derefStrOr(seed.Name, ""), seed.NameEn, member.name, member.nameE) {
				return true
			}
		}
	}
	return false
}

func seriesBucketCondition(buckets map[seriesBucket][]SeriesRow) (string, []any) {
	var keys [serieskey.BucketCount][]string
	for bucket := range buckets {
		keys[bucket.kind] = append(keys[bucket.kind], bucket.key)
	}
	var queries []string
	var args []any
	for kind, group := range keys {
		if len(group) > 0 {
			queries = append(queries, fmt.Sprintf("SELECT appid FROM games WHERE series_bucket_v1(name,name_en,%d) IN (%s)", kind, jsonValuesSQL))
			args = append(args, pyJSONSorted(group))
		}
	}
	return "appid IN (" + strings.Join(queries, " UNION ALL ") + ")", args
}

func orderedAffectedRows(ctx context.Context, conn *sql.Conn, affected map[int64]SeriesRow) ([]SeriesRow, error) {
	rows := make([]SeriesRow, 0, len(affected))
	var hasGame, hasUntyped bool
	for _, row := range affected {
		hasGame = hasGame || row.typeRank == 0
		hasUntyped = hasUntyped || row.typeRank == 1
		rows = append(rows, row)
	}
	byType := false
	if hasGame && hasUntyped {
		// The full refresh breaks name ties in scan order.
		plan, err := conn.QueryContext(ctx, "EXPLAIN QUERY PLAN "+seriesRowsSQL+clusterableCond)
		if err != nil {
			return nil, err
		}
		defer plan.Close()
		for plan.Next() {
			var id, parent, unused int
			var detail string
			if err := plan.Scan(&id, &parent, &unused, &detail); err != nil {
				return nil, err
			}
			byType = byType || detail == "MULTI-INDEX OR"
		}
		if err := plan.Err(); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(rows, func(a, b SeriesRow) int {
		if byType || a.typeRank == 2 || b.typeRank == 2 {
			if order := cmp.Compare(a.typeRank, b.typeRank); order != 0 {
				return order
			}
			if a.typeRank == 2 {
				return cmp.Compare(a.AppID, b.AppID)
			}
		}
		return cmp.Compare(a.rowID, b.rowID)
	})
	return rows, nil
}

func querySeriesRows(ctx context.Context, conn *sql.Conn, cond string, args ...any) ([]SeriesRow, error) {
	rows, err := conn.QueryContext(ctx, seriesRowsSQL+cond, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SeriesRow
	for rows.Next() {
		var r SeriesRow
		var name, nameEn, sid sql.NullString
		if err := rows.Scan(&r.rowID, &r.typeRank, &r.AppID, &name, &nameEn, &sid); err != nil {
			return nil, err
		}
		r.Name = nullStrPtr(name)
		r.NameEn = nullStrPtr(nameEn)
		r.SeriesID = nullStrPtr(sid)
		out = append(out, r)
	}
	return out, rows.Err()
}
