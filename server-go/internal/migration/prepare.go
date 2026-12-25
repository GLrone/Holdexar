package migration

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"holdexar/server-go/internal/store"
)

// PrepareDatabaseAuthorized 同 PrepareDatabase，传入非空 maintenanceToken 时放行 purpose=update 升级验收保护标记。
// 返回读池与写池两个句柄：业务查询用读池，写闸持写池。
func PrepareDatabaseAuthorized(ctx context.Context, path, maintenanceToken string) (*sql.DB, *sql.DB, error) {
	return prepareDatabase(ctx, path, maintenanceToken)
}

func PrepareDatabase(ctx context.Context, path string) (*sql.DB, *sql.DB, error) {
	return prepareDatabase(ctx, path, "")
}

func prepareDatabase(ctx context.Context, path, maintenanceToken string) (*sql.DB, *sql.DB, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	unlock, err := store.LockDatabaseForPreparation(ctx, abs)
	if err != nil {
		return nil, nil, fmt.Errorf("数据库准备未能取得写入保护: %w", err)
	}
	defer unlock()
	if err := store.CheckStartupMaintenance(abs, maintenanceToken); err != nil {
		return nil, nil, fmt.Errorf("已保留原库并停止启动: %w", err)
	}

	_, statErr := os.Stat(abs)
	if statErr != nil && !os.IsNotExist(statErr) {
		return nil, nil, statErr
	}

	// 单句柄读取版本并在必要时执行迁移；就绪后直接复用为写池句柄（仅增开读池）。
	db, err := store.OpenWrite(abs)
	if err != nil {
		return nil, nil, err
	}
	prepared := false
	defer func() {
		if !prepared {
			db.Close()
		}
	}()

	version := 0
	if statErr == nil {
		if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return nil, nil, err
		}
	}
	if version > store.CurrentSchemaVersion {
		return nil, nil, fmt.Errorf("数据库结构版本 v%d 高于当前程序支持的数据库版本 v%d，拒绝启动", version, store.CurrentSchemaVersion)
	}

	if version == 0 {
		var objects int
		if err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'").Scan(&objects); err == nil {
			if objects == 0 {
				err = store.InitializeFreshDatabase(ctx, db)
			} else {
				var recognized int
				err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('games','app_settings')").Scan(&recognized)
				if err == nil && recognized != 2 {
					err = fmt.Errorf("未登记版本的数据库结构无法确认，已保留原库并拒绝启动")
				}
				if err == nil {
					err = snapshotBeforeMigration(ctx, db, abs)
				}
				if err == nil {
					err = upgradeAndLog(ctx, db, version)
				}
			}
		}
	} else if version == store.CurrentSchemaVersion {
		ready, rerr := warmDatabaseReady(ctx, db)
		if rerr != nil {
			err = rerr
		} else if !ready {
			err = upgradeAndLog(ctx, db, version)
		}
	} else {
		err = snapshotBeforeMigration(ctx, db, abs)
		if err == nil {
			err = upgradeAndLog(ctx, db, version)
		}
	}

	if err != nil {
		return nil, nil, err
	}
	// 恢复后的库已通过迁移与完整性校验：解除恢复保护
	if err := store.ClearRestoreMarker(abs); err != nil {
		return nil, nil, fmt.Errorf("恢复保护记录未能解除，已停止启动: %w", err)
	}
	readDB, err := store.Open(abs)
	if err != nil {
		return nil, nil, err
	}
	prepared = true
	return readDB, db, nil
}

func upgradeAndLog(ctx context.Context, db *sql.DB, version int) error {
	started := time.Now()
	err := upgradeDatabase(ctx, db, version)
	if err == nil {
		slog.Info("数据库结构升级完成", "起始版本", version, "目标版本", store.CurrentSchemaVersion, "耗时", time.Since(started).Round(time.Millisecond).String())
	}
	return err
}

func snapshotBeforeMigration(ctx context.Context, db *sql.DB, path string) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".holdexar-migration-*.db")
	if err != nil {
		return fmt.Errorf("迁移前快照未完成，已阻止数据库结构变更: %w", err)
	}
	staging := file.Name()
	file.Close()
	defer os.Remove(staging)
	tSnap := time.Now()
	if err := store.Snapshot(ctx, db, staging); err != nil {
		return fmt.Errorf("迁移前快照未完成，已阻止数据库结构变更: %w", err)
	}
	slog.Info("迁移前快照写入完成", "耗时", time.Since(tSnap).Round(time.Millisecond).String())
	tCheck := time.Now()
	if result, err := store.QuickCheck(staging); err != nil || result != "ok" {
		return fmt.Errorf("迁移前快照校验失败，已阻止数据库结构变更: %q, %v", result, err)
	}
	slog.Info("迁移前快照快检完成", "耗时", time.Since(tCheck).Round(time.Millisecond).String())
	tSync := time.Now()
	file, err = os.OpenFile(staging, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	err = file.Sync()
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(staging, path+".pre-migration.bak"); err != nil {
		return fmt.Errorf("迁移前快照未完成，已阻止数据库结构变更: %w", err)
	}
	slog.Info("迁移前快照落盘完成", "耗时", time.Since(tSync).Round(time.Millisecond).String())
	return nil
}
