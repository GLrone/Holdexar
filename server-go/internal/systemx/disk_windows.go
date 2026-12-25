//go:build windows

package systemx

import (
	"golang.org/x/sys/windows"
)

func diskSpaceForDir(dir string) (freeBytes, totalBytes uint64, ok bool) {
	if dir == "" {
		return 0, 0, false
	}
	ptr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, 0, false
	}
	var freeAvail, total, freeTotal uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &freeAvail, &total, &freeTotal); err != nil {
		return 0, 0, false
	}
	return freeAvail, total, true
}
