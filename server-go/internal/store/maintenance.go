package store

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var (
	ErrMaintenanceProtected = errors.New("数据库维护保护尚未解除")
	errCorruptMarker        = errors.New("数据库维护保护记录损坏")
)

type maintenanceMarker struct {
	PID            int    `json:"pid"`
	CreatedAt      string `json:"created_at"`
	Token          string `json:"token"`
	Purpose        string `json:"purpose"`
	DBPath         string `json:"dbPath"`
	Phase          string `json:"phase,omitempty"`
	RollbackPath   string `json:"rollbackPath,omitempty"`
	RollbackSHA256 string `json:"rollbackSha256,omitempty"`
}

const (
	RestorePhaseReplacing = "replacing"
	RestorePhaseRestored  = "restored"
)

func maintenancePath(dbPath string) string {
	return filepath.Join(filepath.Dir(dbPath), "backups", ".restore.lock")
}

type loadedMarker struct {
	info       os.FileInfo
	marker     maintenanceMarker
	hasPurpose bool
	purposeRaw string
}

func loadMaintenanceMarker(path string) (loadedMarker, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return loadedMarker{}, false, nil
	}
	if err != nil {
		return loadedMarker{}, true, err
	}
	if !info.Mode().IsRegular() {
		return loadedMarker{info: info}, true, ErrMaintenanceProtected
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return loadedMarker{info: info}, true, err
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return loadedMarker{info: info}, true, errCorruptMarker
	}
	var marker maintenanceMarker
	if json.Unmarshal(raw, &marker) != nil {
		return loadedMarker{info: info}, true, errCorruptMarker
	}
	loaded := loadedMarker{info: info, marker: marker}
	if rawPurpose, ok := fields["purpose"]; ok {
		loaded.hasPurpose = true
		loaded.purposeRaw = strings.TrimSpace(string(rawPurpose))
	}
	return loaded, true, nil
}

func CheckMaintenance(dbPath string) error {
	path := maintenancePath(dbPath)
	loaded, exists, err := loadMaintenanceMarker(path)
	if !exists {
		return nil
	}
	if err != nil {
		return ErrMaintenanceProtected
	}
	if loaded.marker.PID <= 0 ||
		(loaded.hasPurpose && (loaded.purposeRaw == "null" || loaded.marker.Purpose != "maintenance")) ||
		!processProvenDead(loaded.marker.PID) {
		return ErrMaintenanceProtected
	}
	return removeOwnedMarker(path, loaded.info)
}

// CheckStartupMaintenance 启动期一次性核验维护标记：restore 仅 restored 阶段放行（待迁移后清除），
// update 凭非空令牌放行，陈旧普通 maintenance 自动清理；其余状态或损坏记录一律拒绝启动。
func CheckStartupMaintenance(dbPath, maintenanceToken string) error {
	path := maintenancePath(dbPath)
	loaded, exists, err := loadMaintenanceMarker(path)
	if !exists {
		return nil
	}
	if err != nil {
		if errors.Is(err, errCorruptMarker) {
			return fmt.Errorf("数据库维护保护记录无法读取，已停止启动；请保留数据目录和保护记录")
		}
		return err
	}
	if loaded.hasPurpose {
		switch {
		case loaded.purposeRaw == "null":
			return ErrMaintenanceProtected
		case loaded.marker.Purpose == "restore":
			if loaded.marker.Phase == RestorePhaseRestored {
				return nil
			}
			return restoreIncompleteError(loaded.marker.RollbackPath)
		case loaded.marker.Purpose == "update":
			if maintenanceToken == "" {
				return ErrMaintenanceProtected
			}
			return nil
		case loaded.marker.Purpose != "maintenance":
			return ErrMaintenanceProtected
		}
	}
	if loaded.marker.PID <= 0 || !processProvenDead(loaded.marker.PID) {
		return ErrMaintenanceProtected
	}
	return removeOwnedMarker(path, loaded.info)
}

func removeOwnedMarker(path string, before os.FileInfo) error {
	after, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return ErrMaintenanceProtected
	}
	return os.Remove(path)
}

func BeginBackupMaintenance(dbPath string) (func() error, error) {
	return beginMaintenance(dbPath, "maintenance")
}

