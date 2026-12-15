package workflow

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func startTwoBoltWaveAtSandboxStage(t *testing.T) (string, *Engine, WorkflowState, string, string) {
	t.Helper()
	root, engine := newWorkflowTestEngine(t)
	now := time.Now().UTC()
	state, _, err := engine.Start(StartRequest{Intent: "dispatch two independent bolts", Scope: ScopeFeature}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, now); err != nil {
		t.Fatal(err)
	}
	artifacts := requiredTestArtifacts(t, engine, state.ID)
	bolts := []Bolt{
		{
			ID:                 "bolt-a",
			Goal:               "implement module A",
			AcceptanceCriteria: []string{"module A passes"},
			EdgeCases:          []string{"module A empty input"},
			TargetFiles:        []string{"internal/a.go"},
			TestEvidence:       []string{"go test ./internal/..."},
			DefinitionOfDone:   []string{"a.go implemented"},
		},
		{
			ID:                 "bolt-b",
			Goal:               "implement module B",
			AcceptanceCriteria: []string{"module B passes"},
			EdgeCases:          []string{"module B empty input"},
			TargetFiles:        []string{"internal/b.go"},
			TestEvidence:       []string{"go test ./internal/..."},
			DefinitionOfDone:   []string{"b.go implemented"},
		},
	}
	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageSpecify,
		Outcome:   ResultComplete,
		Artifacts: artifacts,
		Bolts:     bolts,
	}, now); err != nil {
		t.Fatalf("Report(specify) error = %v", err)
	}
	approveWavePending(t, engine, state.ID) // Inception
	approveWavePending(t, engine, state.ID) // Bolt plan

	sbA := createWaveTestWorktree(t, root, ".worktrees/bolt-a", "sandbox/bolt-a")
	sbB := createWaveTestWorktree(t, root, ".worktrees/bolt-b", "sandbox/bolt-b")
	return root, engine, loadTestState(t, engine, state.ID), sbA, sbB
}

func createWaveTestWorktree(t *testing.T, root, relPath, branch string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(context.Background(), root, "worktree", "add", "-b", branch, full, "HEAD"); err != nil {
		t.Fatalf("git worktree add %s: %v", relPath, err)
	}
	return full
}

func approveWavePending(t *testing.T, engine *Engine, id string) {
	t.Helper()
	st := loadTestState(t, engine, id)
	if st.PendingApproval == nil {
		t.Fatalf("expected pending approval on workflow %s", id)
	}
	if _, err := engine.Approve(id, HumanDecision{
		Kind:        DecisionApprove,
		Gate:        st.PendingApproval.Gate,
		EventID:     st.PendingApproval.EventID,
		Fingerprint: st.PendingApproval.Fingerprint,
	}, time.Now().UTC()); err != nil {
		t.Fatalf("Approve(%s) error = %v", st.PendingApproval.Gate, err)
	}
}

func TestWaveDispatchRejectsDuplicateSandboxAndIsolatesWorkerWrites(t *testing.T) {
	root, engine, state, sbA, sbB := startTwoBoltWaveAtSandboxStage(t)
	now := time.Now().UTC()

	// Next() at prepare_sandbox exposes both Bolts as Tasks.
	dir, err := engine.Next(state.ID)
	if err != nil || len(dir.Tasks) != 2 {
		t.Fatalf("prepare_sandbox directive tasks = %+v, err=%v", dir.Tasks, err)
	}

	// Duplicate worktree assignment across both Bolts in the wave must fail before dispatch.
	if _, err := engine.Report(state.ID, StageResult{
		Stage:   StagePrepareSandbox,
		Outcome: ResultComplete,
		SandboxPaths: map[string]string{
			"bolt-a": ".worktrees/bolt-a",
			"bolt-b": ".worktrees/bolt-a",
		},
	}, now); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("duplicate sandbox err = %v, want ErrInvalidTransition", err)
	}

	// Assign distinct worktrees to bolt-a and bolt-b.
	dir, err = engine.Report(state.ID, StageResult{
		Stage:   StagePrepareSandbox,
		Outcome: ResultComplete,
		SandboxPaths: map[string]string{
			"bolt-a": ".worktrees/bolt-a",
			"bolt-b": ".worktrees/bolt-b",
		},
	}, now)
	if err != nil {
		t.Fatalf("Report(prepare_sandbox) error = %v", err)
	}
	if dir.Stage != StageImplement || len(dir.Tasks) != 2 {
		t.Fatalf("expected StageImplement with 2 tasks, got stage=%q tasks=%+v", dir.Stage, dir.Tasks)
	}

	// Explicit (workflow_id, bolt_id, cwd, target) isolation checks.
	targetA := filepath.Join(sbA, "internal", "a.go")
	targetB := filepath.Join(sbB, "internal", "b.go")
	if err := engine.AuthorizeWriteForBolt(state.ID, "bolt-a", targetA, sbA); err != nil {
		t.Fatalf("bolt-a own target denied: %v", err)
	}
	if err := engine.AuthorizeWriteForBolt(state.ID, "bolt-b", targetB, sbB); err != nil {
		t.Fatalf("bolt-b own target denied: %v", err)
	}
	// Cross-sandbox and cross-target writes must be denied.
	if err := engine.AuthorizeWriteForBolt(state.ID, "bolt-a", targetB, sbA); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("bolt-a writing targetB = %v, want ErrWorkflowWriteBlocked", err)
	}
	if err := engine.AuthorizeWriteForBolt(state.ID, "bolt-a", targetA, sbB); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("bolt-a writing from sbB = %v, want ErrWorkflowWriteBlocked", err)
	}
	if err := engine.AuthorizeWriteFromCWD(targetA, sbB); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("CWD sbB writing targetA = %v, want ErrWorkflowWriteBlocked", err)
	}
	if err := engine.AuthorizeWriteFromCWD(filepath.Join(root, "internal", "a.go"), root); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("base checkout write = %v, want ErrWorkflowWriteBlocked", err)
	}
}

