//go:build !windows

package secretbox

import "os"

func hardenFileACL(path string) error {
	return os.Chmod(path, 0o600)
}