// BeginRestoreMaintenance 建立不参与陈旧 PID 清理的恢复保护标记。
func BeginRestoreMaintenance(dbPath string) (string, func() error, error) {
	token := rand.Text()
	end, err := beginMaintenanceWithToken(dbPath, "restore", token)
	return token, end, err
}

func beginMaintenance(dbPath, purpose string) (func() error, error) {
	end, err := beginMaintenanceWithToken(dbPath, purpose, rand.Text())
	return end, err
}

func beginMaintenanceWithToken(dbPath, purpose, token string) (func() error, error) {
	path := maintenancePath(dbPath)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	if err := CheckMaintenance(dbPath); err != nil {
		return nil, err
	}
	marker := maintenanceMarker{PID: os.Getpid(), Token: token, Purpose: purpose, DBPath: dbPath,
		CreatedAt: time.Now().Format(time.RFC3339Nano)}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil, ErrMaintenanceProtected
	}
	if err != nil {
		return nil, err
	}
	writeErr := json.NewEncoder(file).Encode(marker)
	syncErr := file.Sync()
	before, statErr := file.Stat()
	if err := errors.Join(writeErr, syncErr, statErr, file.Close()); err != nil {
		if before != nil {
			err = errors.Join(err, removeOwnedMarker(path, before))
		}
		return nil, fmt.Errorf("无法建立备份保护：%w", err)
	}
	// 按 token 而非创建时 stat 判权：恢复期间标记会被原子重命名替换。
	return func() error { return removeMarkerByToken(path, token) }, nil
}

func removeMarkerByToken(path, token string) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var marker maintenanceMarker
	if err := json.Unmarshal(raw, &marker); err != nil || marker.Token != token {
		return nil
	}
	return os.Remove(path)
}

func updateRestoreMarker(dbPath, token string, mutate func(*maintenanceMarker)) error {
	path := maintenancePath(dbPath)
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var marker maintenanceMarker
	if err := json.Unmarshal(raw, &marker); err != nil || marker.Token != token {
		return fmt.Errorf("数据库恢复保护的所有权已变更，拒绝替换数据库")
	}
	mutate(&marker)
	payload, err := json.Marshal(marker)
	if err != nil {
		return err
	}
	staging := path + ".recovery.tmp"
	if err := os.WriteFile(staging, payload, 0600); err != nil {
		return err
	}
	if err := os.Rename(staging, path); err != nil {
		os.Remove(staging)
		return err
	}
	if file, err := os.OpenFile(path, os.O_RDWR, 0); err == nil {
		file.Sync()
		file.Close()
	}
	return nil
}

func ProtectRestoreRecovery(dbPath, token, rollbackPath, digest string) error {
	return updateRestoreMarker(dbPath, token, func(m *maintenanceMarker) {
		m.Phase = RestorePhaseReplacing
		m.RollbackPath = rollbackPath
		m.RollbackSHA256 = digest
	})
}

func MarkRestoreReplaced(dbPath, token string) error {
	return updateRestoreMarker(dbPath, token, func(m *maintenanceMarker) {
		m.Phase = RestorePhaseRestored
	})
}

func restoreIncompleteError(rollbackPath string) error {
	rollback := "未找到原库副本，当前数据状态尚未确认。"
	if rollbackPath != "" {
		if _, err := os.Stat(rollbackPath); err == nil {
			rollback = "待校验的原库副本保留在 " + rollbackPath + "。"
		}
	}
	return fmt.Errorf("上次原库恢复未完成，已停止写入；%s请保留整个数据目录并联系维护者恢复原库，勿删除维护保护文件", rollback)
}

func ClearRestoreMarker(dbPath string) error {
	path := maintenancePath(dbPath)
	loaded, exists, err := loadMaintenanceMarker(path)
	if !exists {
		return nil
	}
	if err != nil {
		return err
	}
	if loaded.marker.Purpose != "restore" || loaded.marker.Phase != RestorePhaseRestored {
		return nil
	}
	if err := removeOwnedMarker(path, loaded.info); err != nil {
		return err
	}
	if loaded.marker.RollbackPath != "" {
		os.Remove(loaded.marker.RollbackPath)
	}
	return nil
}
