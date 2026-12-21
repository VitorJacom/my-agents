package workflow

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConcurrentWaveReportRetriesAndSucceeds(t *testing.T) {
	_, engine, state, _, _ := startTwoBoltWaveAtSandboxStage(t)
	now := time.Now().UTC()

	if _, err := engine.Report(state.ID, StageResult{
		Stage:   StagePrepareSandbox,
		Outcome: ResultComplete,
		SandboxPaths: map[string]string{
			"bolt-a": ".worktrees/bolt-a",
			"bolt-b": ".worktrees/bolt-b",
		},
	}, now); err != nil {
		t.Fatalf("Report(prepare_sandbox) error = %v", err)
	}

	// Open two independent Engine instances pointing at the same store so
	// concurrent Report calls contend on the on-disk flock + sequence check
	// and exercise the ErrConcurrentUpdate retry loop under -race.
	repoRoot := filepath.Dir(filepath.Dir(engine.store.root))
	engineA, err := Open(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	engineB, err := Open(repoRoot)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	startGate := make(chan struct{})

	report := func(e *Engine, boltID, ctxID string) {
		defer wg.Done()
		<-startGate
		_, rErr := e.Report(state.ID, StageResult{
			Stage:     StageImplement,
			BoltID:    boltID,
			Outcome:   ResultComplete,
			ContextID: ctxID,
		}, now)
		errs <- rErr
	}

	wg.Add(2)
	go report(engineA, "bolt-a", "ctx-concurrent-a")
	go report(engineB, "bolt-b", "ctx-concurrent-b")
	close(startGate)
	wg.Wait()
	close(errs)

	for rErr := range errs {
		if rErr != nil {
			t.Fatalf("concurrent wave Report error = %v", rErr)
		}
	}

	final := loadTestState(t, engine, state.ID)
	if final.Stage != StageVerify {
		t.Fatalf("stage after both concurrent wave reports = %s, want %s", final.Stage, StageVerify)
	}
}

func TestCancelLifecycleAndCLI(t *testing.T) {
	now := time.Now().UTC()

	// Cancel from awaiting_approval, active, and reject terminal states.
	root, engine := newWorkflowTestEngine(t)
	st, _, err := engine.Start(StartRequest{Intent: "cancel me", Scope: ScopeQuick}, now)
	if err != nil {
		t.Fatal(err)
	}
	// Cancel from active via Engine.
	canceled, err := engine.Cancel(st.ID, "superseded by new plan", now)
	if err != nil {
		t.Fatalf("Cancel(active) error = %v", err)
	}
	if canceled.Status != StatusCanceled || canceled.PendingApproval != nil {
		t.Fatalf("canceled state = %+v", canceled)
	}
	// Event log must remain preserved on disk.
	eventLog := filepath.Join(root, ".mya", "workflows", st.ID, eventsFileName)
	if _, err := os.Stat(eventLog); err != nil {
		t.Fatalf("event log missing after cancel: %v", err)
	}
	// Re-canceling a terminal workflow must fail with ErrInvalidTransition.
	if _, err := engine.Cancel(st.ID, "again", now); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("Cancel(canceled) err = %v, want ErrInvalidTransition", err)
	}
	// Directive for canceled workflow is finish.
	dir, err := engine.Next(st.ID)
	if err != nil || dir.Kind != DirectiveFinish || dir.Task != string(StatusCanceled) {
		t.Fatalf("Next(canceled) = %+v, err=%v", dir, err)
	}

	// Cancel from awaiting_approval via CLI.
	st2, _, err := engine.Start(StartRequest{Intent: "cancel via cli", Scope: ScopeQuick}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(st2.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, now); err != nil {
		t.Fatal(err)
	}
	artifacts := requiredTestArtifacts(t, engine, st2.ID)
	if _, err := engine.Report(st2.ID, StageResult{
		Stage:     StageSpecify,
		Outcome:   ResultComplete,
		Artifacts: artifacts,
		Bolts: []Bolt{{
			ID:                 "bolt-1",
			Goal:               "single bolt",
			AcceptanceCriteria: []string{"works"},
			EdgeCases:          []string{"empty"},
			TargetFiles:        []string{"internal/one.go"},
			TestEvidence:       []string{"go test ./..."},
			DefinitionOfDone:   []string{"done"},
		}},
	}, now); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	rc := RunCLI(context.Background(), []string{"cancel", "--repo", root, "--comment", "no longer needed", st2.ID}, nil, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("CLI cancel rc=%d stderr=%s", rc, stderr.String())
	}
	st2After := loadTestState(t, engine, st2.ID)
	if st2After.Status != StatusCanceled || st2After.PendingApproval != nil {
		t.Fatalf("CLI cancel state = %+v", st2After)
	}
}

func TestAmendBoltTargetsAndCLI(t *testing.T) {
	root, engine, state, sbA, _ := startTwoBoltWaveAtSandboxStage(t)
	now := time.Now().UTC()

	if _, err := engine.Report(state.ID, StageResult{
		Stage:   StagePrepareSandbox,
		Outcome: ResultComplete,
		SandboxPaths: map[string]string{
			"bolt-a": ".worktrees/bolt-a",
			"bolt-b": ".worktrees/bolt-b",
		},
	}, now); err != nil {
		t.Fatalf("Report(prepare_sandbox) error = %v", err)
	}

	// Reject invalid paths.
	for _, bad := range []string{"../escape.go", "/etc/passwd", ".git/config", ".mya/state.json", ".worktrees/bolt-a/x.go"} {
		if _, err := engine.AmendBoltTargets(state.ID, "bolt-a", []string{bad}, "bad", now); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("AmendBoltTargets(%q) err = %v, want ErrInvalidRequest", bad, err)
		}
	}

	// Reject duplicate existing target only.
	if _, err := engine.AmendBoltTargets(state.ID, "bolt-a", []string{"internal/a.go"}, "dup", now); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("AmendBoltTargets(duplicate) err = %v, want ErrInvalidRequest", err)
	}

	// Valid amendment via CLI moves workflow to human-gated GateBoltPlan.
	var stdout, stderr bytes.Buffer
	rc := RunCLI(context.Background(), []string{
		"amend-targets",
		"--repo", root,
		"--bolt", "bolt-a",
		"--add", "internal/a_extra.go,internal/a_helper.go",
		"--comment", "need helper",
		state.ID,
	}, nil, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("CLI amend-targets rc=%d stderr=%s", rc, stderr.String())
	}

	amended := loadTestState(t, engine, state.ID)
	if amended.Status != StatusAwaitingApproval || amended.PendingApproval == nil || amended.PendingApproval.Gate != GateBoltPlan {
		t.Fatalf("amended state = %+v", amended)
	}

	// Approving the amended GateBoltPlan reuses the existing sandbox and returns straight to StageImplement.
	dir, err := engine.Approve(state.ID, HumanDecision{
		Kind:        DecisionApprove,
		Gate:        GateBoltPlan,
		EventID:     amended.PendingApproval.EventID,
		Fingerprint: amended.PendingApproval.Fingerprint,
		Comment:     "ok",
	}, now)
	if err != nil {
		t.Fatalf("Approve(amended GateBoltPlan) error = %v", err)
	}
	if dir.Kind != DirectiveDispatch || dir.Stage != StageImplement {
		t.Fatalf("directive after amend approve = %+v", dir)
	}

	// The newly added target is now authorized inside bolt-a's sandbox.
	if err := engine.AuthorizeWriteForBolt(state.ID, "bolt-a", filepath.Join(sbA, "internal/a_extra.go"), sbA); err != nil {
		t.Fatalf("AuthorizeWriteForBolt(amended target) error = %v", err)
	}
}

