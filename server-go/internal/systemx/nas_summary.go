package systemx

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"holdexar/server-go/internal/timeutil"
)

func nasSummarySnapshot(ctx context.Context, db *sql.DB, deps DiagnosticsDeps) map[string]any {
	diag := diagnosticsSnapshot(ctx, db, deps)
	signals, _ := diag["signals"].([]map[string]any)
	if signals == nil {
		signals = []map[string]any{}
	}

	dataDir := deps.DataDir
	dbOK, dbErr := probeDB(db)
	dbPath := resolveMainDBPath(ctx, db)
	var dbBytes, walBytes int64
	if dbPath != "" && dbPath != ":memory:" {
		dbBytes = fileSizeOrZero(dbPath)
		walBytes = fileSizeOrZero(dbPath + "-wal")
		if dataDir == "" {
			dataDir = filepath.Dir(dbPath)
		}
	}
	if dataDir == "" {
		dataDir = resolveDataDir()
	}

	var backupBytes int64
	var backupCount int
	if dataDir != "" {
		backupDir := filepath.Join(dataDir, "backups")
		if entries, err := os.ReadDir(backupDir); err == nil {
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".gz") {
					continue
				}
				if info, err := e.Info(); err == nil {
					backupBytes += info.Size()
					backupCount++
				}
			}
		}
	}
	freeBytes, totalBytes, diskOK := diskSpaceForDir(dataDir)
	storageMap := map[string]any{
		"dataDir":     dataDir,
		"backupBytes": backupBytes,
		"backupCount": backupCount,
	}
	if diskOK {
		storageMap["freeBytes"] = freeBytes
		storageMap["totalBytes"] = totalBytes
	}

	crawlerMap := map[string]any{
		"running":    false,
		"activePlan": nil,
		"busy":       false,
		"throttled":  false,
		"lastCycle":  nil,
	}
	if deps.CrawlActive != nil {
		if active := deps.CrawlActive(ctx); active != nil {
			crawlerMap["running"] = active["activeJobId"] != nil
			crawlerMap["activeJobId"] = active["activeJobId"]
			crawlerMap["activeCycleId"] = active["activeCycleId"]
			crawlerMap["activePlan"] = active["activeJobPlan"]
			crawlerMap["busy"] = active["busy"]
			crawlerMap["throttled"] = active["throttled"]
		}
	}
	if cycles, ok := diag["cycles"].(map[string]any); ok && cycles != nil {
		if last := cycles["last"]; last != nil {
			crawlerMap["lastCycle"] = last
		}
	}

	notifMap := queryNotificationSummary(ctx, db)
	activities := queryRecentActivities(ctx, db)

	status := "healthy"
	if !dbOK {
		status = "error"
	} else {
		for _, sig := range signals {
			sev, _ := sig["severity"].(string)
			if sev == "error" {
				status = "error"
				break
			}
			if sev == "warning" {
				status = "warning"
			}
		}
	}

	return map[string]any{
		"status":      status,
		"generatedAt": timeutil.Now().Format("2006-01-02T15:04:05"),
		"database": map[string]any{
			"ok":        dbOK,
			"error":     emptyStringNil(dbErr),
			"sizeBytes": dbBytes,
			"walBytes":  walBytes,
		},
		"storage":          storageMap,
		"crawler":          crawlerMap,
		"notifications":    notifMap,
		"recentActivities": activities,
		"signals":          signals,
	}
}

func resolveMainDBPath(ctx context.Context, db *sql.DB) string {
	if db == nil {
		return ""
	}
	rows, err := db.QueryContext(ctx, "PRAGMA database_list")
	if err != nil {
		return ""
	}
	defer rows.Close()
	for rows.Next() {
		var seq int
		var name, file string
		if err := rows.Scan(&seq, &name, &file); err == nil && name == "main" {
			return file
		}
	}
	return ""
}

func fileSizeOrZero(p string) int64 {
	info, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return info.Size()
}

func queryNotificationSummary(ctx context.Context, db *sql.DB) map[string]any {
	out := map[string]any{
		"enabled":    false,
		"configured": false,
		"lastStatus": nil,
		"lastAt":     nil,
	}
	if db == nil {
		return out
	}
	var raw sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key='notifications.prefs'`).Scan(&raw); err == nil && raw.Valid {
		var prefs map[string]any
		if json.Unmarshal([]byte(raw.String), &prefs) == nil {
			if en, ok := prefs["enabled"].(bool); ok {
				out["enabled"] = en
			}
		}
	}
	var smtpRaw sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key='alerts.smtp'`).Scan(&smtpRaw); err == nil && smtpRaw.Valid {
		var smtp map[string]any
		if json.Unmarshal([]byte(smtpRaw.String), &smtp) == nil {
			host, _ := smtp["host"].(string)
			user, _ := smtp["username"].(string)
			to, _ := smtp["to"].(string)
			if strings.TrimSpace(host) != "" && strings.TrimSpace(user) != "" && strings.TrimSpace(to) != "" {
				out["configured"] = true
			}
		}
	}
	var st, at sql.NullString
	if err := db.QueryRowContext(ctx,
		`SELECT status, CAST(COALESCE(delivered_at, updated_at) AS TEXT) FROM notification_candidates
		 WHERE status IN ('delivered','failed','unknown') ORDER BY updated_at DESC LIMIT 1`).Scan(&st, &at); err == nil {
		if st.Valid {
			out["lastStatus"] = st.String
		}
		if at.Valid && at.String != "" {
			out["lastAt"] = timeutil.FormatISO(at.String)
		}
	}
	return out
}

func queryRecentActivities(ctx context.Context, db *sql.DB) []map[string]any {
	if db == nil {
		return []map[string]any{}
	}
	out := []map[string]any{}
	rows, err := db.QueryContext(ctx,
		`SELECT id, kind, status, CAST(COALESCE(finished_at, started_at) AS TEXT), COALESCE(error,'')
		 FROM crawl_jobs ORDER BY id DESC LIMIT 6`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var id int64
			var kind, status, errMsg string
			var at sql.NullString
			if err := rows.Scan(&id, &kind, &status, &at, &errMsg); err != nil {
				continue
			}
			var atISO any
			if at.Valid && at.String != "" {
				atISO = timeutil.FormatISO(at.String)
			}
			out = append(out, map[string]any{
				"id":        id,
				"type":      "crawl_job",
				"kind":      kind,
				"status":    status,
				"at":        atISO,
				"error":     emptyStringNil(errMsg),
				"retryable": status == "failed" || status == "interrupted",
			})
		}
	}
	return out
}

func emptyStringNil(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}
