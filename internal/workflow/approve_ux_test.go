package workflow

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func startQuickWorkflowAwaitingInception(t *testing.T) (string, *Engine, WorkflowState) {
	t.Helper()
	root, engine := newWorkflowTestEngine(t)
	now := time.Now().UTC()
	state, _, err := engine.Start(StartRequest{Intent: "quick UX test", Scope: ScopeQuick}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, now); err != nil {
		t.Fatal(err)
	}
	artifacts := requiredTestArtifacts(t, engine, state.ID)
	bolt := Bolt{
		ID:                 "bolt-1",
		Goal:               "improve UX",
		AcceptanceCriteria: []string{"short approve command works"},
		EdgeCases:          []string{"multiple pending workflows"},
		TargetFiles:        []string{"README.md"},
		TestEvidence:       []string{"go test ./internal/workflow/..."},
		DefinitionOfDone:   []string{"tests green"},
	}
	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageSpecify,
		Outcome:   ResultComplete,
		Artifacts: artifacts,
		Bolts:     []Bolt{bolt},
	}, now); err != nil {
		t.Fatal(err)
	}
	return root, engine, loadTestState(t, engine, state.ID)
}

func TestApproveYesAutoSelectsAndChainsQuickBoltPlan(t *testing.T) {
	root, engine, state := startQuickWorkflowAwaitingInception(t)
	var stdout, stderr bytes.Buffer

	// No workflow id, no JSON stdin: --yes auto-selects the single pending workflow
	// and chains inception-specification + bolt-plan for quick scope.
	code := RunCLI(context.Background(), []string{"approve", "--repo", root, "--yes"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("approve --yes failed: code=%d stderr=%q", code, stderr.String())
	}
	after := loadTestState(t, engine, state.ID)
	if after.Stage != StagePrepareSandbox || after.Status != StatusActive || after.PendingApproval != nil {
		t.Fatalf("after quick approve --yes: stage=%q status=%q pending=%+v, want prepare_sandbox/active/nil", after.Stage, after.Status, after.PendingApproval)
	}
}

func TestApproveInteractiveReviseAndRejectFlags(t *testing.T) {
	root, engine, state := startQuickWorkflowAwaitingInception(t)
	var stdout, stderr bytes.Buffer

	// Interactive mode: prints concise summary and accepts single-letter 'r' to revise.
	code := RunCLI(context.Background(), []string{"approve", "--repo", root}, strings.NewReader("r\n"), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("interactive revise failed: code=%d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Workflow:") || !strings.Contains(stdout.String(), "Decision  [a]pprove / [r]evise / [x]reject:") {
		t.Fatalf("unexpected interactive prompt:\n%s", stdout.String())
	}
	if got := loadTestState(t, engine, state.ID).Stage; got != StageSpecify {
		t.Fatalf("stage after interactive revise = %q, want specify", got)
	}

	// Re-report specify so it is awaiting approval again, then test --reject --comment.
	artifacts := requiredTestArtifacts(t, engine, state.ID)
	bolt := Bolt{
		ID:                 "bolt-1",
		Goal:               "improve UX",
		AcceptanceCriteria: []string{"short reject command works"},
		EdgeCases:          []string{"comment preserved"},
		TargetFiles:        []string{"README.md"},
		TestEvidence:       []string{"go test ./internal/workflow/..."},
		DefinitionOfDone:   []string{"tests green"},
	}
	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageSpecify,
		Outcome:   ResultComplete,
		Artifacts: artifacts,
		Bolts:     []Bolt{bolt},
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	code = RunCLI(context.Background(), []string{"approve", "--repo", root, "--reject", "--comment", "not needed"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("approve --reject failed: code=%d stderr=%q", code, stderr.String())
	}
	final := loadTestState(t, engine, state.ID)
	if final.Status != StatusRejected {
		t.Fatalf("status after --reject = %q, want rejected", final.Status)
	}
	lastDecision := final.Decisions[len(final.Decisions)-1]
	if lastDecision.Comment != "not needed" {
		t.Fatalf("reject comment = %q, want %q", lastDecision.Comment, "not needed")
	}
}

func TestApproveAutoSelectErrorsOnZeroOrMultiplePendingAndConflictingFlags(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	var stdout, stderr bytes.Buffer

	// Zero pending workflows.
	if code := RunCLI(context.Background(), []string{"approve", "--repo", root, "--yes"}, nil, &stdout, &stderr); code == 0 || !strings.Contains(stderr.String(), "no workflow awaiting human approval") {
		t.Fatalf("zero pending: code=%d stderr=%q", code, stderr.String())
	}

	// Conflicting flags.
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(context.Background(), []string{"approve", "--repo", root, "--yes", "--reject"}, nil, &stdout, &stderr); code == 0 || !strings.Contains(stderr.String(), "at most one") {
		t.Fatalf("conflicting flags: code=%d stderr=%q", code, stderr.String())
	}

	// Two pending workflows require explicit id.
	for i := 0; i < 2; i++ {
		now := time.Now().UTC()
		st, _, err := engine.Start(StartRequest{Intent: "parallel ideation", Scope: ScopeFeature, RunIdeation: true}, now)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Report(st.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, now); err != nil {
			t.Fatal(err)
		}
		art := writeTestArtifact(t, engine, st.ID, "intent", "intent.md", "# Intent\nOption A.\n")
		if _, err := engine.Report(st.ID, StageResult{Stage: StageIdeate, Outcome: ResultComplete, Artifacts: []Artifact{art}}, now); err != nil {
			t.Fatal(err)
		}
	}
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(context.Background(), []string{"approve", "--repo", root, "--yes"}, nil, &stdout, &stderr); code == 0 || !strings.Contains(stderr.String(), "multiple workflows awaiting approval") {
		t.Fatalf("multiple pending: code=%d stderr=%q", code, stderr.String())
	}
}
