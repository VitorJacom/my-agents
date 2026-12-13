package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func initTempRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	git := func(args ...string) {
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

	git("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-m", "chore: init")
	return dir
}

func TestSanitizeName(t *testing.T) {
	t.Parallel()

	valid := map[string]string{
		"issue-42":   "issue-42",
		"#42":        "42",
		"feat_1.2-a": "feat_1.2-a",
	}
	for input, want := range valid {
		got, err := SanitizeName(input)
		if err != nil || got != want {
			t.Fatalf("SanitizeName(%q) = (%q, %v), want (%q, nil)", input, got, err, want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"..",
		"../escape",
		"a/b",
		"-leading-dash",
		".hidden",
		"foo..bar",
		"name with spaces",
	}
	for _, input := range invalid {
		if _, err := SanitizeName(input); err == nil {
			t.Fatalf("SanitizeName(%q) expected error, got nil", input)
		}
	}
}

func TestManagerLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTempRepo(t)
	mgr := NewManager(repo)

	// Empty list initially.
	items, err := mgr.List(ctx)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("expected 0 sandboxes, got %d", len(items))
	}

	// Create sandbox.
	info, err := mgr.Create(ctx, "task-1", "main")
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if info.Name != "task-1" || info.Branch != "sandbox/task-1" || info.BaseRef != "main" {
		t.Fatalf("unexpected WorktreeInfo: %+v", info)
	}
	if _, err := os.Stat(filepath.Join(info.Path, "README.md")); err != nil {
		t.Fatalf("expected README.md in worktree: %v", err)
	}

	// Idempotent Create returns same info.
	again, err := mgr.Create(ctx, "task-1", "")
	if err != nil {
		t.Fatalf("idempotent Create failed: %v", err)
	}
	if again.Path != info.Path {
		t.Fatalf("idempotent path mismatch: %q vs %q", again.Path, info.Path)
	}

	// List shows 1 sandbox.
	items, err = mgr.List(ctx)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(items) != 1 || items[0].Name != "task-1" || items[0].Branch != "sandbox/task-1" {
		t.Fatalf("unexpected list result: %+v", items)
	}

	// Clean without deleting branch, then re-create reuses existing branch.
	if err := mgr.Clean(ctx, "task-1", false); err != nil {
		t.Fatalf("Clean(deleteBranch=false) failed: %v", err)
	}
	if _, err := os.Stat(info.Path); !os.IsNotExist(err) {
		t.Fatalf("expected worktree path to be removed")
	}
	recreated, err := mgr.Create(ctx, "task-1", "")
	if err != nil {
		t.Fatalf("re-create with existing branch failed: %v", err)
	}
	if recreated.Branch != "sandbox/task-1" {
		t.Fatalf("unexpected recreated branch: %+v", recreated)
	}

	// Clean with deleteBranch=true removes worktree and branch.
	if err := mgr.Clean(ctx, "task-1", true); err != nil {
		t.Fatalf("Clean(deleteBranch=true) failed: %v", err)
	}
	items, err = mgr.List(ctx)
	if err != nil || len(items) != 0 {
		t.Fatalf("expected empty list after clean, got (%+v, %v)", items, err)
	}
}

func TestManagerErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTempRepo(t)
	mgr := NewManager(repo)

	if _, err := mgr.Create(ctx, "../evil", "main"); err == nil {
		t.Fatal("expected error for path traversal name")
	}
	if _, err := mgr.Create(ctx, "valid-name", "nonexistent-branch"); err == nil {
		t.Fatal("expected error for invalid base ref")
	}
	if err := mgr.Clean(ctx, "../evil", false); err == nil {
		t.Fatal("expected error for invalid clean name")
	}
}

