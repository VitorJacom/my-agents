package doctor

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

func initTempGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command("git", "init", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v\n%s", err, out)
	}
	return dir
}

func findCheck(t *testing.T, r Report, name string) CheckResult {
	t.Helper()
	for _, c := range r.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("check %q not found in report: %+v", name, r.Checks)
	return CheckResult{}
}

func TestRunHealthyRepo(t *testing.T) {
	repo := initTempGitRepo(t)
	home := t.TempDir()

	if err := os.WriteFile(filepath.Join(repo, ".mya.json"), []byte(`{"allowed_commands":["git"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "PROJECT_CONTEXT.md"), []byte("# Context\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hookDir := filepath.Join(home, ".gemini", "config", "plugins", "my-agents")
	if err := os.MkdirAll(hookDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hookDir, "hooks.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}

	report := Run(context.Background(), Options{
		RepoDir: repo,
		HomeDir: home,
		LookPath: func(file string) (string, error) {
			return "/usr/local/bin/" + file, nil
		},
	})

	if !report.OK {
		t.Fatalf("expected OK=true, got report: %+v", report)
	}
	for _, c := range report.Checks {
		if c.Status != StatusPass {
			t.Errorf("expected check %q to pass, got %q (%s)", c.Name, c.Status, c.Message)
		}
	}
}

func TestRunInvalidProjectConfig(t *testing.T) {
	repo := initTempGitRepo(t)
	home := t.TempDir()

	if err := os.WriteFile(filepath.Join(repo, ".mya.json"), []byte(`{invalid json`), 0o644); err != nil {
		t.Fatal(err)
	}

	report := Run(context.Background(), Options{
		RepoDir: repo,
		HomeDir: home,
		LookPath: func(string) (string, error) {
			return "", errors.New("not found")
		},
	})

	if report.OK {
		t.Fatalf("expected OK=false when .mya.json is invalid")
	}
	cfg := findCheck(t, report, "project-config")
	if cfg.Status != StatusFail {
		t.Fatalf("expected project-config fail, got %s", cfg.Status)
	}
	if cfg.FixCmd == "" {
		t.Fatalf("expected non-empty fix_cmd for failed project-config")
	}
}

func TestRunNonGitRepo(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()

	report := Run(context.Background(), Options{
		RepoDir: dir,
		HomeDir: home,
		LookPath: func(file string) (string, error) {
			return "/usr/local/bin/" + file, nil
		},
	})

	if report.OK {
		t.Fatalf("expected OK=false for non-git directory")
	}
	gc := findCheck(t, report, "git-repo")
	if gc.Status != StatusFail {
		t.Fatalf("expected git-repo fail, got %s", gc.Status)
	}
	if gc.FixCmd != "git init" {
		t.Fatalf("expected fix_cmd 'git init', got %q", gc.FixCmd)
	}
}

func TestRunCLIMissingConfigJSONAndQuiet(t *testing.T) {
	repo := initTempGitRepo(t)

	var out, errBuf bytes.Buffer
	code := RunCLI(context.Background(), []string{"--repo", repo, "--json"}, nil, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 for warnings-only repo, got %d (stderr: %s)", code, errBuf.String())
	}

	var report Report
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("expected valid JSON output, got error: %v\n%s", err, out.String())
	}
	if !report.OK {
		t.Fatalf("expected OK=true in JSON report")
	}

	out.Reset()
	errBuf.Reset()
	code = RunCLI(context.Background(), []string{"--repo", repo, "--quiet"}, nil, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 with --quiet, got %d", code)
	}
	if strings.Contains(out.String(), "[PASS]") {
		t.Fatalf("expected --quiet to suppress [PASS] lines, got:\n%s", out.String())
	}
}

func TestRunCLIFailExitCodeAndJSON(t *testing.T) {
	dir := t.TempDir()

	var out, errBuf bytes.Buffer
	code := RunCLI(context.Background(), []string{"--repo", dir, "--json"}, nil, &out, &errBuf)
	if code != 1 {
		t.Fatalf("expected exit 1 for non-git dir, got %d", code)
	}

	var report Report
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("expected valid JSON even on failure, got error: %v\n%s", err, out.String())
	}
	if report.OK {
		t.Fatalf("expected OK=false in JSON report")
	}
}
