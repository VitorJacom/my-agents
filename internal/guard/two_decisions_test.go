package guard

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/adapter"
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
	writes := []string{
		"git add -- src/a.ts src/c.go",
		"git add -A",
		"git rm -- src/a.ts",
		"git rm -r --cached src",
		"git commit -m 'fix: update src' -- src/a.ts src/c.go",
		"git commit -m 'fix: update src'",
	}
	for _, command := range writes {
		check(sandbox, command, true)
		check(filepath.Join(sandbox, "src"), command, true)
		check(root, command, false)
	}
	check(root, "git -C "+sandbox+" add -A", true)
	check(root, "git -C"+sandbox+" commit -m 'fix: update src'", true)
	for _, command := range []string{
		"git add -p src/c.go",
		"git add -f src/c.go",
		"git add ../outside",
		"git rm -f src/c.go",
		"git rm --force src/c.go",
		"git rm -r .",
		"git rm ../outside",
		"git rm /etc/passwd",
		"git rm .git/config",
		"git commit -am update",
		"git commit --amend -m update",
		"git commit --no-verify -m update",
		"git commit --no-edit",
		"git commit -m '' -- src/c.go",
		"git -C .. add -- src/c.go",
		"git -C ../bolt add -- src/c.go",
	} {
		check(sandbox, command, false)
	}
	// Integration worktree must never be allowed for active Bolt git writes.
	intWT := filepath.Join(root, ".worktrees", "integration")
	if err := os.MkdirAll(intWT, 0o700); err != nil {
		t.Fatal(err)
	}
	check(intWT, "git add -A", false)
	check(root, "git -C "+intWT+" add -A", false)

	if err := os.WriteFile(filepath.Join(sandbox, "src/c.go"), []byte("package src\nconst C = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, sandbox, "add", "--", "src/c.go")
	git(t, sandbox, "commit", "-m", "fix: update src", "--", "src/c.go")
	report(workflow.StageResult{Stage: workflow.StageImplement, ContextID: "implementer"})
	// Autonomous Bolt sandbox git remains allowed during Verify and Review.
	for _, command := range []string{"git add -A", "git commit -m 'test: verify'"} {
		check(sandbox, command, true)
		check(root, command, false)
	}
	report(workflow.StageResult{
		Stage: workflow.StageVerify, ContextID: "qa",
		Evidence: []workflow.Evidence{{Gate: "tests", Verdict: "PASS", Checks: []workflow.EvidenceCheck{{Command: "go test ./..."}}}},
	})
	for _, command := range []string{"git add -A", "git commit -m 'fix: review'"} {
		check(sandbox, command, true)
		check(root, command, false)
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
		// Verified Bolt may be synced and integrated before final approval,
		// but clean strictly waits for GateOperation approval.
		for _, command := range []string{
			"mya sandbox sync --base main bolt",
			"mya sandbox integrate --target integration bolt",
		} {
			if result := authorizeWorkflowCommand(engine, command, root, root, active); !result.Allowed {
				t.Errorf("%s denied %q: %+v", status, command, result)
			}
		}
		if result := authorizeWorkflowCommand(engine, "mya sandbox clean bolt", root, root, active); result.Allowed {
			t.Errorf("%s allowed clean before final approval", status)
		}
		for _, badTarget := range []string{"main", "master", "bolt"} {
			cmd := "mya sandbox integrate --target " + badTarget + " bolt"
			if result := authorizeWorkflowCommand(engine, cmd, root, root, active); result.Allowed {
				t.Errorf("%s allowed forbidden target %q", status, cmd)
			}
		}
		gate := "mya contract-integration-gate --workflow-id " + state.ID + " --workflow-repo " + root + " --repo " + sandbox + " --test-cmd 'go test ./...' --coverage 90 --json"
		if result := authorizeWorkflowCommand(engine, gate, sandbox, root, active); result.Allowed {
			t.Errorf("%s allowed integration gate after review", status)
		}
	}
}

func TestThreeTierSandboxLifecycleAndTargetGuard(t *testing.T) {
	root, engine, state := workflowFixture(t, true)
	// Two-decisions workflow in Construction with b1 verified (idx 0 < BoltIndex 1)
	// and b2 active (idx 1 == BoltIndex 1).
	state.TwoDecisions = true
	state.Phase = workflow.PhaseConstruction
	state.Stage = workflow.StageImplement
	state.Bolts = []workflow.Bolt{
		{ID: "b1", SandboxPath: ".worktrees/b1", TargetFiles: []string{"a.go"}},
		{ID: "b2", SandboxPath: ".worktrees/b2", TargetFiles: []string{"b.go"}},
	}
	state.BoltIndex = 1
	state.ExecutionWaves = [][]string{{"b1"}, {"b2"}}
	active := []workflow.WorkflowState{state}

	// sync allows both active (b2) and verified (b1) sandboxes.
	for _, cmd := range []string{
		"mya sandbox sync --base main b1",
		"mya sandbox sync --base main b2",
		"mya sandbox sync --base main --keep-conflict b1 b2",
	} {
		if res := authorizeWorkflowCommand(engine, cmd, root, root, active); !res.Allowed {
			t.Errorf("expected sync allowed for %q, got %+v", cmd, res)
		}
	}
	// integrate allows verified b1, denies active unverified b2 and mixed b1+b2.
	if res := authorizeWorkflowCommand(engine, "mya sandbox integrate --target integration b1", root, root, active); !res.Allowed {
		t.Errorf("expected integrate allowed for verified b1, got %+v", res)
	}
	for _, cmd := range []string{
		"mya sandbox integrate --target integration b2",
		"mya sandbox integrate --target integration b1 b2",
		"mya sandbox integrate --target main b1",
		"mya sandbox integrate --target master b1",
		"mya sandbox integrate --target b2 b1",
		"mya sandbox clean b1",
		"mya sandbox clean b2",
	} {
		if res := authorizeWorkflowCommand(engine, cmd, root, root, active); res.Allowed {
			t.Errorf("expected %q to be denied", cmd)
		}
	}

	// Non-two-decisions workflow must also reject --target matching any active Bolt sandbox or main/master.
	legacy := state
	legacy.TwoDecisions = false
	legacyActive := []workflow.WorkflowState{legacy}
	for _, badTarget := range []string{"main", "master", "b1", "b2"} {
		cmd := "mya sandbox integrate --target " + badTarget + " b1"
		if res := authorizeWorkflowCommand(engine, cmd, root, root, legacyActive); res.Allowed {
			t.Errorf("legacy workflow allowed forbidden target %q", cmd)
		}
	}
	if res := authorizeWorkflowCommand(engine, "mya sandbox clean b1", root, root, legacyActive); !res.Allowed {
		t.Errorf("legacy workflow denied clean for approved b1: %+v", res)
	}
}

func TestMergeHeadRootCWDWriteAndGitResolution(t *testing.T) {
	root, engine, state := workflowReviewFixture(t)
	sandbox := filepath.Join(root, ".worktrees", "bolt")

	// Create a real merge conflict in the Bolt sandbox so MERGE_HEAD is active.
	conflictRel := "conflict.txt"
	if err := os.WriteFile(filepath.Join(root, conflictRel), []byte("main version\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, root, "add", conflictRel)
	git(t, root, "commit", "-m", "main conflict change")

	if err := os.WriteFile(filepath.Join(sandbox, conflictRel), []byte("bolt version\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, sandbox, "add", conflictRel)
	git(t, sandbox, "commit", "-m", "bolt conflict change")

	// Trigger merge conflict (expected non-zero exit).
	mergeCmd := exec.Command("git", "merge", "--no-commit", "HEAD@{1}")
	mergeCmd.Dir = sandbox
	// Merge main branch commit into sandbox.
	mainHead := gitOutput(t, root, "rev-parse", "HEAD")
	mergeCmd = exec.Command("git", "merge", mainHead)
	mergeCmd.Dir = sandbox
	_ = mergeCmd.Run()

	if !hasMergeHead(sandbox) {
		t.Fatal("expected MERGE_HEAD to be present in Bolt sandbox")
	}

	conflictTarget := filepath.Join(sandbox, conflictRel)
	unrelatedTarget := filepath.Join(sandbox, "unrelated.txt")
	reservedTarget := filepath.Join(sandbox, ".mya.json")

	// During StageReview with CWD == repoRoot, conflict file write is routed via sandbox and allowed.
	res := checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{
		ToolName:   "edit_file",
		CWD:        root,
		TargetPath: conflictTarget,
	}, DefaultTimeout)
	if !res.Allowed {
		t.Fatalf("StageReview root-CWD write to conflict file denied: %+v", res)
	}
	// Unrelated and reserved files remain denied.
	for _, blocked := range []string{unrelatedTarget, reservedTarget} {
		if r := checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{
			ToolName:   "edit_file",
			CWD:        root,
			TargetPath: blocked,
		}, DefaultTimeout); r.Allowed {
			t.Fatalf("StageReview root-CWD write to %s should be denied", blocked)
		}
	}

	// git commit --no-edit is allowed while MERGE_HEAD is active; --amend and --no-verify remain denied.
	active, err := engine.ListActive()
	if err != nil {
		t.Fatal(err)
	}
	if r := authorizeWorkflowCommand(engine, "git commit --no-edit", sandbox, root, active); !r.Allowed {
		t.Fatalf("git commit --no-edit during MERGE_HEAD denied: %+v", r)
	}
	for _, bad := range []string{"git commit --amend --no-edit", "git commit --no-verify --no-edit"} {
		if r := authorizeWorkflowCommand(engine, bad, sandbox, root, active); r.Allowed {
			t.Fatalf("%q should be denied even during MERGE_HEAD", bad)
		}
	}

	// Also verify StageOperationSummary: MERGE_HEAD enables root-CWD write + git add/commit --no-edit.
	opState := state
	opState.Phase = workflow.PhaseOperation
	opState.Stage = workflow.StageOperationSummary
	opState.Status = workflow.StatusActive
	opState.PendingApproval = nil
	opActive := []workflow.WorkflowState{opState}
	if r := authorizeWorkflowCommand(engine, "git add "+conflictRel, sandbox, root, opActive); !r.Allowed {
		t.Fatalf("StageOperationSummary git add during MERGE_HEAD denied: %+v", r)
	}
	if r := authorizeWorkflowCommand(engine, "git commit --no-edit", sandbox, root, opActive); !r.Allowed {
		t.Fatalf("StageOperationSummary git commit --no-edit during MERGE_HEAD denied: %+v", r)
	}

	// Resolve and commit the merge -> MERGE_HEAD disappears -> OperationSummary git & conflict writes close.
	if err := os.WriteFile(conflictTarget, []byte("resolved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, sandbox, "add", conflictRel)
	git(t, sandbox, "commit", "--no-edit")
	if hasMergeHead(sandbox) {
		t.Fatal("expected MERGE_HEAD to be cleared after commit")
	}
	if r := authorizeWorkflowCommand(engine, "git commit --no-edit", sandbox, root, active); r.Allowed {
		t.Fatal("git commit --no-edit without MERGE_HEAD should be denied")
	}
	if r := authorizeWorkflowCommand(engine, "git add "+conflictRel, sandbox, root, opActive); r.Allowed {
		t.Fatal("StageOperationSummary git add without MERGE_HEAD should be denied")
	}
	if r := checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{
		ToolName:   "edit_file",
		CWD:        root,
		TargetPath: conflictTarget,
	}, DefaultTimeout); r.Allowed {
		t.Fatal("StageReview root-CWD write after MERGE_HEAD cleared should be denied")
	}
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out[:len(out)-1])
}
