package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initTestRepoForSync(t *testing.T) (string, *Manager) {
	t.Helper()
	repoDir := t.TempDir()
	runGitTest(t, repoDir, "init", "-b", "main")
	runGitTest(t, repoDir, "config", "user.email", "test@example.com")
	runGitTest(t, repoDir, "config", "user.name", "Test User")
	writeFileTest(t, filepath.Join(repoDir, "shared.txt"), "base line\n")
	runGitTest(t, repoDir, "add", ".")
	runGitTest(t, repoDir, "commit", "-m", "initial commit")
	return repoDir, NewManager(repoDir)
}

func runGitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed in %s: %v\n%s", strings.Join(args, " "), dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func writeFileTest(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestSyncMergesBaseWithoutTouchingMain(t *testing.T) {
	ctx := context.Background()
	repoDir, mgr := initTestRepoForSync(t)

	info, err := mgr.Create(ctx, "dev-b", "main")
	if err != nil {
		t.Fatalf("create sandbox: %v", err)
	}

	// Dev B commits in sandbox.
	writeFileTest(t, filepath.Join(info.Path, "b.txt"), "dev b work\n")
	runGitTest(t, info.Path, "add", "b.txt")
	runGitTest(t, info.Path, "commit", "-m", "dev b commit")

	// Main advances with Dev A work.
	writeFileTest(t, filepath.Join(repoDir, "a.txt"), "dev a work\n")
	runGitTest(t, repoDir, "add", "a.txt")
	runGitTest(t, repoDir, "commit", "-m", "dev a commit")
	mainBefore := runGitTest(t, repoDir, "rev-parse", "main")

	report, err := mgr.Sync(ctx, "dev-b", SyncOptions{BaseRef: "main"})
	if err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	if !report.Merged || report.AlreadyUpToDate {
		t.Fatalf("expected fresh merge, got %+v", report)
	}
	if report.SandboxCommitBefore == report.SandboxCommitAfter {
		t.Fatalf("expected sandbox commit to advance after merge")
	}
	if mainAfter := runGitTest(t, repoDir, "rev-parse", "main"); mainAfter != mainBefore {
		t.Fatalf("main moved from %s to %s", mainBefore, mainAfter)
	}
	if _, err := os.Stat(filepath.Join(info.Path, "a.txt")); err != nil {
		t.Fatalf("expected a.txt in synced sandbox: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "b.txt")); err == nil {
		t.Fatalf("did not expect b.txt to appear in main")
	}

	// Second sync is already up to date.
	second, err := mgr.Sync(ctx, "dev-b", SyncOptions{BaseRef: "main"})
	if err != nil {
		t.Fatalf("second sync failed: %v", err)
	}
	if !second.AlreadyUpToDate || !second.Merged {
		t.Fatalf("expected already up to date, got %+v", second)
	}
}

func TestSyncRefusesDirtySandboxAndReportsStrayMya(t *testing.T) {
	ctx := context.Background()
	_, mgr := initTestRepoForSync(t)

	info, err := mgr.Create(ctx, "dirty-sync", "main")
	if err != nil {
		t.Fatalf("create sandbox: %v", err)
	}
	writeFileTest(t, filepath.Join(info.Path, ".mya", "stray.json"), "{}\n")

	_, err = mgr.Sync(ctx, "dirty-sync", SyncOptions{BaseRef: "main"})
	if !errors.Is(err, ErrSyncDirty) {
		t.Fatalf("expected ErrSyncDirty, got %v", err)
	}
	if !strings.Contains(err.Error(), ".mya/stray.json") {
		t.Fatalf("expected stray .mya file in error, got %v", err)
	}
}

