package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	run("init")
	if err := os.WriteFile(filepath.Join(dir, "sample_test.go"), []byte("package sample\n"), 0o644); err != nil {
		t.Fatalf("write sample_test.go: %v", err)
	}
	run("add", "sample_test.go")
	run("commit", "-m", "initial commit")

	return dir
}

func TestRunCLI_RuntimeAdapter_SafeCommandAllow(t *testing.T) {
	t.Run("agy", func(t *testing.T) {
		payload := `{"hookEventName":"PreToolUse","cwd":"/tmp","toolCall":{"id":"tc1","name":"run_command","args":{"CommandLine":"go test ./..."}}}`
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--runtime", "agy"}, strings.NewReader(payload), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
		}
		if stderr.Len() != 0 {
			t.Fatalf("expected empty stderr, got %q", stderr.String())
		}
		var resp map[string]string
		if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
			t.Fatalf("invalid JSON stdout %q: %v", stdout.String(), err)
		}
		if resp["decision"] != "allow" {
			t.Fatalf("expected decision=allow, got %+v", resp)
		}
	})

	t.Run("codex", func(t *testing.T) {
		payload := `{"tool_name":"Bash","tool_input":{"command":"go test ./..."},"cwd":"/tmp"}`
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--runtime", "codex"}, strings.NewReader(payload), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected empty stdout for codex allow, got %q", stdout.String())
		}
		if stderr.Len() != 0 {
			t.Fatalf("expected empty stderr, got %q", stderr.String())
		}
	})
}

func TestRunCLI_RuntimeAdapter_DangerousCommandDenyBlock(t *testing.T) {
	t.Run("agy", func(t *testing.T) {
		payload := `{"hookEventName":"PreToolUse","cwd":"/tmp","toolCall":{"id":"tc2","name":"run_command","args":{"CommandLine":"rm -rf /"}}}`
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--runtime", "agy"}, strings.NewReader(payload), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit 0 for AGY deny, got %d", code)
		}
		if !strings.Contains(stderr.String(), "FAIL [guard/destructive-fs]") {
			t.Fatalf("expected diagnostic on stderr, got %q", stderr.String())
		}
		var resp map[string]string
		if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
			t.Fatalf("invalid JSON stdout %q: %v", stdout.String(), err)
		}
		if resp["decision"] != "deny" {
			t.Fatalf("expected decision=deny, got %+v", resp)
		}
		if strings.TrimSpace(resp["reason"]) == "" {
			t.Fatalf("expected non-empty reason in AGY deny response")
		}
	})

	t.Run("codex", func(t *testing.T) {
		payload := `{"tool_name":"Bash","tool_input":{"command":"git push --force origin main"},"cwd":"/tmp"}`
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--runtime", "codex"}, strings.NewReader(payload), &stdout, &stderr)
		if code != 2 {
			t.Fatalf("expected exit 2 for Codex block, got %d", code)
		}
		if !strings.Contains(stderr.String(), "FAIL [guard/git-force-push]") {
			t.Fatalf("expected diagnostic on stderr, got %q", stderr.String())
		}
		var resp map[string]string
		if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
			t.Fatalf("invalid JSON stdout %q: %v", stdout.String(), err)
		}
		if resp["decision"] != "block" {
			t.Fatalf("expected decision=block, got %+v", resp)
		}
		if strings.TrimSpace(resp["reason"]) == "" {
			t.Fatalf("expected non-empty reason in Codex block response")
		}
	})
}

func TestRunCLI_RuntimeAdapter_MalformedOrEmptyStdinFailsClosed(t *testing.T) {
	cases := []struct {
		name     string
		runtime  string
		input    string
		wantCode int
		wantDec  string
	}{
		{name: "agy_empty", runtime: "agy", input: "", wantCode: 0, wantDec: "deny"},
		{name: "agy_malformed", runtime: "agy", input: "{not-json", wantCode: 0, wantDec: "deny"},
		{name: "codex_empty", runtime: "codex", input: "", wantCode: 2, wantDec: "block"},
		{name: "codex_malformed", runtime: "codex", input: "{not-json", wantCode: 2, wantDec: "block"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := RunCLI(context.Background(), []string{"--runtime", tc.runtime}, strings.NewReader(tc.input), &stdout, &stderr)
			if code != tc.wantCode {
				t.Fatalf("expected exit %d, got %d", tc.wantCode, code)
			}
			if !strings.Contains(stderr.String(), "FAIL [guard/hook-input]") {
				t.Fatalf("expected hook-input error on stderr, got %q", stderr.String())
			}
			var resp map[string]string
			if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
				t.Fatalf("invalid JSON stdout %q: %v", stdout.String(), err)
			}
			if resp["decision"] != tc.wantDec {
				t.Fatalf("expected decision=%q, got %+v", tc.wantDec, resp)
			}
		})
	}
}

