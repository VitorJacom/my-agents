package ctxloader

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
	git("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, DefaultContextFile), []byte("# Demo Context\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-m", "chore: init")
	return dir
}

func TestCollectAndRender(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := initTempRepo(t)

	snap, err := Collect(ctx, dir, 5*time.Second)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if snap.Branch != "main" || snap.ContextFile != DefaultContextFile || snap.GitStatus != "clean" {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	rendered := Render(snap)
	if !strings.Contains(rendered, "# Demo Context") || !strings.Contains(rendered, "Branch: main") {
		t.Fatalf("unexpected rendered output:\n%s", rendered)
	}
}

func TestCollectErrorsAndDirtyTree(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	if _, err := Collect(ctx, "", 0); err == nil {
		t.Fatal("expected error for empty repo dir")
	}

	dir := initTempRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := Collect(ctx, dir, 0)
	if err != nil {
		t.Fatalf("Collect dirty failed: %v", err)
	}
	if !strings.Contains(snap.GitStatus, "dirty.txt") {
		t.Fatalf("expected dirty.txt in GitStatus, got %q", snap.GitStatus)
	}
}

func TestRunCLI(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := initTempRepo(t)

	var out, errBuf bytes.Buffer
	if code := RunCLI(ctx, []string{"--repo", dir}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI text failed (code=%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "# Demo Context") {
		t.Fatalf("unexpected text output: %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := RunCLI(ctx, []string{"--repo", dir, "--json"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("RunCLI json failed (code=%d): %s", code, errBuf.String())
	}
	var snap Snapshot
	if err := json.Unmarshal(out.Bytes(), &snap); err != nil || snap.Branch != "main" {
		t.Fatalf("invalid json output: %v (%s)", err, out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := RunCLI(ctx, []string{"--repo", ""}, nil, &out, &errBuf); code != 1 {
		t.Fatalf("expected exit 1 for empty repo, got %d", code)
	}

	out.Reset()
	errBuf.Reset()
	if code := RunCLI(ctx, []string{"--unknown"}, nil, &out, &errBuf); code != 1 {
		t.Fatalf("expected exit 1 for unknown flag, got %d", code)
	}
}

func TestRunCLIEventAwareContext(t *testing.T) {
	t.Parallel()
	dir := initTempRepo(t)
	for _, source := range []string{"startup", "resume", "compact"} {
		t.Run(source, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			payload := `{"cwd":"` + dir + `","source":"` + source + `"}`
			code := RunCLI(context.Background(), []string{"--runtime", "codex"}, strings.NewReader(payload), &out, &errBuf)
			if code != 0 {
				t.Fatalf("RunCLI failed (code=%d): %s", code, errBuf.String())
			}
			var response struct {
				HookSpecificOutput struct {
					AdditionalContext string `json:"additionalContext"`
				} `json:"hookSpecificOutput"`
			}
			if err := json.Unmarshal(out.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			content := response.HookSpecificOutput.AdditionalContext
			if source == "startup" && !strings.Contains(content, "# Demo Context") {
				t.Fatalf("startup missing project context: %q", content)
			}
			if source != "startup" && strings.Contains(content, "# Demo Context") {
				t.Fatalf("%s re-injected project context: %q", source, content)
			}
			if !strings.Contains(content, "Branch: main") {
				t.Fatalf("missing live git state: %q", content)
			}
		})
	}
}

func TestCapGitStatus(t *testing.T) {
	status := make([]string, 25)
	for i := range status {
		status[i] = "?? file" + string(rune('a'+i))
	}
	got := capGitStatus(strings.Join(status, "\n"))
	lines := strings.Split(got, "\n")
	if len(lines) != 21 {
		t.Fatalf("got %d lines, want 21: %q", len(lines), got)
	}
	if lines[20] != "+5 more" {
		t.Fatalf("unexpected truncation summary: %q", lines[20])
	}
}
