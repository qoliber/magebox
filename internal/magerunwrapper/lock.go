package magerunwrapper

import (
	"os"
	"path/filepath"
	"syscall"
)

const lockFileName = ".lock"

// lockDir takes an exclusive advisory lock on pharDir, blocking until it is
// available, so concurrent magerun2 invocations do not overwrite each other's
// index updates or prune a phar another process just selected. The returned
// function releases the lock.
func lockDir(pharDir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(pharDir, lockFileName), os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
