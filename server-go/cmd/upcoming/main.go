package main

import (
	"context"
	"flag"
	"fmt"
	"holdexar/server-go/internal/boards"
	"holdexar/server-go/internal/discovery"
	"holdexar/server-go/internal/monitoring"
	"holdexar/server-go/internal/store"
	"os"
	"os/signal"
)

func run() error {
	path := flag.String("db", "", "游戏数据库")
	apply := flag.Bool("apply", false, "应用可恢复的目录清理")
	limit := flag.Int("limit", -1, "检查数量")
	flag.Parse()
	if _, e := os.Stat(*path); e != nil {
		return e
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	db, e := store.OpenReadOnly(*path)
	if e != nil {
		return e
	}
	defer db.Close()
	var gate *store.WriteGate
	if *apply {
		writer, e := store.OpenWrite(*path)
		if e != nil {
			return e
		}
		defer writer.Close()
		gate = store.NewWriteGate(writer, *path)
		defer gate.Close()
	}
	s := discovery.New(db, gate, discovery.Options{Boards: boards.New(boards.Options{}), Monitor: monitoring.New(db, gate), Log: func(f string, a ...any) { fmt.Printf(f+"\n", a...) }})
	result, e := s.FilterUpcoming(ctx, true, *apply, *limit)
	if e != nil {
		return e
	}
	fmt.Printf("应用清理=%t，检查 %d，低于门槛 %d，恢复 %d，资料不足保留原状 %d\n", *apply, result.Checked, result.Low, result.Restored, result.Unknown)
	if result.Unknown > 0 {
		return fmt.Errorf("部分数据不可用，可重新运行")
	}
	return nil
}
func main() {
	if e := run(); e != nil {
		fmt.Println(e)
		os.Exit(1)
	}
}
