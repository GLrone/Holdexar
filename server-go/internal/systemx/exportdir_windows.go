//go:build windows

package systemx

import (
	"errors"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	supportsOpenFolder = true
	supportsPickFolder = true

	coinitApartmentThreaded = 0x2
	bifReturnOnlyFSDirs     = 0x0001
	bifNewDialogStyle       = 0x0040
)

var (
	modOle32                  = windows.NewLazySystemDLL("ole32.dll")
	modShell32                = windows.NewLazySystemDLL("shell32.dll")
	procCoInitializeEx        = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize        = modOle32.NewProc("CoUninitialize")
	procCoTaskMemFree         = modOle32.NewProc("CoTaskMemFree")
	procSHBrowseForFolderW    = modShell32.NewProc("SHBrowseForFolderW")
	procSHGetPathFromIDListW  = modShell32.NewProc("SHGetPathFromIDListW")
)

type browseInfoW struct {
	hwndOwner      uintptr
	pidlRoot       uintptr
	pszDisplayName *uint16
	lpszTitle      *uint16
	ulFlags        uint32
	lpfn           uintptr
	lParam         uintptr
	iImage         int32
}

func openFolderInShell(dir string) error {
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, nil, path, nil, nil, windows.SW_SHOWNORMAL)
}

func pickFolderDialog(title string) (string, bool, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	// S_OK (0) 或 S_FALSE (1) 表示当前线程已初始化 COM，退出时配对反初始化。
	if hr == 0 || hr == 1 {
		defer procCoUninitialize.Call()
	}

	titlePtr, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return "", false, err
	}
	var displayBuf [windows.MAX_PATH]uint16
	bi := browseInfoW{
		pszDisplayName: &displayBuf[0],
		lpszTitle:      titlePtr,
		ulFlags:        bifReturnOnlyFSDirs | bifNewDialogStyle,
	}
	pidl, _, _ := procSHBrowseForFolderW.Call(uintptr(unsafe.Pointer(&bi)))
	if pidl == 0 {
		return "", true, nil
	}
	defer procCoTaskMemFree.Call(pidl)

	var pathBuf [windows.MAX_PATH]uint16
	ok, _, _ := procSHGetPathFromIDListW.Call(pidl, uintptr(unsafe.Pointer(&pathBuf[0])))
	if ok == 0 {
		return "", false, errors.New("无法读取所选文件夹路径")
	}
	return syscall.UTF16ToString(pathBuf[:]), false, nil
}
