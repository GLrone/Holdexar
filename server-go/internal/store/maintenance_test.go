package store

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBackupMaintenanceKeepsLiveAndRecoveryMarkers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "holdexar.db")
	end, err := BeginBackupMaintenance(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := BeginBackupMaintenance(path); !errors.Is(err, ErrMaintenanceProtected) {
		t.Fatalf("concurrent maintenance error=%v", err)
	}
	if err := end(); err != nil {
		t.Fatal(err)
	}
	child := exec.Command(os.Args[0], "-test.run=^$")
	if err := child.Run(); err != nil {
		t.Fatal(err)
	}
	marker := maintenancePath(path)
	for _, purpose := range []string{`"restore"`, `"update"`, `null`, `"maintenance"`} {
		body := fmt.Sprintf(`{"pid":%d,"purpose":%s}`, child.Process.Pid, purpose)
		if err := os.WriteFile(marker, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if purpose != `"maintenance"` {
			if err := CheckMaintenance(path); !errors.Is(err, ErrMaintenanceProtected) {
				t.Fatalf("dangerous marker %s was not protected: %v", body, err)
			}
			continue
		}
		if err := CheckMaintenance(path); err != nil {
			t.Fatalf("dead ordinary marker not released: %v", err)
		}
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dead ordinary marker remains: %v", err)
	}
}

func TestCheckStartupMaintenanceAndClearRestoreMarker(t *testing.T) {
	child := exec.Command(os.Args[0], "-test.run=^$")
	if err := child.Run(); err != nil {
		t.Fatal(err)
	}
	deadPID := child.Process.Pid

	t.Run("absent marker passes", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "holdexar.db")
		if err := CheckStartupMaintenance(path, ""); err != nil {
			t.Fatalf("absent marker rejected: %v", err)
		}
	})

	t.Run("restore phases and ClearRestoreMarker", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "holdexar.db")
		marker := maintenancePath(path)
		if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
			t.Fatal(err)
		}
		rollback := path + ".rollback.db"
		if err := os.WriteFile(rollback, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}

		replacing := fmt.Sprintf(`{"pid":%d,"purpose":"restore","phase":"replacing","rollbackPath":%q}`, os.Getpid(), rollback)
		if err := os.WriteFile(marker, []byte(replacing), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := CheckStartupMaintenance(path, ""); err == nil {
			t.Fatal("replacing phase must be rejected")
		}
		if err := ClearRestoreMarker(path); err != nil {
			t.Fatalf("ClearRestoreMarker on replacing failed: %v", err)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("ClearRestoreMarker must not delete replacing marker: %v", err)
		}

		restored := fmt.Sprintf(`{"pid":%d,"purpose":"restore","phase":"restored","rollbackPath":%q}`, os.Getpid(), rollback)
		if err := os.WriteFile(marker, []byte(restored), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := CheckStartupMaintenance(path, ""); err != nil {
			t.Fatalf("restored phase rejected: %v", err)
		}
		if err := ClearRestoreMarker(path); err != nil {
			t.Fatalf("ClearRestoreMarker failed: %v", err)
		}
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("restored marker still exists: %v", err)
		}
		if _, err := os.Stat(rollback); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("rollback file still exists: %v", err)
		}
	})

	t.Run("update marker requires non-empty token and is preserved by ClearRestoreMarker", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "holdexar.db")
		marker := maintenancePath(path)
		if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(marker, []byte(`{"purpose":"update"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := CheckStartupMaintenance(path, ""); !errors.Is(err, ErrMaintenanceProtected) {
			t.Fatalf("update marker without token = %v", err)
		}
		if err := CheckStartupMaintenance(path, "tok-1"); err != nil {
			t.Fatalf("update marker with token = %v", err)
		}
		if err := ClearRestoreMarker(path); err != nil {
			t.Fatalf("ClearRestoreMarker = %v", err)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("update marker must remain: %v", err)
		}
	})

	t.Run("maintenance marker cleans dead pid and rejects live pid", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "holdexar.db")
		marker := maintenancePath(path)
		if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
			t.Fatal(err)
		}
		live := fmt.Sprintf(`{"pid":%d,"purpose":"maintenance"}`, os.Getpid())
		if err := os.WriteFile(marker, []byte(live), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := CheckStartupMaintenance(path, ""); !errors.Is(err, ErrMaintenanceProtected) {
			t.Fatalf("live maintenance = %v", err)
		}
		dead := fmt.Sprintf(`{"pid":%d,"purpose":"maintenance"}`, deadPID)
		if err := os.WriteFile(marker, []byte(dead), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := CheckStartupMaintenance(path, ""); err != nil {
			t.Fatalf("dead maintenance = %v", err)
		}
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("dead maintenance marker remains: %v", err)
		}
	})

	t.Run("corrupt json, null, and non-regular markers fail closed", func(t *testing.T) {
		for _, body := range []string{"damaged", "null", "[]", `{"purpose":null}`, `{"purpose":"bogus"}`} {
			path := filepath.Join(t.TempDir(), "holdexar.db")
			marker := maintenancePath(path)
			if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(marker, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := CheckStartupMaintenance(path, "tok"); err == nil {
				t.Fatalf("body=%s unexpectedly accepted", body)
			}
		}
		path := filepath.Join(t.TempDir(), "holdexar.db")
		if err := os.MkdirAll(maintenancePath(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := CheckStartupMaintenance(path, "tok"); !errors.Is(err, ErrMaintenanceProtected) {
			t.Fatalf("directory marker = %v", err)
		}
	})
}
