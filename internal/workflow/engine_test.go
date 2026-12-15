package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkflowLifecycleRequiresApprovalsAndRecordsUnverifiedEvidence(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	state, directive, err := engine.Start(StartRequest{Intent: "add a workflow lifecycle", Scope: ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if directive.Kind != DirectiveRunStage || directive.Stage != StageInitialize {
		t.Fatalf("start directive = %+v", directive)
	}

	if _, err := engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}
	bolt := validTestBolt()
	if _, err := engine.Report(state.ID, StageResult{
		Stage: StageSpecify, Outcome: ResultComplete, Artifacts: requiredTestArtifacts(t, engine, state.ID), Bolts: []Bolt{bolt},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	state = loadTestState(t, engine, state.ID)
	if state.Status != StatusAwaitingApproval || state.PendingApproval.Gate != GateInception {
		t.Fatalf("specification did not request inception approval: %+v", state)
	}
	approveTestGate(t, engine, state.ID)
	state = loadTestState(t, engine, state.ID)
	if state.PendingApproval == nil || state.PendingApproval.Gate != GateBoltPlan {
		t.Fatalf("inception approval did not request Bolt approval: %+v", state)
	}
	approveTestGate(t, engine, state.ID)

	sandboxPath := filepath.Join(root, ".worktrees", "bolt")
	if err := os.MkdirAll(filepath.Dir(sandboxPath), 0o755); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, root, "worktree", "add", "-b", "workflow-test-bolt", sandboxPath, "HEAD")
	if _, err := engine.Report(state.ID, StageResult{Stage: StagePrepareSandbox, Outcome: ResultComplete, SandboxPath: ".worktrees/bolt"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	directive, err = engine.Next(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if directive.Kind != DirectiveDispatch || directive.Role != "implementer" || directive.Inputs[0] != ".worktrees/bolt" {
		t.Fatalf("implementation directive = %+v", directive)
	}

	if _, err := engine.Report(state.ID, StageResult{
		Stage: StageImplement, Outcome: ResultComplete, ContextID: "implementer-1",
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	implementation := loadTestState(t, engine, state.ID).Bolts[0].ImplementationFingerprint
	if _, err := engine.Report(state.ID, StageResult{
		Stage: StageVerify, Outcome: ResultComplete, ContextID: "qa-1",
		Evidence: []Evidence{{Gate: "unit-tests", Verdict: "PASS", Checks: []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}}},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	state = loadTestState(t, engine, state.ID)
	if state.Stage != StageReview || len(state.Evidence) != 1 || state.Evidence[0].VerificationStatus != "reported_unverified" {
		t.Fatalf("verification result was not retained as unverified evidence: %+v", state)
	}
	if state.Evidence[0].Fingerprint != implementation || !validSHA256(implementation) {
		t.Fatalf("engine did not bind evidence to implementation: got %q, implementation %q", state.Evidence[0].Fingerprint, implementation)
	}
	if len(state.ExecutionContexts) != 2 || state.ExecutionContexts[0].ContextID == state.ExecutionContexts[1].ContextID {
		t.Fatalf("worker contexts were not kept distinct: %+v", state.ExecutionContexts)
	}
	if _, err := engine.Report(state.ID, StageResult{Stage: StageReview, Outcome: ResultComplete, ContextID: "reviewer-1"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	state = loadTestState(t, engine, state.ID)
	if state.PendingApproval == nil || state.PendingApproval.Gate != GateBoltResult {
		t.Fatalf("review did not require human approval: %+v", state)
	}
	approveTestGate(t, engine, state.ID)
	if directive, err := engine.Next(state.ID); err != nil || directive.Stage != StageOperationSummary {
		t.Fatalf("operation summary directive = %+v, err=%v", directive, err)
	}
	operation := writeTestArtifact(t, engine, state.ID, "operation_summary", "operation.md", "delivered locally\n")
	if _, err := engine.Report(state.ID, StageResult{Stage: StageOperationSummary, Outcome: ResultComplete, Artifacts: []Artifact{operation}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	state = loadTestState(t, engine, state.ID)
	if state.PendingApproval == nil || state.PendingApproval.Gate != GateOperation {
		t.Fatalf("operation result did not request final approval: %+v", state)
	}
	approvedFingerprint := state.PendingApproval.Fingerprint
	changed := state
	changed.Artifacts = append([]Artifact(nil), state.Artifacts...)
	for i := range changed.Artifacts {
		if changed.Artifacts[i].Key == "operation_summary" {
			changed.Artifacts[i].Fingerprint = strings.Repeat("d", 64)
		}
	}
	changedFingerprint, err := gateFingerprint(changed, GateOperation)
	if err != nil {
		t.Fatal(err)
	}
	if changedFingerprint == approvedFingerprint {
		t.Fatal("operation approval fingerprint did not change with its summary")
	}
	approveTestGate(t, engine, state.ID)
	state = loadTestState(t, engine, state.ID)
	if state.Status != StatusComplete {
		t.Fatalf("final approval status = %q, want complete", state.Status)
	}
}

func TestWorkflowSpecificationRejectsMissingArtifactsAndQuickMultipleBolts(t *testing.T) {
	_, engine := newWorkflowTestEngine(t)
	state, _, err := engine.Start(StartRequest{Intent: "small change", Scope: ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}
	_, err = engine.Report(state.ID, StageResult{Stage: StageSpecify, Outcome: ResultComplete, Bolts: []Bolt{validTestBolt()}}, time.Now())
	if !errors.Is(err, ErrMissingArtifacts) {
		t.Fatalf("missing artifacts error = %v, want ErrMissingArtifacts", err)
	}
	if got := loadTestState(t, engine, state.ID).Stage; got != StageSpecify {
		t.Fatalf("stage after rejected report = %q, want specify", got)
	}
	_, err = engine.Report(state.ID, StageResult{
		Stage: StageSpecify, Outcome: ResultComplete, Artifacts: requiredTestArtifacts(t, engine, state.ID), Bolts: []Bolt{validTestBolt(), validTestBoltWithID("bolt-2")},
	}, time.Now())
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("multiple Bolt error = %v, want ErrInvalidRequest", err)
	}
}

func TestWorkflowSpecificationPersistsExecutionWaves(t *testing.T) {
	_, engine := newWorkflowTestEngine(t)
	state, _, err := engine.Start(StartRequest{Intent: "schedule independent changes", Scope: ScopeFeature}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}
	first := validTestBolt()
	first.TargetFiles = []string{"internal/first.go"}
	second := validTestBoltWithID("bolt-2")
	second.TargetFiles = []string{"internal/second.go"}
	third := validTestBoltWithID("bolt-3")
	third.TargetFiles = []string{"internal/third.go"}
	third.Dependencies = []string{"bolt-1"}
	if _, err := engine.Report(state.ID, StageResult{
		Stage: StageSpecify, Outcome: ResultComplete,
		Artifacts: requiredTestArtifacts(t, engine, state.ID), Bolts: []Bolt{first, second, third},
	}, time.Now()); err != nil {
		t.Fatalf("specify workflow with independent Bolts: %v", err)
	}
	state = loadTestState(t, engine, state.ID)
	want := [][]string{{"bolt-1", "bolt-2"}, {"bolt-3"}}
	if !equalExecutionWaves(state.ExecutionWaves, want) {
		t.Fatalf("execution waves = %#v, want %#v", state.ExecutionWaves, want)
	}
}

func TestWorkflowApprovalRejectsStaleIdentityAndFingerprint(t *testing.T) {
	_, engine := newWorkflowTestEngine(t)
	state := startAtInceptionApproval(t, engine)
	pending := state.PendingApproval
	_, err := engine.Approve(state.ID, HumanDecision{Kind: DecisionApprove, Gate: pending.Gate, EventID: "ev-stale", Fingerprint: pending.Fingerprint}, time.Now())
	if !errors.Is(err, ErrApprovalMismatch) {
		t.Fatalf("stale event error = %v, want ErrApprovalMismatch", err)
	}
	_, err = engine.Approve(state.ID, HumanDecision{Kind: DecisionApprove, Gate: pending.Gate, EventID: pending.EventID, Fingerprint: strings.Repeat("e", 64)}, time.Now())
	if !errors.Is(err, ErrApprovalMismatch) {
		t.Fatalf("stale fingerprint error = %v, want ErrApprovalMismatch", err)
	}
	state = loadTestState(t, engine, state.ID)
	if state.Status != StatusAwaitingApproval || state.PendingApproval == nil {
		t.Fatalf("failed approval attempt consumed pending approval: %+v", state)
	}
}

func TestInceptionApprovalRejectsArtifactContentChangedAfterReport(t *testing.T) {
	_, engine := newWorkflowTestEngine(t)
	state, _, err := engine.Start(StartRequest{Intent: "approve only written artifacts", Scope: ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}
	artifacts := requiredTestArtifacts(t, engine, state.ID)
	if _, err := engine.Report(state.ID, StageResult{Stage: StageSpecify, Outcome: ResultComplete, Artifacts: artifacts, Bolts: []Bolt{validTestBolt()}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	state = loadTestState(t, engine, state.ID)
	path := filepath.Join(filepath.Dir(filepath.Dir(engine.store.root)), filepath.FromSlash(artifacts[0].Path))
	if err := os.WriteFile(path, []byte("changed after report\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pending := state.PendingApproval
	_, err = engine.Approve(state.ID, HumanDecision{Kind: DecisionApprove, Gate: pending.Gate, EventID: pending.EventID, Fingerprint: pending.Fingerprint}, time.Now())
	if !errors.Is(err, ErrStaleEvidence) {
		t.Fatalf("approval with changed artifact = %v, want ErrStaleEvidence", err)
	}
}

func TestWorkflowNeedsRevisionAndFailedStagesReturnToImplementer(t *testing.T) {
	_, engine, state := startAtVerifyStage(t)
	_, err := engine.Report(state.ID, StageResult{Stage: StageVerify, Outcome: ResultNeedsRevision, ContextID: "qa-needs-revision", Findings: []string{"acceptance case is missing"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	state = loadTestState(t, engine, state.ID)
	if state.Stage != StageImplement || len(state.Findings) != 1 {
		t.Fatalf("needs-revision did not return findings to implementation: %+v", state)
	}
	if _, err := engine.Report(state.ID, StageResult{Stage: StageImplement, Outcome: ResultFailed, ContextID: "implementer-2", Findings: []string{"write failed"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	state = loadTestState(t, engine, state.ID)
	if state.Stage != StageImplement || len(state.Failures) != 1 || state.Failures[0].Findings[0] != "write failed" {
		t.Fatalf("failed implementation was not recorded and retryable: %+v", state)
	}
	_, err = engine.Report(state.ID, StageResult{Stage: StageImplement, Outcome: ResultComplete, ContextID: "implementer-3"}, time.Now())
	if err != nil {
		t.Fatalf("fresh implementer context could not retry: %v", err)
	}
	state = loadTestState(t, engine, state.ID)
	if state.Stage != StageVerify {
		t.Fatalf("stage after retry = %q, want verify", state.Stage)
	}
	_, err = engine.Report(state.ID, StageResult{
		Stage: StageVerify, Outcome: ResultComplete, ContextID: "qa-2",
		Evidence: []Evidence{{Fingerprint: strings.Repeat("b", 64), Gate: "unit-tests", Verdict: "PASS", Checks: []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}}},
	}, time.Now())
	if !errors.Is(err, ErrStaleEvidence) {
		t.Fatalf("old implementation evidence error = %v, want ErrStaleEvidence", err)
	}
}

func TestWorkflowStoreDetectsConcurrentUpdateAndTruncatedEventLog(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	state, _, err := engine.Start(StartRequest{Intent: "detect write races", Scope: ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	first, err := engine.store.Load(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	second := first
	first.Intent = "first writer"
	if err := engine.store.Commit(first, "first_writer", time.Now()); err != nil {
		t.Fatal(err)
	}
	second.Intent = "stale writer"
	if err := engine.store.Commit(second, "stale_writer", time.Now()); !errors.Is(err, ErrConcurrentUpdate) {
		t.Fatalf("stale update error = %v, want ErrConcurrentUpdate", err)
	}
	logPath := filepath.Join(root, ".aidd", "workflows", state.ID, eventsFileName)
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"truncated":`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.State(state.ID); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("truncated event log error = %v, want ErrCorruptState", err)
	}
}

func TestVerifyImplementationFingerprintBindsCurrentSandboxAndRejectsDrift(t *testing.T) {
	root, engine, state := startAtVerifyStage(t)
	fingerprint, boundState, err := engine.VerifyImplementationFingerprint(state.ID)
	if err != nil {
		t.Fatalf("verify current implementation: %v", err)
	}
	if fingerprint != boundState.Bolts[boundState.BoltIndex].ImplementationFingerprint {
		t.Fatalf("verified fingerprint %q differs from state", fingerprint)
	}
	target := filepath.Join(root, ".worktrees", "bolt", "internal", "bolt-1.go")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("package internal\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := engine.VerifyImplementationFingerprint(state.ID); !errors.Is(err, ErrStaleEvidence) {
		t.Fatalf("verification after sandbox drift = %v, want ErrStaleEvidence", err)
	}
}

func TestRecordGateEvidencePersistsVerifiedChecksAndCoverage(t *testing.T) {
	root, engine, state := startAtReviewStage(t)
	commit, err := runGit(context.Background(), filepath.Join(root, ".worktrees", "bolt"), "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	commit = strings.TrimSpace(commit)
	current, err := engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	coverage, minimum := 91.5, 85.0
	checks := []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}, {Command: "coverage >= 85%", ExitCode: 0}}
	stored, err := engine.RecordGateEvidence(state.ID, current.Bolts[current.BoltIndex].ImplementationFingerprint, commit, "PASS", checks, &coverage, &minimum, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	verified := stored.Evidence[len(stored.Evidence)-1]
	if verified.VerificationStatus != "verified" || verified.Commit != commit || verified.Coverage == nil || *verified.Coverage != coverage || len(verified.Checks) != 2 {
		t.Fatalf("verified evidence = %+v", verified)
	}
	stored, err = engine.RecordGateEvidence(state.ID, current.Bolts[current.BoltIndex].ImplementationFingerprint, commit, "PASS", checks, &coverage, &minimum, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, item := range stored.Evidence {
		if item.Gate == "contract-integration" && item.VerificationStatus == "verified" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("repeated gate report left %d current verified records", count)
	}
}

func TestReportVerifyBindsWorkerEvidenceAsUnverified(t *testing.T) {
	_, engine, state := startAtVerifyStage(t)
	if _, err := engine.Report(state.ID, StageResult{
		Stage:       StageVerify,
		Outcome:     ResultComplete,
		ContextID:   "ctx-qa-evidence",
		SandboxPath: ".worktrees/bolt",
		Evidence: []Evidence{{
			Gate:    "unit-tests",
			Verdict: "PASS",
			Checks:  []EvidenceCheck{{Command: "go test ./internal/...", ExitCode: 0}},
		}},
	}, time.Now()); err != nil {
		t.Fatalf("Report(verify) error = %v", err)
	}
	updated, err := engine.State(state.ID)
	if err != nil {
		t.Fatalf("State() error = %v", err)
	}
	if len(updated.Evidence) == 0 {
		t.Fatal("Report(verify) did not retain worker evidence")
	}
	last := updated.Evidence[len(updated.Evidence)-1]
	if last.VerificationStatus != "reported_unverified" || last.BoltID != "bolt-1" || !validSHA256(last.Fingerprint) {
		t.Fatalf("worker evidence was not bound as unverified: %+v", last)
	}
}

func TestRecordGateEvidenceRejectsStaleSnapshotAndReturnsFailedBoltToImplement(t *testing.T) {
	root, engine, state := startAtReviewStage(t)
	current, err := engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := current.Bolts[current.BoltIndex].ImplementationFingerprint
	commit, err := runGit(context.Background(), filepath.Join(root, ".worktrees", "bolt"), "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	commit = strings.TrimSpace(commit)
	if _, err := engine.RecordGateEvidence(state.ID, strings.Repeat("a", 64), commit, "PASS", []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}, nil, nil, time.Now()); !errors.Is(err, ErrStaleEvidence) {
		t.Fatalf("wrong fingerprint error = %v", err)
	}
	if _, err := engine.RecordGateEvidence(state.ID, fingerprint, "old-commit", "PASS", []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}, nil, nil, time.Now()); !errors.Is(err, ErrStaleEvidence) {
		t.Fatalf("wrong commit error = %v", err)
	}
	stored, err := engine.RecordGateEvidence(state.ID, fingerprint, commit, "FAIL", []EvidenceCheck{{Command: "go test ./...", ExitCode: 1}}, nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if stored.Stage != StageImplement || len(stored.Findings) == 0 || stored.Evidence[len(stored.Evidence)-1].Verdict != "FAIL" {
		t.Fatalf("failed gate did not return to implementation: %+v", stored)
	}
}

func TestRecordGateEvidenceRejectsInvalidStateAndPayload(t *testing.T) {
	root, engine, state := startAtVerifyStage(t)
	current, err := engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	commit, err := runGit(context.Background(), filepath.Join(root, ".worktrees", "bolt"), "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := current.Bolts[current.BoltIndex].ImplementationFingerprint
	checks := []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}
	if _, err := engine.RecordGateEvidence(state.ID, fingerprint, strings.TrimSpace(commit), "PASS", checks, nil, nil, time.Now()); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("gate before review error = %v", err)
	}
	if _, err := engine.Report(state.ID, StageResult{
		Stage: StageVerify, Outcome: ResultComplete, ContextID: "quality-engineer-invalid-gate",
		Evidence: []Evidence{{Gate: "tests", Verdict: "PASS", Checks: checks}},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, commit, verdict string
		checks                []EvidenceCheck
		coverage              *float64
		want                  error
	}{
		{name: "missing commit", verdict: "PASS", checks: checks, want: ErrInvalidRequest},
		{name: "invalid verdict", commit: strings.TrimSpace(commit), verdict: "MAYBE", checks: checks, want: ErrInvalidRequest},
		{name: "pass with failing check", commit: strings.TrimSpace(commit), verdict: "PASS", checks: []EvidenceCheck{{Command: "go test ./...", ExitCode: 1}}, want: ErrInvalidRequest},
		{name: "out of range coverage", commit: strings.TrimSpace(commit), verdict: "PASS", checks: checks, coverage: floatPointer(101), want: ErrInvalidRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := engine.RecordGateEvidence(state.ID, fingerprint, tc.commit, tc.verdict, tc.checks, tc.coverage, nil, time.Now())
			if !errors.Is(err, tc.want) {
				t.Fatalf("RecordGateEvidence error = %v, want %v", err, tc.want)
			}
		})
	}
}

func floatPointer(value float64) *float64 { return &value }

func startAtReviewStage(t *testing.T) (string, *Engine, WorkflowState) {
	t.Helper()
	root, engine, state := startAtVerifyStage(t)
	if _, err := engine.Report(state.ID, StageResult{
		Stage: StageVerify, Outcome: ResultComplete, ContextID: "quality-engineer-1",
		Evidence: []Evidence{{Gate: "unit-tests", Verdict: "PASS", Checks: []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}}},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return root, engine, loadTestState(t, engine, state.ID)
}

func startAtInceptionApproval(t *testing.T, engine *Engine) WorkflowState {
	t.Helper()
	state, _, err := engine.Start(StartRequest{Intent: "approve the design", Scope: ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, StageResult{Stage: StageSpecify, Outcome: ResultComplete, Artifacts: requiredTestArtifacts(t, engine, state.ID), Bolts: []Bolt{validTestBolt()}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return loadTestState(t, engine, state.ID)
}

func TestStoreRecoversMissingAndLaggingSnapshotFromWAL(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	state, _, err := engine.Start(StartRequest{Intent: "recover from WAL", Scope: ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, workflowDirectory, state.ID)
	statePath := filepath.Join(stateDir, stateFileName)
	initialSnapshot, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}

	// Advance one stage so WAL has sequence 2.
	if _, err := engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}

	// 1. Crash before state.json exists: remove snapshot and reopen engine.
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := reopened.State(state.ID)
	if err != nil {
		t.Fatalf("reopened.State() after missing snapshot error = %v", err)
	}
	if recovered.Stage != StageSpecify || recovered.Sequence != 2 {
		t.Fatalf("recovered missing snapshot = stage %q seq %d, want specify/2", recovered.Stage, recovered.Sequence)
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("expected WAL recovery to recreate state.json: %v", err)
	}

	// 2. Crash after WAL append while state.json still holds sequence 1.
	if err := os.WriteFile(statePath, initialSnapshot, 0o644); err != nil {
		t.Fatal(err)
	}
	recovered, err = reopened.State(state.ID)
	if err != nil {
		t.Fatalf("reopened.State() after lagging snapshot error = %v", err)
	}
	if recovered.Stage != StageSpecify || recovered.Sequence != 2 {
		t.Fatalf("recovered lagging snapshot = stage %q seq %d, want specify/2", recovered.Stage, recovered.Sequence)
	}

	// 3. Incompatible schema version in snapshot fails closed.
	var badSchema WorkflowState
	if err := json.Unmarshal(initialSnapshot, &badSchema); err != nil {
		t.Fatal(err)
	}
	badSchema.SchemaVersion = CurrentSchemaVersion + 1
	badBytes, _ := json.Marshal(badSchema)
	if err := os.WriteFile(statePath, badBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.State(state.ID); !errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("unsupported schema err = %v, want ErrUnsupportedSchema", err)
	}
}

func TestApproveReviseAndRejectPaths(t *testing.T) {
	_, engine := newWorkflowTestEngine(t)
	state, _, err := engine.Start(StartRequest{Intent: "evaluate revise and reject", Scope: ScopeFeature, RunIdeation: true}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}
	intentArtifact := writeTestArtifact(t, engine, state.ID, "intent", "intent.md", "# Intent\nCompare option A vs option B.\n")
	dir, err := engine.Report(state.ID, StageResult{Stage: StageIdeate, Outcome: ResultComplete, Artifacts: []Artifact{intentArtifact}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if dir.Kind != DirectiveAskHuman {
		t.Fatalf("expected ask-human after ideate, got %+v", dir)
	}

	// Revise sends workflow back to ideate.
	st := loadTestState(t, engine, state.ID)
	dir, err = engine.Approve(state.ID, HumanDecision{
		Kind:        DecisionRevise,
		Gate:        st.PendingApproval.Gate,
		EventID:     st.PendingApproval.EventID,
		Fingerprint: st.PendingApproval.Fingerprint,
		Comment:     "compare one more option",
	}, time.Now())
	if err != nil {
		t.Fatalf("Approve(revise) error = %v", err)
	}
	if dir.Stage != StageIdeate {
		t.Fatalf("revise stage = %q, want ideate", dir.Stage)
	}

	// Re-report ideate and reject -> closes workflow as rejected.
	intentArtifact = writeTestArtifact(t, engine, state.ID, "intent", "intent.md", "# Intent\nCompare option A, B, and C.\n")
	if _, err := engine.Report(state.ID, StageResult{Stage: StageIdeate, Outcome: ResultComplete, Artifacts: []Artifact{intentArtifact}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	st = loadTestState(t, engine, state.ID)
	dir, err = engine.Approve(state.ID, HumanDecision{
		Kind:        DecisionReject,
		Gate:        st.PendingApproval.Gate,
		EventID:     st.PendingApproval.EventID,
		Fingerprint: st.PendingApproval.Fingerprint,
		Comment:     "not worth pursuing",
	}, time.Now())
	if err != nil {
		t.Fatalf("Approve(reject) error = %v", err)
	}
	if dir.Kind != DirectiveFinish {
		t.Fatalf("reject directive = %+v, want finish", dir)
	}
	if final := loadTestState(t, engine, state.ID); final.Status != StatusRejected {
		t.Fatalf("final status = %q, want rejected", final.Status)
	}
}

func startAtVerifyStage(t *testing.T) (string, *Engine, WorkflowState) {
	t.Helper()
	root, engine := newWorkflowTestEngine(t)
	state := startAtInceptionApproval(t, engine)
	approveTestGate(t, engine, state.ID)
	approveTestGate(t, engine, state.ID)
	sandboxPath := filepath.Join(root, ".worktrees", "bolt")
	if err := os.MkdirAll(filepath.Dir(sandboxPath), 0o755); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, root, "worktree", "add", "-b", "workflow-test-bolt", sandboxPath, "HEAD")
	if _, err := engine.Report(state.ID, StageResult{Stage: StagePrepareSandbox, Outcome: ResultComplete, SandboxPath: ".worktrees/bolt"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, StageResult{Stage: StageImplement, Outcome: ResultComplete, ContextID: "implementer-1"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return root, engine, loadTestState(t, engine, state.ID)
}

func approveTestGate(t *testing.T, engine *Engine, id string) {
	t.Helper()
	state := loadTestState(t, engine, id)
	if state.PendingApproval == nil {
		t.Fatalf("workflow %s has no pending approval", id)
	}
	pending := state.PendingApproval
	if _, err := engine.Approve(id, HumanDecision{Kind: DecisionApprove, Gate: pending.Gate, EventID: pending.EventID, Fingerprint: pending.Fingerprint}, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func requiredTestArtifacts(t *testing.T, engine *Engine, workflowID string) []Artifact {
	t.Helper()
	return []Artifact{
		writeTestArtifact(t, engine, workflowID, "requirements", "requirements.md", "requirements\n"),
		writeTestArtifact(t, engine, workflowID, "edge_cases", "edge-cases.md", "edge cases\n"),
		writeTestArtifact(t, engine, workflowID, "architecture", "architecture.md", "architecture\n"),
		writeTestArtifact(t, engine, workflowID, "test_plan", "test-plan.md", "test plan\n"),
		writeTestArtifact(t, engine, workflowID, "bolt_plan", "bolt-plan.md", "Bolt plan\n"),
	}
}

func writeTestArtifact(t *testing.T, engine *Engine, workflowID, key, name, contents string) Artifact {
	t.Helper()
	repoRoot := filepath.Dir(filepath.Dir(engine.store.root))
	relative := filepath.ToSlash(filepath.Join(workflowDirectory, workflowID, "artifacts", name))
	absolute := filepath.Join(repoRoot, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(absolute), 0o700); err != nil {
		t.Fatal(err)
	}
	data := []byte(contents)
	if err := os.WriteFile(absolute, data, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return Artifact{Key: key, Path: relative, Fingerprint: hex.EncodeToString(sum[:])}
}

func validTestBolt() Bolt {
	return Bolt{
		ID: "bolt-1", Goal: "implement one vertical slice", AcceptanceCriteria: []string{"observable behavior is correct"},
		EdgeCases: []string{"empty input is rejected"}, TargetFiles: []string{"internal/example.go"},
		TestEvidence: []string{"unit test covers the acceptance criterion"}, DefinitionOfDone: []string{"deterministic checks pass"},
	}
}

func validTestBoltWithID(id string) Bolt {
	bolt := validTestBolt()
	bolt.ID = id
	bolt.TargetFiles = []string{fmt.Sprintf("internal/%s.go", id)}
	return bolt
}

func newWorkflowTestEngine(t *testing.T) (string, *Engine) {
	t.Helper()
	root := t.TempDir()
	runGitTest(t, root, "init", "-b", "main")
	runGitTest(t, root, "config", "user.name", "Workflow Tests")
	runGitTest(t, root, "config", "user.email", "workflow-tests@example.invalid")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("workflow fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, root, "add", "README.md")
	runGitTest(t, root, "commit", "-m", "fixture")
	engine, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, engine
}

func runGitTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	command := exec.CommandContext(context.Background(), "git", args...)
	command.Dir = dir
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
}

func loadTestState(t *testing.T, engine *Engine, id string) WorkflowState {
	t.Helper()
	state, err := engine.State(id)
	if err != nil {
		t.Fatal(err)
	}
	return state
}