func TestRunCLI(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTempRepo(t)

	// Missing action.
	var out, errBuf bytes.Buffer
	if code := RunCLI(ctx, nil, nil, &out, &errBuf); code != 1 {
		t.Fatalf("expected exit 1 for missing action, got %d", code)
	}

	// Unknown action.
	out.Reset()
	errBuf.Reset()
	if code := RunCLI(ctx, []string{"bogus"}, nil, &out, &errBuf); code != 1 {
		t.Fatalf("expected exit 1 for unknown action, got %d", code)
	}

	// Create via CLI (--json).
	out.Reset()
	errBuf.Reset()
	code := RunCLI(ctx, []string{"create", "--repo", repo, "--json", "demo-1"}, nil, &out, &errBuf)
	if code != 0 {
		t.Fatalf("create failed (code=%d): %s", code, errBuf.String())
	}
	var created WorktreeInfo
	if err := json.Unmarshal(out.Bytes(), &created); err != nil {
		t.Fatalf("invalid JSON from create: %v (%s)", err, out.String())
	}
	if created.Name != "demo-1" {
		t.Fatalf("unexpected created info: %+v", created)
	}

	// List via CLI (text).
	out.Reset()
	errBuf.Reset()
	code = RunCLI(ctx, []string{"list", "--repo", repo}, nil, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), "demo-1") {
		t.Fatalf("list failed (code=%d): out=%q err=%q", code, out.String(), errBuf.String())
	}

	// Clean via CLI.
	out.Reset()
	errBuf.Reset()
	code = RunCLI(ctx, []string{"clean", "--repo", repo, "--delete-branch", "demo-1"}, nil, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), "PASS [sandbox/clean]") {
		t.Fatalf("clean failed (code=%d): out=%q err=%q", code, out.String(), errBuf.String())
	}

	// Empty list text output.
	out.Reset()
	errBuf.Reset()
	code = RunCLI(ctx, []string{"list", "--repo", repo}, nil, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), "No active sandboxes.") {
		t.Fatalf("empty list failed (code=%d): out=%q", code, out.String())
	}

	// Create text output + List JSON + Clean JSON.
	out.Reset()
	errBuf.Reset()
	code = RunCLI(ctx, []string{"create", "--repo", repo, "demo-2"}, nil, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), "PASS [sandbox/create]") {
		t.Fatalf("create text failed (code=%d): out=%q err=%q", code, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code = RunCLI(ctx, []string{"list", "--repo", repo, "--json"}, nil, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), `"demo-2"`) {
		t.Fatalf("list json failed (code=%d): out=%q err=%q", code, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code = RunCLI(ctx, []string{"clean", "--repo", repo, "--delete-branch", "--json", "demo-2"}, nil, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), `"cleaned":"demo-2"`) {
		t.Fatalf("clean json failed (code=%d): out=%q err=%q", code, out.String(), errBuf.String())
	}

	// CLI error paths: missing names, invalid flags, invalid base ref.
	for _, badArgs := range [][]string{
		{"create", "--repo", repo},
		{"create", "--unknown"},
		{"create", "--repo", repo, "--base", "nope", "demo-3"},
		{"list", "--unknown"},
		{"clean", "--repo", repo},
		{"clean", "--unknown"},
		{"clean", "--repo", repo, "../evil"},
	} {
		out.Reset()
		errBuf.Reset()
		if code := RunCLI(ctx, badArgs, nil, &out, &errBuf); code != 1 {
			t.Fatalf("RunCLI(%v) = %d, want 1", badArgs, code)
		}
	}
}

func TestManagerEmptyRepoAndDefaults(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Repo initialized with no commits has no valid HEAD/main.
	emptyRepo := t.TempDir()
	cmd := exec.Command("git", "init", "-b", "main")
	cmd.Dir = emptyRepo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v %s", err, out)
	}

	mgr := &Manager{RepoDir: emptyRepo}
	if _, err := mgr.Create(ctx, "x", ""); err == nil {
		t.Fatal("expected error creating sandbox in repo without commits")
	}
	// Default worktreesDir() resolution when WorktreesDir is unset.
	items, err := mgr.List(ctx)
	if err != nil || len(items) != 0 {
		t.Fatalf("expected empty list for default WorktreesDir, got (%+v, %v)", items, err)
	}
}

