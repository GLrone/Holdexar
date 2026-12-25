//go:build windows

package hostkit

import (
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"
)

func TestTrustedPathAcceptsWindowsShortPath(t *testing.T) {
	base := t.TempDir()
	longDir := filepath.Join(base, "runneradmin_long_folder_name")
	file := filepath.Join(longDir, "holdexar.txt")
	writeTestFile(t, file, []byte("ok"))

	procGetShortPathNameW := modKernel32.NewProc("GetShortPathNameW")
	ptr, err := syscall.UTF16PtrFromString(file)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 1024)
	n, _, _ := procGetShortPathNameW.Call(
		uintptr(unsafe.Pointer(ptr)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if n == 0 || n >= uintptr(len(buf)) {
		t.Skip("8.3 short paths disabled on volume")
	}
	shortFile := syscall.UTF16ToString(buf[:n])
	got, err := TrustedPath(shortFile)
	if err != nil {
		t.Fatalf("TrustedPath(%q) failed: %v", shortFile, err)
	}
	if !SamePath(got, file) {
		t.Fatalf("TrustedPath(%q) = %q, want %q", shortFile, got, file)
	}
	missingViaShort := filepath.Join(filepath.Dir(shortFile), "pending.json")
	if gotMissing, err := TrustedPath(missingViaShort); err != nil || !SamePath(gotMissing, filepath.Join(longDir, "pending.json")) {
		t.Fatalf("TrustedPath(%q) = (%q, %v)", missingViaShort, gotMissing, err)
	}
}
