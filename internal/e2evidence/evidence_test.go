package e2evidence

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunPassingAndCheckExactTree(t *testing.T) {
	repo := newEvidenceRepo(t)
	now := time.Date(2026, time.December, 15, 10, 11, 12, 0, time.UTC)
	clients := map[string]string{"codex": "codex-cli 1.2.3", "agy": "agy 4.5.6"}

	record, err := Run(context.Background(), repo, RuntimeHooks, clients, now, func() error { return nil }, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if record.Result != "PASS" || record.RecordedAt != now || record.Profile != RuntimeHooks {
		t.Fatalf("unexpected record: %#v", record)
	}
	if got, err := Check(context.Background(), repo, RuntimeHooks); err != nil || got.Commit != record.Commit || got.Tree != record.Tree {
		t.Fatalf("Check() = %#v, %v; want same identity as record", got, err)
	}

	path := filepath.Join(repo, filepath.FromSlash(recordPath))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	serialized := string(data)
	for _, forbidden := range []string{"prompt", "model_output", "trace", "token", "authorization", "environment"} {
		if strings.Contains(strings.ToLower(serialized), forbidden) {
			t.Errorf("evidence contains forbidden field %q: %s", forbidden, serialized)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("evidence file mode = %04o, want 0600", got)
	}
	if got, err := os.Stat(filepath.Dir(path)); err != nil {
		t.Errorf("stat evidence directory: %v", err)
	} else if got.Mode().Perm() != 0o700 {
		t.Errorf("evidence directory mode = %04o, want 0700", got.Mode().Perm())
	}
}

func TestRunRejectsDirtyTreeWithoutWriting(t *testing.T) {
	repo := newEvidenceRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "source.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runnerCalled := false
	_, err := Run(context.Background(), repo, RuntimeHooks, goodClients(), time.Now(), func() error { return nil }, func() error {
		runnerCalled = true
		return nil
	})
	if !errors.Is(err, ErrDirtyTree) {
		t.Fatalf("Run() error = %v, want ErrDirtyTree", err)
	}
	if runnerCalled {
		t.Fatal("Run() called live runner for dirty checkout")
	}
	if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(recordPath))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("evidence file stat error = %v, want not exist", err)
	}
}