func TestSyncConflictAbortKeepResolveAndIntegrate(t *testing.T) {
	ctx := context.Background()
	repoDir, mgr := initTestRepoForSync(t)

	info, err := mgr.Create(ctx, "dev-b", "main")
	if err != nil {
		t.Fatalf("create sandbox: %v", err)
	}

	// Both main (Dev A) and sandbox (Dev B) modify shared.txt.
	writeFileTest(t, filepath.Join(info.Path, "shared.txt"), "dev b line\n")
	runGitTest(t, info.Path, "add", "shared.txt")
	runGitTest(t, info.Path, "commit", "-m", "dev b change")

	writeFileTest(t, filepath.Join(repoDir, "shared.txt"), "dev a line\n")
	runGitTest(t, repoDir, "add", "shared.txt")
	runGitTest(t, repoDir, "commit", "-m", "dev a change")

	// Default sync aborts cleanly.
	report, err := mgr.Sync(ctx, "dev-b", SyncOptions{BaseRef: "main"})
	if !errors.Is(err, ErrSyncConflict) {
		t.Fatalf("expected ErrSyncConflict, got %v", err)
	}
	if report.Merged || report.ConflictKept {
		t.Fatalf("expected aborted conflict report, got %+v", report)
	}
	if len(report.ConflictFiles) != 1 || report.ConflictFiles[0] != "shared.txt" {
		t.Fatalf("expected conflict on shared.txt, got %+v", report.ConflictFiles)
	}
	if status := runGitTest(t, info.Path, "status", "--porcelain"); status != "" {
		t.Fatalf("expected clean sandbox after aborted sync, got %q", status)
	}

	// KeepConflict leaves conflict markers in sandbox.
	kept, err := mgr.Sync(ctx, "dev-b", SyncOptions{BaseRef: "main", KeepConflict: true})
	if !errors.Is(err, ErrSyncConflict) {
		t.Fatalf("expected ErrSyncConflict with KeepConflict, got %v", err)
	}
	if !kept.ConflictKept {
		t.Fatalf("expected ConflictKept=true, got %+v", kept)
	}
	raw, err := os.ReadFile(filepath.Join(info.Path, "shared.txt"))
	if err != nil {
		t.Fatalf("read conflicted file: %v", err)
	}
	if !strings.Contains(string(raw), "<<<<<<<") {
		t.Fatalf("expected conflict markers in shared.txt, got %q", string(raw))
	}

	// Resolve conflict preserving both Dev A and Dev B work.
	writeFileTest(t, filepath.Join(info.Path, "shared.txt"), "dev a line\ndev b line\n")
	runGitTest(t, info.Path, "add", "shared.txt")
	runGitTest(t, info.Path, "commit", "--no-edit")

	intReport, err := mgr.IntegrateSerial(ctx, "integration-1", "main", []string{"dev-b"})
	if err != nil {
		t.Fatalf("IntegrateSerial after conflict resolution failed: %v", err)
	}
	if len(intReport.Steps) != 1 || !intReport.Steps[0].Merged {
		t.Fatalf("expected merged integration step, got %+v", intReport)
	}
	merged, err := os.ReadFile(filepath.Join(intReport.IntegrationPath, "shared.txt"))
	if err != nil {
		t.Fatalf("read integrated shared.txt: %v", err)
	}
	if string(merged) != "dev a line\ndev b line\n" {
		t.Fatalf("unexpected integrated content: %q", string(merged))
	}
}

func TestRollbackSyncRestoresCommit(t *testing.T) {
	ctx := context.Background()
	repoDir, mgr := initTestRepoForSync(t)

	info, err := mgr.Create(ctx, "rollback-b", "main")
	if err != nil {
		t.Fatalf("create sandbox: %v", err)
	}
	writeFileTest(t, filepath.Join(info.Path, "b.txt"), "b\n")
	runGitTest(t, info.Path, "add", "b.txt")
	runGitTest(t, info.Path, "commit", "-m", "b")

	writeFileTest(t, filepath.Join(repoDir, "a.txt"), "a\n")
	runGitTest(t, repoDir, "add", "a.txt")
	runGitTest(t, repoDir, "commit", "-m", "a")

	report, err := mgr.Sync(ctx, "rollback-b", SyncOptions{BaseRef: "main"})
	if err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	if err := mgr.RollbackSync(ctx, "rollback-b", report.SandboxCommitBefore); err != nil {
		t.Fatalf("RollbackSync failed: %v", err)
	}
	head := runGitTest(t, info.Path, "rev-parse", "HEAD")
	if head != report.SandboxCommitBefore {
		t.Fatalf("expected HEAD %s after rollback, got %s", report.SandboxCommitBefore, head)
	}
}

