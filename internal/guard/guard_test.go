package guard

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

func TestCheckCommand(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		command   string
		wantAllow bool
		wantRule  string
	}{
		// Happy paths
		{name: "empty command", command: "   ", wantAllow: true, wantRule: "command-safety"},
		{name: "safe go test", command: "go test -race -cover ./...", wantAllow: true, wantRule: "command-safety"},
		{name: "safe project rm", command: "rm -rf ./bin/aidd", wantAllow: true, wantRule: "command-safety"},
		{name: "safe feature branch push", command: "git push origin refactor/v2-harness", wantAllow: true, wantRule: "command-safety"},

		// Failure modes / blocked commands
		{name: "rm rf root", command: "rm -rf /", wantAllow: false, wantRule: "destructive-fs"},
		{name: "rm fr home", command: "rm -fr $HOME", wantAllow: false, wantRule: "destructive-fs"},
		{name: "rm rf parent", command: "echo ok && rm -rf ..", wantAllow: false, wantRule: "destructive-fs"},
		{name: "mkfs command", command: "mkfs.ext4 /dev/sda1", wantAllow: false, wantRule: "destructive-fs"},
		{name: "dd overwrite", command: "dd if=/dev/zero of=/dev/sda", wantAllow: false, wantRule: "destructive-fs"},
		{name: "fork bomb", command: ":(){ :|:& };:", wantAllow: false, wantRule: "destructive-fs"},
		{name: "cat ssh key", command: "cat ~/.ssh/id_ed25519", wantAllow: false, wantRule: "secret-exposure"},
		{name: "grep aws credentials", command: "grep secret ~/.aws/credentials", wantAllow: false, wantRule: "secret-exposure"},
		{name: "git push force flag", command: "git push --force origin feat/x", wantAllow: false, wantRule: "git-force-push"},
		{name: "git push -f", command: "git push origin feat/x -f", wantAllow: false, wantRule: "git-force-push"},
		{name: "git push main", command: "git push origin main", wantAllow: false, wantRule: "git-push-protected-branch"},
		{name: "git push HEAD:master", command: "git push -u origin HEAD:master", wantAllow: false, wantRule: "git-push-protected-branch"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := CheckCommand(tc.command)
			if got.Allowed != tc.wantAllow {
				t.Fatalf("CheckCommand(%q) Allowed=%v, want %v (reason=%q)", tc.command, got.Allowed, tc.wantAllow, got.Reason)
			}
			if got.Rule != tc.wantRule {
				t.Fatalf("CheckCommand(%q) Rule=%q, want %q", tc.command, got.Rule, tc.wantRule)
			}
			if !tc.wantAllow && (got.Reason == "" || got.Hint == "") {
				t.Fatalf("expected non-empty Reason and Hint for blocked command %q", tc.command)
			}
		})
	}
}

func TestExtractCommandFromHookJSON(t *testing.T) {
	t.Parallel()

	t.Run("nil reader", func(t *testing.T) {
		cmd, err := ExtractCommandFromHookJSON(nil)
		if err != nil || cmd != "" {
			t.Fatalf("got (%q, %v), want empty nil", cmd, err)
		}
	})

	t.Run("empty stdin", func(t *testing.T) {
		cmd, err := ExtractCommandFromHookJSON(strings.NewReader("  \n"))
		if err != nil || cmd != "" {
			t.Fatalf("got (%q, %v), want empty nil", cmd, err)
		}
	})

	t.Run("CommandLine top-level", func(t *testing.T) {
		cmd, err := ExtractCommandFromHookJSON(strings.NewReader(`{"CommandLine":"go test ./..."}`))
		if err != nil || cmd != "go test ./..." {
			t.Fatalf("got (%q, %v), want go test ./...", cmd, err)
		}
	})

	t.Run("nested tool_input command", func(t *testing.T) {
		cmd, err := ExtractCommandFromHookJSON(strings.NewReader(`{"tool_input":{"command":"rm -rf /"}}`))
		if err != nil || cmd != "rm -rf /" {
			t.Fatalf("got (%q, %v), want rm -rf /", cmd, err)
		}
	})

	t.Run("invalid JSON fails closed", func(t *testing.T) {
		_, err := ExtractCommandFromHookJSON(strings.NewReader(`{not-json`))
		if err == nil {
			t.Fatal("expected error for malformed JSON, got nil")
		}
	})

	t.Run("JSON without command returns empty", func(t *testing.T) {
		cmd, err := ExtractCommandFromHookJSON(strings.NewReader(`{"tool":"read_file"}`))
		if err != nil || cmd != "" {
			t.Fatalf("got (%q, %v), want empty nil", cmd, err)
		}
	})
}

