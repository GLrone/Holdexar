//go:build windows

package main

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modVersion                 = syscall.NewLazyDLL("version.dll")
	procGetFileVersionInfoSize = modVersion.NewProc("GetFileVersionInfoSizeW")
	procGetFileVersionInfo     = modVersion.NewProc("GetFileVersionInfoW")
	procVerQueryValue          = modVersion.NewProc("VerQueryValueW")
)

func readPEVersionProperties(exePath string) map[string]string {
	props := map[string]string{}
	pathPtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return props
	}
	var handle uint32
	size, _, _ := procGetFileVersionInfoSize.Call(uintptr(unsafe.Pointer(pathPtr)), uintptr(unsafe.Pointer(&handle)))
	if size == 0 {
		return props
	}
	buf := make([]byte, size)
	ok, _, _ := procGetFileVersionInfo.Call(uintptr(unsafe.Pointer(pathPtr)), 0, size, uintptr(unsafe.Pointer(&buf[0])))
	if ok == 0 {
		return props
	}
	codePages := []string{"040904b0", "080404b0", "000004b0", "040904e4", "080404e4"}
	keys := []string{
		"CompanyName", "FileDescription", "FileVersion", "InternalName",
		"LegalCopyright", "OriginalFilename", "ProductName", "ProductVersion",
	}
	for _, key := range keys {
		for _, cp := range codePages {
			sub, err := windows.UTF16PtrFromString(`\StringFileInfo\` + cp + `\` + key)
			if err != nil {
				continue
			}
			var valPtr *uint16
			var valLen uint32
			r, _, _ := procVerQueryValue.Call(
				uintptr(unsafe.Pointer(&buf[0])),
				uintptr(unsafe.Pointer(sub)),
				uintptr(unsafe.Pointer(&valPtr)),
				uintptr(unsafe.Pointer(&valLen)),
			)
			if r != 0 && valLen > 0 && valPtr != nil {
				val := windows.UTF16PtrToString(valPtr)
				if val != "" {
					props[key] = val
					break
				}
			}
		}
	}
	return props
}