func TestRollbackSyncRefusesDirtyWorktree(t *testing.T) {
	ctx := context.Background()
	_, mgr := initTestRepoForSync(t)

	info, err := mgr.Create(ctx, "rollback-dirty", "main")
	if err != nil {
		t.Fatalf("create sandbox: %v", err)
	}
	initialHead := runGitTest(t, info.Path, "rev-parse", "HEAD")

	dirtyFile := filepath.Join(info.Path, "shared.txt")
	writeFileTest(t, dirtyFile, "uncommitted local edit\n")

	err = mgr.RollbackSync(ctx, "rollback-dirty", initialHead)
	if !errors.Is(err, ErrSyncDirty) {
		t.Fatalf("expected ErrSyncDirty, got %v", err)
	}
	content, readErr := os.ReadFile(dirtyFile)
	if readErr != nil {
		t.Fatalf("read dirty file: %v", readErr)
	}
	if string(content) != "uncommitted local edit\n" {
		t.Fatalf("expected uncommitted edit to be preserved, got %q", string(content))
	}
}

func TestIntegrateSerialRejectsReservedTargets(t *testing.T) {
	ctx := context.Background()
	_, mgr := initTestRepoForSync(t)

	if _, err := mgr.Create(ctx, "src-a", "main"); err != nil {
		t.Fatalf("create src-a: %v", err)
	}
	for _, reserved := range []string{"main", "master", "MAIN", "Master"} {
		_, err := mgr.IntegrateSerial(ctx, reserved, "main", []string{"src-a"})
		if !errors.Is(err, ErrReservedTargetName) {
			t.Fatalf("target %q: expected ErrReservedTargetName, got %v", reserved, err)
		}
	}
}

func TestIntegrateSerialReportsStrayMyaOnDirty(t *testing.T) {
	ctx := context.Background()
	_, mgr := initTestRepoForSync(t)

	info, err := mgr.Create(ctx, "src-dirty", "main")
	if err != nil {
		t.Fatalf("create src-dirty: %v", err)
	}
	writeFileTest(t, filepath.Join(info.Path, ".mya", "audit.jsonl"), "{}\n")

	_, err = mgr.IntegrateSerial(ctx, "int-dirty", "main", []string{"src-dirty"})
	if !errors.Is(err, ErrIntegrationDirty) {
		t.Fatalf("expected ErrIntegrationDirty, got %v", err)
	}
	if !strings.Contains(err.Error(), ".mya/audit.jsonl") {
		t.Fatalf("expected stray .mya file in error, got %v", err)
	}
}

func TestRunCLISyncJSON(t *testing.T) {
	ctx := context.Background()
	repoDir, mgr := initTestRepoForSync(t)

	if _, err := mgr.Create(ctx, "cli-sync", "main"); err != nil {
		t.Fatalf("create cli-sync: %v", err)
	}
	writeFileTest(t, filepath.Join(repoDir, "next.txt"), "next\n")
	runGitTest(t, repoDir, "add", "next.txt")
	runGitTest(t, repoDir, "commit", "-m", "next")

	var stdout, stderr bytes.Buffer
	code := RunCLI(ctx, []string{"sync", "--repo", repoDir, "--base", "main", "--json", "cli-sync"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr: %s)", code, stderr.String())
	}
	var report SyncReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("decode json: %v (raw: %s)", err, stdout.String())
	}
	if !report.Merged || report.Sandbox != "cli-sync" {
		t.Fatalf("unexpected sync report: %+v", report)
	}
}
