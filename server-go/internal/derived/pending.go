package derived

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
)

// PriceObservations 只保留本页已有的游戏、地区和可结算时间。
type PriceObservations map[int64]map[string]string

func (p PriceObservations) Record(id int64, region, status string, updated, success *string) {
	if p[id] == nil {
		p[id] = map[string]string{}
	}
	at := ""
	switch status {
	case "ok", "locked", "missing", "blocked":
		if updated != nil {
			at = *updated
		}
		if success != nil {
			at = max(at, *success)
		}
	}
	p[id][region] = at
}

func (p PriceObservations) Pending(ctx context.Context, db *sql.DB, cutoff string) (map[string]bool, error) {
	if len(p) == 0 {
		return nil, nil
	}
	latest := map[string]string{}
	err := VisitPriceTargets(ctx, db, cutoff, func(ids []int64, regions []string, th string) {
		for _, id := range ids {
			prices := p[id]
			if prices == nil {
				continue
			}
			for _, region := range regions {
				cc := strings.ToUpper(region)
				if at, ok := prices[cc]; ok && at < th {
					key := strconv.FormatInt(id, 10) + ":" + cc
					latest[key] = max(latest[key], th)
				}
			}
		}
	})
	if err != nil || len(latest) == 0 {
		return nil, err
	}
	minT := cutoff
	for _, th := range latest {
		minT = min(minT, th)
	}
	err = VisitPriceSkips(ctx, db, minT, func(th string, units []string) bool {
		for _, key := range units {
			if target, ok := latest[key]; ok && target <= th {
				delete(latest, key)
			}
		}
		return len(latest) > 0
	})
	if err != nil {
		return nil, err
	}
	pending := make(map[string]bool, len(latest))
	for key := range latest {
		pending[key] = true
	}
	return pending, nil
}

// 按批读取任务目标，供列表、价格状态和补抓计划共用。
func VisitPriceTargets(ctx context.Context, db *sql.DB, cutoff string, visit func([]int64, []string, string)) error {
	rows, err := db.QueryContext(ctx, `SELECT stats_json FROM crawl_jobs j
 WHERE status IN ('failed','interrupted')
 AND NOT EXISTS(SELECT 1 FROM price_cycles c WHERE c.id=j.cycle_id AND c.status='cancelled')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		var job struct {
			Start   string      `json:"targetStartedAt"`
			Targets targetsJSON `json:"targets"`
		}
		if json.Unmarshal(raw, &job) != nil {
			continue
		}
		th := strings.ReplaceAll(job.Start, "T", " ")
		if th == "" || th >= cutoff {
			continue
		}
		tgt := job.Targets
		if len(tgt.Regions) > 0 {
			if ids, err := parseTargetAppIDs(tgt.AppIDs); err == nil && len(ids) > 0 {
				visit(ids, tgt.Regions, th)
			}
		}
		for _, task := range tgt.Tasks {
			if ids, err := parseTargetAppIDs(task.AppIDs); err == nil && len(ids) > 0 && task.Region != "" {
				visit(ids, []string{task.Region}, th)
			}
		}
	}
	return rows.Err()
}

// 跳过记录按任务解析，全部结算后回调返回 false。
func VisitPriceSkips(ctx context.Context, db *sql.DB, minT string, visit func(string, []string) bool) error {
	rows, err := db.QueryContext(ctx, `SELECT replace(json_extract(stats_json,'$.targetStartedAt'),'T',' '),json_extract(stats_json,'$.skipUnits')
 FROM crawl_jobs WHERE stats_json LIKE '%"skipUnits"%' AND json_valid(stats_json)
 AND replace(json_extract(stats_json,'$.targetStartedAt'),'T',' ')>=?`, minT)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var th string
		var raw []byte
		if err := rows.Scan(&th, &raw); err != nil {
			return err
		}
		var units []string
		if json.Unmarshal(raw, &units) == nil && !visit(th, units) {
			break
		}
	}
	return rows.Err()
}

type targetTaskJSON struct {
	Region string          `json:"region"`
	AppIDs json.RawMessage `json:"appids"`
}

type targetsJSON struct {
	AppIDs  json.RawMessage  `json:"appids"`
	Regions []string         `json:"regions"`
	Tasks   []targetTaskJSON `json:"tasks"`
}

func parseTargetAppIDs(raw json.RawMessage) ([]int64, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var ids []int64
	if err := json.Unmarshal(raw, &ids); err == nil {
		return ids, nil
	}
	var mixed []any
	if err := json.Unmarshal(raw, &mixed); err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(mixed))
	for _, v := range mixed {
		switch x := v.(type) {
		case float64:
			out = append(out, int64(x))
		case string:
			if n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64); err == nil {
				out = append(out, n)
			}
		}
	}
	return out, nil
}
