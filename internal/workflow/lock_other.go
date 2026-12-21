//go:build !unix

package workflow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	return acquireWorkflowFileLock(dir, timeout)
}

func acquireWorkflowReadLockWithTimeout(dir string, timeout time.Duration) (*workflowLock, error) {
	return acquireWorkflowFileLock(dir, timeout)
}

func acquireWorkflowFileLock(dir string, timeout time.Duration) (*workflowLock, error) {
	path := filepath.Join(dir, lockFileName)
	deadline := time.Now().Add(timeout)
	for {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, writeErr := fmt.Fprintf(file, "%d %s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano))
			if writeErr == nil {
				writeErr = file.Sync()
			}
			if writeErr != nil {
				_ = file.Close()
				_ = os.Remove(path)
				return nil, fmt.Errorf("workflow: initialize lock: %w", writeErr)
			}
			return &workflowLock{path: path, file: file}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("workflow: create lock: %w", err)
		}
		if !time.Now().Before(deadline) {
			return nil, fmt.Errorf("%w: %s; if the owning process crashed, confirm no writer is active and remove this stale lock file to resume", ErrWorkflowLocked, path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (l *workflowLock) Release() {
	if l == nil {
		return
	}
	if l.file != nil {
		_ = l.file.Close()
	}
	_ = os.Remove(l.path)
}
