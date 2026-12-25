package priceevents

import (
	"testing"
	"time"
)

func TestRecoveryAfterSnapshotWriteFailure(t *testing.T) {
	for _, tc := range []struct {
		table string
		id    int64
	}{{"price_cycles", 1}, {"crawl_jobs", -1}} {
		t.Run(tc.table, func(t *testing.T) {
			f := fresh(t)
			if tc.id > 0 {
				f.cycle(1)
				f.exec(`UPDATE price_cycles SET event_retry_json='{}',notification_scan_json=NULL`)
			} else {
				f.exec(`INSERT INTO crawl_jobs(id,kind,status,started_at,finished_at,stats_json,event_retry_json)
 VALUES(1,'repair','done',?,?,'{"targets":{"tasks":[{"region":"CN","appids":[620]}]}}','{}')`, stamp(testStart), stamp(testEnd))
			}
			f.history(620, 499, 1999, 1, "CNY", "steam", testStart.Add(-2*time.Hour))
			f.history(620, 1999, 1999, 1, "CNY", "steam", testStart.Add(-time.Hour))
			at := testStart.Add(time.Minute)
			f.history(620, 999, 1999, 1, "CNY", "steam", at)
			f.current(620, "ok", 999, 1, "CNY", at)
			f.exec(`CREATE TRIGGER reject_snapshot BEFORE UPDATE OF event_retry_json ON ` + tc.table + `
 WHEN NEW.event_retry_json!='{}' BEGIN SELECT RAISE(ABORT,'snapshot failure'); END`)
			if _, err := f.detector.Detect(t.Context(), tc.id); err == nil {
				t.Fatal("snapshot failure ignored")
			}
			var n int
			if err := f.db.QueryRow(`SELECT COUNT(*) FROM ` + tc.table + ` WHERE event_retry_json='{}' AND notification_scan_json IS NULL`).Scan(&n); err != nil || n != 1 {
				t.Fatalf("pending without snapshot=%d err=%v", n, err)
			}
			f.exec("DROP TRIGGER reject_snapshot")
			f.current(620, "ok", 999, 1, "CNY", testEnd.Add(time.Hour))
			f.detector = New(f.db, f.detector.gate)
			got := f.detect(tc.id)
			if len(got) != 1 || got[0].Type != PriceDrop || got[0].OccurredAt != iso(stamp(at)) || len(f.detect(tc.id)) != 0 {
				t.Fatalf("recovered changes=%+v", got)
			}
			if err := f.db.QueryRow(`SELECT COUNT(*) FROM `+tc.table+` WHERE event_retry_json IS NULL
 AND json_extract(notification_scan_json,'$.state')='pending'
 AND (SELECT COUNT(*) FROM price_events WHERE cycle_id=? AND json_extract(previous_json,'$.price')=1999 AND json_extract(current_json,'$.price')=999)=1`, tc.id).Scan(&n); err != nil || n != 1 {
				t.Fatalf("restored drop and scan=%d err=%v", n, err)
			}
		})
	}
}

func TestRecoveryLateRegionStateDoesNotReverseNewerObservation(t *testing.T) {
	for _, current := range []string{"ok", "locked"} {
		t.Run(current, func(t *testing.T) {
			f := fresh(t)
			f.cycle(1)
			locked, unlocked := testStart.Add(-2*time.Hour), testStart.Add(-time.Hour)
			if current == "locked" {
				locked, unlocked = unlocked, locked
				f.current(620, current, nil, 0, "", testStart.Add(time.Minute))
			} else {
				f.current(620, current, 999, 1, "CNY", testStart.Add(time.Minute))
			}
			f.exec(`INSERT INTO price_events(cycle_id,appid,region_code,event_type,current_json,occurred_at)
 SELECT * FROM (SELECT 2,620,'CN','REGION_LOCKED','{"status":"locked"}',? UNION ALL
 SELECT 3,620,'CN','REGION_UNLOCKED','{"status":"ok"}',?) ORDER BY 6 DESC`, stamp(locked), stamp(unlocked))
			if got := f.detect(1); len(got) != 0 {
				t.Fatalf("duplicate transition=%v", kinds(got))
			}
		})
	}
}

func TestRecoveryPendingLockFollowedByUnlock(t *testing.T) {
	f := fresh(t)
	f.cycle(1)
	f.exec(`UPDATE price_cycles SET event_retry_json='{}',notification_scan_json=NULL;
 CREATE TRIGGER reject_lock BEFORE INSERT ON price_events WHEN NEW.cycle_id=1 BEGIN SELECT RAISE(ABORT,'lock pending'); END`)
	f.history(620, 999, 1999, 1, "CNY", "steam", testStart.Add(-time.Hour))
	f.current(620, "locked", nil, 0, "", testStart.Add(time.Minute))
	if _, err := f.detector.Detect(t.Context(), 1); err == nil {
		t.Fatal("lock write failure ignored")
	}
	f.cycle(2)
	f.exec(`UPDATE price_cycles SET started_at=?,finished_at=?,event_retry_json='{}',notification_scan_json=NULL WHERE id=2`, stamp(testEnd), stamp(testEnd.Add(time.Hour)))
	f.current(620, "ok", 999, 1, "CNY", testEnd.Add(time.Minute))
	f.detect(2)
	f.exec("DROP TRIGGER reject_lock")
	f.detect(1)
	var transitions string
	if err := f.db.QueryRow(`SELECT coalesce(group_concat(event_type ORDER BY occurred_at,id),'') FROM price_events`).Scan(&transitions); err != nil || transitions != RegionLocked+","+RegionUnlocked {
		t.Fatalf("transitions=%q err=%v", transitions, err)
	}
}
