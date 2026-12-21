//go:build unix

package workflow

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkflowReadLockAllowsConcurrentReadersAndBlocksWriter(t *testing.T) {
	dir := t.TempDir()
	first, err := acquireWorkflowReadLockWithTimeout(dir, time.Second)
	if err != nil {
		t.Fatalf("acquire first read lock: %v", err)
	}
	second, err := acquireWorkflowReadLockWithTimeout(dir, time.Second)
	if err != nil {
		first.Release()
		t.Fatalf("acquire second read lock: %v", err)
	}

	if _, err := acquireWorkflowLockWithTimeout(dir, 40*time.Millisecond); !errors.Is(err, ErrWorkflowLocked) {
		second.Release()
		first.Release()
		t.Fatalf("writer lock error = %v, want ErrWorkflowLocked", err)
	}
	second.Release()
	first.Release()

	writer, err := acquireWorkflowLockWithTimeout(dir, time.Second)
	if err != nil {
		t.Fatalf("acquire writer after readers released: %v", err)
	}
	writer.Release()
}

func TestStoreIgnoresOrphanLockFile(t *testing.T) {
	engine, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	state, _, err := engine.Start(StartRequest{Intent: "ignore stale lock metadata", Scope: ScopeQuick}, time.Now())
	if err != nil {
		t.Fatalf("start workflow: %v", err)
	}
	dir := filepath.Join(engine.store.root, state.ID)
	lockPath := filepath.Join(dir, lockFileName)
	if err := os.WriteFile(lockPath, []byte("999999 stale lock metadata\n"), 0o600); err != nil {
		t.Fatalf("write orphan lock file: %v", err)
	}

	loaded, err := engine.store.Load(state.ID)
	if err != nil {
		t.Fatalf("load with orphan lock file: %v", err)
	}
	if loaded.ID != state.ID {
		t.Fatalf("loaded workflow ID = %q, want %q", loaded.ID, state.ID)
	}
	listed, err := engine.store.List()
	if err != nil {
		t.Fatalf("list with orphan lock file: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != state.ID {
		t.Fatalf("listed workflows = %#v, want workflow %q", listed, state.ID)
	}
	if err := engine.store.Commit(loaded, "lock_file_test", time.Now()); err != nil {
		t.Fatalf("commit with orphan lock file: %v", err)
	}
}
