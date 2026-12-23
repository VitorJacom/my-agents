//go:build windows

package audit

import (
	"os"
	"syscall"
	"unsafe"
)

const lockfileExclusive = 0x00000002

var (
	kernel32       = syscall.NewLazyDLL("kernel32.dll")
	lockFileExProc = kernel32.NewProc("LockFileEx")
	unlockFileProc = kernel32.NewProc("UnlockFileEx")
)

// acquireFIFOLock uses the native Windows byte-range lock API. The descriptor
// lock is released by Windows when the process exits, even if the marker file
// remains on disk.
func acquireFIFOLock(logPath string) (func(), error) {
	file, err := os.OpenFile(logPath+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	var overlapped syscall.Overlapped
	r1, _, callErr := lockFileExProc.Call(uintptr(file.Fd()), lockfileExclusive, 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)))
	if r1 == 0 {
		_ = file.Close()
		return nil, callErr
	}
	return func() {
		_, _, _ = unlockFileProc.Call(uintptr(file.Fd()), 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)))
		_ = file.Close()
	}, nil
}
