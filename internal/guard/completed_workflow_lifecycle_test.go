package guard

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestReadOnlyGitMergeBaseAllowedDuringActiveWorkflow(t *testing.T) {
	root, engine := initMultiWorkflowRepo(t)
	state, _, err := engine.Start(workflow.StartRequest{
		Intent:       "active workflow",
		Scope:        workflow.ScopeQuick,
		TwoDecisions: true,
	}, time.Now())
	if err != nil {
		t.Fatalf("start workflow: %v", err)
	}

	st, err := engine.State(state.ID)
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	active := []workflow.WorkflowState{st}
	for _, cmd := range []string{
		"git merge-base --is-ancestor HEAD 60203d4097a7587e0cae056b171e627daebaa8a2",
		"git -C .worktrees/b1 merge-base --is-ancestor HEAD 7856278",
	} {
		res := authorizeWorkflowCommand(engine, cmd, root, root, active)
		if !res.Allowed {
			t.Fatalf("expected read-only merge-base command %q to be allowed, got reason=%q", cmd, res.Reason)
		}
	}
}

func TestCompletedWorkflowSandboxIntegrateAndCleanAllowedWhileOtherWorkflowActive(t *testing.T) {
	root, engine := initMultiWorkflowRepo(t)
	now := time.Now().UTC()

	writeSpec := func(id string) []workflow.Artifact {
		t.Helper()
		dir := filepath.Join(root, ".mya", "workflows", id, "artifacts")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		var out []workflow.Artifact
		for _, key := range []string{"requirements", "edge_cases", "architecture", "test_plan", "bolt_plan"} {
			rel := filepath.Join(".mya", "workflows", id, "artifacts", key+".md")
			body := []byte(key + "\n")
			if err := os.WriteFile(filepath.Join(root, rel), body, 0o644); err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(body)
			out = append(out, workflow.Artifact{Key: key, Path: filepath.ToSlash(rel), Fingerprint: fmt.Sprintf("%x", sum)})
		}
		return out
	}

	approve := func(id string) {
		t.Helper()
		st, err := engine.State(id)
		if err != nil {
			t.Fatal(err)
		}
		if st.PendingApproval == nil {
			t.Fatalf("workflow %s has no pending approval", id)
		}
		if _, err := engine.Approve(id, workflow.HumanDecision{
			Kind:        workflow.DecisionApprove,
			EventID:     st.PendingApproval.EventID,
			Fingerprint: st.PendingApproval.Fingerprint,
		}, now); err != nil {
			t.Fatalf("approve %s: %v", id, err)
		}
	}

	makeWorktree := func(name string) string {
		t.Helper()
		wt := filepath.Join(root, ".worktrees", name)
		cmd := exec.Command("git", "worktree", "add", "-b", "sandbox/"+name, wt, "HEAD")
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("worktree add %s: %v (%s)", name, err, out)
		}
		return wt
	}

	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s: %v (%s)", args, dir, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	// Workflow A: completed two-decisions workflow with approved sandbox .worktrees/wf-a-b1.
	stateA, _, err := engine.Start(workflow.StartRequest{
		Intent:       "completed studio workflow",
		Scope:        workflow.ScopeQuick,
		TwoDecisions: true,
	}, now)
	if err != nil {
		t.Fatalf("start A: %v", err)
	}
	if _, err := engine.Report(stateA.ID, workflow.StageResult{Stage: workflow.StageInitialize, Outcome: workflow.ResultComplete}, now); err != nil {
		t.Fatalf("init A: %v", err)
	}
	if _, err := engine.Report(stateA.ID, workflow.StageResult{
		Stage:     workflow.StageSpecify,
		Outcome:   workflow.ResultComplete,
		Artifacts: writeSpec(stateA.ID),
		Bolts: []workflow.Bolt{{
			ID: "B1", Goal: "studio feature", AcceptanceCriteria: []string{"works"}, EdgeCases: []string{"none"},
			TargetFiles: []string{"studio.txt"}, TestEvidence: []string{"go test ./..."}, DefinitionOfDone: []string{"green"},
		}},
	}, now); err != nil {
		t.Fatalf("specify A: %v", err)
	}
	approve(stateA.ID)

	sbA := makeWorktree("wf-a-b1")
	if _, err := engine.Report(stateA.ID, workflow.StageResult{
		Stage: workflow.StagePrepareSandbox, Outcome: workflow.ResultComplete, BoltID: "B1", SandboxPath: ".worktrees/wf-a-b1",
	}, now); err != nil {
		t.Fatalf("prepare_sandbox A: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sbA, "studio.txt"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(sbA, "add", "--", "studio.txt")
	runGit(sbA, "commit", "-m", "feat: studio")
	if _, err := engine.Report(stateA.ID, workflow.StageResult{
		Stage: workflow.StageImplement, Outcome: workflow.ResultComplete, BoltID: "B1", ContextID: "impl-a",
	}, now); err != nil {
		t.Fatalf("implement A: %v", err)
	}
	if _, err := engine.Report(stateA.ID, workflow.StageResult{
		Stage: workflow.StageVerify, Outcome: workflow.ResultComplete, BoltID: "B1", ContextID: "qa-a",
		Evidence: []workflow.Evidence{{Gate: "unit", Verdict: "pass", Checks: []workflow.EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}}},
	}, now); err != nil {
		t.Fatalf("verify A: %v", err)
	}
	stA, err := engine.State(stateA.ID)
	if err != nil {
		t.Fatal(err)
	}
	headA := runGit(sbA, "rev-parse", "HEAD")
	if _, err := engine.RecordGateEvidence(stateA.ID, stA.Bolts[0].ImplementationFingerprint, headA, "PASS", []workflow.EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}, nil, nil, now); err != nil {
		t.Fatalf("record gate A: %v", err)
	}
	if _, err := engine.Report(stateA.ID, workflow.StageResult{
		Stage: workflow.StageReview, Outcome: workflow.ResultComplete, BoltID: "B1", ContextID: "rev-a",
	}, now); err != nil {
		t.Fatalf("review A: %v", err)
	}
	opRel := filepath.Join(".mya", "workflows", stateA.ID, "artifacts", "operation_summary.md")
	opBody := []byte("# Summary\n")
	if err := os.WriteFile(filepath.Join(root, opRel), opBody, 0o644); err != nil {
		t.Fatal(err)
	}
	opSum := sha256.Sum256(opBody)
	if _, err := engine.Report(stateA.ID, workflow.StageResult{
		Stage:     workflow.StageOperationSummary,
		Outcome:   workflow.ResultComplete,
		Artifacts: []workflow.Artifact{{Key: "operation_summary", Path: filepath.ToSlash(opRel), Fingerprint: fmt.Sprintf("%x", opSum)}},
	}, now); err != nil {
		t.Fatalf("operation_summary A: %v", err)
	}
	approve(stateA.ID)

	// Workflow B: concurrently active in StageImplement with its own sandbox .worktrees/wf-b-b1.
	stateB, _, err := engine.Start(workflow.StartRequest{
		Intent:       "other active shop workflow",
		Scope:        workflow.ScopeQuick,
		TwoDecisions: true,
	}, now)
	if err != nil {
		t.Fatalf("start B: %v", err)
	}
	if _, err := engine.Report(stateB.ID, workflow.StageResult{Stage: workflow.StageInitialize, Outcome: workflow.ResultComplete}, now); err != nil {
		t.Fatalf("init B: %v", err)
	}
	if _, err := engine.Report(stateB.ID, workflow.StageResult{
		Stage:     workflow.StageSpecify,
		Outcome:   workflow.ResultComplete,
		Artifacts: writeSpec(stateB.ID),
		Bolts: []workflow.Bolt{{
			ID: "B1", Goal: "shop feature", AcceptanceCriteria: []string{"works"}, EdgeCases: []string{"none"},
			TargetFiles: []string{"shop.txt"}, TestEvidence: []string{"go test ./..."}, DefinitionOfDone: []string{"green"},
		}},
	}, now); err != nil {
		t.Fatalf("specify B: %v", err)
	}
	approve(stateB.ID)
	_ = makeWorktree("wf-b-b1")
	if _, err := engine.Report(stateB.ID, workflow.StageResult{
		Stage: workflow.StagePrepareSandbox, Outcome: workflow.ResultComplete, BoltID: "B1", SandboxPath: ".worktrees/wf-b-b1",
	}, now); err != nil {
		t.Fatalf("prepare_sandbox B: %v", err)
	}

	stB, err := engine.State(stateB.ID)
	if err != nil {
		t.Fatalf("load B: %v", err)
	}
	active := []workflow.WorkflowState{stB}
	// Completed workflow A's approved sandbox must be allowed for integrate and clean even while B is active.
	for _, cmd := range []string{
		"mya sandbox integrate --base main --target integration wf-a-b1",
		"mya sandbox clean --delete-branch wf-a-b1",
	} {
		res := authorizeWorkflowCommand(engine, cmd, root, root, active)
		if !res.Allowed {
			t.Fatalf("expected completed workflow command %q to be allowed while B is active, got reason=%q", cmd, res.Reason)
		}
	}

	// Active unverified workflow B's sandbox must remain blocked for integrate and clean.
	for _, cmd := range []string{
		"mya sandbox integrate --base main --target integration wf-b-b1",
		"mya sandbox clean wf-b-b1",
	} {
		res := authorizeWorkflowCommand(engine, cmd, root, root, active)
		if res.Allowed {
			t.Fatalf("expected unverified active workflow command %q to remain blocked", cmd)
		}
	}
}