func TestListActiveFastSnapshotAndFallback(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	now := time.Now().UTC()

	activeWF, _, err := engine.Start(StartRequest{Intent: "active one", Scope: ScopeQuick}, now)
	if err != nil {
		t.Fatal(err)
	}
	canceledWF, _, err := engine.Start(StartRequest{Intent: "canceled one", Scope: ScopeQuick}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Cancel(canceledWF.ID, "done", now); err != nil {
		t.Fatal(err)
	}

	// Remove state.json for activeWF to verify fallback to Load()/events.jsonl.
	statePath := filepath.Join(root, ".mya", "workflows", activeWF.ID, stateFileName)
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}

	active, err := engine.ListActive()
	if err != nil {
		t.Fatalf("ListActive error = %v", err)
	}
	if len(active) != 1 || active[0].ID != activeWF.ID {
		t.Fatalf("ListActive = %+v, want only %s", active, activeWF.ID)
	}
}

func TestRecordGateEvidenceFailUnblocksImplementerWrite(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	now := time.Now().UTC()

	state, _, err := engine.Start(StartRequest{Intent: "gate fail unblocks implementer", Scope: ScopeQuick}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, now); err != nil {
		t.Fatal(err)
	}
	bolt := validTestBolt()
	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageSpecify,
		Outcome:   ResultComplete,
		Artifacts: requiredTestArtifacts(t, engine, state.ID),
		Bolts:     []Bolt{bolt},
	}, now); err != nil {
		t.Fatal(err)
	}
	approveTestGate(t, engine, state.ID)
	approveTestGate(t, engine, state.ID)

	sandboxPath := filepath.Join(root, ".worktrees", "bolt")
	if err := os.MkdirAll(filepath.Dir(sandboxPath), 0o755); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, root, "worktree", "add", "-b", "workflow-test-gate-fail", sandboxPath, "HEAD")
	if _, err := engine.Report(state.ID, StageResult{
		Stage:       StagePrepareSandbox,
		Outcome:     ResultComplete,
		SandboxPath: ".worktrees/bolt",
	}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageImplement,
		Outcome:   ResultComplete,
		ContextID: "implementer-gate-fail",
	}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageVerify,
		Outcome:   ResultComplete,
		ContextID: "qa-gate-fail",
		Evidence:  []Evidence{{Gate: "unit-tests", Verdict: "PASS", Checks: []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}}},
	}, now); err != nil {
		t.Fatal(err)
	}

	reviewState := loadTestState(t, engine, state.ID)
	if reviewState.Stage != StageReview {
		t.Fatalf("stage before RecordGateEvidence = %s, want %s", reviewState.Stage, StageReview)
	}
	workerBefore, ok := workerRecordFor(reviewState, bolt.ID)
	if !ok || workerBefore.Status != WorkerReported {
		t.Fatalf("worker before RecordGateEvidence(FAIL) = %+v (ok=%v), want %s", workerBefore, ok, WorkerReported)
	}
	commit, err := runGit(context.Background(), sandboxPath, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	fp := reviewState.Bolts[0].ImplementationFingerprint
	failedState, err := engine.RecordGateEvidence(
		state.ID,
		fp,
		strings.TrimSpace(commit),
		"FAIL",
		[]EvidenceCheck{{Command: "go test ./...", ExitCode: 1}},
		nil,
		nil,
		now,
	)
	if err != nil {
		t.Fatalf("RecordGateEvidence(FAIL) error = %v", err)
	}
	if failedState.Stage != StageImplement {
		t.Fatalf("stage after RecordGateEvidence(FAIL) = %s, want %s", failedState.Stage, StageImplement)
	}
	workerAfter, ok := workerRecordFor(failedState, bolt.ID)
	if !ok || workerAfter.Status != WorkerFailed {
		t.Fatalf("worker after RecordGateEvidence(FAIL) = %+v (ok=%v), want %s", workerAfter, ok, WorkerFailed)
	}

	target := filepath.Join(sandboxPath, filepath.FromSlash(bolt.TargetFiles[0]))
	if err := engine.AuthorizeWrite(target); err != nil {
		t.Fatalf("AuthorizeWrite after RecordGateEvidence(FAIL) error = %v", err)
	}
	if err := engine.AuthorizeWriteForBolt(state.ID, bolt.ID, target, sandboxPath); err != nil {
		t.Fatalf("AuthorizeWriteForBolt after RecordGateEvidence(FAIL) error = %v", err)
	}
}
