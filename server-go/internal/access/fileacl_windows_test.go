//go:build windows

package access

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func currentProcessUserSID(t *testing.T) string {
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
	return user.User.Sid.String()
}

func readObjectDACL(t *testing.T, path string) (windows.SECURITY_DESCRIPTOR_CONTROL, *windows.ACL, string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo(%s): %v", path, err)
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		t.Fatalf("sd.Control(%s): %v", path, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatalf("sd.DACL(%s): %v", path, err)
	}
	if dacl == nil {
		t.Fatalf("nil DACL on %s", path)
	}
	return ctrl, dacl, sd.String()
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

func TestHardenFileACLRestrictsToCurrentOwner(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.key")
	if err := os.WriteFile(path, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := hardenFileACL(path); err != nil {
		t.Fatalf("hardenFileACL failed: %v", err)
	}

	userSID := currentProcessUserSID(t)
	ctrl, dacl, sddl := readObjectDACL(t, path)
	if ctrl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("expected protected DACL (no inherited ACEs), SDDL=%s", sddl)
	}
	if dacl.AceCount != 1 {
		t.Fatalf("expected exactly 1 ACE for owner, got %d (SDDL=%s)", dacl.AceCount, sddl)
	}
	if !sddlHasUserPrincipal(sddl, userSID) || !strings.Contains(sddl, "FA") {
		t.Fatalf("expected full-access ACE for current user %s, SDDL=%s", userSID, sddl)
	}
	for _, unexpected := range []string{";;;WD)", ";;;BU)", ";;;AU)"} {
		if strings.Contains(sddl, unexpected) {
			t.Fatalf("unexpected broad principal %q in hardened SDDL=%s", unexpected, sddl)
		}
	}
}

func TestHardenDirACLProtectedAndInheritedByChildFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tls")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := hardenDirACL(dir); err != nil {
		t.Fatalf("hardenDirACL failed: %v", err)
	}

	userSID := currentProcessUserSID(t)
	ctrl, dacl, sddl := readObjectDACL(t, dir)
	if ctrl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("expected protected DACL on directory, SDDL=%s", sddl)
	}
	if dacl.AceCount != 1 || !sddlHasUserPrincipal(sddl, userSID) {
		t.Fatalf("expected single owner ACE on directory, count=%d SDDL=%s", dacl.AceCount, sddl)
	}
	if !strings.Contains(sddl, "OICI") {
		t.Fatalf("expected OICI inheritance flags on directory SDDL=%s", sddl)
	}

	child := filepath.Join(dir, "child.tmp")
	if err := os.WriteFile(child, []byte("tmp"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, childDACL, childSDDL := readObjectDACL(t, child)
	if childDACL.AceCount != 1 || !sddlHasUserPrincipal(childSDDL, userSID) {
		t.Fatalf("child file inside hardened dir should only inherit owner ACE, count=%d SDDL=%s", childDACL.AceCount, childSDDL)
	}
}

func TestHardenFileACLNonExistentPathReturnsError(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist.key")
	if err := hardenFileACL(missing); err == nil {
		t.Fatal("expected error for missing path")
	}
}
