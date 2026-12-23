//go:build unix

package audit

import (
	"os"
	"syscall"
)

// acquireFIFOLock uses an advisory descriptor lock. The marker file is kept so
// an abrupt process exit cannot leave a stale pathname that blocks future work;
// the kernel releases the descriptor lock automatically.
func acquireFIFOLock(logPath string) (func(), error) {
	file, err := os.OpenFile(logPath+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		_ = file.Close()
	}, nil
}
