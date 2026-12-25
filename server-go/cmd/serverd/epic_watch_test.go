package main

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"holdexar/server-go/internal/contentsched"
	"holdexar/server-go/internal/epicfree"
)

func TestEpicWatchSharesDailyJobSwitchAndBody(t *testing.T) {
	calls := 0
	daily := &contentsched.Automation{Job: "epic_free", DB: &sql.DB{}, Run: func(context.Context) (map[string]any, error) {
		calls++
		return map[string]any{"ok": true}, nil
	}}
	watch := epicWatchAutomation(daily)
	if watch.Job != epicfree.WatchJob || watch.Interval != 30*time.Minute || watch.FirstAfter != time.Minute {
		t.Fatalf("巡检节拍不符：%+v", watch)
	}
	// 数据获取页的 Epic 开关按每日任务的任务名读取，巡检必须挂同一个来源才会一并跳过。
	if watch.Source != daily.Job || watch.DB != daily.DB {
		t.Fatalf("巡检须沿用每日任务的开关来源：source=%q db=%p", watch.Source, watch.DB)
	}
	if _, err := watch.Run(t.Context()); err != nil || calls != 1 {
		t.Fatalf("巡检须走每日任务的执行体：calls=%d err=%v", calls, err)
	}
}
