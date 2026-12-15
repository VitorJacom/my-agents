package e2ehook

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallRemoveOwnsOnlyCloneLocalHookSetting(t *testing.T) {
	repo := newHookRepo(t)
	installHookFixture(t, repo)
	if err := Install(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	if got := gitConfigFixture(t, repo, "--local", "--get", hooksPathKey); got != projectHooks {
		t.Fatalf("local hooksPath = %q, want %q", got, projectHooks)
	}
	if got := gitConfigFixture(t, repo, "--local", "--get", ownerKey); got != ownedValue {
		t.Fatalf("ownership marker = %q, want %q", got, ownedValue)
	}
	// Reinstall is idempotent only for the setting this command owns.
	if err := Install(context.Background(), repo); err != nil {
		t.Fatalf("idempotent install failed: %v", err)
	}
	if err := Remove(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	if _, err := gitConfigFixtureOptional(t, repo, "--local", "--get", hooksPathKey); err == nil {
		t.Fatal("local hooksPath remains after remove")
	}
	if _, err := gitConfigFixtureOptional(t, repo, "--local", "--get", ownerKey); err == nil {
		t.Fatal("ownership marker remains after remove")
	}
}

func TestInstallRefusesExistingLocalOrGlobalHooksPath(t *testing.T) {
	t.Run("local custom path", func(t *testing.T) {
		repo := newHookRepo(t)
		installHookFixture(t, repo)
		gitHook(t, repo, "config", "--local", hooksPathKey, "custom-hooks")
		if err := Install(context.Background(), repo); err == nil || !strings.Contains(err.Error(), "refusing to replace") {
			t.Fatalf("Install() error = %v, want refusal", err)
		}
		if got := gitConfigFixture(t, repo, "--local", "--get", hooksPathKey); got != "custom-hooks" {
			t.Fatalf("custom hooksPath changed to %q", got)
		}
	})
	t.Run("global custom path", func(t *testing.T) {
		repo := newHookRepo(t)
		installHookFixture(t, repo)
		globalConfig := filepath.Join(t.TempDir(), "gitconfig")
		t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
		gitHook(t, repo, "config", "--global", hooksPathKey, "global-hooks")
		if err := Install(context.Background(), repo); err == nil || !strings.Contains(err.Error(), "refusing to replace") {
			t.Fatalf("Install() error = %v, want refusal", err)
		}
		if _, err := gitConfigFixtureOptional(t, repo, "--local", "--get", hooksPathKey); err == nil {
			t.Fatal("Install() wrote a clone-local hooksPath over global config")
		}
	})
}

func TestRemoveLeavesPreexistingProjectHookPathUntouched(t *testing.T) {
	repo := newHookRepo(t)
	installHookFixture(t, repo)
	gitHook(t, repo, "config", "--local", hooksPathKey, projectHooks)
	if err := Install(context.Background(), repo); err == nil || !strings.Contains(err.Error(), "not installed by this command") {
		t.Fatalf("Install() error = %v, want ownership refusal", err)
	}
	if err := Remove(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	if got := gitConfigFixture(t, repo, "--local", "--get", hooksPathKey); got != projectHooks {
		t.Fatalf("preexisting project hooksPath was removed: %q", got)
	}
}

func TestInstallRejectsSymlinkedHookPaths(t *testing.T) {
	t.Run("hook directory", func(t *testing.T) {
		repo := newHookRepo(t)
		outside := t.TempDir()
		if err := os.WriteFile(filepath.Join(outside, "pre-push"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(repo, projectHooks)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if err := Install(context.Background(), repo); err == nil || !strings.Contains(err.Error(), "hook directory") {
			t.Fatalf("Install() error = %v, want symlinked hook directory rejection", err)
		}
	})
	t.Run("hook file", func(t *testing.T) {
		repo := newHookRepo(t)
		outside := t.TempDir()
		if err := os.WriteFile(filepath.Join(outside, "pre-push"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(repo, projectHooks), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "pre-push"), filepath.Join(repo, projectHooks, "pre-push")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if err := Install(context.Background(), repo); err == nil || !strings.Contains(err.Error(), "not an executable regular file") {
			t.Fatalf("Install() error = %v, want symlinked hook file rejection", err)
		}
	})
}

func TestInstallRejectsMissingOrNonExecutableHook(t *testing.T) {
	t.Run("missing directory", func(t *testing.T) {
		repo := newHookRepo(t)
		if err := Install(context.Background(), repo); err == nil || !strings.Contains(err.Error(), "hook directory is missing") {
			t.Fatalf("Install() error = %v, want missing directory", err)
		}
	})
	t.Run("missing file", func(t *testing.T) {
		repo := newHookRepo(t)
		if err := os.Mkdir(filepath.Join(repo, projectHooks), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := Install(context.Background(), repo); err == nil || !strings.Contains(err.Error(), "hook is missing") {
			t.Fatalf("Install() error = %v, want missing hook", err)
		}
	})
	t.Run("not executable", func(t *testing.T) {
		repo := newHookRepo(t)
		hook := filepath.Join(repo, projectHooks, "pre-push")
		if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Install(context.Background(), repo); err == nil || !strings.Contains(err.Error(), "not an executable regular file") {
			t.Fatalf("Install() error = %v, want non-executable rejection", err)
		}
	})
}

func TestInstallAndRemoveRejectInconsistentOwnershipMarkers(t *testing.T) {
	t.Run("install marker points elsewhere", func(t *testing.T) {
		repo := newHookRepo(t)
		installHookFixture(t, repo)
		gitHook(t, repo, "config", "--local", ownerKey, ownedValue)
		gitHook(t, repo, "config", "--local", hooksPathKey, "custom-hooks")
		if err := Install(context.Background(), repo); err == nil || !strings.Contains(err.Error(), "ownership marker exists") {
			t.Fatalf("Install() error = %v, want inconsistent marker failure", err)
		}
	})
	t.Run("remove unknown marker", func(t *testing.T) {
		repo := newHookRepo(t)
		gitHook(t, repo, "config", "--local", ownerKey, "someone-else")
		gitHook(t, repo, "config", "--local", hooksPathKey, projectHooks)
		if err := Remove(context.Background(), repo); err == nil || !strings.Contains(err.Error(), "unexpected local ownership marker") {
			t.Fatalf("Remove() error = %v, want unknown marker failure", err)
		}
		if got := gitConfigFixture(t, repo, "--local", "--get", hooksPathKey); got != projectHooks {
			t.Fatalf("Remove() altered hooksPath to %q", got)
		}
	})
	t.Run("remove changed path", func(t *testing.T) {
		repo := newHookRepo(t)
		gitHook(t, repo, "config", "--local", ownerKey, ownedValue)
		gitHook(t, repo, "config", "--local", hooksPathKey, "custom-hooks")
		if err := Remove(context.Background(), repo); err == nil || !strings.Contains(err.Error(), "ownership marker exists") {
			t.Fatalf("Remove() error = %v, want changed path failure", err)
		}
		if got := gitConfigFixture(t, repo, "--local", "--get", hooksPathKey); got != "custom-hooks" {
			t.Fatalf("Remove() altered hooksPath to %q", got)
		}
	})
}

func TestCanonicalRepoRootRequiresGitTopLevel(t *testing.T) {
	repo := newHookRepo(t)
	nested := filepath.Join(repo, "subdir")
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := canonicalRepoRoot(context.Background(), nested); err == nil || !strings.Contains(err.Error(), "top-level") {
		t.Fatalf("canonicalRepoRoot(nested) error = %v, want top-level failure", err)
	}
	if _, err := canonicalRepoRoot(context.Background(), t.TempDir()); err == nil {
		t.Fatal("canonicalRepoRoot(non-repo) unexpectedly succeeded")
	}
}

func installHookFixture(t *testing.T, repo string) {
	t.Helper()
	hook := filepath.Join(repo, filepath.FromSlash(projectHooks), "pre-push")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func gitConfigFixture(t *testing.T, repo string, args ...string) string {
	t.Helper()
	value, err := gitConfigFixtureOptional(t, repo, args...)
	if err != nil {
		t.Fatalf("git config %v: %v", args, err)
	}
	return value
}

func gitConfigFixtureOptional(t *testing.T, repo string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"config"}, args...)...)
	cmd.Dir = repo
	output, err := cmd.Output()
	return strings.TrimSpace(string(output)), err
}
