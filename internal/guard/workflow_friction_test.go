package guard

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestResolveAllowedCDTargetAndOperationIntegrationWorktree(t *testing.T) {
	root := t.TempDir()
	waveA := filepath.Join(root, ".worktrees", "bolt-a")
	waveB := filepath.Join(root, ".worktrees", "bolt-b")
	intWT := filepath.Join(root, ".worktrees", "review-integration")
	other := filepath.Join(root, ".worktrees", "unregistered")
	for _, dir := range []string{waveA, waveB, intWT, other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	waveState := workflow.WorkflowState{
		ID:     "wf-wave",
		Status: workflow.StatusActive,
		Stage:  workflow.StageImplement,
		Bolts: []workflow.Bolt{
			{ID: "B1", SandboxPath: ".worktrees/bolt-a"},
			{ID: "B2", SandboxPath: ".worktrees/bolt-b"},
		},
		BoltIndex:      0,
		ExecutionWaves: [][]string{{"B1", "B2"}},
	}

	for _, tc := range []struct {
		name string
		arg  string
		want bool
	}{
		{"wave bolt A", ".worktrees/bolt-a", true},
		{"wave bolt B", ".worktrees/bolt-b", true},
		{"unregistered worktree", ".worktrees/unregistered", false},
		{"path traversal", ".worktrees/bolt-a/../../etc", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, got := resolveAllowedCDTarget([]string{"cd", tc.arg}, root, root, []workflow.WorkflowState{waveState})
			if got != tc.want {
				t.Fatalf("resolveAllowedCDTarget(%q) = %v, want %v", tc.arg, got, tc.want)
			}
		})
	}

	opState := workflow.WorkflowState{
		ID:     "wf-op",
		Status: workflow.StatusAwaitingApproval,
		Stage:  workflow.StageOperationSummary,
	}
	if _, ok := resolveAllowedCDTarget([]string{"cd", ".worktrees/review-integration"}, root, root, []workflow.WorkflowState{opState}); !ok {
		t.Fatal("expected cd into integration worktree to be allowed during operation_summary awaiting_approval")
	}
	if _, ok := resolveAllowedCDTarget([]string{"cd", ".worktrees/unregistered"}, root, root, []workflow.WorkflowState{opState}); ok {
		t.Fatal("expected cd into unregistered worktree to be blocked during operation_summary")
	}

	if !activeSandboxCWD(nil, intWT, root, []workflow.WorkflowState{opState}) {
		t.Fatal("expected activeSandboxCWD to accept integration worktree during operation_summary awaiting_approval")
	}
	if activeSandboxCWD(nil, other, root, []workflow.WorkflowState{opState}) {
		t.Fatal("expected activeSandboxCWD to reject unregistered worktree during operation_summary")
	}

	engine, err := workflow.Open(root)
	if err != nil {
		t.Fatalf("workflow.Open: %v", err)
	}
	if !isSandboxVerificationCommand(engine, []string{"go", "test", "-race", "./..."}, intWT, root, []workflow.WorkflowState{opState}) {
		t.Fatal("expected go test -race to be allowed in integration worktree during operation_summary awaiting_approval")
	}
	if !isSandboxVerificationCommand(engine, []string{"go", "vet", "./..."}, intWT, root, []workflow.WorkflowState{opState}) {
		t.Fatal("expected go vet to be allowed in integration worktree during operation_summary awaiting_approval")
	}
	if isSandboxVerificationCommand(engine, []string{"go", "test", "./..."}, other, root, []workflow.WorkflowState{opState}) {
		t.Fatal("expected go test to be blocked in unregistered worktree during operation_summary")
	}
}

func TestDetectManifestCommandsMakefile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "Makefile"), []byte("test:\n\t@true\n"), 0o644); err != nil {
		t.Fatalf("write Makefile: %v", err)
	}
	cmds := detectManifestCommands(root)
	if !slices.Contains(cmds, "make") {
		t.Fatalf("expected detectManifestCommands to include make, got %v", cmds)
	}

	// Respect auto_detect_commands: false
	cfg := []byte(`{"auto_detect_commands": false}` + "\n")
	if err := os.WriteFile(filepath.Join(root, ProjectConfigFilename), cfg, 0o644); err != nil {
		t.Fatalf("write .mya.json: %v", err)
	}
	effective := effectiveAllowedCommands(root)
	if slices.Contains(effective, "make") {
		t.Fatalf("expected make to be excluded when auto_detect_commands is false, got %v", effective)
	}

	gnuRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(gnuRoot, "GNUmakefile"), []byte("test:\n\t@true\n"), 0o644); err != nil {
		t.Fatalf("write GNUmakefile: %v", err)
	}
	if !slices.Contains(detectManifestCommands(gnuRoot), "make") {
		t.Fatalf("expected detectManifestCommands to include make for GNUmakefile")
	}
}

func TestEchoWorkflowCommand(t *testing.T) {
	root := t.TempDir()
	if !isReadOnlyWorkflowCommand([]string{"echo", "hello"}) {
		t.Fatal("expected echo to be treated as a read-only workflow command")
	}
	res := authorizeWorkflowCommand(nil, "echo hello", root, root, nil)
	if !res.Allowed {
		t.Fatalf("expected echo without redirection to be allowed, got: %+v", res)
	}
	redirRes := authorizeWorkflowCommand(nil, "echo hello > out.txt", root, root, nil)
	if redirRes.Allowed {
		t.Fatalf("expected echo with redirection to be blocked, got: %+v", redirRes)
	}
}

func TestVerificationChainForGoldenRule(t *testing.T) {
	for _, cmd := range []string{
		"go vet ./...",
		"go build ./...",
		"make vet",
		"make build",
		"go vet ./... && go build ./...",
	} {
		if !isVerificationChainForGoldenRule(cmd) {
			t.Errorf("expected %q to be allowed by isVerificationChainForGoldenRule", cmd)
		}
	}
	for _, cmd := range []string{
		"go test ./...",
		"make test",
		"rm -rf internal/foo_test.go",
		"cd .worktrees/bolt && go vet ./...",
		"make deploy",
		"sed -i s/a/b/ foo_test.go",
	} {
		if isVerificationChainForGoldenRule(cmd) {
			t.Errorf("expected %q to be rejected by isVerificationChainForGoldenRule", cmd)
		}
	}
}
