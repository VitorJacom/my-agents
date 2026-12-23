//go:build unix

package lock

import (
	"os"
	"syscall"
)

// tryLockFile attempts to acquire a non-blocking exclusive OS advisory lock on f.
// Returns (true, nil) if acquired, (false, nil) if held by another process/fd.
func tryLockFile(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return true, nil
	}
	if err == syscall.EWOULDBLOCK || err == syscall.EAGAIN {
		return false, nil
	}
	return false, err
}

// unlockFile releases an OS advisory lock on f.
func unlockFile(f *os.File) {
	if f == nil {
		return
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
