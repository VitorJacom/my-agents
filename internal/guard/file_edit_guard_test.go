package guard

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
	"time"
)

func initEmptyGitRepoWithoutHead(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-b", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v\n%s", err, string(out))
	}
	return dir
}

func initRepoWithDemoAndTest(t *testing.T) string {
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
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	run("init", "-b", "main")
	demoDir := filepath.Join(dir, "internal", "demo")
	if err := os.MkdirAll(demoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(demoDir, "demo.go"), []byte("package demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(demoDir, "demo_test.go"), []byte("package demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "chore: initial commit")
	return dir
}

func TestGoldenRule_RepoWithoutHead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("CheckGoldenRule allows with warning mentioning HEAD", func(t *testing.T) {
		t.Parallel()
		dir := initEmptyGitRepoWithoutHead(t)

		res, err := CheckGoldenRule(ctx, dir, "", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Allowed {
			t.Fatalf("expected Allowed=true, got false: %+v", res)
		}
		if res.Rule != "golden-rule" {
			t.Fatalf("Rule=%q, want golden-rule", res.Rule)
		}
		if !strings.Contains(res.Reason, "HEAD") {
			t.Fatalf("expected Reason to mention HEAD, got %q", res.Reason)
		}
	})

	t.Run("CheckProtectedFileEdit allows with warning mentioning HEAD", func(t *testing.T) {
		t.Parallel()
		dir := initEmptyGitRepoWithoutHead(t)

		res, err := CheckProtectedFileEdit(ctx, dir, "internal/demo/demo_test.go", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Allowed {
			t.Fatalf("expected Allowed=true, got false: %+v", res)
		}
		if res.Rule != "golden-rule" {
			t.Fatalf("Rule=%q, want golden-rule", res.Rule)
		}
		if !strings.Contains(res.Reason, "HEAD") {
			t.Fatalf("expected Reason to mention HEAD, got %q", res.Reason)
		}
	})

	t.Run("RunCLI runtime agy allows with WARN on stderr", func(t *testing.T) {
		t.Parallel()
		dir := initEmptyGitRepoWithoutHead(t)
		payload := `{"hookEventName":"PreToolUse","cwd":` + mustQuoteJSON(t, dir) + `,"toolCall":{"id":"c1","name":"run_command","args":{"CommandLine":"go test ./..."}}}`

		var stdout, stderr bytes.Buffer
		code := RunCLI(ctx, []string{"--golden-rule", "--runtime", "agy"}, strings.NewReader(payload), &stdout, &stderr)
		if code != ExitCodeOK {
			t.Fatalf("exit=%d, want 0; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		var dec struct {
			Decision string `json:"decision"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal agy stdout %q: %v", stdout.String(), err)
		}
		if dec.Decision != "allow" {
			t.Fatalf("decision=%q, want allow", dec.Decision)
		}
		if !strings.Contains(stderr.String(), "WARN [guard/golden-rule]") || !strings.Contains(stderr.String(), "HEAD") {
			t.Fatalf("expected WARN [guard/golden-rule] mentioning HEAD on stderr, got %q", stderr.String())
		}
	})

	t.Run("RunCLI runtime codex allows with WARN on stderr", func(t *testing.T) {
		t.Parallel()
		dir := initEmptyGitRepoWithoutHead(t)
		payload := `{"tool_name":"Bash","cwd":` + mustQuoteJSON(t, dir) + `,"tool_input":{"command":"go test ./..."}}`

		var stdout, stderr bytes.Buffer
		code := RunCLI(ctx, []string{"--golden-rule", "--runtime", "codex"}, strings.NewReader(payload), &stdout, &stderr)
		if code != ExitCodeOK {
			t.Fatalf("exit=%d, want 0; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		if strings.TrimSpace(stdout.String()) != "" {
			t.Fatalf("expected empty stdout on codex allow, got %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "WARN [guard/golden-rule]") || !strings.Contains(stderr.String(), "HEAD") {
			t.Fatalf("expected WARN [guard/golden-rule] mentioning HEAD on stderr, got %q", stderr.String())
		}
	})

	t.Run("RunCLI plain cli emits WARN on stderr and PASS on stdout", func(t *testing.T) {
		t.Parallel()
		dir := initEmptyGitRepoWithoutHead(t)

		var stdout, stderr bytes.Buffer
		code := RunCLI(ctx, []string{"--golden-rule", "--repo", dir}, nil, &stdout, &stderr)
		if code != ExitCodeOK {
			t.Fatalf("exit=%d, want 0; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), "PASS [guard/golden-rule]") {
			t.Fatalf("expected PASS on stdout, got %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "WARN [guard/golden-rule]") {
			t.Fatalf("expected WARN on stderr, got %q", stderr.String())
		}
	})
}

func TestCheckProtectedFileEdit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("editing tracked test file by relative path is denied", func(t *testing.T) {
		t.Parallel()
		dir := initRepoWithDemoAndTest(t)

		res, err := CheckProtectedFileEdit(ctx, dir, "internal/demo/demo_test.go", nil, 0)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Allowed {
			t.Fatalf("expected Allowed=false, got true: %+v", res)
		}
		if res.Rule != "golden-rule" {
			t.Fatalf("Rule=%q, want golden-rule", res.Rule)
		}
		if len(res.Violations) != 1 || res.Violations[0] != "internal/demo/demo_test.go" {
			t.Fatalf("Violations=%v, want [internal/demo/demo_test.go]", res.Violations)
		}
		if res.Reason == "" || res.Hint == "" {
			t.Fatalf("expected non-empty Reason and Hint, got %+v", res)
		}
	})

	t.Run("editing tracked test file by absolute path is denied", func(t *testing.T) {
		t.Parallel()
		dir := initRepoWithDemoAndTest(t)
		absTarget := filepath.Join(dir, "internal", "demo", "demo_test.go")

		res, err := CheckProtectedFileEdit(ctx, dir, absTarget, nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Allowed {
			t.Fatalf("expected Allowed=false for absolute path, got true: %+v", res)
		}
		if len(res.Violations) != 1 || res.Violations[0] != "internal/demo/demo_test.go" {
			t.Fatalf("Violations=%v, want [internal/demo/demo_test.go]", res.Violations)
		}
	})

	t.Run("creating brand-new untracked test file is allowed", func(t *testing.T) {
		t.Parallel()
		dir := initRepoWithDemoAndTest(t)

		res, err := CheckProtectedFileEdit(ctx, dir, "internal/demo/new_feature_test.go", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Allowed {
			t.Fatalf("expected Allowed=true for untracked new test file, got false: %+v", res)
		}
	})

	t.Run("editing non-protected production file is allowed", func(t *testing.T) {
		t.Parallel()
		dir := initRepoWithDemoAndTest(t)

		res, err := CheckProtectedFileEdit(ctx, dir, "internal/demo/demo.go", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Allowed {
			t.Fatalf("expected Allowed=true for production file, got false: %+v", res)
		}
	})

	t.Run("editing file outside repo by absolute path is allowed", func(t *testing.T) {
		t.Parallel()
		dir := initRepoWithDemoAndTest(t)

		res, err := CheckProtectedFileEdit(ctx, dir, "/tmp/outside_test.go", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Allowed {
			t.Fatalf("expected Allowed=true for file outside repo, got false: %+v", res)
		}
	})

	t.Run("editing file outside repo by relative traversal is allowed", func(t *testing.T) {
		t.Parallel()
		dir := initRepoWithDemoAndTest(t)

		res, err := CheckProtectedFileEdit(ctx, dir, "../outside_test.go", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Allowed {
			t.Fatalf("expected Allowed=true for relative traversal outside repo, got false: %+v", res)
		}
	})

	t.Run("non-git directory allows with warning reason", func(t *testing.T) {
		t.Parallel()
		nonGitDir := t.TempDir()

		res, err := CheckProtectedFileEdit(ctx, nonGitDir, "internal/demo/demo_test.go", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Allowed {
			t.Fatalf("expected Allowed=true for non-git dir, got false: %+v", res)
		}
		if !strings.Contains(res.Reason, "not a git repository") {
			t.Fatalf("expected non-git warning reason, got %q", res.Reason)
		}
	})

	t.Run("empty repoDir returns ErrInvalidInput", func(t *testing.T) {
		t.Parallel()
		_, err := CheckProtectedFileEdit(ctx, "   ", "internal/demo/demo_test.go", nil, 10*time.Second)
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("err=%v, want ErrInvalidInput", err)
		}
	})

	t.Run("empty targetPath returns ErrInvalidInput", func(t *testing.T) {
		t.Parallel()
		dir := initRepoWithDemoAndTest(t)
		_, err := CheckProtectedFileEdit(ctx, dir, "   ", nil, 10*time.Second)
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("err=%v, want ErrInvalidInput", err)
		}
	})
}

func TestRunCLI_RuntimeFileEditGoldenRule(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("AGY edit tracked test file denied with exit 0 and stderr", func(t *testing.T) {
		t.Parallel()
		dir := initRepoWithDemoAndTest(t)
		absTarget := filepath.Join(dir, "internal", "demo", "demo_test.go")

		for _, tc := range []struct {
			name   string
			target string
		}{
			{name: "relative", target: "internal/demo/demo_test.go"},
			{name: "absolute", target: absTarget},
		} {
			t.Run(tc.name, func(t *testing.T) {
				payload := `{"hookEventName":"PreToolUse","cwd":` + mustQuoteJSON(t, dir) + `,"toolCall":{"id":"e1","name":"edit_file","args":{"Path":` + mustQuoteJSON(t, tc.target) + `}}}`
				var stdout, stderr bytes.Buffer
				code := RunCLI(ctx, []string{"--golden-rule", "--runtime", "agy"}, strings.NewReader(payload), &stdout, &stderr)
				if code != ExitCodeOK {
					t.Fatalf("exit=%d, want 0; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
				}
				var dec struct {
					Decision string `json:"decision"`
					Reason   string `json:"reason"`
				}
				if err := json.Unmarshal(stdout.Bytes(), &dec); err != nil {
					t.Fatalf("unmarshal stdout %q: %v", stdout.String(), err)
				}
				if dec.Decision != "deny" || strings.TrimSpace(dec.Reason) == "" {
					t.Fatalf("expected deny with reason, got %+v", dec)
				}
				if !strings.Contains(stderr.String(), "FAIL [guard/golden-rule]") {
					t.Fatalf("expected FAIL [guard/golden-rule] on stderr, got %q", stderr.String())
				}
			})
		}
	})

	t.Run("Codex edit tracked test file blocked with exit 2 and stderr", func(t *testing.T) {
		t.Parallel()
		dir := initRepoWithDemoAndTest(t)
		absTarget := filepath.Join(dir, "internal", "demo", "demo_test.go")

		for _, tc := range []struct {
			name   string
			target string
		}{
			{name: "relative", target: "internal/demo/demo_test.go"},
			{name: "absolute", target: absTarget},
		} {
			t.Run(tc.name, func(t *testing.T) {
				payload := `{"tool_name":"edit_file","cwd":` + mustQuoteJSON(t, dir) + `,"tool_input":{"file_path":` + mustQuoteJSON(t, tc.target) + `}}`
				var stdout, stderr bytes.Buffer
				code := RunCLI(ctx, []string{"--golden-rule", "--runtime", "codex"}, strings.NewReader(payload), &stdout, &stderr)
				if code != 2 {
					t.Fatalf("exit=%d, want 2; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
				}
				var dec struct {
					Decision string `json:"decision"`
					Reason   string `json:"reason"`
				}
				if err := json.Unmarshal(stdout.Bytes(), &dec); err != nil {
					t.Fatalf("unmarshal stdout %q: %v", stdout.String(), err)
				}
				if dec.Decision != "block" || strings.TrimSpace(dec.Reason) == "" {
					t.Fatalf("expected block with reason, got %+v", dec)
				}
				if !strings.Contains(stderr.String(), "FAIL [guard/golden-rule]") {
					t.Fatalf("expected FAIL [guard/golden-rule] on stderr, got %q", stderr.String())
				}
			})
		}
	})

	t.Run("AGY write new untracked test file allowed", func(t *testing.T) {
		t.Parallel()
		dir := initRepoWithDemoAndTest(t)
		payload := `{"hookEventName":"PreToolUse","cwd":` + mustQuoteJSON(t, dir) + `,"toolCall":{"id":"w1","name":"write_file","args":{"Path":"internal/demo/new_feature_test.go"}}}`

		var stdout, stderr bytes.Buffer
		code := RunCLI(ctx, []string{"--golden-rule", "--runtime", "agy"}, strings.NewReader(payload), &stdout, &stderr)
		if code != ExitCodeOK {
			t.Fatalf("exit=%d, want 0; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		var dec struct {
			Decision string `json:"decision"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal stdout %q: %v", stdout.String(), err)
		}
		if dec.Decision != "allow" {
			t.Fatalf("decision=%q, want allow", dec.Decision)
		}
	})

	t.Run("Codex write new untracked test file allowed", func(t *testing.T) {
		t.Parallel()
		dir := initRepoWithDemoAndTest(t)
		payload := `{"tool_name":"write_file","cwd":` + mustQuoteJSON(t, dir) + `,"tool_input":{"path":"internal/demo/new_feature_test.go"}}`

		var stdout, stderr bytes.Buffer
		code := RunCLI(ctx, []string{"--golden-rule", "--runtime", "codex"}, strings.NewReader(payload), &stdout, &stderr)
		if code != ExitCodeOK {
			t.Fatalf("exit=%d, want 0; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		if strings.TrimSpace(stdout.String()) != "" {
			t.Fatalf("expected empty stdout on codex allow, got %q", stdout.String())
		}
	})

	t.Run("AGY edit non-protected production file allowed", func(t *testing.T) {
		t.Parallel()
		dir := initRepoWithDemoAndTest(t)
		payload := `{"hookEventName":"PreToolUse","cwd":` + mustQuoteJSON(t, dir) + `,"toolCall":{"id":"e2","name":"edit_file","args":{"Path":"internal/demo/demo.go"}}}`

		var stdout, stderr bytes.Buffer
		code := RunCLI(ctx, []string{"--golden-rule", "--runtime", "agy"}, strings.NewReader(payload), &stdout, &stderr)
		if code != ExitCodeOK {
			t.Fatalf("exit=%d, want 0; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		var dec struct {
			Decision string `json:"decision"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal stdout %q: %v", stdout.String(), err)
		}
		if dec.Decision != "allow" {
			t.Fatalf("decision=%q, want allow", dec.Decision)
		}
	})

	t.Run("AGY file edit error path with empty repo flag returns deny", func(t *testing.T) {
		t.Parallel()
		payload := `{"hookEventName":"PreToolUse","toolCall":{"id":"e3","name":"edit_file","args":{"Path":"internal/demo/demo_test.go"}}}`

		var stdout, stderr bytes.Buffer
		code := RunCLI(ctx, []string{"--golden-rule", "--runtime", "agy", "--repo", ""}, strings.NewReader(payload), &stdout, &stderr)
		if code != ExitCodeOK {
			t.Fatalf("exit=%d, want 0; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		var dec struct {
			Decision string `json:"decision"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal stdout %q: %v", stdout.String(), err)
		}
		if dec.Decision != "deny" {
			t.Fatalf("decision=%q, want deny", dec.Decision)
		}
		if !strings.Contains(stderr.String(), "FAIL [guard/golden-rule]") {
			t.Fatalf("expected FAIL [guard/golden-rule] on stderr, got %q", stderr.String())
		}
	})
}

func mustQuoteJSON(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal string %q: %v", s, err)
	}
	return string(b)
}
