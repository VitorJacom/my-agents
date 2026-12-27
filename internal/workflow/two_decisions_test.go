package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTwoDecisionsStartRestrictions(t *testing.T) {
	for _, request := range []StartRequest{
		{Scope: ScopeFeature, RunIdeation: true},
		{Scope: ScopeDeep},
		{Scope: ScopeQuick, RunIdeation: true},
	} {
		_, engine := newWorkflowTestEngine(t)
		request.Intent = "change README"
		request.TwoDecisions = true
		if _, _, err := engine.Start(request, time.Now()); err == nil {
			t.Errorf("accepted %+v", request)
		}
	}

	_, engine := newWorkflowTestEngine(t)
	state, _, err := engine.Start(StartRequest{Intent: "change README", Scope: ScopeQuick, TwoDecisions: true}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	reportTwoDecisionsStage(t, engine, state.ID, StageResult{Stage: StageInitialize})
	_, err = engine.Report(state.ID, StageResult{
		Stage: StageSpecify, Outcome: ResultComplete,
		Artifacts: requiredTestArtifacts(t, engine, state.ID),
		Bolts:     []Bolt{validTestBolt(), validTestBoltWithID("bolt-2")},
	}, time.Now())
	if err == nil {
		t.Fatal("accepted multiple Bolts")
	}
}

func reportTwoDecisionsStage(t *testing.T, engine *Engine, id string, result StageResult) {
	t.Helper()
	result.Outcome = ResultComplete
	if _, err := engine.Report(id, result, time.Now()); err != nil {
		t.Fatalf("report %s: %v", result.Stage, err)
	}
}

func approveTwoDecisionsCLI(t *testing.T, root, channel string, pending *ApprovalRequest) {
	t.Helper()
	args := []string{"approve", "--repo", root}
	var input bytes.Buffer
	switch channel {
	case "json":
		args = append(args, "--json")
		decision := HumanDecision{Kind: DecisionApprove, Gate: pending.Gate, EventID: pending.EventID, Fingerprint: pending.Fingerprint}
		if err := json.NewEncoder(&input).Encode(decision); err != nil {
			t.Fatal(err)
		}
	case "prompt":
		input.WriteString("a\n")
	case "yes":
		args = append(args, "--yes")
	default:
		t.Fatalf("unknown approval channel %q", channel)
	}
	var stdout, stderr bytes.Buffer
	if code := RunCLI(context.Background(), args, &input, &stdout, &stderr); code != 0 {
		t.Fatalf("approve %s: %s", channel, stderr.String())
	}
	if channel == "prompt" && !strings.Contains(stdout.String(), string(pending.Gate)) {
		t.Fatalf("missing gate in prompt: %s", stdout.String())
	}
}

func startTwoDecisionsImplementation(t *testing.T, channel string) (string, *Engine, WorkflowState) {
	t.Helper()
	root, engine := newWorkflowTestEngine(t)
	var stdout, stderr bytes.Buffer
	args := []string{"start", "--repo", root, "--scope", "quick", "--two-decisions", "--intent", "change README", "--json"}
	if code := RunCLI(context.Background(), args, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("start: %s", stderr.String())
	}
	var output cliOutput
	if err := json.Unmarshal(stdout.Bytes(), &output); err != nil || output.State == nil || !output.State.TwoDecisions {
		t.Fatalf("start JSON: %s, err=%v", stdout.String(), err)
	}
	id := output.State.ID
	reportTwoDecisionsStage(t, engine, id, StageResult{Stage: StageInitialize})
	bolt := validTestBolt()
	bolt.TargetFiles = []string{"README.md"}
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage: StageSpecify, Artifacts: requiredTestArtifacts(t, engine, id), Bolts: []Bolt{bolt},
	})
	plan := loadTestState(t, engine, id).PendingApproval
	if plan == nil || plan.Gate != GateInception {
		t.Fatalf("plan request: %+v", plan)
	}
	approveTwoDecisionsCLI(t, root, channel, plan)
	state := loadTestState(t, engine, id)
	if !state.TwoDecisions || state.Stage != StagePrepareSandbox || state.PendingApproval != nil ||
		len(state.Decisions) != 1 || state.Decisions[0].EventID != plan.EventID {
		t.Fatalf("expected one plan approval: %+v", state)
	}
	sandbox := createWaveTestWorktree(t, root, ".worktrees/bolt", "sandbox/bolt")
	reportTwoDecisionsStage(t, engine, id, StageResult{Stage: StagePrepareSandbox, SandboxPath: ".worktrees/bolt"})
	if err := engine.AuthorizeWriteForBolt(id, bolt.ID, filepath.Join(sandbox, "README.md"), sandbox); err != nil {
		t.Fatalf("approved write: %v", err)
	}
	return root, engine, loadTestState(t, engine, id)
}

