package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/lock"
	"github.com/VitorJacom/my-agents/internal/sandbox"
)

func TestSandboxCLIRejectsInvalidActions(t *testing.T) {
	repo := t.TempDir()
	writeInstallerFixture(t, filepath.Join(repo, ".worktrees"), "blocked")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "Usage: mya sandbox"},
		{[]string{"unknown"}, "unknown action"},
		{[]string{"create"}, "missing sandbox name"},
		{[]string{"clean", "one", "two"}, "missing sandbox name"},
		{[]string{"integrate", "feature"}, "--target"},
		{[]string{"integrate", "--target", "integration"}, "at least one source"},
		{[]string{"create", "../outside"}, sandbox.ErrInvalidName.Error()},
		{[]string{"clean", "--force", "../outside"}, sandbox.ErrInvalidName.Error()},
		{[]string{"integrate", "--json", "--target", "../outside", "feature"}, sandbox.ErrInvalidName.Error()},
		{[]string{"list", "--repo", repo}, "failed reading worktrees directory"},
	} {
		out, stderr := dispatchCoverageCLI(t, 1, append([]string{"sandbox"}, tc.args...)...)
		if out != "" || !strings.Contains(stderr, tc.want) {
			t.Errorf("%v: %s %s", tc.args, out, stderr)
		}
	}
	for _, action := range []string{"create", "clean", "list", "integrate"} {
		out, stderr := dispatchCoverageCLI(t, 1, "sandbox", action, "--unknown")
		if out != "" || !strings.Contains(stderr, "flag provided but not defined") {
			t.Errorf("%s: %s %s", action, out, stderr)
		}
	}
}

