package guard

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestTwoDecisionsGitWritesOnlyDuringImplementation(t *testing.T) {
	root, engine := initMultiWorkflowRepo(t)
	state, _, err := engine.Start(workflow.StartRequest{Intent: "update src", Scope: workflow.ScopeQuick, TwoDecisions: true}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	report := func(result workflow.StageResult) {
		t.Helper()
		result.Outcome = workflow.ResultComplete
		if _, err := engine.Report(state.ID, result, time.Now()); err != nil {
			t.Fatal(err)
		}
		state, err = engine.State(state.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	report(workflow.StageResult{Stage: workflow.StageInitialize})
	bolt := workflow.Bolt{
		ID: "bolt", Goal: "update src", AcceptanceCriteria: []string{"works"}, EdgeCases: []string{"empty"},
		TargetFiles: []string{"src/a.ts", "src/c.go"}, TestEvidence: []string{"go test ./..."}, DefinitionOfDone: []string{"verified"},
	}
	plan := workflow.StageResult{Stage: workflow.StageSpecify, Bolts: []workflow.Bolt{bolt}}
	if err := os.MkdirAll(filepath.Join(root, ".mya", "workflows", state.ID, "artifacts"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"requirements", "edge_cases", "architecture", "test_plan", "bolt_plan"} {
		path := filepath.Join(".mya", "workflows", state.ID, "artifacts", key+".md")
		contents := []byte(key + "\n")
		if err := os.WriteFile(filepath.Join(root, path), contents, 0o600); err != nil {
			t.Fatal(err)
		}
		plan.Artifacts = append(plan.Artifacts, workflow.Artifact{Key: key, Path: path, Fingerprint: fmt.Sprintf("%x", sha256.Sum256(contents))})
	}
	report(plan)
	approveCurrent(t, engine, state.ID)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	git(t, root, "worktree", "add", "--detach", sandbox, "HEAD")
	report(workflow.StageResult{Stage: workflow.StagePrepareSandbox, SandboxPath: ".worktrees/bolt"})
	check := func(cwd, command string, allowed bool) {
		t.Helper()
		result := authorizeWorkflowCommand(engine, command, cwd, root, []workflow.WorkflowState{state})
		if result.Allowed != allowed {
			t.Errorf("%s in %s running %q: %+v", state.Stage, cwd, command, result)
		}
	}
	writes := []string{"git add -- src/a.ts src/c.go", "git commit -m 'fix: update src' -- src/a.ts src/c.go"}
	for _, command := range writes {
		check(sandbox, command, true)
		check(root, command, false)
		check(filepath.Join(sandbox, "src"), command, false)
		check(sandbox, command+" go.mod", false)
	}
	for _, command := range []string{
		"git add -A", "git add -- .", "git add -- src", "git add -- 'src/*'", "git add src/c.go",
		"git commit -am update", "git commit -m update", "git commit -m update -- .",
		"git commit -m update -- src", "git commit -m '' -- src/c.go",
		"git -C . add -- src/c.go",
	} {
		check(sandbox, command, false)
	}
	if err := os.WriteFile(filepath.Join(sandbox, "src/c.go"), []byte("package src\nconst C = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, sandbox, "add", "--", "src/c.go")
	git(t, sandbox, "commit", "-m", "fix: update src", "--", "src/c.go")
	report(workflow.StageResult{Stage: workflow.StageImplement, ContextID: "implementer"})
	for _, command := range writes {
		check(sandbox, command, false)
	}
	report(workflow.StageResult{
		Stage: workflow.StageVerify, ContextID: "qa",
		Evidence: []workflow.Evidence{{Gate: "tests", Verdict: "PASS", Checks: []workflow.EvidenceCheck{{Command: "go test ./..."}}}},
	})
	for _, command := range writes {
		check(sandbox, command, false)
	}
}

func TestTwoDecisionsRejectsIntegrationIntoActiveSandbox(t *testing.T) {
	root, engine, quick := workflowFixture(t, true)
	quick.TwoDecisions = true
	quick.Decisions = quick.Decisions[:1]
	approved := startImplementWorkflow(t, root, engine, "source", "source", ".worktrees/source", []string{"other.go"})
	approved.BoltIndex = 1
	active := []workflow.WorkflowState{quick, approved}
	for _, target := range []string{"bolt", "integration"} {
		command := "mya sandbox integrate --target " + target + " source"
		if result := authorizeWorkflowCommand(engine, command, root, root, active); result.Allowed != (target == "integration") {
			t.Errorf("unexpected decision for %q: %+v", command, result)
		}
	}
}

func TestTwoDecisionsSandboxLifecycleWaitsForFinalApproval(t *testing.T) {
	root, engine, state := workflowReviewFixture(t)
	state.TwoDecisions = true
	state.Decisions = state.Decisions[:1]
	state.Phase = workflow.PhaseOperation
	state.Stage = workflow.StageOperationSummary
	sandbox := filepath.Join(root, state.Bolts[0].SandboxPath)
	for _, status := range []workflow.WorkflowStatus{workflow.StatusActive, workflow.StatusAwaitingApproval} {
		state.Status = status
		if status == workflow.StatusAwaitingApproval {
			state.PendingApproval = &workflow.ApprovalRequest{Gate: workflow.GateOperation, Stage: state.Stage}
		}
		active := []workflow.WorkflowState{state}
		for _, command := range []string{"mya sandbox integrate --target integration bolt", "mya sandbox clean bolt"} {
			if result := authorizeWorkflowCommand(engine, command, root, root, active); result.Allowed {
				t.Errorf("%s allowed %q", status, command)
			}
		}
		gate := "mya contract-integration-gate --workflow-id " + state.ID + " --workflow-repo " + root + " --repo " + sandbox + " --test-cmd 'go test ./...' --coverage 90 --json"
		if result := authorizeWorkflowCommand(engine, gate, sandbox, root, active); result.Allowed {
			t.Errorf("%s allowed integration gate after review", status)
		}
	}
}
