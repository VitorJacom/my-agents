package e2ehook

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseRefUpdates(t *testing.T) {
	input := "refs/heads/feature aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa refs/heads/feature bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\n"
	updates, err := ParseRefUpdates(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 1 || updates[0].LocalRef != "refs/heads/feature" || updates[0].LocalSHA[:2] != "aa" || updates[0].RemoteSHA[:2] != "bb" {
		t.Fatalf("unexpected updates: %#v", updates)
	}
	if _, err := ParseRefUpdates(strings.NewReader("bad input\n")); !errors.Is(err, ErrInvalidPushInput) {
		t.Fatalf("invalid input error = %v, want ErrInvalidPushInput", err)
	}
}

func TestCheckPushExistingBranchAndProfileUnion(t *testing.T) {
	repo := newHookRepo(t)
	base := commitHookFile(t, repo, "README.md", "first\n", "initial")
	gitHook(t, repo, "update-ref", "refs/remotes/origin/main", base)
	target := commitHookFile(t, repo, "adapters/codex/hooks.json", "{}\n", "runtime hooks")
	var checked []string
	updates := []RefUpdate{
		{LocalRef: "refs/heads/feature", LocalSHA: target, RemoteRef: "refs/heads/feature", RemoteSHA: base},
		{LocalRef: "refs/tags/release", LocalSHA: target, RemoteRef: "refs/tags/release", RemoteSHA: zeroSHA(40)},
	}
	err := CheckPush(context.Background(), repo, "origin", updates, func(profile string) error {
		checked = append(checked, profile)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(checked) != 1 || checked[0] != RuntimeHooks {
		t.Fatalf("checked profiles = %v, want one runtime-hooks check", checked)
	}
}

func TestCheckPushNewBranchUsesRemoteDefaultMergeBase(t *testing.T) {
	repo := newHookRepo(t)
	base := commitHookFile(t, repo, "README.md", "first\n", "initial")
	gitHook(t, repo, "update-ref", "refs/remotes/origin/main", base)
	gitHook(t, repo, "checkout", "-b", "feature")
	target := commitHookFile(t, repo, "hooks.json", "{}\n", "add hooks")
	checked := false
	err := CheckPush(context.Background(), repo, "origin", []RefUpdate{{
		LocalRef: "refs/heads/feature", LocalSHA: target,
		RemoteRef: "refs/heads/feature", RemoteSHA: zeroSHA(40),
	}}, func(profile string) error {
		checked = true
		if profile != RuntimeHooks {
			t.Fatalf("profile = %q, want runtime-hooks", profile)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !checked {
		t.Fatal("new branch runtime profile was not checked")
	}
}

func TestCheckPushTagUsesRemoteDefaultMergeBase(t *testing.T) {
	repo := newHookRepo(t)
	base := commitHookFile(t, repo, "README.md", "first\n", "initial")
	gitHook(t, repo, "update-ref", "refs/remotes/origin/main", base)
	target := commitHookFile(t, repo, "hooks.json", "{}\n", "add hooks")
	checked := false
	err := CheckPush(context.Background(), repo, "origin", []RefUpdate{{
		LocalRef: "refs/tags/release", LocalSHA: target,
		RemoteRef: "refs/tags/release", RemoteSHA: zeroSHA(40),
	}}, func(profile string) error {
		checked = true
		if profile != RuntimeHooks {
			t.Fatalf("profile = %q, want runtime-hooks", profile)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !checked {
		t.Fatal("tag pointing to source changes did not require runtime-hooks profile")
	}
}

func TestCheckPushNewBranchFailsWithoutFetchedDefault(t *testing.T) {
	repo := newHookRepo(t)
	gitHook(t, repo, "checkout", "-b", "feature")
	target := commitHookFile(t, repo, "hooks.json", "{}\n", "add hooks")
	err := CheckPush(context.Background(), repo, "origin", []RefUpdate{{
		LocalRef: "refs/heads/feature", LocalSHA: target,
		RemoteRef: "refs/heads/feature", RemoteSHA: zeroSHA(40),
	}}, func(string) error {
		t.Fatal("new branch without remote default reached evidence checker")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "cannot identify a fetched default branch") {
		t.Fatalf("error = %v, want missing fetched default failure", err)
	}
}

func TestCheckPushDeletionAndAuxiliaryRefSkip(t *testing.T) {
	repo := newHookRepo(t)
	base := gitHook(t, repo, "rev-parse", "HEAD")
	called := false
	err := CheckPush(context.Background(), repo, "origin", []RefUpdate{
		{LocalRef: "refs/heads/deleted", LocalSHA: zeroSHA(40), RemoteRef: "refs/heads/deleted", RemoteSHA: base},
		{LocalRef: "refs/notes/commits", LocalSHA: base, RemoteRef: "refs/notes/commits", RemoteSHA: zeroSHA(40)},
	}, func(string) error { called = true; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("deletion or auxiliary ref unexpectedly required profile evidence")
	}
}

func TestCheckPushRequiresAgentWorkflowEvidenceAndUnrelatedTarget(t *testing.T) {
	t.Run("agent workflow evidence is required", func(t *testing.T) {
		repo := newHookRepo(t)
		base := gitHook(t, repo, "rev-parse", "HEAD")
		target := commitHookFile(t, repo, "agents/new/agent.md", "role\n", "add agent")
		checked := ""
		err := CheckPush(context.Background(), repo, "origin", []RefUpdate{{LocalRef: "refs/heads/feature", LocalSHA: target, RemoteRef: "refs/heads/feature", RemoteSHA: base}}, func(profile string) error {
			checked = profile
			return errors.New("missing evidence")
		})
		if checked != AgentWorkflow {
			t.Fatalf("checked profile = %q, want %q", checked, AgentWorkflow)
		}
		if err == nil || !strings.Contains(err.Error(), AgentWorkflow) || !strings.Contains(err.Error(), "PROFILE=agent-workflow") {
			t.Fatalf("error = %v, want missing agent-workflow evidence and run command", err)
		}
	})
	t.Run("target must be current exact commit", func(t *testing.T) {
		repo := newHookRepo(t)
		base := commitHookFile(t, repo, "README.md", "first\n", "initial")
		target := commitHookFile(t, repo, "hooks.json", "{}\n", "runtime hooks")
		current := commitHookFile(t, repo, "README.md", "later\n", "later commit")
		if current == target {
			t.Fatal("fixture commits unexpectedly match")
		}
		err := CheckPush(context.Background(), repo, "origin", []RefUpdate{{LocalRef: "refs/heads/feature", LocalSHA: target, RemoteRef: "refs/heads/feature", RemoteSHA: base}}, func(string) error {
			t.Fatal("mismatched target reached evidence checker")
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "not current HEAD") {
			t.Fatalf("error = %v, want mismatched target failure", err)
		}
	})
}

func TestCheckPushFailsClosedWithoutMergeBase(t *testing.T) {
	repo := newHookRepo(t)
	base := gitHook(t, repo, "rev-parse", "HEAD")
	gitHook(t, repo, "update-ref", "refs/remotes/origin/main", base)
	gitHook(t, repo, "checkout", "--orphan", "orphan")
	gitHook(t, repo, "rm", "-rf", ".")
	writeHookFile(t, repo, "adapters/codex/hooks.json", "{}\n")
	gitHook(t, repo, "add", "-A")
	gitHook(t, repo, "commit", "-m", "unrelated root")
	target := gitHook(t, repo, "rev-parse", "HEAD")
	err := CheckPush(context.Background(), repo, "origin", []RefUpdate{{LocalRef: "refs/heads/orphan", LocalSHA: target, RemoteRef: "refs/heads/orphan", RemoteSHA: zeroSHA(40)}}, func(string) error {
		t.Fatal("unrelated history reached evidence checker")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "no merge base") {
		t.Fatalf("error = %v, want no merge base failure", err)
	}
}

func TestCheckPushDocsDoNotRequireEvidenceAndCheckerFailureBlocks(t *testing.T) {
	t.Run("docs-only", func(t *testing.T) {
		repo := newHookRepo(t)
		base := commitHookFile(t, repo, "README.md", "first\n", "initial")
		target := commitHookFile(t, repo, "docs/guide.md", "guide\n", "docs")
		if err := CheckPush(context.Background(), repo, "origin", []RefUpdate{{LocalRef: "refs/heads/docs", LocalSHA: target, RemoteRef: "refs/heads/docs", RemoteSHA: base}}, func(string) error {
			t.Fatal("docs-only update invoked evidence checker")
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("missing evidence", func(t *testing.T) {
		repo := newHookRepo(t)
		base := commitHookFile(t, repo, "README.md", "first\n", "initial")
		target := commitHookFile(t, repo, "hooks.json", "{}\n", "runtime hooks")
		err := CheckPush(context.Background(), repo, "origin", []RefUpdate{{LocalRef: "refs/heads/feature", LocalSHA: target, RemoteRef: "refs/heads/feature", RemoteSHA: base}}, func(profile string) error {
			return errors.New("synthetic stale evidence for " + profile)
		})
		if err == nil || !strings.Contains(err.Error(), "no fresh evidence") {
			t.Fatalf("CheckPush() error = %v, want missing evidence", err)
		}
	})
}

func TestCheckPushRejectsInvalidRepositoryAndCommitRefs(t *testing.T) {
	t.Run("not a repo", func(t *testing.T) {
		if err := CheckPush(context.Background(), t.TempDir(), "origin", nil, func(string) error { return nil }); err == nil {
			t.Fatal("CheckPush(non-repo) unexpectedly succeeded")
		}
	})
	t.Run("invalid target", func(t *testing.T) {
		repo := newHookRepo(t)
		err := CheckPush(context.Background(), repo, "origin", []RefUpdate{{LocalRef: "refs/heads/x", LocalSHA: "bad", RemoteRef: "refs/heads/x", RemoteSHA: zeroSHA(40)}}, func(string) error { return nil })
		if err == nil || !strings.Contains(err.Error(), "cannot resolve pushed ref") {
			t.Fatalf("CheckPush(invalid target) error = %v", err)
		}
	})
	t.Run("invalid previous target", func(t *testing.T) {
		repo := newHookRepo(t)
		target := gitHook(t, repo, "rev-parse", "HEAD")
		err := CheckPush(context.Background(), repo, "origin", []RefUpdate{{LocalRef: "refs/heads/x", LocalSHA: target, RemoteRef: "refs/heads/x", RemoteSHA: "bad"}}, func(string) error { return nil })
		if err == nil || !strings.Contains(err.Error(), "cannot resolve previous commit") {
			t.Fatalf("CheckPush(invalid previous target) error = %v", err)
		}
	})
}

func TestGitHelpersRejectBadArgumentsAndZeroSHA(t *testing.T) {
	if _, err := changedPaths(context.Background(), t.TempDir(), "bad", "bad"); err == nil {
		t.Fatal("changedPaths with invalid refs unexpectedly succeeded")
	}
	if _, err := runGit(context.Background(), t.TempDir(), "rev-parse", "HEAD"); err == nil {
		t.Fatal("runGit outside a repo unexpectedly succeeded")
	}
	if isZeroSHA(strings.Repeat("0", 39)) || isZeroSHA("0000") || isZeroSHA(strings.Repeat("0", 64)+"0") {
		t.Fatal("isZeroSHA accepted an unsupported hash length")
	}
}

func TestCheckPushRenameOutOfRuntimePathStillRequiresRuntimeProfile(t *testing.T) {
	repo := newHookRepo(t)
	base := commitHookFile(t, repo, "adapters/codex/hooks.json", "{}\n", "add hook")
	target := commitHookDeleteAndAdd(t, repo, "adapters/codex/hooks.json", "docs/old-hook.json", "{}\n", "rename hook")
	checked := false
	err := CheckPush(context.Background(), repo, "origin", []RefUpdate{{LocalRef: "refs/heads/feature", LocalSHA: target, RemoteRef: "refs/heads/feature", RemoteSHA: base}}, func(profile string) error {
		checked = profile == RuntimeHooks
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !checked {
		t.Fatal("renamed runtime hook did not require runtime-hooks profile")
	}
}

func newHookRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	gitHook(t, repo, "init", "-b", "main")
	gitHook(t, repo, "config", "user.name", "E2E Hook Test")
	gitHook(t, repo, "config", "user.email", "hook@example.invalid")
	writeHookFile(t, repo, "README.md", "fixture\n")
	gitHook(t, repo, "add", "README.md")
	gitHook(t, repo, "commit", "-m", "initial")
	return repo
}

func commitHookFile(t *testing.T, repo, name, content, message string) string {
	t.Helper()
	writeHookFile(t, repo, name, content)
	gitHook(t, repo, "add", "-A")
	gitHook(t, repo, "commit", "-m", message)
	return gitHook(t, repo, "rev-parse", "HEAD")
}

func commitHookDeleteAndAdd(t *testing.T, repo, oldName, newName, content, message string) string {
	t.Helper()
	if err := os.Remove(filepath.Join(repo, filepath.FromSlash(oldName))); err != nil {
		t.Fatal(err)
	}
	writeHookFile(t, repo, newName, content)
	gitHook(t, repo, "add", "-A")
	gitHook(t, repo, "commit", "-m", message)
	return gitHook(t, repo, "rev-parse", "HEAD")
}

func writeHookFile(t *testing.T, repo, name, content string) {
	t.Helper()
	file := filepath.Join(repo, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func gitHook(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = repo
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func zeroSHA(length int) string { return strings.Repeat("0", length) }
