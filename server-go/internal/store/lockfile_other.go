//go:build !windows

// POSIX flock 非阻塞独占锁原语（LOCK_EX|LOCK_NB），依赖系统临时目录所在本地盘。
package store

import (
	"os"
	"syscall"
)

func lockFileExclusive(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func unlockFileExclusive(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
