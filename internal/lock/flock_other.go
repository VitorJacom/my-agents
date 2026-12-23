//go:build !unix && !windows

package lock

import (
	"errors"
	"os"
)

var errLockUnsupported = errors.New("lock: OS advisory file locking is not supported on this platform")

func tryLockFile(_ *os.File) (bool, error) {
	return false, errLockUnsupported
}

func unlockFile(_ *os.File) {}