func initTempGitRepo(t *testing.T) string {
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
	coreDir := filepath.Join(dir, "tests", "core")
	if err := os.MkdirAll(coreDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(coreDir, "invariant_test.go"), []byte("package core\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "chore: initial commit")
	return dir
}

func TestCheckGoldenRule(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("clean repo passes", func(t *testing.T) {
		dir := initTempGitRepo(t)
		res, err := CheckGoldenRule(ctx, dir, "main", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Allowed {
			t.Fatalf("expected Allowed=true, got false: %+v", res)
		}
	})

	t.Run("adding new file in tests/core is allowed", func(t *testing.T) {
		dir := initTempGitRepo(t)
		newFile := filepath.Join(dir, "tests", "core", "promoted_test.go")
		if err := os.WriteFile(newFile, []byte("package core\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("git", "add", ".")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git add failed: %v %s", err, out)
		}

		res, err := CheckGoldenRule(ctx, dir, "main", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Allowed {
			t.Fatalf("expected Allowed=true for addition, got false: %+v", res)
		}
	})

	t.Run("modifying protected file in working tree fails", func(t *testing.T) {
		dir := initTempGitRepo(t)
		target := filepath.Join(dir, "tests", "core", "invariant_test.go")
		if err := os.WriteFile(target, []byte("package core // tampered\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		res, err := CheckGoldenRule(ctx, dir, "main", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Allowed {
			t.Fatal("expected Allowed=false for modified protected file")
		}
		if len(res.Violations) != 1 || res.Violations[0] != "tests/core/invariant_test.go" {
			t.Fatalf("unexpected violations: %+v", res.Violations)
		}
	})

	t.Run("deleting protected file in branch commit fails against baseRef", func(t *testing.T) {
		dir := initTempGitRepo(t)
		git := func(args ...string) {
			cmd := exec.Command("git", args...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Test",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=Test",
				"GIT_COMMITTER_EMAIL=test@example.com",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v %s", args, err, out)
			}
		}
		git("checkout", "-b", "feat/tamper")
		git("rm", "tests/core/invariant_test.go")
		git("commit", "-m", "test: tamper")

		res, err := CheckGoldenRule(ctx, dir, "main", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Allowed {
			t.Fatal("expected Allowed=false for deleted protected file")
		}
	})

	t.Run("empty repo dir returns error", func(t *testing.T) {
		_, err := CheckGoldenRule(ctx, "", "main", nil, 5*time.Second)
		if err == nil {
			t.Fatal("expected error for empty repoDir")
		}
	})

	t.Run("invalid base ref returns error", func(t *testing.T) {
		dir := initTempGitRepo(t)
		_, err := CheckGoldenRule(ctx, dir, "nonexistent-ref", nil, 5*time.Second)
		if err == nil {
			t.Fatal("expected error for invalid baseRef")
		}
	})

	t.Run("recursive glob pattern protects internal tests", func(t *testing.T) {
		if !matchesProtected("internal/guard/guard_test.go", "internal/**/*_test.go") {
			t.Fatal("expected internal/guard/guard_test.go to match internal/**/*_test.go")
		}
		if matchesProtected("internal/guard/guard.go", "internal/**/*_test.go") {
			t.Fatal("expected production file not to match *_test.go glob")
		}
		if !matchesProtected("foo_test.go", "*_test.go") {
			t.Fatal("expected *_test.go suffix match")
		}
	})
}

func TestRunCLI(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("hook stdin blocked returns 1", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := RunCLI(ctx, nil, strings.NewReader(`{"CommandLine":"rm -rf /"}`), &out, &errBuf)
		if code != ExitCodeBlocked {
			t.Fatalf("exit=%d, want %d", code, ExitCodeBlocked)
		}
		if !strings.Contains(errBuf.String(), "FAIL [guard/destructive-fs]") {
			t.Fatalf("unexpected stderr: %q", errBuf.String())
		}
	})

	t.Run("command flag safe json returns 0", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := RunCLI(ctx, []string{"--command", "go test ./...", "--json"}, nil, &out, &errBuf)
		if code != ExitCodeOK {
			t.Fatalf("exit=%d, want 0 (stderr=%s)", code, errBuf.String())
		}
		var res Result
		if err := json.Unmarshal(out.Bytes(), &res); err != nil {
			t.Fatalf("invalid json output: %v (%s)", err, out.String())
		}
		if !res.Allowed {
			t.Fatalf("expected Allowed=true, got %+v", res)
		}
	})

	t.Run("golden-rule violation returns 3", func(t *testing.T) {
		dir := initTempGitRepo(t)
		target := filepath.Join(dir, "tests", "core", "invariant_test.go")
		if err := os.WriteFile(target, []byte("package core // bad\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		var out, errBuf bytes.Buffer
		code := RunCLI(ctx, []string{"--golden-rule", "--repo", dir, "--base", "main"}, nil, &out, &errBuf)
		if code != ExitCodeGoldenRule {
			t.Fatalf("exit=%d, want %d (stderr=%s)", code, ExitCodeGoldenRule, errBuf.String())
		}
		if !strings.Contains(errBuf.String(), "FAIL [guard/golden-rule]") {
			t.Fatalf("unexpected stderr: %q", errBuf.String())
		}
	})

	t.Run("malformed hook JSON returns 1", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := RunCLI(ctx, []string{"--json"}, strings.NewReader("{bad"), &out, &errBuf)
		if code != ExitCodeBlocked {
			t.Fatalf("exit=%d, want %d", code, ExitCodeBlocked)
		}
	})

	t.Run("golden-rule clean json returns 0", func(t *testing.T) {
		dir := initTempGitRepo(t)
		var out, errBuf bytes.Buffer
		code := RunCLI(ctx, []string{"--golden-rule", "--repo", dir, "--base", "main", "--json"}, nil, &out, &errBuf)
		if code != ExitCodeOK {
			t.Fatalf("exit=%d, want 0 (stderr=%s)", code, errBuf.String())
		}
	})

	t.Run("golden-rule error returns 1", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := RunCLI(ctx, []string{"--golden-rule", "--repo", ""}, nil, &out, &errBuf)
		if code != ExitCodeBlocked {
			t.Fatalf("exit=%d, want 1", code)
		}
		if !strings.Contains(errBuf.String(), "FAIL [guard/golden-rule]") {
			t.Fatalf("unexpected stderr: %q", errBuf.String())
		}
	})

	t.Run("unknown flag returns 1", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := RunCLI(ctx, []string{"--unknown-flag"}, nil, &out, &errBuf)
		if code != ExitCodeBlocked {
			t.Fatalf("exit=%d, want 1", code)
		}
	})
}
