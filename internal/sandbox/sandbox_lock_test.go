package sandbox

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/lock"
)

func initLockTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial")
	return dir
}

func TestSandboxLockBlocksMutatingOpsAndAllowsList(t *testing.T) {
	t.Parallel()

	repoDir := initLockTestRepo(t)
	mgr := NewManager(repoDir)
	mgr.LockTimeout = 80 * time.Millisecond

	// Create a sandbox first so Clean/Sync/Rollback/Integrate have a valid target.
	info, err := mgr.Create(context.Background(), "alpha", "main")
	if err != nil {
		t.Fatalf("initial Create: %v", err)
	}

	// Hold .mya/.sandbox.lock directly.
	lockPath := filepath.Join(repoDir, ".mya", ".sandbox.lock")
	release, err := lock.AcquireFile(context.Background(), lockPath, time.Second)
	if err != nil {
		t.Fatalf("AcquireFile: %v", err)
	}
	defer release()

	// List must stay lock-free even while .sandbox.lock is held.
	items, err := mgr.List(context.Background())
	if err != nil {
		t.Fatalf("List while locked: %v", err)
	}
	if len(items) != 1 || items[0].Name != "alpha" {
		t.Fatalf("unexpected List result: %+v", items)
	}

	// Mutating operations must return ErrSandboxLocked on timeout.
	if _, err := mgr.Create(context.Background(), "beta", "main"); !errors.Is(err, ErrSandboxLocked) {
		t.Fatalf("Create expected ErrSandboxLocked, got %v", err)
	}
	if err := mgr.CleanWithOptions(context.Background(), "alpha", CleanOptions{}); !errors.Is(err, ErrSandboxLocked) {
		t.Fatalf("CleanWithOptions expected ErrSandboxLocked, got %v", err)
	}
	if _, err := mgr.Sync(context.Background(), "alpha", SyncOptions{BaseRef: "main"}); !errors.Is(err, ErrSandboxLocked) {
		t.Fatalf("Sync expected ErrSandboxLocked, got %v", err)
	}
	if err := mgr.RollbackSync(context.Background(), "alpha", "HEAD"); !errors.Is(err, ErrSandboxLocked) {
		t.Fatalf("RollbackSync expected ErrSandboxLocked, got %v", err)
	}
	if _, err := mgr.IntegrateSerial(context.Background(), "integ", "main", []string{"alpha"}); !errors.Is(err, ErrSandboxLocked) {
		t.Fatalf("IntegrateSerial expected ErrSandboxLocked, got %v", err)
	}
	if err := mgr.RollbackIntegration(context.Background(), "alpha", "HEAD"); !errors.Is(err, ErrSandboxLocked) {
		t.Fatalf("RollbackIntegration expected ErrSandboxLocked, got %v", err)
	}

	_ = info
}

func TestSandboxConcurrentCreatesSerializeCleanly(t *testing.T) {
	t.Parallel()

	repoDir := initLockTestRepo(t)
	mgr := NewManager(repoDir)
	mgr.LockTimeout = 10 * time.Second

	names := []string{"w1", "w2", "w3", "w4"}
	var wg sync.WaitGroup
	errs := make(chan error, len(names))

	for _, name := range names {
		wg.Add(1)
		go func(n string) {
			defer wg.Done()
			_, err := mgr.Create(context.Background(), n, "main")
			if err != nil {
				errs <- err
			}
		}(name)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent Create failed: %v", err)
	}

	items, err := mgr.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(items) != len(names) {
		t.Fatalf("expected %d sandboxes, got %d", len(names), len(items))
	}
}

func TestIntegrateSerialDoesNotSelfDeadlock(t *testing.T) {
	t.Parallel()

	repoDir := initLockTestRepo(t)
	mgr := NewManager(repoDir)
	mgr.LockTimeout = 2 * time.Second

	src, err := mgr.Create(context.Background(), "worker-a", "main")
	if err != nil {
		t.Fatalf("Create worker-a: %v", err)
	}

	// Add a commit in worker-a so IntegrateSerial performs a real merge.
	if err := os.WriteFile(filepath.Join(src.Path, "a.txt"), []byte("from a\n"), 0o644); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	for _, args := range [][]string{{"add", "a.txt"}, {"commit", "-m", "add a"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = src.Path
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	report, err := mgr.IntegrateSerial(context.Background(), "integ-a", "main", []string{"worker-a"})
	if err != nil {
		t.Fatalf("IntegrateSerial: %v", err)
	}
	if len(report.Steps) != 1 || !report.Steps[0].Merged {
		t.Fatalf("expected 1 merged step, got %+v", report.Steps)
	}
}
