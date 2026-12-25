//go:build !windows

package systemx

import "errors"

const (
	supportsOpenFolder = false
	supportsPickFolder = false
)

func openFolderInShell(string) error {
	return errors.New("unsupported")
}

func pickFolderDialog(string) (string, bool, error) {
	return "", false, errors.New("unsupported")
}
