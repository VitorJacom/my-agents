//go:build unix

package workflow

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

type workflowLock struct {
	path string
	file *os.File
}

func acquireWorkflowLock(dir string) (*workflowLock, error) {
	return acquireWorkflowLockWithTimeout(dir, 2*time.Second)
}

func acquireWorkflowReadLock(dir string) (*workflowLock, error) {
	return acquireWorkflowReadLockWithTimeout(dir, 2*time.Second)
}

func acquireWorkflowLockWithTimeout(dir string, timeout time.Duration) (*workflowLock, error) {
	return acquireWorkflowFileLock(dir, syscall.LOCK_EX, timeout)
}

func acquireWorkflowReadLockWithTimeout(dir string, timeout time.Duration) (*workflowLock, error) {
	return acquireWorkflowFileLock(dir, syscall.LOCK_SH, timeout)
}

func acquireWorkflowFileLock(dir string, mode int, timeout time.Duration) (*workflowLock, error) {
	path := filepath.Join(dir, lockFileName)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("workflow: open lock: %w", err)
	}

	deadline := time.Now().Add(timeout)
	for {
		err = syscall.Flock(int(file.Fd()), mode|syscall.LOCK_NB)
		if err == nil {
			lock := &workflowLock{path: path, file: file}
			if mode == syscall.LOCK_EX {
				if err := file.Truncate(0); err == nil {
					_, err = file.Seek(0, 0)
				}
				if err == nil {
					_, err = fmt.Fprintf(file, "%d %s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano))
				}
				if err != nil {
					lock.Release()
					return nil, fmt.Errorf("workflow: initialize lock: %w", err)
				}
			}
			return lock, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EAGAIN {
			_ = file.Close()
			return nil, fmt.Errorf("workflow: acquire lock: %w", err)
		}
		if !time.Now().Before(deadline) {
			_ = file.Close()
			return nil, fmt.Errorf("%w: %s", ErrWorkflowLocked, path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (l *workflowLock) Release() {
	if l == nil || l.file == nil {
		return
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	_ = l.file.Close()
	l.file = nil
}
