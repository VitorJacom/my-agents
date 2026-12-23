package doctor

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRunCLI_HelpReturnsZero(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := RunCLI(context.Background(), []string{"--help"}, bytes.NewReader(nil), &out, &errBuf)
	if code != 0 {
		t.Fatalf("RunCLI(--help) = %d, want 0", code)
	}
}

func TestRun_FromSubdirectoryResolvesRepoRoot(t *testing.T) {
	repo := t.TempDir()
	cmd := exec.Command("git", "init", repo)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v (%s)", err, out)
	}
	if err := os.WriteFile(filepath.Join(repo, ".mya.json"), []byte(`{"approval_mode":"chat"}`), 0o644); err != nil {
		t.Fatalf("write .mya.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "PROJECT_CONTEXT.md"), []byte("# Context\n"), 0o644); err != nil {
		t.Fatalf("write PROJECT_CONTEXT.md: %v", err)
	}
	sub := filepath.Join(repo, "internal", "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}

	report := Run(context.Background(), Options{
		RepoDir: sub,
		HomeDir: t.TempDir(),
		LookPath: func(string) (string, error) {
			return "/usr/local/bin/mya", nil
		},
	})
	for _, c := range report.Checks {
		if (c.Name == "project-config" || c.Name == "project-context") && c.Status != StatusPass {
			t.Errorf("expected %s to pass from subdirectory, got %s (%s)", c.Name, c.Status, c.Message)
		}
	}
}
