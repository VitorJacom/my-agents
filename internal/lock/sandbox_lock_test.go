package lock

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestListSurfacesInternalSandboxLockAndCleanPreservesIt(t *testing.T) {
	t.Parallel()

	repoDir := t.TempDir()
	mgr, err := NewManager(repoDir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	myaDir := filepath.Join(mgr.CommonRoot, ".mya")
	if err := os.MkdirAll(myaDir, 0o755); err != nil {
		t.Fatalf("MkdirAll .mya: %v", err)
	}
	sandboxLockPath := filepath.Join(myaDir, ".sandbox.lock")

	// Acquire the internal sandbox lock to create it and hold it.
	release, err := AcquireFile(context.Background(), sandboxLockPath, time.Second)
	if err != nil {
		t.Fatalf("AcquireFile: %v", err)
	}

	entries, err := mgr.List(context.Background())
	if err != nil {
		release()
		t.Fatalf("List (held): %v", err)
	}
	var found *LockEntry
	for i := range entries {
		if entries[i].Name == "sandbox" && entries[i].Scope == "internal" {
			found = &entries[i]
			break
		}
	}
	if found == nil {
		release()
		t.Fatalf("expected internal sandbox lock in List, got %+v", entries)
	}
	if found.Path != sandboxLockPath {
		release()
		t.Fatalf("expected path %q, got %q", sandboxLockPath, found.Path)
	}
	if found.Status != "held" {
		release()
		t.Fatalf("expected status held while locked, got %q", found.Status)
	}

	// Release and verify status becomes idle.
	release()

	entries, err = mgr.List(context.Background())
	if err != nil {
		t.Fatalf("List (idle): %v", err)
	}
	found = nil
	for i := range entries {
		if entries[i].Name == "sandbox" && entries[i].Scope == "internal" {
			found = &entries[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected internal sandbox lock in List after release, got %+v", entries)
	}
	if found.Status != "idle" {
		t.Fatalf("expected status idle after release, got %q", found.Status)
	}

	// Clean must never remove internal .sandbox.lock.
	res, err := mgr.Clean(context.Background())
	if err != nil {
		t.Fatalf("Clean: %v", err)
	}
	if len(res.Removed) != 0 {
		t.Fatalf("expected 0 removed user locks, got %+v", res.Removed)
	}
	if _, err := os.Stat(sandboxLockPath); err != nil {
		t.Fatalf("expected .sandbox.lock to be preserved by Clean: %v", err)
	}
}