func TestCheckRejectsMissingStaleAndMalformedEvidence(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		repo := newEvidenceRepo(t)
		if _, err := Check(context.Background(), repo, RuntimeHooks); !errors.Is(err, ErrMissingEvidence) {
			t.Fatalf("Check() error = %v, want ErrMissingEvidence", err)
		}
	})

	t.Run("wrong profile", func(t *testing.T) {
		repo := newEvidenceRepo(t)
		if _, err := Run(context.Background(), repo, RuntimeHooks, goodClients(), time.Now(), func() error { return nil }, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := Check(context.Background(), repo, "unknown-profile"); err == nil || !strings.Contains(err.Error(), "unsupported profile") {
			t.Fatalf("Check() error = %v, want unsupported profile", err)
		}
	})

	t.Run("stale tree", func(t *testing.T) {
		repo := newEvidenceRepo(t)
		if _, err := Run(context.Background(), repo, RuntimeHooks, goodClients(), time.Now(), func() error { return nil }, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		writeFile(t, repo, "source.txt", "new source\n")
		gitFixture(t, repo, "add", "source.txt")
		gitFixture(t, repo, "commit", "-m", "update source")
		if _, err := Check(context.Background(), repo, RuntimeHooks); !errors.Is(err, ErrStaleEvidence) {
			t.Fatalf("Check() error = %v, want ErrStaleEvidence", err)
		}
	})

	t.Run("malformed json", func(t *testing.T) {
		repo := newEvidenceRepo(t)
		path := filepath.Join(repo, filepath.FromSlash(recordPath))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Check(context.Background(), repo, RuntimeHooks); err == nil || !strings.Contains(err.Error(), "malformed") {
			t.Fatalf("Check() error = %v, want malformed", err)
		}
	})

	t.Run("unknown field", func(t *testing.T) {
		repo := newEvidenceRepo(t)
		if _, err := Run(context.Background(), repo, RuntimeHooks, goodClients(), time.Now(), func() error { return nil }, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(repo, filepath.FromSlash(recordPath))
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		data = []byte(strings.TrimSpace(string(data))[:len(strings.TrimSpace(string(data)))-1] + `,"secret":"value"}`)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Check(context.Background(), repo, RuntimeHooks); err == nil || !strings.Contains(err.Error(), "malformed") {
			t.Fatalf("Check() error = %v, want unknown field rejected", err)
		}
	})
}

func TestRunValidatesInputs(t *testing.T) {
	repo := newEvidenceRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("dirty"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(context.Background(), repo, RuntimeHooks, goodClients(), time.Now(), func() error { return nil }, func() error { return nil }); !errors.Is(err, ErrDirtyTree) {
		t.Fatalf("Run() error = %v, want ErrDirtyTree", err)
	}
	if _, err := Run(context.Background(), repo, "unknown", goodClients(), time.Now(), func() error { return nil }, func() error { return nil }); err == nil {
		t.Fatal("Run() accepted unsupported profile")
	}
	if _, err := Run(context.Background(), repo, RuntimeHooks, map[string]string{"codex": "x\nsecret", "agy": "v1"}, time.Now(), func() error { return nil }, func() error { return nil }); err == nil {
		t.Fatal("Run() accepted unsafe client version")
	}
	if _, err := Run(context.Background(), repo, RuntimeHooks, map[string]string{"codex": "x"}, time.Now(), func() error { return nil }, func() error { return nil }); err == nil {
		t.Fatal("Run() accepted missing client version")
	}
}

func TestRunDoesNotWriteAfterFailedOrMutatingLiveCheck(t *testing.T) {
	t.Run("failed live check", func(t *testing.T) {
		repo := newEvidenceRepo(t)
		_, err := Run(context.Background(), repo, RuntimeHooks, goodClients(), time.Now(), func() error { return nil }, func() error {
			return errors.New("simulated live failure")
		})
		if err == nil || !strings.Contains(err.Error(), "live E2E failed") {
			t.Fatalf("Run() error = %v, want live E2E failure", err)
		}
		if _, err := os.Stat(Path(repo)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("evidence after failed E2E: stat error = %v, want not exist", err)
		}
	})

	t.Run("identity changed during live check", func(t *testing.T) {
		repo := newEvidenceRepo(t)
		_, err := Run(context.Background(), repo, RuntimeHooks, goodClients(), time.Now(), func() error { return nil }, func() error {
			return os.WriteFile(filepath.Join(repo, "changed.txt"), []byte("changed\n"), 0o600)
		})
		if !errors.Is(err, ErrDirtyTree) {
			t.Fatalf("Run() error = %v, want ErrDirtyTree", err)
		}
		if _, err := os.Stat(Path(repo)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("evidence after identity changed: stat error = %v, want not exist", err)
		}
	})
}

func TestRunDoesNotWriteOrStartLiveCheckAfterFailedBuild(t *testing.T) {
	repo := newEvidenceRepo(t)
	executeCalled := false
	_, err := Run(context.Background(), repo, RuntimeHooks, goodClients(), time.Now(), func() error {
		return errors.New("simulated build failure")
	}, func() error {
		executeCalled = true
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "build current source failed") {
		t.Fatalf("Run() error = %v, want build failure", err)
	}
	if executeCalled {
		t.Fatal("Run() executed live test after build failure")
	}
	if _, err := os.Stat(Path(repo)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("evidence after failed build: stat error = %v, want not exist", err)
	}
}

func TestRunRejectsRepositoryChangeDuringBuild(t *testing.T) {
	repo := newEvidenceRepo(t)
	executeCalled := false
	_, err := Run(context.Background(), repo, RuntimeHooks, goodClients(), time.Now(), func() error {
		return os.WriteFile(filepath.Join(repo, "build-output.txt"), []byte("unexpected source change\n"), 0o600)
	}, func() error {
		executeCalled = true
		return nil
	})
	if !errors.Is(err, ErrDirtyTree) {
		t.Fatalf("Run() error = %v, want ErrDirtyTree", err)
	}
	if executeCalled {
		t.Fatal("Run() executed live test after build changed checkout")
	}
	if _, err := os.Stat(Path(repo)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("evidence after build changed checkout: stat error = %v, want not exist", err)
	}
}

func newEvidenceRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	gitFixture(t, repo, "init", "-q")
	gitFixture(t, repo, "config", "user.name", "Evidence Test")
	gitFixture(t, repo, "config", "user.email", "evidence@example.invalid")
	writeFile(t, repo, ".gitignore", ".aidd/\n")
	writeFile(t, repo, "source.txt", "initial\n")
	gitFixture(t, repo, "add", ".gitignore", "source.txt")
	gitFixture(t, repo, "commit", "-m", "initial")
	return repo
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func gitFixture(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func goodClients() map[string]string {
	return map[string]string{"codex": "codex-cli 1.2.3", "agy": "agy 4.5.6"}
}
