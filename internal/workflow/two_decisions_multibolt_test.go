package workflow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testHeadCommit(t *testing.T, dir string) string {
	t.Helper()
	out, err := runGit(context.Background(), dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse HEAD in %s: %v", dir, err)
	}
	return strings.TrimSpace(out)
}

func TestTwoDecisionsMultiBoltFeatureLifecycleAndRework(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	state, _, err := engine.Start(StartRequest{
		Intent:       "multi-bolt feature with two decisions",
		Scope:        ScopeFeature,
		TwoDecisions: true,
	}, time.Now())
	if err != nil {
		t.Fatalf("start feature two-decisions: %v", err)
	}
	id := state.ID
	reportTwoDecisionsStage(t, engine, id, StageResult{Stage: StageInitialize})

	bolt1 := validTestBolt()
	bolt1.ID = "bolt-1"
	bolt1.TargetFiles = []string{"README.md"}

	bolt2 := validTestBoltWithID("bolt-2")
	bolt2.TargetFiles = []string{"README.md"}

	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage:     StageSpecify,
		Outcome:   ResultComplete,
		Artifacts: requiredTestArtifacts(t, engine, id),
		Bolts:     []Bolt{bolt1, bolt2},
	})
	state = loadTestState(t, engine, id)
	if state.PendingApproval == nil || state.PendingApproval.Gate != GateInception {
		t.Fatalf("expected GateInception pending approval, got: %+v", state.PendingApproval)
	}
	approveTwoDecisionsCLI(t, root, "yes", state.PendingApproval)

	checks := []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}

	// Bolt 1: prepare sandbox, implement, verify, review (needs-revision -> rework -> complete)
	state = loadTestState(t, engine, id)
	if state.PendingApproval != nil || state.BoltIndex != 0 {
		t.Fatalf("expected Bolt 1 to start without extra approval, got stage=%s bolt=%d pending=%+v", state.Stage, state.BoltIndex, state.PendingApproval)
	}
	sb1 := createWaveTestWorktree(t, root, ".worktrees/bolt-1", "sandbox/bolt-1")
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage:       StagePrepareSandbox,
		Outcome:     ResultComplete,
		BoltID:      "bolt-1",
		SandboxPath: ".worktrees/bolt-1",
	})
	if err := os.WriteFile(filepath.Join(sb1, "README.md"), []byte("bolt 1 change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, sb1, "add", "--", "README.md")
	runGitTest(t, sb1, "commit", "-m", "feat: bolt 1", "--", "README.md")
	commit1 := testHeadCommit(t, sb1)

	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage: StageImplement, Outcome: ResultComplete, BoltID: "bolt-1", ContextID: "ctx-b1-impl-1",
	})
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage: StageVerify, Outcome: ResultComplete, BoltID: "bolt-1", ContextID: "ctx-b1-qa-1",
		Evidence: []Evidence{{Gate: "unit-tests", Verdict: "PASS", Checks: checks}},
	})
	state = loadTestState(t, engine, id)
	if _, err := engine.RecordGateEvidence(id, state.Bolts[0].ImplementationFingerprint, commit1, "PASS", checks, floatPointer(90), floatPointer(85), time.Now()); err != nil {
		t.Fatalf("record gate evidence bolt 1: %v", err)
	}
	// Rework on Bolt 1 should return to StageImplement without any human gate
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage: StageReview, Outcome: ResultNeedsRevision, BoltID: "bolt-1", ContextID: "ctx-b1-rev-1",
		Findings: []string{"fix edge case"},
	})
	state = loadTestState(t, engine, id)
	if state.Stage != StageImplement || state.BoltIndex != 0 || state.PendingApproval != nil {
		t.Fatalf("expected Bolt 1 rework at StageImplement without approval, got stage=%s bolt=%d pending=%+v", state.Stage, state.BoltIndex, state.PendingApproval)
	}

	if err := os.WriteFile(filepath.Join(sb1, "README.md"), []byte("bolt 1 revised\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, sb1, "add", "--", "README.md")
	runGitTest(t, sb1, "commit", "-m", "fix: bolt 1 rework", "--", "README.md")
	commit1 = testHeadCommit(t, sb1)

	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage: StageImplement, Outcome: ResultComplete, BoltID: "bolt-1", ContextID: "ctx-b1-impl-2",
	})
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage: StageVerify, Outcome: ResultComplete, BoltID: "bolt-1", ContextID: "ctx-b1-qa-2",
		Evidence: []Evidence{{Gate: "unit-tests", Verdict: "PASS", Checks: checks}},
	})
	state = loadTestState(t, engine, id)
	if _, err := engine.RecordGateEvidence(id, state.Bolts[0].ImplementationFingerprint, commit1, "PASS", checks, floatPointer(90), floatPointer(85), time.Now()); err != nil {
		t.Fatalf("record gate evidence bolt 1 rework: %v", err)
	}
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage: StageReview, Outcome: ResultComplete, BoltID: "bolt-1", ContextID: "ctx-b1-rev-2",
	})

	// Bolt 2: should advance automatically without GateBoltResult or GateBoltPlan
	state = loadTestState(t, engine, id)
	if state.BoltIndex != 1 || state.PendingApproval != nil || len(state.Decisions) != 1 {
		t.Fatalf("expected Bolt 2 without intermediate approvals, got bolt=%d pending=%+v decisions=%d", state.BoltIndex, state.PendingApproval, len(state.Decisions))
	}
	sb2 := createWaveTestWorktree(t, root, ".worktrees/bolt-2", "sandbox/bolt-2")
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage:       StagePrepareSandbox,
		Outcome:     ResultComplete,
		BoltID:      "bolt-2",
		SandboxPath: ".worktrees/bolt-2",
	})
	if err := os.WriteFile(filepath.Join(sb2, "README.md"), []byte("bolt 2 change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, sb2, "add", "--", "README.md")
	runGitTest(t, sb2, "commit", "-m", "feat: bolt 2", "--", "README.md")
	commit2 := testHeadCommit(t, sb2)

	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage: StageImplement, Outcome: ResultComplete, BoltID: "bolt-2", ContextID: "ctx-b2-impl-1",
	})
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage: StageVerify, Outcome: ResultComplete, BoltID: "bolt-2", ContextID: "ctx-b2-qa-1",
		Evidence: []Evidence{{Gate: "unit-tests", Verdict: "PASS", Checks: checks}},
	})
	state = loadTestState(t, engine, id)
	if _, err := engine.RecordGateEvidence(id, state.Bolts[1].ImplementationFingerprint, commit2, "PASS", checks, floatPointer(90), floatPointer(85), time.Now()); err != nil {
		t.Fatalf("record gate evidence bolt 2: %v", err)
	}
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage: StageReview, Outcome: ResultComplete, BoltID: "bolt-2", ContextID: "ctx-b2-rev-1",
	})

	state = loadTestState(t, engine, id)
	if state.Stage != StageOperationSummary || state.PendingApproval != nil || len(state.Decisions) != 1 {
		t.Fatalf("expected StageOperationSummary after last Bolt, got stage=%s pending=%+v decisions=%d", state.Stage, state.PendingApproval, len(state.Decisions))
	}
	summary := writeTestArtifact(t, engine, id, "operation_summary", "operation.md", "verified multi-bolt delivery\n")
	reportTwoDecisionsStage(t, engine, id, StageResult{Stage: StageOperationSummary, Artifacts: []Artifact{summary}})

	state = loadTestState(t, engine, id)
	if state.PendingApproval == nil || state.PendingApproval.Gate != GateOperation {
		t.Fatalf("expected GateOperation pending approval, got: %+v", state.PendingApproval)
	}

	// Dirtying Bolt 1 sandbox must block GateOperation even though Bolt 2 is clean
	dirtyFile := filepath.Join(sb1, "stray.txt")
	if err := os.WriteFile(dirtyFile, []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pending := state.PendingApproval
	if _, err := engine.Approve(id, HumanDecision{Kind: DecisionApprove, Gate: pending.Gate, EventID: pending.EventID, Fingerprint: pending.Fingerprint}, time.Now()); err == nil {
		t.Fatal("expected GateOperation approval to fail when Bolt 1 sandbox is dirty")
	}
	if err := os.Remove(dirtyFile); err != nil {
		t.Fatal(err)
	}

	// Clean Bolt 1 -> GateOperation succeeds with exactly 2 total human approvals
	approveTwoDecisionsCLI(t, root, "yes", pending)
	final := loadTestState(t, engine, id)
	if final.Status != StatusComplete || len(final.Decisions) != 2 || final.Decisions[1].Gate != GateOperation {
		t.Fatalf("expected complete workflow with 2 approvals, got status=%s decisions=%d", final.Status, len(final.Decisions))
	}
}
