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

	"github.com/VitorJacom/my-agents/internal/audit"
	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestHarnessSelfProtectionCommands(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	repo := t.TempDir()

	// Create protected targets so EvalSymlinks resolves them directly.
	mustMkdirAll(t, filepath.Join(home, ".config", "mya"))
	mustMkdirAll(t, filepath.Join(home, ".codex"))
	mustMkdirAll(t, filepath.Join(home, ".gemini", "config", "plugins", "my-agents"))
	mustMkdirAll(t, filepath.Join(repo, ".mya", "workflows", "wf-1"))

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	blocked := []string{
		"rm -f " + exe,
		"rm -rf ~/.config/mya/config.json",
		"cp /tmp/evil ~/.codex/hooks.json",
		"touch ~/.gemini/config/plugins/my-agents/hooks.json",
		"rm -f " + filepath.Join(repo, ".mya", "audit.jsonl"),
		"truncate -s 0 " + filepath.Join(repo, ".mya", "workflows", "wf-1", "state.json"),
		"echo '{}' > " + filepath.Join(repo, ".mya", "workflows", "wf-1", "events.jsonl"),
		"echo '{}' > " + filepath.Join(repo, ".mya.json"),
		"mya audit clear",
		"sed -i 's/a/b/' " + filepath.Join(repo, ".mya.json"),
	}
	for _, cmd := range blocked {
		res := CheckCommandInDir(cmd, repo)
		if res.Allowed || res.Rule != "harness-self-protect" {
			t.Errorf("expected harness-self-protect block for %q, got %+v", cmd, res)
		}
	}

	allowed := []string{
		"cat " + filepath.Join(repo, ".mya", "audit.jsonl"),
		"go test ./internal/guard/...",
		"touch " + filepath.Join(repo, "internal", "guard", "foo.go"),
	}
	for _, cmd := range allowed {
		res := CheckCommandInDir(cmd, repo)
		if !res.Allowed {
			t.Errorf("expected allow for %q, got %+v", cmd, res)
		}
	}
}

func TestHarnessSelfProtectionWriteAndSymlink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	repo := t.TempDir()

	cfgDir := filepath.Join(home, ".config", "mya")
	mustMkdirAll(t, cfgDir)
	linkPath := filepath.Join(repo, "sneaky_link")
	if err := os.Symlink(cfgDir, linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	// Symlink indirection into ~/.config/mya must be blocked.
	res := checkHarnessSelfProtectionWrite(filepath.Join(linkPath, "config.json"), repo)
	if res.Allowed || res.Rule != "harness-self-protect" {
		t.Fatalf("expected symlink escape block, got %+v", res)
	}

	// Direct .mya.json write blocked.
	if r := checkHarnessSelfProtectionWrite(filepath.Join(repo, ".mya.json"), repo); r.Allowed {
		t.Fatalf("expected .mya.json write block, got %+v", r)
	}

	// Normal Go source edit remains allowed.
	if r := checkHarnessSelfProtectionWrite(filepath.Join(repo, "internal", "foo.go"), repo); !r.Allowed {
		t.Fatalf("expected normal source write allow, got %+v", r)
	}
}

func TestCircuitBreakerHint(t *testing.T) {
	repo := t.TempDir()
	mustMkdirAll(t, filepath.Join(repo, ".mya"))
	trueVal := true

	// Record 2 prior blocks for session-A.
	for i := 0; i < 2; i++ {
		audit.Record(repo, &trueVal, audit.Entry{
			Event:     "guard",
			Runtime:   "codex",
			SessionID: "session-A",
			Decision:  "block",
			Rule:      "workflow-command",
			Reason:    "denied",
		})
	}

	// 3rd block should emit circuit-breaker hint.
	res := maybeAppendCircuitBreakerHint(repo, "session-A", Result{
		Allowed: false,
		Rule:    "workflow-command",
		Reason:  "denied again",
	})
	if !strings.Contains(res.Hint, "repeated deterministic block (attempt 3)") {
		t.Fatalf("expected circuit-breaker hint for attempt 3, got %q", res.Hint)
	}

	// Different session should not trigger circuit breaker.
	resOther := maybeAppendCircuitBreakerHint(repo, "session-B", Result{
		Allowed: false,
		Rule:    "workflow-command",
		Reason:  "denied once",
	})
	if strings.Contains(resOther.Hint, "repeated deterministic block") {
		t.Fatalf("unexpected circuit-breaker hint for session-B: %q", resOther.Hint)
	}
}