func TestWaveDispatchOutOfOrderReportsDuplicateRejectionAndPartialRetryAfterRestart(t *testing.T) {
	root, engine, state, sbA, sbB := startTwoBoltWaveAtSandboxStage(t)
	now := time.Now().UTC()

	if _, err := engine.Report(state.ID, StageResult{
		Stage:   StagePrepareSandbox,
		Outcome: ResultComplete,
		SandboxPaths: map[string]string{
			"bolt-a": ".worktrees/bolt-a",
			"bolt-b": ".worktrees/bolt-b",
		},
	}, now); err != nil {
		t.Fatal(err)
	}

	// Missing bolt_id in a multi-bolt wave is rejected.
	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageImplement,
		Outcome:   ResultComplete,
		ContextID: "ctx-missing-bolt",
	}, now); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("missing bolt_id err = %v, want ErrInvalidRequest", err)
	}

	// Write work in both sandboxes.
	for _, p := range []string{filepath.Join(sbA, "internal", "a.go"), filepath.Join(sbB, "internal", "b.go")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("package internal\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Out-of-order: bolt-b reports complete FIRST; stage stays StageImplement.
	dir, err := engine.Report(state.ID, StageResult{
		Stage:     StageImplement,
		BoltID:    "bolt-b",
		Outcome:   ResultComplete,
		ContextID: "ctx-impl-b",
	}, now)
	if err != nil {
		t.Fatalf("Report(bolt-b) error = %v", err)
	}
	if dir.Stage != StageImplement || len(dir.Tasks) != 1 || dir.Tasks[0].BoltID != "bolt-a" {
		t.Fatalf("after bolt-b complete: stage=%q tasks=%+v, want StageImplement/[bolt-a]", dir.Stage, dir.Tasks)
	}

	// Duplicate report for already-completed bolt-b is rejected without advancing wave.
	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageImplement,
		BoltID:    "bolt-b",
		Outcome:   ResultComplete,
		ContextID: "ctx-impl-b-dup",
	}, now); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("duplicate bolt-b report err = %v, want ErrInvalidTransition", err)
	}

	// bolt-a fails; bolt-b remains WorkerReported; restart engine and confirm only bolt-a is retried.
	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageImplement,
		BoltID:    "bolt-a",
		Outcome:   ResultFailed,
		ContextID: "ctx-impl-a-fail",
		Findings:  []string{"compile error in a.go"},
	}, now); err != nil {
		t.Fatalf("Report(bolt-a failed) error = %v", err)
	}

	reopened, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	resumedDir, err := reopened.Next(state.ID)
	if err != nil {
		t.Fatalf("reopened.Next() error = %v", err)
	}
	if resumedDir.Stage != StageImplement || len(resumedDir.Tasks) != 1 || resumedDir.Tasks[0].BoltID != "bolt-a" || resumedDir.Tasks[0].Status != WorkerFailed {
		t.Fatalf("resumed wave tasks = %+v, want only failed bolt-a", resumedDir.Tasks)
	}

	// Now bolt-a completes on retry -> wave finishes and advances to serial StageVerify!
	finalDir, err := reopened.Report(state.ID, StageResult{
		Stage:     StageImplement,
		BoltID:    "bolt-a",
		Outcome:   ResultComplete,
		ContextID: "ctx-impl-a-ok",
	}, now)
	if err != nil {
		t.Fatalf("Report(bolt-a retry) error = %v", err)
	}
	if finalDir.Stage != StageVerify {
		t.Fatalf("after full wave completion: stage=%q, want verify", finalDir.Stage)
	}
}
