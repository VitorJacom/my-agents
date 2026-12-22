package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func createWorkflowOwningSandbox(t *testing.T, repoDir, sandboxRel string) string {
	t.Helper()
	engine, err := workflow.Open(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	state, _, err := engine.Start(workflow.StartRequest{Intent: "own sandbox", Scope: workflow.ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageInitialize, Outcome: workflow.ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}
	artifactDir := filepath.Join(repoDir, ".mya", "workflows", state.ID, "artifacts")
	if err := os.MkdirAll(artifactDir, 0o700); err != nil {
		t.Fatal(err)
	}
	makeArtifact := func(key, name string) workflow.Artifact {
		content := []byte("artifact " + key + "\n")
		rel := filepath.ToSlash(filepath.Join(".mya", "workflows", state.ID, "artifacts", name))
		if err := os.WriteFile(filepath.Join(repoDir, filepath.FromSlash(rel)), content, 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(content)
		return workflow.Artifact{Key: key, Path: rel, Fingerprint: hex.EncodeToString(sum[:])}
	}
	artifacts := []workflow.Artifact{
		makeArtifact("requirements", "requirements.md"),
		makeArtifact("edge_cases", "edge_cases.md"),
		makeArtifact("architecture", "architecture.md"),
		makeArtifact("test_plan", "test_plan.md"),
		makeArtifact("bolt_plan", "bolt_plan.md"),
	}
	bolt := workflow.Bolt{
		ID:                 "bolt-1",
		Goal:               "test sandbox ownership",
		AcceptanceCriteria: []string{"works"},
		EdgeCases:          []string{"canceled"},
		TargetFiles:        []string{"README.md"},
		TestEvidence:       []string{"go test ./..."},
		DefinitionOfDone:   []string{"passes"},
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage: workflow.StageSpecify, Outcome: workflow.ResultComplete,
		Artifacts: artifacts, Bolts: []workflow.Bolt{bolt},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		st, err := engine.State(state.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Approve(state.ID, workflow.HumanDecision{
			Kind: workflow.DecisionApprove, Gate: st.PendingApproval.Gate,
			EventID: st.PendingApproval.EventID, Fingerprint: st.PendingApproval.Fingerprint,
		}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage: workflow.StagePrepareSandbox, Outcome: workflow.ResultComplete, SandboxPath: sandboxRel,
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return state.ID
}

func TestCleanWithOptionsAllowsCanceledWorkflowAndRefusesActive(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTempRepo(t)
	mgr := NewManager(repo)

	wtActive, err := mgr.Create(ctx, "active-wt", "main")
	if err != nil {
		t.Fatal(err)
	}
	createWorkflowOwningSandbox(t, repo, ".worktrees/active-wt")
	if err := mgr.CleanWithOptions(ctx, "active-wt", CleanOptions{DeleteBranch: true}); !errors.Is(err, ErrActiveWorkflow) {
		t.Fatalf("clean active workflow sandbox = %v, want ErrActiveWorkflow", err)
	}
	if _, err := os.Stat(wtActive.Path); err != nil {
		t.Fatalf("active sandbox should still exist: %v", err)
	}

	wtCanceled, err := mgr.Create(ctx, "canceled-wt", "main")
	if err != nil {
		t.Fatal(err)
	}
	wfID := createWorkflowOwningSandbox(t, repo, ".worktrees/canceled-wt")
	engine, err := workflow.Open(repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Cancel(wfID, "abandoned", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := mgr.CleanWithOptions(ctx, "canceled-wt", CleanOptions{DeleteBranch: true}); err != nil {
		t.Fatalf("clean canceled workflow sandbox should succeed: %v", err)
	}
	if _, err := os.Stat(wtCanceled.Path); !os.IsNotExist(err) {
		t.Fatalf("canceled sandbox should be removed, stat err = %v", err)
	}
}

func TestIntegrateSerialRejectsStaleBaseIntegrationBranch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTempRepo(t)
	mgr := NewManager(repo)

	wtA, err := mgr.Create(ctx, "bolt-a", "main")
	if err != nil {
		t.Fatal(err)
	}
	commitInWorktree(t, mgr, wtA.Path, "a.txt", "from A\n", "feat: add a.txt")

	// First integration creates sandbox/int-shared at current main.
	if _, err := mgr.IntegrateSerial(ctx, "int-shared", "main", []string{"bolt-a"}); err != nil {
		t.Fatalf("initial IntegrateSerial() error = %v", err)
	}

	// Simulate another parallel workflow merging into main.
	commitInWorktree(t, mgr, repo, "other.txt", "from parallel workflow\n", "feat: parallel merge")

	wtB, err := mgr.Create(ctx, "bolt-b", "main")
	if err != nil {
		t.Fatal(err)
	}
	commitInWorktree(t, mgr, wtB.Path, "b.txt", "from B\n", "feat: add b.txt")

	// Reusing stale int-shared must fail with ErrIntegrationStaleBase and preserve worktrees.
	_, err = mgr.IntegrateSerial(ctx, "int-shared", "main", []string{"bolt-b"})
	if !errors.Is(err, ErrIntegrationStaleBase) {
		t.Fatalf("IntegrateSerial(stale target) = %v, want ErrIntegrationStaleBase", err)
	}
	for _, p := range []string{wtA.Path, wtB.Path, filepath.Join(mgr.worktreesDir(), "int-shared")} {
		if _, statErr := os.Stat(p); statErr != nil {
			t.Fatalf("worktree %s should remain intact: %v", p, statErr)
		}
	}
}

func TestIntegrateSerialFreshTargetAfterMainAdvances(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTempRepo(t)
	mgr := NewManager(repo)

	wtDisjoint, err := mgr.Create(ctx, "bolt-disjoint", "main")
	if err != nil {
		t.Fatal(err)
	}
	wtConflict, err := mgr.Create(ctx, "bolt-conflict", "main")
	if err != nil {
		t.Fatal(err)
	}
	commitInWorktree(t, mgr, wtDisjoint.Path, "disjoint.txt", "disjoint\n", "feat: add disjoint.txt")
	commitInWorktree(t, mgr, wtConflict.Path, "README.md", "# bolt conflict\n", "feat: update README in bolt")

	// Advance main with a change overlapping README.md.
	commitInWorktree(t, mgr, repo, "README.md", "# main updated\n", "feat: update README in main")

	// Non-overlapping bolt succeeds with a fresh --target.
	report, err := mgr.IntegrateSerial(ctx, "int-fresh-ok", "main", []string{"bolt-disjoint"})
	if err != nil {
		t.Fatalf("IntegrateSerial(fresh non-overlapping) error = %v", err)
	}
	if len(report.Steps) != 1 || !report.Steps[0].Merged {
		t.Fatalf("unexpected report steps: %+v", report.Steps)
	}

	// Overlapping bolt fails with ErrIntegrationConflict and sorted ConflictFiles.
	conflictReport, err := mgr.IntegrateSerial(ctx, "int-fresh-conflict", "main", []string{"bolt-conflict"})
	if !errors.Is(err, ErrIntegrationConflict) {
		t.Fatalf("IntegrateSerial(fresh overlapping) = %v, want ErrIntegrationConflict", err)
	}
	if len(conflictReport.Steps) != 1 || conflictReport.Steps[0].Merged {
		t.Fatalf("unexpected conflict report steps: %+v", conflictReport.Steps)
	}
	if len(conflictReport.Steps[0].ConflictFiles) != 1 || conflictReport.Steps[0].ConflictFiles[0] != "README.md" {
		t.Fatalf("conflict files = %v, want [README.md]", conflictReport.Steps[0].ConflictFiles)
	}
}

func TestIntegrateSerialRejectsStaleBaseWhenBaseRefIsHEAD(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTempRepo(t)
	mgr := NewManager(repo)

	if _, err := mgr.runGit(ctx, repo, "checkout", "-b", "feature/base"); err != nil {
		t.Fatal(err)
	}

	wtA, err := mgr.Create(ctx, "bolt-head-a", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	commitInWorktree(t, mgr, wtA.Path, "head_a.txt", "from A\n", "feat: add head_a.txt")

	// First integration creates sandbox/int-head at current HEAD.
	if _, err := mgr.IntegrateSerial(ctx, "int-head", "HEAD", []string{"bolt-head-a"}); err != nil {
		t.Fatalf("initial IntegrateSerial(HEAD) error = %v", err)
	}

	// Advance HEAD in m.RepoDir after the integration worktree was created.
	commitInWorktree(t, mgr, repo, "head_other.txt", "from parallel workflow\n", "feat: advance HEAD")

	wtB, err := mgr.Create(ctx, "bolt-head-b", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	commitInWorktree(t, mgr, wtB.Path, "head_b.txt", "from B\n", "feat: add head_b.txt")

	// Reusing int-head with baseRef="HEAD" must resolve HEAD in m.RepoDir and detect staleness.
	_, err = mgr.IntegrateSerial(ctx, "int-head", "HEAD", []string{"bolt-head-b"})
	if !errors.Is(err, ErrIntegrationStaleBase) {
		t.Fatalf("IntegrateSerial(stale HEAD) = %v, want ErrIntegrationStaleBase", err)
	}
}