func TestLockCLIContention(t *testing.T) {
	repo := newSandboxCoverageRepo(t)
	path := filepath.Join(repo, ".mya", "locks", "build.lock")
	writeInstallerFixture(t, path, `{"name":"build","pid":42,"owner":"builder","cmd":"go build"}`)
	release, err := lock.AcquireFile(context.Background(), path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	args := []string{"lock", "run", "--repo", repo}
	out, stderr := dispatchCoverageCLI(t, lock.ExitCodeBusy, append(args, "build", "--", "true")...)
	if out != "" || !strings.Contains(stderr, `owner="builder"`) || !strings.Contains(stderr, lock.ErrLockBusy.Error()) {
		t.Fatalf("busy lock: %s %s", out, stderr)
	}
	out, stderr = dispatchCoverageCLI(t, lock.ExitCodeBusy, append(args, "--wait", "--timeout", "1ms", "build", "--", "true")...)
	if out != "" || !strings.Contains(stderr, lock.ErrLockTimeout.Error()) || !strings.Contains(stderr, `owner="builder"`) {
		t.Fatalf("run timeout: %s %s", out, stderr)
	}
	out, stderr = dispatchCoverageCLI(t, lock.ExitCodeBusy, append(args, "--json", "build", "--", "true")...)
	var busy struct {
		Code   int
		Holder lock.HolderInfo
	}
	if err := json.Unmarshal([]byte(out), &busy); err != nil || busy.Code != lock.ExitCodeBusy || busy.Holder.Owner != "builder" || stderr != "" {
		t.Fatalf("busy lock JSON: %s %s", out, stderr)
	}
	out, stderr = dispatchCoverageCLI(t, lock.ExitCodeBusy, "lock", "wait", "--repo", repo, "--timeout", "1ms", "--json", "build")
	var wait struct{ Status string }
	if err := json.Unmarshal([]byte(out), &wait); err != nil || wait.Status != "timeout" || stderr != "" {
		t.Fatalf("wait: %s %s", out, stderr)
	}
	out, _ = dispatchCoverageCLI(t, 0, "lock", "list", "--repo", repo)
	if !strings.Contains(out, `owner="builder"`) {
		t.Fatal(out)
	}
	out, _ = dispatchCoverageCLI(t, 0, "lock", "clean", "--repo", repo)
	if !strings.Contains(out, "Removed: 0, Skipped: 1") {
		t.Fatal(out)
	}
}

func newSandboxCoverageRepo(t *testing.T) string {
	t.Helper()
	// Clear repository overrides from Git hooks before initializing the fixture.
	for _, key := range []string{
		"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR",
		"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
		"GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
		"GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE", "GIT_NO_REPLACE_OBJECTS",
		"GIT_REPLACE_REF_BASE", "GIT_PREFIX", "GIT_SHALLOW_FILE",
	} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	return createTempGitRepo(t)
}

func dispatchCoverageCLI(t *testing.T, wantCode int, args ...string) (string, string) {
	t.Helper()
	var out, stderr bytes.Buffer
	if code := cli.Dispatch(context.Background(), args, nil, &out, &stderr); code != wantCode {
		t.Fatalf("%v exit %d, want %d: %s %s", args, code, wantCode, out.String(), stderr.String())
	}
	return out.String(), stderr.String()
}

func TestSandboxCLISyncConflict(t *testing.T) {
	repo := newSandboxCoverageRepo(t)
	dispatchCoverageCLI(t, 0, "sandbox", "create", "--repo", repo, "feature")
	worktree := filepath.Join(repo, ".worktrees", "feature")
	syncArgs := []string{"sandbox", "sync", "--repo", repo}
	out, _ := dispatchCoverageCLI(t, 0, append(syncArgs, "feature")...)
	if !strings.Contains(out, "already up to date") {
		t.Fatal(out)
	}
	const file = "internal/sample/sample.go"
	for _, dir := range []string{worktree, repo} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("package sample\n// "+dir+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runEvidenceGit(t, dir, "commit", "-am", "Change sample")
	}
	for _, keep := range []bool{false, true} {
		args := append(syncArgs, "--json")
		if keep {
			args = append(args, "--keep-conflict")
		}
		out, stderr := dispatchCoverageCLI(t, 1, append(args, "feature")...)
		var report sandbox.SyncReport
		if err := json.Unmarshal([]byte(out), &report); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stderr, sandbox.ErrSyncConflict.Error()) || report.Merged || report.ConflictKept != keep || !slices.Equal(report.ConflictFiles, []string{file}) {
			t.Fatalf("unexpected conflict report: %+v %s", report, stderr)
		}
		code, status, stderr := runCmd(t, worktree, "", "git", "status", "--porcelain")
		if code != 0 || (keep && !strings.Contains(status, "UU "+file)) || (!keep && status != "") {
			t.Fatalf("keep=%v, git status exit %d: %s %s", keep, code, status, stderr)
		}
	}
	out, stderr := dispatchCoverageCLI(t, 1, append(syncArgs, "--json", "feature")...)
	if out != "" || !strings.Contains(stderr, sandbox.ErrSyncDirty.Error()) {
		t.Fatalf("dirty sync: %s %s", out, stderr)
	}
}

func TestSandboxCLISyncArguments(t *testing.T) {
	repo := newSandboxCoverageRepo(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--unknown"}, "flag provided but not defined"},
		{nil, "missing sandbox name"},
		{[]string{"one", "two"}, "missing sandbox name"},
		{[]string{"../outside"}, sandbox.ErrInvalidName.Error()},
		{[]string{"missing"}, "does not exist"},
	} {
		out, stderr := dispatchCoverageCLI(t, 1, append([]string{"sandbox", "sync", "--repo", repo}, tc.args...)...)
		if out != "" || !strings.Contains(stderr, tc.want) {
			t.Errorf("%v: %s %s", tc.args, out, stderr)
		}
	}
	dispatchCoverageCLI(t, 0, "sandbox", "create", "--repo", repo, "feature")
	_, stderr := dispatchCoverageCLI(t, 1, "sandbox", "sync", "--repo", repo, "--base", "missing", "feature")
	if !strings.Contains(stderr, "missing") {
		t.Fatal(stderr)
	}
	if err := os.WriteFile(filepath.Join(repo, "new.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	runEvidenceGit(t, repo, "add", "new.txt")
	runEvidenceGit(t, repo, "commit", "-m", "Add file")
	out, _ := dispatchCoverageCLI(t, 0, "sandbox", "sync", "--repo", repo, "--base", "main", "feature")
	if !strings.Contains(out, "synced main into feature") {
		t.Fatal(out)
	}
}
