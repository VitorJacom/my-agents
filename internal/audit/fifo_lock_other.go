//go:build !unix && !windows

package audit

import (
	"errors"
	"os"
	"time"
)

// acquireFIFOLock provides a portable stdlib-only lock for platforms without
// a descriptor-lock API in the standard library. Normal release removes the
// marker; Unix and Windows use crash-safe descriptor locks instead.
func acquireFIFOLock(logPath string) (func(), error) {
	lockPath := logPath + ".lock"
	deadline := time.Now().Add(5 * time.Second)
	for {
		file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			return func() {
				_ = file.Close()
				_ = os.Remove(lockPath)
			}, nil
		}
		if !errors.Is(err, os.ErrExist) || !time.Now().Before(deadline) {
			return nil, err
		}
		time.Sleep(5 * time.Millisecond)
	}
}
