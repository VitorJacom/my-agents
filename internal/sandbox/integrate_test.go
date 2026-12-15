package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func commitInWorktree(t *testing.T, mgr *Manager, wtPath, relPath, content, msg string) {
	t.Helper()
	full := filepath.Join(wtPath, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := mgr.runGit(ctx, wtPath, "add", relPath); err != nil {
		t.Fatalf("git add %s: %v", relPath, err)
	}
	if _, err := mgr.runGit(ctx, wtPath, "commit", "-m", msg); err != nil {
		t.Fatalf("git commit %s: %v", relPath, err)
	}
}

func TestIntegrateSerialMergesDisjointWorktreesAndSupportsRollback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTempRepo(t)
	mgr := NewManager(repo)

	wtA, err := mgr.Create(ctx, "bolt-a", "main")
	if err != nil {
		t.Fatal(err)
	}
	wtB, err := mgr.Create(ctx, "bolt-b", "main")
	if err != nil {
		t.Fatal(err)
	}

	commitInWorktree(t, mgr, wtA.Path, "a.txt", "from bolt A\n", "feat: add a.txt")
	commitInWorktree(t, mgr, wtB.Path, "b.txt", "from bolt B\n", "feat: add b.txt")

	report, err := mgr.IntegrateSerial(ctx, "int-wave-1", "main", []string{"bolt-a", "bolt-b"})
	if err != nil {
		t.Fatalf("IntegrateSerial() error = %v", err)
	}
	if len(report.Steps) != 2 || !report.Steps[0].Merged || !report.Steps[1].Merged {
		t.Fatalf("unexpected steps: %+v", report.Steps)
	}
	if report.FinalCommit == report.InitialCommit {
		t.Fatalf("expected integration commit to advance beyond initial %s", report.InitialCommit)
	}

	// Both files exist in the integration worktree; base checkout remains untouched.
	for _, want := range []string{"a.txt", "b.txt"} {
		if _, err := os.Stat(filepath.Join(report.IntegrationPath, want)); err != nil {
			t.Fatalf("integrated worktree missing %s: %v", want, err)
		}
		if _, err := os.Stat(filepath.Join(repo, want)); !os.IsNotExist(err) {
			t.Fatalf("base checkout should not contain %s", want)
		}
	}

	// Rollback resets integration worktree back to InitialCommit without touching worker worktrees.
	if err := mgr.RollbackIntegration(ctx, "int-wave-1", report.InitialCommit); err != nil {
		t.Fatalf("RollbackIntegration() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(report.IntegrationPath, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected rollback to remove merged a.txt from integration worktree")
	}
	if _, err := os.Stat(filepath.Join(wtA.Path, "a.txt")); err != nil {
		t.Fatalf("rollback must not touch worker bolt-a: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wtB.Path, "b.txt")); err != nil {
		t.Fatalf("rollback must not touch worker bolt-b: %v", err)
	}
}

func TestIntegrateSerialStopsOnConflictPreservingPriorResultsAndSources(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTempRepo(t)
	mgr := NewManager(repo)

	wtA, err := mgr.Create(ctx, "bolt-a", "main")
	if err != nil {
		t.Fatal(err)
	}
	wtB, err := mgr.Create(ctx, "bolt-b", "main")
	if err != nil {
		t.Fatal(err)
	}
	wtC, err := mgr.Create(ctx, "bolt-c", "main")
	if err != nil {
		t.Fatal(err)
	}

	commitInWorktree(t, mgr, wtA.Path, "README.md", "# Version from A\n", "feat: update README from A")
	commitInWorktree(t, mgr, wtB.Path, "README.md", "# Version from B\n", "feat: update README from B")
	commitInWorktree(t, mgr, wtC.Path, "c.txt", "from C\n", "feat: add c.txt")

	report, err := mgr.IntegrateSerial(ctx, "int-conflict", "main", []string{"bolt-a", "bolt-b", "bolt-c"})
	if !errors.Is(err, ErrIntegrationConflict) {
		t.Fatalf("IntegrateSerial(conflict) error = %v, want ErrIntegrationConflict", err)
	}
	// Step 0 (bolt-a) merged; step 1 (bolt-b) conflicted and stopped before bolt-c.
	if len(report.Steps) != 2 || !report.Steps[0].Merged || report.Steps[1].Merged {
		t.Fatalf("unexpected conflict steps: %+v", report.Steps)
	}
	if len(report.Steps[1].ConflictFiles) != 1 || report.Steps[1].ConflictFiles[0] != "README.md" {
		t.Fatalf("conflict files = %v, want [README.md]", report.Steps[1].ConflictFiles)
	}

	// Integration worktree must be left clean (merge aborted) at bolt-a's merged commit.
	dirty, dirtyErr := mgr.isWorktreeDirty(ctx, report.IntegrationPath)
	if dirtyErr != nil || dirty {
		t.Fatalf("integration worktree should be clean after conflict abort: dirty=%v err=%v", dirty, dirtyErr)
	}
	gotReadme, err := os.ReadFile(filepath.Join(report.IntegrationPath, "README.md"))
	if err != nil || !strings.Contains(string(gotReadme), "Version from A") {
		t.Fatalf("prior merged result from A was lost: %q err=%v", string(gotReadme), err)
	}
	// Source bolt-b still holds its own unharmed commit.
	gotB, err := os.ReadFile(filepath.Join(wtB.Path, "README.md"))
	if err != nil || !strings.Contains(string(gotB), "Version from B") {
		t.Fatalf("source worktree bolt-b was harmed: %q err=%v", string(gotB), err)
	}
}

func TestIntegrateSerialRefusesDirtySourceAndCLIRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTempRepo(t)
	mgr := NewManager(repo)

	wtA, err := mgr.Create(ctx, "bolt-dirty", "main")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtA.Path, "uncommitted.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.IntegrateSerial(ctx, "int-dirty", "main", []string{"bolt-dirty"}); !errors.Is(err, ErrIntegrationDirty) {
		t.Fatalf("dirty source err = %v, want ErrIntegrationDirty", err)
	}

	// Commit and test CLI integrate --json.
	commitInWorktree(t, mgr, wtA.Path, "uncommitted.txt", "committed\n", "feat: commit wip")
	var stdout, stderr bytes.Buffer
	code := RunCLI(ctx, []string{"integrate", "--repo", repo, "--target", "int-cli", "--base", "main", "--json", "bolt-dirty"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("CLI integrate failed: code=%d stderr=%q", code, stderr.String())
	}
	var parsed IntegrateReport
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Fatalf("decode CLI integrate JSON: %v\n%s", err, stdout.String())
	}
	if parsed.IntegrationSandbox != "int-cli" || len(parsed.Steps) != 1 || !parsed.Steps[0].Merged {
		t.Fatalf("unexpected CLI integrate report: %+v", parsed)
	}

	// Missing --target returns exit 1.
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(ctx, []string{"integrate", "--repo", repo, "bolt-dirty"}, nil, &stdout, &stderr); code == 0 {
		t.Fatal("expected CLI integrate without --target to fail")
	}
}