func twoDecisionsAwaitingResult(t *testing.T, channel string) (string, *Engine, WorkflowState) {
	t.Helper()
	root, engine, state := startTwoDecisionsImplementation(t, channel)
	id := state.ID
	sandbox := filepath.Join(root, state.Bolts[0].SandboxPath)
	if err := os.WriteFile(filepath.Join(sandbox, "README.md"), []byte("implemented\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	implementation := StageResult{Stage: StageImplement, Outcome: ResultComplete, ContextID: "implementer"}
	if _, err := engine.Report(id, implementation, time.Now()); !errors.Is(err, ErrStaleEvidence) {
		t.Fatalf("uncommitted implementation: %v", err)
	}
	runGitTest(t, sandbox, "add", "--", "README.md")
	runGitTest(t, sandbox, "commit", "-m", "docs: update README", "--", "README.md")
	reportTwoDecisionsStage(t, engine, id, implementation)
	checks := []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage: StageVerify, ContextID: "qa",
		Evidence: []Evidence{{Gate: "unit-tests", Verdict: "PASS", Checks: checks}},
	})
	review := StageResult{Stage: StageReview, Outcome: ResultComplete, ContextID: "reviewer"}
	if _, err := engine.Report(id, review, time.Now()); err == nil {
		t.Fatal("review accepted without verified integration evidence")
	}
	state = loadTestState(t, engine, id)
	commit, err := runGit(context.Background(), sandbox, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.RecordGateEvidence(id, state.Bolts[0].ImplementationFingerprint, strings.TrimSpace(commit), "PASS", checks, floatPointer(90), floatPointer(85), time.Now()); err != nil {
		t.Fatal(err)
	}
	untracked := filepath.Join(sandbox, "untracked.txt")
	if err := os.WriteFile(untracked, []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(id, review, time.Now()); !errors.Is(err, ErrStaleEvidence) {
		t.Fatalf("dirty review: %v", err)
	}
	if err := os.Remove(untracked); err != nil {
		t.Fatal(err)
	}
	reportTwoDecisionsStage(t, engine, id, review)
	state = loadTestState(t, engine, id)
	if state.Stage != StageOperationSummary || state.PendingApproval != nil || len(state.Decisions) != 1 || len(ApprovedBoltSandboxes(state)) != 0 {
		t.Fatalf("expected summary before final approval: %+v", state)
	}
	summary := writeTestArtifact(t, engine, id, "operation_summary", "operation.md", "verified delivery\n")
	reportTwoDecisionsStage(t, engine, id, StageResult{Stage: StageOperationSummary, Artifacts: []Artifact{summary}})
	state = loadTestState(t, engine, id)
	if state.PendingApproval == nil || state.PendingApproval.Gate != GateOperation || len(state.Decisions) != 1 ||
		state.PendingApproval.EventID == state.Decisions[0].EventID || len(ApprovedBoltSandboxes(state)) != 0 {
		t.Fatalf("expected one pending result decision: %+v", state)
	}
	return root, engine, state
}

func TestTwoDecisionsApprovalChannels(t *testing.T) {
	for _, channel := range []string{"json", "prompt", "yes"} {
		t.Run(channel, func(t *testing.T) {
			root, engine, state := twoDecisionsAwaitingResult(t, channel)
			reopened, err := Open(root)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := reopened.Approve(state.ID, state.Decisions[0], time.Now()); err == nil {
				t.Fatal("replayed plan approval at result gate")
			}
			approveTwoDecisionsCLI(t, root, channel, state.PendingApproval)
			final := loadTestState(t, engine, state.ID)
			if final.Status != StatusComplete || final.PendingApproval != nil || len(final.Decisions) != 2 ||
				final.Decisions[1].EventID != state.PendingApproval.EventID || final.Decisions[1].Gate != GateOperation {
				t.Fatalf("expected exactly two approvals: %+v", final)
			}
			if _, err := reopened.Approve(state.ID, final.Decisions[1], time.Now()); err == nil {
				t.Fatal("replayed final approval")
			}
		})
	}
}

func TestTwoDecisionsRejectsDriftAtFinalApproval(t *testing.T) {
	for _, change := range []string{"diff", "untracked", "HEAD", "operation.md", "bolt-plan.md"} {
		t.Run(change, func(t *testing.T) {
			root, engine, state := twoDecisionsAwaitingResult(t, "yes")
			sandbox := filepath.Join(root, state.Bolts[0].SandboxPath)
			var path string
			switch change {
			case "HEAD":
				runGitTest(t, sandbox, "commit", "--allow-empty", "-m", "changed HEAD")
			case "diff":
				path = filepath.Join(sandbox, "README.md")
			case "untracked":
				path = filepath.Join(sandbox, "untracked.txt")
			default:
				path = filepath.Join(root, workflowDirectory, state.ID, "artifacts", change)
			}
			if path != "" {
				if err := os.WriteFile(path, []byte("changed\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			pending := state.PendingApproval
			decision := HumanDecision{Kind: DecisionApprove, Gate: pending.Gate, EventID: pending.EventID, Fingerprint: pending.Fingerprint}
			if _, err := engine.Approve(state.ID, decision, time.Now()); err == nil {
				t.Fatalf("approved stale %s", change)
			}
			after := loadTestState(t, engine, state.ID)
			if after.Status != StatusAwaitingApproval || len(after.Decisions) != 1 {
				t.Fatalf("failed approval mutated state: %+v", after)
			}
		})
	}
}

func TestTwoDecisionsBindsEvidenceAndTargets(t *testing.T) {
	_, _, state := twoDecisionsAwaitingResult(t, "yes")
	for _, change := range []string{"evidence", "targets"} {
		t.Run(change, func(t *testing.T) {
			changed, err := cloneState(state)
			if err != nil {
				t.Fatal(err)
			}
			if change == "evidence" {
				changed.Evidence = changed.Evidence[:1]
			} else {
				changed.Bolts[0].TargetFiles = append(changed.Bolts[0].TargetFiles, "extra.go")
			}
			if err := validateState(changed); err == nil {
				t.Fatalf("accepted pending result with changed %s", change)
			}
		})
	}
}

func TestTwoDecisionsAmendNonBlockingAndAudited(t *testing.T) {
	root, engine, state := startTwoDecisionsImplementation(t, "yes")
	bolt := state.Bolts[0]
	sandbox := filepath.Join(root, bolt.SandboxPath)
	target := filepath.Join(sandbox, "extra.go")

	// Blank reason must fail closed in two-decisions mode.
	if _, err := engine.AmendBoltTargets(state.ID, bolt.ID, []string{"extra.go"}, "   ", time.Now()); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("blank reason error = %v, want ErrInvalidRequest", err)
	}

	// First amendment: non-blocking, snapshots OriginalTargetFiles, keeps GateInception valid.
	dir, err := engine.AmendBoltTargets(state.ID, bolt.ID, []string{"extra.go"}, "needed helper file", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if dir.Kind != DirectiveDispatch || dir.Stage != StageImplement {
		t.Fatalf("amend directive = %+v, want dispatch implement", dir)
	}
	updated := loadTestState(t, engine, state.ID)
	if updated.Status != StatusActive || updated.PendingApproval != nil || updated.Stage != StageImplement || len(updated.Decisions) != 1 {
		t.Fatalf("expected non-blocking amend without new approval: %+v", updated)
	}
	if !hasCurrentApproval(updated, GateInception) {
		t.Fatal("GateInception should remain valid after non-blocking two-decisions amendment")
	}
	if len(updated.Bolts[0].OriginalTargetFiles) != 1 || updated.Bolts[0].OriginalTargetFiles[0] != "README.md" {
		t.Fatalf("OriginalTargetFiles = %v, want [README.md]", updated.Bolts[0].OriginalTargetFiles)
	}
	if len(updated.Bolts[0].TargetAmendments) != 1 || updated.Bolts[0].TargetAmendments[0].Reason != "needed helper file" || updated.Bolts[0].TargetAmendments[0].Stage != StageImplement {
		t.Fatalf("TargetAmendments = %+v", updated.Bolts[0].TargetAmendments)
	}
	if err := engine.AuthorizeWriteForBolt(state.ID, bolt.ID, target, sandbox); err != nil {
		t.Fatalf("amended target should be immediately writable: %v", err)
	}

	// Second amendment with directory glob: OriginalTargetFiles must remain unchanged.
	if _, err := engine.AmendBoltTargets(state.ID, bolt.ID, []string{"src/helpers/**"}, "add helper package", time.Now()); err != nil {
		t.Fatal(err)
	}
	updated = loadTestState(t, engine, state.ID)
	if len(updated.Bolts[0].OriginalTargetFiles) != 1 || updated.Bolts[0].OriginalTargetFiles[0] != "README.md" {
		t.Fatalf("OriginalTargetFiles mutated on 2nd amend: %v", updated.Bolts[0].OriginalTargetFiles)
	}
	if len(updated.Bolts[0].TargetAmendments) != 2 || updated.Bolts[0].TargetAmendments[1].Paths[0] != "src/helpers/" {
		t.Fatalf("2nd TargetAmendment = %+v", updated.Bolts[0].TargetAmendments)
	}
	if err := engine.AuthorizeWriteForBolt(state.ID, bolt.ID, filepath.Join(sandbox, "src", "helpers", "util.go"), sandbox); err != nil {
		t.Fatalf("amended directory target should be writable: %v", err)
	}

	// Implement, commit, and reach StageVerify, then amend during verify -> resets to StageImplement.
	if err := os.WriteFile(filepath.Join(sandbox, "README.md"), []byte("updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, sandbox, "add", "--", "README.md")
	runGitTest(t, sandbox, "commit", "-m", "feat: update README", "--", "README.md")
	reportTwoDecisionsStage(t, engine, state.ID, StageResult{Stage: StageImplement, ContextID: "impl-1"})
	if _, err := engine.AmendBoltTargets(state.ID, bolt.ID, []string{"docs/notes.md"}, "add verification note", time.Now()); err != nil {
		t.Fatal(err)
	}
	updated = loadTestState(t, engine, state.ID)
	if updated.Stage != StageImplement || updated.Bolts[0].ImplementationFingerprint != "" {
		t.Fatalf("amend during verify did not reset to implement: stage=%s fp=%q", updated.Stage, updated.Bolts[0].ImplementationFingerprint)
	}
	if got := updated.Bolts[0].TargetAmendments[2].Stage; got != StageVerify {
		t.Fatalf("amendment stage = %s, want %s", got, StageVerify)
	}

	// Re-implement, verify, record gate evidence, and check StageReview + StageOperationSummary directives surface amendments.
	reportTwoDecisionsStage(t, engine, state.ID, StageResult{Stage: StageImplement, ContextID: "impl-2"})
	checks := []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}
	reportTwoDecisionsStage(t, engine, state.ID, StageResult{
		Stage: StageVerify, ContextID: "qa-1",
		Evidence: []Evidence{{Gate: "unit-tests", Verdict: "PASS", Checks: checks}},
	})
	reviewDir, err := engine.Next(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reviewDir.Stage != StageReview || len(reviewDir.Amendments) != 3 {
		t.Fatalf("StageReview directive amendments = %+v, want 3", reviewDir.Amendments)
	}
	updated = loadTestState(t, engine, state.ID)
	commit, err := runGit(context.Background(), sandbox, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.RecordGateEvidence(state.ID, updated.Bolts[0].ImplementationFingerprint, strings.TrimSpace(commit), "PASS", checks, floatPointer(90), floatPointer(85), time.Now()); err != nil {
		t.Fatal(err)
	}
	reportTwoDecisionsStage(t, engine, state.ID, StageResult{Stage: StageReview, ContextID: "rev-1"})
	opDir, err := engine.Next(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if opDir.Stage != StageOperationSummary || len(opDir.Amendments) != 3 {
		t.Fatalf("StageOperationSummary directive amendments = %+v, want 3", opDir.Amendments)
	}
	summary := writeTestArtifact(t, engine, state.ID, "operation_summary", "operation.md", "summary\n")
	gateDir, err := engine.Report(state.ID, StageResult{Stage: StageOperationSummary, Outcome: ResultComplete, Artifacts: []Artifact{summary}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if gateDir.Kind != DirectiveAskHuman || len(gateDir.Amendments) != 3 {
		t.Fatalf("GateOperation directive amendments = %+v, want 3", gateDir.Amendments)
	}

	// GateOperation must bind TargetAmendments: tampering invalidates state.
	tampered, err := cloneState(loadTestState(t, engine, state.ID))
	if err != nil {
		t.Fatal(err)
	}
	tampered.Bolts[0].TargetAmendments[0].Reason = "tampered reason"
	if err := validateState(tampered); err == nil {
		t.Fatal("GateOperation accepted tampered TargetAmendments")
	}
}

func TestLegacyAmendRequiresHumanBoltPlanApproval(t *testing.T) {
	root, engine, state := startAtImplementStage(t)
	bolt := state.Bolts[0]
	sandbox := filepath.Join(root, bolt.SandboxPath)
	target := filepath.Join(sandbox, "extra.go")
	if _, err := engine.AmendBoltTargets(state.ID, bolt.ID, []string{"extra.go"}, "additional target", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := engine.AuthorizeWriteForBolt(state.ID, bolt.ID, target, sandbox); err == nil {
		t.Fatal("legacy mode allowed amended target before human approval")
	}
	pending := loadTestState(t, engine, state.ID)
	if pending.Status != StatusAwaitingApproval || pending.PendingApproval == nil || pending.PendingApproval.Gate != GateBoltPlan {
		t.Fatalf("legacy amend should pause at GateBoltPlan: %+v", pending)
	}
	approveTestGate(t, engine, state.ID)
	if err := engine.AuthorizeWriteForBolt(state.ID, bolt.ID, target, sandbox); err != nil {
		t.Fatalf("approved legacy amended target: %v", err)
	}
}

func TestSandboxTiersAcrossLifecycle(t *testing.T) {
	// Two-decisions multi-bolt state progression.
	tdState := WorkflowState{
		TwoDecisions: true,
		Phase:        PhaseConstruction,
		Stage:        StageImplement,
		Status:       StatusActive,
		BoltIndex:    0,
		ExecutionWaves: [][]string{
			{"b1", "b2"},
			{"b3"},
		},
		Bolts: []Bolt{
			{ID: "b1", SandboxPath: ".worktrees/b1"},
			{ID: "b2", SandboxPath: ".worktrees/b2"},
			{ID: "b3", SandboxPath: ".worktrees/b3"},
		},
	}
	active := ActiveConstructionBoltSandboxes(tdState)
	if !active["b1"] || !active[".worktrees/b1"] || !active["b2"] || active["b3"] {
		t.Fatalf("wave 1 active sandboxes = %+v", active)
	}
	if verified := VerifiedBoltSandboxes(tdState); len(verified) != 0 {
		t.Fatalf("expected no verified sandboxes yet: %+v", verified)
	}
	if approved := ApprovedBoltSandboxes(tdState); len(approved) != 0 {
		t.Fatalf("expected no approved sandboxes yet: %+v", approved)
	}

	// After b1 finishes review and BoltIndex advances to 1 (b2 in StageVerify):
	tdState.BoltIndex = 1
	tdState.Stage = StageVerify
	active = ActiveConstructionBoltSandboxes(tdState)
	if active["b1"] || !active["b2"] || active["b3"] {
		t.Fatalf("active after b1 verified = %+v", active)
	}
	verified := VerifiedBoltSandboxes(tdState)
	if !verified["b1"] || !verified[".worktrees/b1"] || verified["b2"] || verified["b3"] {
		t.Fatalf("verified after b1 = %+v", verified)
	}
	if approved := ApprovedBoltSandboxes(tdState); len(approved) != 0 {
		t.Fatalf("two-decisions approved must remain empty before GateOperation: %+v", approved)
	}

	// In PhaseOperation / StageOperationSummary: all Bolts verified, none active, none approved yet.
	tdState.Phase = PhaseOperation
	tdState.Stage = StageOperationSummary
	tdState.BoltIndex = 2
	if active := ActiveConstructionBoltSandboxes(tdState); len(active) != 0 {
		t.Fatalf("active in PhaseOperation = %+v, want empty", active)
	}
	verified = VerifiedBoltSandboxes(tdState)
	if !verified["b1"] || !verified["b2"] || !verified["b3"] {
		t.Fatalf("verified in PhaseOperation = %+v, want all 3", verified)
	}

	// Legacy mode: VerifiedBoltSandboxes delegates to ApprovedBoltSandboxes.
	legacyState := WorkflowState{
		TwoDecisions: false,
		Phase:        PhaseConstruction,
		Stage:        StageImplement,
		Status:       StatusActive,
		BoltIndex:    1,
		ExecutionWaves: [][]string{
			{"b1"},
			{"b2"},
		},
		Bolts: []Bolt{
			{ID: "b1", SandboxPath: ".worktrees/b1"},
			{ID: "b2", SandboxPath: ".worktrees/b2"},
		},
	}
	legacyVerified := VerifiedBoltSandboxes(legacyState)
	legacyApproved := ApprovedBoltSandboxes(legacyState)
	if !legacyVerified["b1"] || legacyVerified["b2"] || len(legacyVerified) != len(legacyApproved) {
		t.Fatalf("legacy verified = %+v, approved = %+v", legacyVerified, legacyApproved)
	}
}

func TestTwoDecisionsFinalReviseAndReject(t *testing.T) {
	for _, kind := range []DecisionKind{DecisionRevise, DecisionReject} {
		t.Run(string(kind), func(t *testing.T) {
			root, engine, state := twoDecisionsAwaitingResult(t, "yes")
			summary := filepath.Join(root, workflowDirectory, state.ID, "artifacts", "operation.md")
			if err := os.WriteFile(summary, []byte("changed summary\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			pending := state.PendingApproval
			decision := HumanDecision{Kind: kind, Gate: pending.Gate, EventID: pending.EventID, Fingerprint: pending.Fingerprint}
			wrongEvent, wrongFingerprint := decision, decision
			wrongEvent.EventID = state.Decisions[0].EventID
			wrongFingerprint.Fingerprint = state.Decisions[0].Fingerprint
			for _, stale := range []HumanDecision{wrongEvent, wrongFingerprint} {
				if _, err := engine.Approve(state.ID, stale, time.Now()); !errors.Is(err, ErrApprovalMismatch) {
					t.Fatalf("mismatched %s decision: %v", kind, err)
				}
			}
			var stdout, stderr bytes.Buffer
			args := []string{"approve", "--repo", root, "--yes"}
			if code := RunCLI(context.Background(), args, nil, &stdout, &stderr); code == 0 {
				t.Fatal("approved changed summary")
			}
			args[len(args)-1] = "--" + string(kind)
			stderr.Reset()
			if code := RunCLI(context.Background(), args, nil, &stdout, &stderr); code != 0 {
				t.Fatalf("%s changed summary: %s", kind, stderr.String())
			}
			after := loadTestState(t, engine, state.ID)
			if after.PendingApproval != nil || len(ApprovedBoltSandboxes(after)) != 0 {
				t.Fatalf("unexpected result after %s: %+v", kind, after)
			}
			if kind == DecisionReject && after.Status != StatusRejected {
				t.Fatalf("rejection status: %s", after.Status)
			}
			if kind == DecisionRevise && (after.Stage != StageImplement || after.Bolts[0].ImplementationFingerprint != "") {
				t.Fatalf("revision did not reset implementation: %+v", after)
			}
		})
	}
}

func TestTwoDecisionsLegacyQuickKeepsSeparateGates(t *testing.T) {
	_, engine, state := startQuickWorkflowAwaitingInception(t)
	encoded, err := json.Marshal(state)
	if err != nil || bytes.Contains(encoded, []byte("two_decisions")) {
		t.Fatalf("legacy state JSON: %s, err=%v", encoded, err)
	}
	approveTestGate(t, engine, state.ID)
	after := loadTestState(t, engine, state.ID)
	if after.TwoDecisions || after.PendingApproval == nil || after.PendingApproval.Gate != GateBoltPlan {
		t.Fatalf("legacy plan approval: %+v", after)
	}
}

func TestTwoDecisionsLegacyWaveSecondBoltRevision(t *testing.T) {
	_, engine, state, _, sandbox := startTwoBoltWaveAtSandboxStage(t)
	id := state.ID
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage: StagePrepareSandbox, SandboxPaths: map[string]string{"bolt-a": ".worktrees/bolt-a", "bolt-b": ".worktrees/bolt-b"},
	})
	for _, bolt := range state.Bolts {
		reportTwoDecisionsStage(t, engine, id, StageResult{Stage: StageImplement, BoltID: bolt.ID, ContextID: "impl-" + bolt.ID})
	}
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage: StageVerify, ContextID: "qa-a", Evidence: []Evidence{{Gate: "unit", Verdict: "PASS", Checks: []EvidenceCheck{{Command: "go test ./..."}}}},
	})
	reportTwoDecisionsStage(t, engine, id, StageResult{Stage: StageReview, ContextID: "review-a"})
	approveTestGate(t, engine, id)
	if _, err := engine.Report(id, StageResult{Stage: StageVerify, Outcome: ResultNeedsRevision, ContextID: "qa-b", Findings: []string{"fix B"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := engine.AuthorizeWriteForBolt(id, "bolt-b", filepath.Join(sandbox, "internal", "b.go"), sandbox); err != nil {
		t.Fatalf("second Bolt revision write: %v", err)
	}
	reportTwoDecisionsStage(t, engine, id, StageResult{Stage: StageImplement, BoltID: "bolt-b", ContextID: "retry-b"})
	after := loadTestState(t, engine, id)
	first, ok := workerRecordFor(after, "bolt-a")
	if after.Stage != StageVerify || after.BoltIndex != 1 || !ok || first.Status != WorkerReported ||
		len(after.Decisions) != 3 || after.Decisions[2].Gate != GateBoltResult {
		t.Fatalf("revision lost first Bolt approval: %+v", after)
	}
}

func TestAmendBoltTargetsRejectsSameWaveOverlap(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	state, _, err := engine.Start(StartRequest{
		Intent:       "parallel wave amend overlap",
		Scope:        ScopeFeature,
		TwoDecisions: true,
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	reportTwoDecisionsStage(t, engine, state.ID, StageResult{Stage: StageInitialize})

	boltA := validTestBoltWithID("bolt-a")
	boltA.TargetFiles = []string{"internal/a.go"}
	boltB := validTestBoltWithID("bolt-b")
	boltB.TargetFiles = []string{"internal/b.go"}
	reportTwoDecisionsStage(t, engine, state.ID, StageResult{
		Stage:     StageSpecify,
		Artifacts: requiredTestArtifacts(t, engine, state.ID),
		Bolts:     []Bolt{boltA, boltB},
	})
	approveTestGate(t, engine, state.ID)

	createWaveTestWorktree(t, root, ".worktrees/bolt-a", "sandbox/bolt-a")
	createWaveTestWorktree(t, root, ".worktrees/bolt-b", "sandbox/bolt-b")
	reportTwoDecisionsStage(t, engine, state.ID, StageResult{
		Stage: StagePrepareSandbox,
		SandboxPaths: map[string]string{
			"bolt-a": ".worktrees/bolt-a",
			"bolt-b": ".worktrees/bolt-b",
		},
	})

	before := loadTestState(t, engine, state.ID)
	if len(before.ExecutionWaves) != 1 || len(before.ExecutionWaves[0]) != 2 {
		t.Fatalf("expected 2 bolts in wave 0, got %+v", before.ExecutionWaves)
	}

	for _, overlapTarget := range []string{"internal/b.go", "internal/"} {
		_, err := engine.AmendBoltTargets(state.ID, "bolt-a", []string{overlapTarget}, "conflicts with sibling", time.Now())
		if !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("amend %q error = %v, want ErrInvalidRequest", overlapTarget, err)
		}
		if errors.Is(err, ErrCorruptState) {
			t.Fatalf("amend %q returned ErrCorruptState: %v", overlapTarget, err)
		}
		after := loadTestState(t, engine, state.ID)
		if after.Sequence != before.Sequence || len(after.Bolts[0].TargetFiles) != 1 || after.Bolts[0].TargetFiles[0] != "internal/a.go" || len(after.Bolts[0].TargetAmendments) != 0 {
			t.Fatalf("failed amend %q mutated state: before=%+v after=%+v", overlapTarget, before, after)
		}
	}
}

func TestAmendBoltTargetsRejectsBoltOutsideActiveWave(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	state, _, err := engine.Start(StartRequest{
		Intent:       "multi-wave amend guard",
		Scope:        ScopeFeature,
		TwoDecisions: true,
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	reportTwoDecisionsStage(t, engine, state.ID, StageResult{Stage: StageInitialize})

	bolt0 := validTestBoltWithID("b0")
	bolt0.TargetFiles = []string{"internal/a.go"}
	bolt1 := validTestBoltWithID("b1")
	bolt1.TargetFiles = []string{"internal/b.go"}
	bolt1.Dependencies = []string{"b0"}
	reportTwoDecisionsStage(t, engine, state.ID, StageResult{
		Stage:     StageSpecify,
		Artifacts: requiredTestArtifacts(t, engine, state.ID),
		Bolts:     []Bolt{bolt0, bolt1},
	})
	approveTestGate(t, engine, state.ID)

	createWaveTestWorktree(t, root, ".worktrees/b0", "sandbox/b0")
	reportTwoDecisionsStage(t, engine, state.ID, StageResult{
		Stage:       StagePrepareSandbox,
		BoltID:      "b0",
		SandboxPath: ".worktrees/b0",
	})

	before := loadTestState(t, engine, state.ID)
	if len(before.ExecutionWaves) != 2 || before.Bolts[1].SandboxPath != "" {
		t.Fatalf("expected 2 waves with unprepared b1, got waves=%+v b1=%+v", before.ExecutionWaves, before.Bolts[1])
	}

	_, err = engine.AmendBoltTargets(state.ID, "b1", []string{"internal/extra.go"}, "future wave", time.Now())
	if !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("amend future-wave Bolt error = %v, want ErrInvalidTransition", err)
	}
	if errors.Is(err, ErrCorruptState) {
		t.Fatalf("amend future-wave Bolt returned ErrCorruptState: %v", err)
	}
	after := loadTestState(t, engine, state.ID)
	if after.Sequence != before.Sequence || len(after.Bolts[1].TargetFiles) != 1 || after.Bolts[1].TargetFiles[0] != "internal/b.go" {
		t.Fatalf("failed future-wave amend mutated state: before=%+v after=%+v", before, after)
	}
}

func TestTwoDecisionsAmendHigherIndexSiblingPreservesUnreviewedBolt(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	state, _, err := engine.Start(StartRequest{
		Intent:       "parallel wave sibling amend at review",
		Scope:        ScopeFeature,
		TwoDecisions: true,
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	id := state.ID
	reportTwoDecisionsStage(t, engine, id, StageResult{Stage: StageInitialize})

	bolt0 := validTestBoltWithID("b0")
	bolt0.TargetFiles = []string{"internal/a.go"}
	bolt1 := validTestBoltWithID("b1")
	bolt1.TargetFiles = []string{"internal/b.go"}
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage:     StageSpecify,
		Artifacts: requiredTestArtifacts(t, engine, id),
		Bolts:     []Bolt{bolt0, bolt1},
	})
	approveTestGate(t, engine, id)

	sb0 := createWaveTestWorktree(t, root, ".worktrees/b0", "sandbox/b0")
	sb1 := createWaveTestWorktree(t, root, ".worktrees/b1", "sandbox/b1")
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage: StagePrepareSandbox,
		SandboxPaths: map[string]string{
			"b0": ".worktrees/b0",
			"b1": ".worktrees/b1",
		},
	})

	for _, entry := range []struct {
		boltID, dir, rel, content string
	}{
		{"b0", sb0, "internal/a.go", "package internal\n"},
		{"b1", sb1, "internal/b.go", "package internal\n"},
	} {
		full := filepath.Join(entry.dir, filepath.FromSlash(entry.rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(entry.content), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitTest(t, entry.dir, "add", "--", entry.rel)
		runGitTest(t, entry.dir, "commit", "-m", "feat: "+entry.boltID, "--", entry.rel)
		reportTwoDecisionsStage(t, engine, id, StageResult{
			Stage:     StageImplement,
			BoltID:    entry.boltID,
			ContextID: "impl-" + entry.boltID,
		})
	}

	checks := []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}
	for _, boltID := range []string{"b0", "b1"} {
		reportTwoDecisionsStage(t, engine, id, StageResult{
			Stage:     StageVerify,
			BoltID:    boltID,
			ContextID: "qa-" + boltID,
			Evidence:  []Evidence{{Gate: "unit-tests", Verdict: "PASS", Checks: checks}},
		})
	}

	atReview := loadTestState(t, engine, id)
	if atReview.Stage != StageReview || atReview.BoltIndex != 0 {
		t.Fatalf("expected StageReview at BoltIndex 0, got stage=%s boltIndex=%d", atReview.Stage, atReview.BoltIndex)
	}

	// Amend higher-index sibling b1 while b0 is unreviewed.
	if _, err := engine.AmendBoltTargets(id, "b1", []string{"internal/b_extra.go"}, "need extra helper", time.Now()); err != nil {
		t.Fatalf("amend b1: %v", err)
	}

	afterAmend := loadTestState(t, engine, id)
	if afterAmend.Stage != StageImplement || afterAmend.BoltIndex != 0 {
		t.Fatalf("expected StageImplement with BoltIndex=0, got stage=%s boltIndex=%d", afterAmend.Stage, afterAmend.BoltIndex)
	}
	if verified := VerifiedBoltSandboxes(afterAmend); verified["b0"] || verified[".worktrees/b0"] {
		t.Fatalf("unreviewed b0 must not be in VerifiedBoltSandboxes: %+v", verified)
	}
	nextDir, err := engine.Next(id)
	if err != nil {
		t.Fatal(err)
	}
	if nextDir.Stage != StageImplement || len(nextDir.Tasks) != 1 || nextDir.Tasks[0].BoltID != "b1" {
		t.Fatalf("expected next directive to dispatch only b1, got %+v", nextDir)
	}

	// Re-implement and re-verify b1.
	extraPath := filepath.Join(sb1, "internal", "b_extra.go")
	if err := os.WriteFile(extraPath, []byte("package internal\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, sb1, "add", "--", "internal/b_extra.go")
	runGitTest(t, sb1, "commit", "-m", "feat: b1 extra", "--", "internal/b_extra.go")
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage:     StageImplement,
		BoltID:    "b1",
		ContextID: "impl-b1-retry",
	})
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage:     StageVerify,
		BoltID:    "b1",
		ContextID: "qa-b1-retry",
		Evidence:  []Evidence{{Gate: "unit-tests", Verdict: "PASS", Checks: checks}},
	})

	// Both b0 and b1 must be reviewed before StageOperationSummary.
	backAtReview := loadTestState(t, engine, id)
	if backAtReview.Stage != StageReview || backAtReview.BoltIndex != 0 {
		t.Fatalf("expected return to StageReview at BoltIndex 0 for b0, got stage=%s boltIndex=%d", backAtReview.Stage, backAtReview.BoltIndex)
	}
	if _, err := engine.RecordGateEvidence(id, backAtReview.Bolts[0].ImplementationFingerprint, testHeadCommit(t, sb0), "PASS", checks, floatPointer(90), floatPointer(85), time.Now()); err != nil {
		t.Fatalf("record gate evidence b0: %v", err)
	}
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage:     StageReview,
		BoltID:    "b0",
		ContextID: "rev-b0",
	})

	reviewB1 := loadTestState(t, engine, id)
	if reviewB1.Stage != StageReview || reviewB1.BoltIndex != 1 {
		t.Fatalf("expected StageReview at BoltIndex 1 for b1 after b0 review, got stage=%s boltIndex=%d", reviewB1.Stage, reviewB1.BoltIndex)
	}
	if _, err := engine.RecordGateEvidence(id, reviewB1.Bolts[1].ImplementationFingerprint, testHeadCommit(t, sb1), "PASS", checks, floatPointer(90), floatPointer(85), time.Now()); err != nil {
		t.Fatalf("record gate evidence b1: %v", err)
	}
	reportTwoDecisionsStage(t, engine, id, StageResult{
		Stage:     StageReview,
		BoltID:    "b1",
		ContextID: "rev-b1",
	})

	finalReview := loadTestState(t, engine, id)
	if finalReview.Stage != StageOperationSummary {
		t.Fatalf("expected StageOperationSummary after both b0 and b1 reviews, got stage=%s", finalReview.Stage)
	}
}
