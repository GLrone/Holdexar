//go:build !windows

package access

import "os"

// hardenFileACL 强制收紧敏感文件为仅属主可读写（0600）。
func hardenFileACL(path string) error {
	return os.Chmod(path, 0o600)
}

// hardenDirACL 强制收紧敏感目录为仅属主可访问（0700）。
func hardenDirACL(path string) error {
	return os.Chmod(path, 0o700)
}