func TestRunCLI_RuntimeAdapter_GoldenRuleWithCWD(t *testing.T) {
	cleanRepo := initTestGitRepo(t)
	tamperedRepo := initTestGitRepo(t)
	if err := os.WriteFile(filepath.Join(tamperedRepo, "sample_test.go"), []byte("package sample\n// tampered\n"), 0o644); err != nil {
		t.Fatalf("tamper sample_test.go: %v", err)
	}
	nonGitDir := t.TempDir()

	agyPayload := func(cwd string) string {
		return fmt.Sprintf(`{"hookEventName":"PreToolUse","cwd":%q,"toolCall":{"id":"tc3","name":"run_command","args":{"CommandLine":"go test ./..."}}}`, cwd)
	}
	codexPayload := func(cwd string) string {
		return fmt.Sprintf(`{"tool_name":"Bash","tool_input":{"command":"go test ./..."},"cwd":%q}`, cwd)
	}

	t.Run("agy_clean_repo_allows", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--golden-rule", "--runtime", "agy"}, strings.NewReader(agyPayload(cleanRepo)), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
		}
		var resp map[string]string
		if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
			t.Fatalf("invalid JSON stdout %q: %v", stdout.String(), err)
		}
		if resp["decision"] != "allow" {
			t.Fatalf("expected decision=allow, got %+v", resp)
		}
	})

	t.Run("codex_clean_repo_allows", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--golden-rule", "--runtime", "codex"}, strings.NewReader(codexPayload(cleanRepo)), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected empty stdout for codex allow, got %q", stdout.String())
		}
	})

	t.Run("agy_tampered_test_denies", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--golden-rule", "--runtime", "agy"}, strings.NewReader(agyPayload(tamperedRepo)), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit 0 for AGY deny, got %d", code)
		}
		if !strings.Contains(stderr.String(), "FAIL [guard/golden-rule]") {
			t.Fatalf("expected golden-rule stderr diagnostic, got %q", stderr.String())
		}
		var resp map[string]string
		if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
			t.Fatalf("invalid JSON stdout %q: %v", stdout.String(), err)
		}
		if resp["decision"] != "deny" {
			t.Fatalf("expected decision=deny, got %+v", resp)
		}
	})

	t.Run("codex_tampered_test_blocks", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--golden-rule", "--runtime", "codex"}, strings.NewReader(codexPayload(tamperedRepo)), &stdout, &stderr)
		if code != 2 {
			t.Fatalf("expected exit 2 for Codex block, got %d", code)
		}
		if !strings.Contains(stderr.String(), "FAIL [guard/golden-rule]") {
			t.Fatalf("expected golden-rule stderr diagnostic, got %q", stderr.String())
		}
		var resp map[string]string
		if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
			t.Fatalf("invalid JSON stdout %q: %v", stdout.String(), err)
		}
		if resp["decision"] != "block" {
			t.Fatalf("expected decision=block, got %+v", resp)
		}
	})

	t.Run("agy_non_git_dir_skips_with_warning", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--golden-rule", "--runtime", "agy"}, strings.NewReader(agyPayload(nonGitDir)), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit 0 for AGY non-git skip, got %d (stderr=%q)", code, stderr.String())
		}
		errOut := stderr.String()
		if !strings.Contains(errOut, "WARN [guard/golden-rule]") || !strings.Contains(errOut, "not a git repository") {
			t.Fatalf("expected concise non-git warning on stderr, got %q", errOut)
		}
		if strings.Contains(errOut, "usage: git diff") || strings.Contains(errOut, "--no-index") {
			t.Fatalf("stderr should not leak git diff usage text, got %q", errOut)
		}
		var resp map[string]string
		if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
			t.Fatalf("invalid JSON stdout %q: %v", stdout.String(), err)
		}
		if resp["decision"] != "allow" {
			t.Fatalf("expected decision=allow, got %+v", resp)
		}
	})

	t.Run("codex_non_git_dir_skips_with_warning", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--golden-rule", "--runtime", "codex"}, strings.NewReader(codexPayload(nonGitDir)), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit 0 for Codex non-git skip, got %d (stderr=%q)", code, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected empty stdout for Codex allow, got %q", stdout.String())
		}
		errOut := stderr.String()
		if !strings.Contains(errOut, "WARN [guard/golden-rule]") || !strings.Contains(errOut, "not a git repository") {
			t.Fatalf("expected concise non-git warning on stderr, got %q", errOut)
		}
		if strings.Contains(errOut, "usage: git diff") || strings.Contains(errOut, "--no-index") {
			t.Fatalf("stderr should not leak git diff usage text, got %q", errOut)
		}
	})
}

func TestRunCLI_RuntimeAdapter_UnsupportedRuntime(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunCLI(context.Background(), []string{"--runtime", "unknown"}, strings.NewReader(`{}`), &stdout, &stderr)
	if code != ExitCodeBlocked {
		t.Fatalf("expected exit %d, got %d", ExitCodeBlocked, code)
	}
	if !strings.Contains(stderr.String(), "unsupported runtime") {
		t.Fatalf("expected unsupported runtime error on stderr, got %q", stderr.String())
	}
}
