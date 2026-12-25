//go:build windows

package secretbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWriteAndRestoreMasterFileEnforcesOwnerACL(t *testing.T) {
	dir := t.TempDir()
	master := randBytes(keyBytes)
	rec, err := WrapPassphrase(master, "acl-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteRecord(dir, rec); err != nil {
		t.Fatal(err)
	}

	assertProtectedOwnerACL(t, masterPath(dir))

	raw := SnapshotRecord(dir)
	if len(raw) == 0 {
		t.Fatal("SnapshotRecord 返回为空")
	}
	if err := RemoveRecord(dir); err != nil {
		t.Fatal(err)
	}
	if err := RestoreRecord(dir, raw); err != nil {
		t.Fatal(err)
	}
	assertProtectedOwnerACL(t, masterPath(dir))

	if _, err := os.Stat(filepath.Join(dir, "secret.tmp")); !os.IsNotExist(err) {
		t.Fatalf("不应残留临时文件: %v", err)
	}
}

func assertProtectedOwnerACL(t *testing.T, path string) {
	t.Helper()
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		t.Fatalf("OpenCurrentProcessToken: %v", err)
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		t.Fatalf("GetTokenUser: %v", err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo(%s): %v", path, err)
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		t.Fatalf("sd.Control(%s): %v", path, err)
	}
	if ctrl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("expected protected DACL on %s, SDDL=%s", path, sd.String())
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatalf("sd.DACL(%s): %v", path, err)
	}
	if dacl == nil || dacl.AceCount != 1 {
		t.Fatalf("expected 1 ACE for owner on %s, dacl=%v SDDL=%s", path, dacl, sd.String())
	}
	sddl := sd.String()
	userSID := user.User.Sid.String()
	if !sddlHasUserPrincipal(sddl, userSID) || !strings.Contains(sddl, "FA") {
		t.Fatalf("expected FA ACE for %s on %s, SDDL=%s", userSID, path, sddl)
	}
	for _, unexpected := range []string{";;;WD)", ";;;BU)", ";;;AU)"} {
		if strings.Contains(sddl, unexpected) {
			t.Fatalf("unexpected broad principal %q in SDDL=%s", unexpected, sddl)
		}
	}
}

func sddlHasUserPrincipal(sddl, userSID string) bool {
	if strings.Contains(sddl, ";"+userSID+")") {
		return true
	}
	switch {
	case strings.HasSuffix(userSID, "-500"):
		return strings.Contains(sddl, ";LA)")
	case userSID == "S-1-5-18":
		return strings.Contains(sddl, ";SY)")
	case userSID == "S-1-5-19":
		return strings.Contains(sddl, ";LS)")
	case userSID == "S-1-5-20":
		return strings.Contains(sddl, ";NS)")
	}
	return false
}
