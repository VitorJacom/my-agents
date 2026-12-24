package workflow

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func advanceTwoBoltWaveToVerify(t *testing.T) (string, *Engine, WorkflowState, string, string) {
	t.Helper()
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
		t.Fatalf("Report(prepare_sandbox) error = %v", err)
	}

	for _, p := range []string{filepath.Join(sbA, "internal", "a.go"), filepath.Join(sbB, "internal", "b.go")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("package internal\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageImplement,
		BoltID:    "bolt-a",
		Outcome:   ResultComplete,
		ContextID: "ctx-impl-a",
	}, now); err != nil {
		t.Fatalf("Report(implement bolt-a) error = %v", err)
	}
	dir, err := engine.Report(state.ID, StageResult{
		Stage:     StageImplement,
		BoltID:    "bolt-b",
		Outcome:   ResultComplete,
		ContextID: "ctx-impl-b",
	}, now)
	if err != nil {
		t.Fatalf("Report(implement bolt-b) error = %v", err)
	}
	if dir.Stage != StageVerify || len(dir.Tasks) != 2 {
		t.Fatalf("expected StageVerify with 2 tasks, got stage=%q tasks=%+v", dir.Stage, dir.Tasks)
	}
	return root, engine, loadTestState(t, engine, state.ID), sbA, sbB
}

func TestWaveVerifyParallelReportingAndNonBlockingFindings(t *testing.T) {
	_, engine, state, _, _ := advanceTwoBoltWaveToVerify(t)
	now := time.Now().UTC()

	// Missing bolt_id in a multi-bolt wave is rejected.
	// bolt_id outside the active wave is rejected.
	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageVerify,
		BoltID:    "bolt-outside",
		Outcome:   ResultComplete,
		ContextID: "ctx-qa-outside",
		Evidence: []Evidence{{
			Gate:    "unit-tests",
			Verdict: "PASS",
			Checks:  []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}},
		}},
	}, now); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("outside bolt_id err = %v, want ErrInvalidRequest", err)
	}

	// Malformed evidence gives an actionable schema error.
	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageVerify,
		BoltID:    "bolt-b",
		Outcome:   ResultComplete,
		ContextID: "ctx-qa-bad-evidence",
		Evidence:  []Evidence{{}},
	}, now); !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), `"gate":"unit-tests"`) {
		t.Fatalf("malformed evidence err = %v, want ErrInvalidRequest with JSON shape hint", err)
	}

	// Out-of-order: bolt-b reports QA complete with non-blocking findings FIRST.
	dir, err := engine.Report(state.ID, StageResult{
		Stage:     StageVerify,
		BoltID:    "bolt-b",
		Outcome:   ResultComplete,
		ContextID: "ctx-qa-b",
		Findings:  []string{"non-blocking note: consider extracting helper later"},
		Evidence: []Evidence{{
			Gate:    "unit-tests",
			Verdict: "PASS",
			Checks:  []EvidenceCheck{{Command: "go test ./internal/...", ExitCode: 0}},
		}},
	}, now)
	if err != nil {
		t.Fatalf("Report(verify bolt-b) error = %v", err)
	}
	if dir.Stage != StageVerify || len(dir.Tasks) != 1 || dir.Tasks[0].BoltID != "bolt-a" {
		t.Fatalf("after bolt-b QA complete: stage=%q tasks=%+v, want StageVerify/[bolt-a]", dir.Stage, dir.Tasks)
	}

	// bolt-a reports QA complete -> wave advances to StageReview.
	finalDir, err := engine.Report(state.ID, StageResult{
		Stage:     StageVerify,
		BoltID:    "bolt-a",
		Outcome:   ResultComplete,
		ContextID: "ctx-qa-a",
		Evidence: []Evidence{{
			Gate:    "unit-tests",
			Verdict: "PASS",
			Checks:  []EvidenceCheck{{Command: "go test ./internal/...", ExitCode: 0}},
		}},
	}, now)
	if err != nil {
		t.Fatalf("Report(verify bolt-a) error = %v", err)
	}
	if finalDir.Stage != StageReview {
		t.Fatalf("after full wave QA: stage=%q, want review", finalDir.Stage)
	}
}

func TestWaveVerifyBlockingFailReturnsToImplement(t *testing.T) {
	_, engine, state, _, _ := advanceTwoBoltWaveToVerify(t)
	now := time.Now().UTC()

	dir, err := engine.Report(state.ID, StageResult{
		Stage:     StageVerify,
		BoltID:    "bolt-b",
		Outcome:   ResultComplete,
		ContextID: "ctx-qa-b-fail",
		Findings:  []string{"test assertion failed"},
		Evidence: []Evidence{{
			Gate:    "unit-tests",
			Verdict: "FAIL",
			Checks:  []EvidenceCheck{{Command: "go test ./internal/...", ExitCode: 1}},
		}},
	}, now)
	if err != nil {
		t.Fatalf("Report(verify bolt-b FAIL) error = %v", err)
	}
	if dir.Stage != StageImplement {
		t.Fatalf("blocking FAIL verdict stage=%q, want implement", dir.Stage)
	}
}