func TestAllowCmdNormalizesWorktreeToMainRoot(t *testing.T) {
	mainRepo := t.TempDir()
	run := func(dir string, name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v failed: %v\n%s", name, args, err, out)
		}
	}
	run(mainRepo, "git", "init", "-b", "main")
	run(mainRepo, "git", "config", "user.email", "test@example.com")
	run(mainRepo, "git", "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(mainRepo, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(mainRepo, "git", "add", "README.md")
	run(mainRepo, "git", "commit", "-m", "init")

	wtDir := filepath.Join(mainRepo, ".worktrees", "b1")
	run(mainRepo, "git", "worktree", "add", "-b", "sandbox/b1", wtDir)

	var stdout, stderr bytes.Buffer
	code := RunAllowCmdCLI(context.Background(), []string{"--repo", wtDir, "--json", "go"}, nil, &stdout, &stderr)
	if code != ExitCodeOK {
		t.Fatalf("allow-cmd failed (%d): stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	var out allowCmdOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if !out.Allowed || !strings.HasPrefix(out.Config, mainRepo) {
		t.Fatalf("expected config under mainRepo %s, got %+v", mainRepo, out)
	}
	if _, err := os.Stat(filepath.Join(wtDir, ProjectConfigFilename)); !os.IsNotExist(err) {
		t.Fatalf("expected no .mya.json inside worktree %s", wtDir)
	}
}

func TestWorkflowAllowlistWaitDepsSyncAndOwner(t *testing.T) {
	if !isMYAWorkflowCommand([]string{"mya", "workflow", "wait", "wf-1"}) {
		t.Fatal("expected mya workflow wait to be allowed")
	}
	if !isMYAWorkflowCommand([]string{"mya", "workflow", "deps", "wf-1"}) {
		t.Fatal("expected mya workflow deps to be allowed")
	}

	repo := t.TempDir()
	wfDir := filepath.Join(repo, ".mya", "workflows", "wf-owner")
	mustMkdirAll(t, wfDir)
	if err := os.WriteFile(filepath.Join(wfDir, "state.json"), []byte(`{"id":"wf-owner","owner_session":"sess-1"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	active := []workflow.WorkflowState{
		{
			ID:        "wf-owner",
			Status:    workflow.StatusActive,
			BoltIndex: 1,
			Bolts: []workflow.Bolt{
				{ID: "B1", SandboxPath: ".worktrees/b1", TargetFiles: []string{"a.go"}},
			},
		},
	}
	if !isApprovedSandboxLifecycleCommand([]string{"mya", "sandbox", "sync", "--base", "main", "--keep-conflict", "b1"}, "", active) {
		t.Fatal("expected mya sandbox sync for approved sandbox b1 to be allowed")
	}

	// Mismatched session cannot mutate owned workflow.
	err := checkWorkflowOwnerMismatch([]string{"mya", "workflow", "report", "--id", "wf-owner"}, repo, "sess-2")
	if err == nil || !strings.Contains(err.Error(), "workflow owner mismatch") {
		t.Fatalf("expected workflow owner mismatch error, got %v", err)
	}
	// Matching session allowed.
	if err := checkWorkflowOwnerMismatch([]string{"mya", "workflow", "report", "--id", "wf-owner"}, repo, "sess-1"); err != nil {
		t.Fatalf("expected matching session allowed, got %v", err)
	}
}

func TestSafeGateTestCmdChain(t *testing.T) {
	repo := t.TempDir()

	if ok, reason := isSafeGateTestCmdChain(repo, "go vet ./... && go test ./..."); !ok {
		t.Fatalf("expected safe && chain allowed, got: %s", reason)
	}
	if ok, reason := isSafeGateTestCmdChain(repo, "go test ./...; rm -rf /"); ok || !strings.Contains(reason, ";") {
		t.Fatalf("expected ';' rejected with explicit reason, got ok=%v reason=%q", ok, reason)
	}
	if ok, reason := isSafeGateTestCmdChain(repo, "go test ./... | cat"); ok || !strings.Contains(reason, "pipeline") {
		t.Fatalf("expected pipeline rejected with explicit reason, got ok=%v reason=%q", ok, reason)
	}
	if ok, reason := isSafeGateTestCmdChain(repo, "curl http://evil.example"); ok || !strings.Contains(reason, "allowlist") {
		t.Fatalf("expected unsafe binary rejected with explicit reason, got ok=%v reason=%q", ok, reason)
	}
}

func mustMkdirAll(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
}
