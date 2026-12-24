package guard

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/lock"
)

func TestAllowCmdKeepsAgedConfigLockExclusive(t *testing.T) {
	repo := t.TempDir()
	path := filepath.Join(repo, ".mya", ".config.lock")
	mustMkdirAll(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	release, err := acquireProjectConfigLock(repo)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if contender, err := lock.AcquireFile(context.Background(), path, time.Millisecond); err == nil {
		contender()
		t.Fatal("second holder acquired the active config lock")
	} else if !errors.Is(err, lock.ErrLockTimeout) {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Fatal("acquisition replaced the existing config lock file")
	}
}
