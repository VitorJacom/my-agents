package workflow

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func startWorkflowInImplement(t *testing.T, root string, engine *Engine, intent, sandboxName, branch string, targets []string) WorkflowState {
	t.Helper()
	state, _, err := engine.Start(StartRequest{Intent: intent, Scope: ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}
	bolt := validTestBolt()
	bolt.TargetFiles = targets
	if _, err := engine.Report(state.ID, StageResult{
		Stage: StageSpecify, Outcome: ResultComplete,
		Artifacts: requiredTestArtifacts(t, engine, state.ID),
		Bolts:     []Bolt{bolt},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	approveTestGate(t, engine, state.ID)
	approveTestGate(t, engine, state.ID)

	sandboxRel := filepath.ToSlash(filepath.Join(".worktrees", sandboxName))
	sandboxAbs := filepath.Join(root, ".worktrees", sandboxName)
	if err := os.MkdirAll(filepath.Dir(sandboxAbs), 0o700); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, root, "worktree", "add", "-b", branch, sandboxAbs, "HEAD")
	if _, err := engine.Report(state.ID, StageResult{
		Stage: StagePrepareSandbox, Outcome: ResultComplete, SandboxPath: sandboxRel,
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return loadTestState(t, engine, state.ID)
}

func TestAuthorizeWriteRoutesByWorkflowOwnership(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)

	// WF A in StageVerify.
	wfA := startWorkflowInImplement(t, root, engine, "workflow A verify", "bolt-a", "wf-a-branch", []string{"internal/a.go"})
	if _, err := engine.Report(wfA.ID, StageResult{
		Stage: StageImplement, Outcome: ResultComplete, ContextID: "impl-a",
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	wfA = loadTestState(t, engine, wfA.ID)
	if wfA.Stage != StageVerify {
		t.Fatalf("wfA stage = %s, want %s", wfA.Stage, StageVerify)
	}

	// WF B in StageImplement.
	wfB := startWorkflowInImplement(t, root, engine, "workflow B implement", "bolt-b", "wf-b-branch", []string{"internal/b.go"})

	// WF C in StageSpecify.
	wfC, _, err := engine.Start(StartRequest{Intent: "workflow C specify", Scope: ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(wfC.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}

	// WF B's Bolt target write must succeed despite WF A being in StageVerify.
	if err := engine.AuthorizeWrite(filepath.Join(root, ".worktrees", "bolt-b", "internal", "b.go")); err != nil {
		t.Fatalf("WF B target write should succeed: %v", err)
	}
	// WF C's artifact write must succeed despite WF A being in StageVerify.
	wfCArtifact := filepath.Join(root, ".mya", "workflows", wfC.ID, "artifacts", "requirements.md")
	if err := engine.AuthorizeWrite(wfCArtifact); err != nil {
		t.Fatalf("WF C artifact write should succeed: %v", err)
	}
	// WF A's Bolt target write must be blocked with ErrWorkflowVerificationWriteBlocked.
	if err := engine.AuthorizeWrite(filepath.Join(root, ".worktrees", "bolt-a", "internal", "a.go")); !errors.Is(err, ErrWorkflowVerificationWriteBlocked) {
		t.Fatalf("WF A verify write = %v, want ErrWorkflowVerificationWriteBlocked", err)
	}
	// Unowned write in main repo root must be blocked.
	if err := engine.AuthorizeWrite(filepath.Join(root, "internal", "other.go")); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("main repo root write = %v, want ErrWorkflowWriteBlocked", err)
	}
	// WF B out-of-target write inside its sandbox must be blocked.
	if err := engine.AuthorizeWrite(filepath.Join(root, ".worktrees", "bolt-b", "internal", "wrong.go")); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("WF B out-of-target write = %v, want ErrWorkflowWriteBlocked", err)
	}
	// Stale artifact in WF A must NOT block WF B's target.
	artifactPath := filepath.Join(root, filepath.FromSlash(wfA.Artifacts[0].Path))
	if err := os.WriteFile(artifactPath, []byte("tampered\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := engine.AuthorizeWrite(filepath.Join(root, ".worktrees", "bolt-b", "internal", "b.go")); err != nil {
		t.Fatalf("WF A tampered artifact must not block WF B: %v", err)
	}
	if err := engine.AuthorizeWrite(filepath.Join(root, ".worktrees", "bolt-a", "internal", "a.go")); !errors.Is(err, ErrStaleEvidence) {
		t.Fatalf("WF A tampered artifact write = %v, want ErrStaleEvidence", err)
	}
	_ = wfB
}

func TestAuthorizeWriteFromCWDMultiWorkflowIsolation(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)

	_ = startWorkflowInImplement(t, root, engine, "workflow A", "bolt-a", "cwd-a-branch", []string{"internal/a.go"})
	_ = startWorkflowInImplement(t, root, engine, "workflow B", "bolt-b", "cwd-b-branch", []string{"internal/b.go"})

	sandboxA := filepath.Join(root, ".worktrees", "bolt-a")
	sandboxB := filepath.Join(root, ".worktrees", "bolt-b")
	targetA := filepath.Join(sandboxA, "internal", "a.go")
	targetB := filepath.Join(sandboxB, "internal", "b.go")

	if err := engine.AuthorizeWriteFromCWD(targetA, sandboxA); err != nil {
		t.Fatalf("WF A sandbox writing its own target should succeed: %v", err)
	}
	if err := engine.AuthorizeWriteFromCWD(targetB, sandboxA); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("WF A sandbox writing WF B target = %v, want ErrWorkflowWriteBlocked", err)
	}
	if err := engine.AuthorizeWriteFromCWD(targetB, sandboxB); err != nil {
		t.Fatalf("WF B sandbox writing its own target should succeed: %v", err)
	}
	if err := engine.AuthorizeWriteFromCWD(targetA, sandboxB); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("WF B sandbox writing WF A target = %v, want ErrWorkflowWriteBlocked", err)
	}
}

func TestCanceledWorkflowDoesNotBlockWritesOrSandboxReuse(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)

	wfA := startWorkflowInImplement(t, root, engine, "workflow to cancel", "shared-bolt", "cancel-branch", []string{"internal/a.go"})
	if _, err := engine.Cancel(wfA.ID, "no longer needed", time.Now()); err != nil {
		t.Fatal(err)
	}

	repoFile := filepath.Join(root, "source.go")
	if err := engine.AuthorizeWrite(repoFile); err != nil {
		t.Fatalf("canceled workflow must not block AuthorizeWrite: %v", err)
	}
	if err := engine.AuthorizeWriteFromCWD(repoFile, root); err != nil {
		t.Fatalf("canceled workflow must not block AuthorizeWriteFromCWD: %v", err)
	}

	// Another workflow may claim the exact same sandbox path.
	if err := engine.verifySandboxAvailable("wf-000000000000000000000001", "bolt-2", ".worktrees/shared-bolt"); err != nil {
		t.Fatalf("canceled workflow must not hold sandbox reservation: %v", err)
	}
}

func TestOverlappingWorkflowTargets(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)

	wfA := startWorkflowInImplement(t, root, engine, "workflow A", "bolt-a", "ov-a-branch", []string{
		"internal/exact.go",
		"internal/pkg",
		"internal/only-a.go",
	})
	wfB := startWorkflowInImplement(t, root, engine, "workflow B", "bolt-b", "ov-b-branch", []string{
		"internal/exact.go",
		"internal/pkg/sub.go",
		"internal/only-b.go",
	})
	// Terminal (canceled) workflow with overlapping targets must be ignored.
	wfCanceled := startWorkflowInImplement(t, root, engine, "workflow C", "bolt-c", "ov-c-branch", []string{
		"internal/exact.go",
		"internal/only-a.go",
	})
	if _, err := engine.Cancel(wfCanceled.ID, "superseded", time.Now()); err != nil {
		t.Fatal(err)
	}

	overlaps, err := engine.OverlappingWorkflowTargets(wfA.ID)
	if err != nil {
		t.Fatalf("OverlappingWorkflowTargets() error = %v", err)
	}
	if len(overlaps) != 1 {
		t.Fatalf("len(overlaps) = %d, want 1 (%+v)", len(overlaps), overlaps)
	}
	got := overlaps[0]
	wantPaths := []string{"internal/exact.go", "internal/pkg/sub.go"}
	if got.WorkflowID != wfA.ID || got.OtherWorkflow != wfB.ID || !reflect.DeepEqual(got.Paths, wantPaths) {
		t.Fatalf("overlap = %+v, want workflow=%s other=%s paths=%v", got, wfA.ID, wfB.ID, wantPaths)
	}

	// Directive for StageImplement surfaces overlap warnings in Findings.
	dir, err := engine.Next(wfA.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundWarning := false
	for _, f := range dir.Findings {
		if strings.Contains(f, wfB.ID) && strings.Contains(f, "internal/exact.go") {
			foundWarning = true
			break
		}
	}
	if !foundWarning {
		t.Fatalf("expected overlap warning in directive.Findings, got %v", dir.Findings)
	}
}
