package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestE2EEvidenceCLI(t *testing.T) {
	repo := t.TempDir()
	runEvidenceGit(t, repo, "init", "-q")
	runEvidenceGit(t, repo, "config", "user.name", "CLI Test")
	runEvidenceGit(t, repo, "config", "user.email", "cli@example.invalid")
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".aidd/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "source.txt"), []byte("source\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runEvidenceGit(t, repo, "add", ".gitignore", "source.txt")
	runEvidenceGit(t, repo, "commit", "-m", "initial")

	t.Run("unsupported profile", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runE2EEvidenceCLI(context.Background(), []string{"run", "--profile", "unknown-profile", "--repo", repo}, strings.NewReader(""), &stdout, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "unsupported profile") {
			t.Fatalf("run = %d, stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})

	t.Run("missing evidence", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runE2EEvidenceCLI(context.Background(), []string{"check", "--profile", "runtime-hooks", "--repo", repo}, strings.NewReader(""), &stdout, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "no passing evidence") {
			t.Fatalf("check = %d, stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})

	t.Run("cannot record without running e2e", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runE2EEvidenceCLI(context.Background(), []string{"record", "--profile", "runtime-hooks", "--repo", repo}, strings.NewReader(""), &stdout, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), "Usage:") {
			t.Fatalf("record = %d, stdout=%q stderr=%q; wanted removed action", code, stdout.String(), stderr.String())
		}
	})
}

func TestLiveE2EEnvironmentForcesStrictMode(t *testing.T) {
	got := liveE2EEnvironment([]string{"PATH=/bin", "AIDD_E2E_LIVE=0", "AIDD_E2E_STRICT=0", "OTHER=value"})
	want := []string{"PATH=/bin", "OTHER=value", "AIDD_E2E_LIVE=1", "AIDD_E2E_STRICT=1"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("liveE2EEnvironment() = %v, want %v", got, want)
	}
}

func runEvidenceGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}