func TestManagerListEdgeCasesAndDetached(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTempRepo(t)
	mgr := NewManager(repo)

	wtB, err := mgr.Create(ctx, "zeta", "main")
	if err != nil {
		t.Fatalf("Create zeta failed: %v", err)
	}
	wtA, err := mgr.Create(ctx, "alpha", "main")
	if err != nil {
		t.Fatalf("Create alpha failed: %v", err)
	}

	// Detach HEAD in alpha to exercise detached branch detection in both List and idempotent Create.
	detach := exec.Command("git", "checkout", "--detach", "HEAD")
	detach.Dir = wtA.Path
	if out, err := detach.CombinedOutput(); err != nil {
		t.Fatalf("git checkout --detach failed: %v\n%s", err, string(out))
	}

	// Idempotent Create on detached worktree falls back to expected branch name.
	reused, err := mgr.Create(ctx, "alpha", "main")
	if err != nil {
		t.Fatalf("idempotent Create on detached worktree failed: %v", err)
	}
	if reused.Branch != "sandbox/alpha" {
		t.Fatalf("expected fallback branch sandbox/alpha, got %q", reused.Branch)
	}

	// Place a regular file, a hidden dir, and a non-git stray dir inside .worktrees.
	if err := os.WriteFile(filepath.Join(mgr.WorktreesDir, "README.tmp"), []byte("ignore\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(mgr.WorktreesDir, ".hidden"), 0o755); err != nil {
		t.Fatal(err)
	}
	strayDir := filepath.Join(mgr.WorktreesDir, "mid-stray")
	if err := os.MkdirAll(strayDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Write an invalid .git pointer so git does not walk up to the parent repo.
	if err := os.WriteFile(filepath.Join(strayDir, ".git"), []byte("gitdir: /nonexistent/worktree\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	items, err := mgr.List(ctx)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("expected 3 sorted entries (alpha, mid-stray, zeta), got %+v", items)
	}
	if items[0].Name != "alpha" || items[0].Branch != "detached" {
		t.Fatalf("unexpected alpha entry: %+v", items[0])
	}
	if items[1].Name != "mid-stray" || items[1].Branch != "detached" {
		t.Fatalf("unexpected mid-stray entry: %+v", items[1])
	}
	if items[2].Name != "zeta" || items[2].Branch != "sandbox/zeta" || items[2].Path != wtB.Path {
		t.Fatalf("unexpected zeta entry: %+v", items[2])
	}

	// Clean on stray non-git dir exercises os.RemoveAll fallback when git worktree remove fails.
	if err := mgr.Clean(ctx, "mid-stray", false); err != nil {
		t.Fatalf("Clean stray dir failed: %v", err)
	}
	if _, err := os.Stat(strayDir); !os.IsNotExist(err) {
		t.Fatalf("expected stray dir to be removed, stat err=%v", err)
	}
}

func TestManagerWorktreesDirFileErrorAndTimeout(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTempRepo(t)

	// Block .worktrees with a regular file so MkdirAll and ReadDir fail deterministically.
	blocker := filepath.Join(repo, DefaultWorktreesSubdir)
	if err := os.WriteFile(blocker, []byte("not a dir\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(repo)
	if _, err := mgr.Create(ctx, "blocked", "main"); err == nil {
		t.Fatal("expected Create to fail when .worktrees is a regular file")
	}
	if _, err := mgr.List(ctx); err == nil {
		t.Fatal("expected List to fail when .worktrees is a regular file")
	}

	var out, errBuf bytes.Buffer
	if code := RunCLI(ctx, []string{"list", "--repo", repo}, nil, &out, &errBuf); code != 1 {
		t.Fatalf("expected CLI list exit 1 when .worktrees is a file, got %d", code)
	}

	// Expired deadline exercises the timeout error path in runGit.
	expiredCtx, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	if _, err := mgr.runGit(expiredCtx, repo, "status"); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error from runGit, got %v", err)
	}
}
