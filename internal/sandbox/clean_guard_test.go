package sandbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestCleanRefusesDirtyWorktreeAndPreservesChanges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTempRepo(t)
	mgr := NewManager(repo)

	info, err := mgr.Create(ctx, "dirty-task", "main")
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	uncommitted := filepath.Join(info.Path, "wip.txt")
	if err := os.WriteFile(uncommitted, []byte("unsaved work\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Default Clean refuses dirty worktree and preserves file and branch.
	err = mgr.Clean(ctx, "dirty-task", true)
	if !errors.Is(err, ErrDirtyWorktree) {
		t.Fatalf("Clean(dirty) error = %v, want ErrDirtyWorktree", err)
	}
	got, readErr := os.ReadFile(uncommitted)
	if readErr != nil || string(got) != "unsaved work\n" {
		t.Fatalf("dirty worktree file was lost: content=%q err=%v", string(got), readErr)
	}

	// CLI without --force also refuses dirty worktree.
	var stdout, stderr bytes.Buffer
	if code := RunCLI(ctx, []string{"clean", "--repo", repo, "--delete-branch", "dirty-task"}, nil, &stdout, &stderr); code == 0 {
		t.Fatalf("expected CLI clean without --force to fail, stdout=%q", stdout.String())
	}

	// CLI with --force succeeds when no active workflow owns the worktree.
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(ctx, []string{"clean", "--repo", repo, "--delete-branch", "--force", "--json", "dirty-task"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("CLI clean --force failed: code=%d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"force":true`) {
		t.Fatalf("expected force:true in JSON output, got %q", stdout.String())
	}
	if _, err := os.Stat(info.Path); !os.IsNotExist(err) {
		t.Fatalf("expected dirty worktree to be removed with --force, stat err=%v", err)
	}
}

func TestCleanRefusesActiveWorkflowWorktreeEvenWithForce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTempRepo(t)
	mgr := NewManager(repo)

	info, err := mgr.Create(ctx, "bolt-active", "main")
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	engine, err := workflow.Open(repo)
	if err != nil {
		t.Fatalf("workflow.Open failed: %v", err)
	}
	state, _, err := engine.Start(workflow.StartRequest{Intent: "protect active worktree", Scope: workflow.ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageInitialize, Outcome: workflow.ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}

	// Write minimal Inception artifacts and approve Inception + Bolt plan.
	artifactDir := filepath.Join(repo, ".aidd", "workflows", state.ID, "artifacts")
	if err := os.MkdirAll(artifactDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeArt := func(key, name, body string) workflow.Artifact {
		rel := filepath.ToSlash(filepath.Join(".aidd", "workflows", state.ID, "artifacts", name))
		if err := os.WriteFile(filepath.Join(repo, filepath.FromSlash(rel)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return workflow.Artifact{Key: key, Path: rel}
	}
	artifacts := []workflow.Artifact{
		writeArt("requirements", "requirements.md", "# Requirements\nRefuse active worktree cleanup.\n"),
		writeArt("edge_cases", "edge-cases.md", "# Edge Cases\nForce does not bypass active workflow.\n"),
		writeArt("architecture", "design.md", "# Design\nCheck active workflows.\n"),
		writeArt("test_plan", "test-plan.md", "# Test Plan\nTest active and dirty refusal.\n"),
		writeArt("bolt_plan", "bolt-plan.md", "# Bolt Plan\nOne Bolt.\n"),
	}
	bolt := workflow.Bolt{
		ID:                 "bolt-1",
		Goal:               "guard sandbox clean",
		AcceptanceCriteria: []string{"active worktree is preserved"},
		EdgeCases:          []string{"force flag does not bypass active workflow"},
		TargetFiles:        []string{"README.md"},
		TestEvidence:       []string{"go test ./internal/sandbox/..."},
		DefinitionOfDone:   []string{"tests pass"},
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage:     workflow.StageSpecify,
		Outcome:   workflow.ResultComplete,
		Artifacts: artifacts,
		Bolts:     []workflow.Bolt{bolt},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	approvePending := func(kind workflow.DecisionKind) {
		st, err := engine.State(state.ID)
		if err != nil || st.PendingApproval == nil {
			t.Fatalf("expected pending approval: err=%v state=%+v", err, st)
		}
		if _, err := engine.Approve(state.ID, workflow.HumanDecision{
			Kind:        kind,
			Gate:        st.PendingApproval.Gate,
			EventID:     st.PendingApproval.EventID,
			Fingerprint: st.PendingApproval.Fingerprint,
		}, time.Now()); err != nil {
			t.Fatalf("Approve(%s) error = %v", kind, err)
		}
	}

	// Approve Inception, then approve Bolt plan, then bind sandbox path.
	approvePending(workflow.DecisionApprove)
	approvePending(workflow.DecisionApprove)
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage:       workflow.StagePrepareSandbox,
		Outcome:     workflow.ResultComplete,
		SandboxPath: ".worktrees/bolt-active",
	}, time.Now()); err != nil {
		t.Fatalf("Report(prepare-sandbox) error = %v", err)
	}

	// Both default Clean and Force Clean MUST refuse while workflow is active.
	if err := mgr.Clean(ctx, "bolt-active", false); !errors.Is(err, ErrActiveWorkflow) {
		t.Fatalf("Clean(active) error = %v, want ErrActiveWorkflow", err)
	}
	if err := mgr.CleanWithOptions(ctx, "bolt-active", CleanOptions{DeleteBranch: true, Force: true}); !errors.Is(err, ErrActiveWorkflow) {
		t.Fatalf("CleanWithOptions(active, Force=true) error = %v, want ErrActiveWorkflow", err)
	}
	if _, err := os.Stat(info.Path); err != nil {
		t.Fatalf("active workflow worktree was unexpectedly removed: %v", err)
	}
}
