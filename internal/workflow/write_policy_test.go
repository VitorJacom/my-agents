package workflow

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAuthorizeWriteAllowsUnmanagedRepositoriesAndInitializationArtifacts(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	if err := engine.AuthorizeWrite(filepath.Join(root, "source.go")); err != nil {
		t.Fatalf("write without an active workflow should be allowed: %v", err)
	}
	state, _, err := engine.Start(StartRequest{Intent: "specify a small change", Scope: ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(root, ".aidd", "workflows", state.ID, "artifacts", "requirements.md")
	if err := engine.AuthorizeWrite(artifact); err != nil {
		t.Fatalf("active initialization should allow workflow artifact writes: %v", err)
	}
	if err := engine.AuthorizeWrite(filepath.Join(root, "source.go")); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("active initialization source write = %v, want ErrWorkflowWriteBlocked", err)
	}
}

func TestAuthorizeWriteRequiresCurrentApprovalsAndExactSandboxTargets(t *testing.T) {
	root, engine, state := startAtImplementStage(t)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	if err := engine.AuthorizeWrite(filepath.Join(sandbox, "internal", "example.go")); err != nil {
		t.Fatalf("approved Bolt target should be writable: %v", err)
	}
	if err := engine.AuthorizeWrite(filepath.Join(sandbox, "internal", "other.go")); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("out-of-target write = %v, want ErrWorkflowWriteBlocked", err)
	}
	if err := engine.AuthorizeWrite(filepath.Join(root, ".aidd", "workflows", state.ID, "artifacts", "new.md")); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("artifact writes after Inception = %v, want ErrWorkflowWriteBlocked", err)
	}
	outside := filepath.Join(t.TempDir(), "outside.go")
	if err := os.WriteFile(outside, []byte("package p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(sandbox, "internal", "example.go")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := engine.AuthorizeWrite(link); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("symlink escape = %v, want ErrWorkflowWriteBlocked", err)
	}
}

func TestAuthorizeWriteFromCWDRequiresOwningSandbox(t *testing.T) {
	root, engine, _ := startAtImplementStage(t)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	target := filepath.Join(sandbox, "internal", "example.go")
	if err := engine.AuthorizeWriteFromCWD(target, sandbox); err != nil {
		t.Fatalf("write from the owning worktree should be allowed: %v", err)
	}
	if err := engine.AuthorizeWriteFromCWD(target, root); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("write from repository root = %v, want ErrWorkflowWriteBlocked", err)
	}
	if err := engine.AuthorizeWriteFromCWD(target, filepath.Dir(root)); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("write from outside the repository = %v, want ErrWorkflowWriteBlocked", err)
	}
}

func TestActiveBoltsCannotShareSandbox(t *testing.T) {
	root, engine, state := startAtImplementStage(t)
	if err := engine.verifySandboxAvailable(state.ID, "bolt-2", ".worktrees/bolt"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("sandbox already assigned to another Bolt = %v, want ErrInvalidTransition", err)
	}

	otherSandbox := filepath.Join(root, ".worktrees", "other-bolt")
	if err := os.MkdirAll(filepath.Dir(otherSandbox), 0o700); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, root, "worktree", "add", "-b", "workflow-policy-other-bolt", otherSandbox, "HEAD")
	if err := engine.verifySandboxAvailable(state.ID, "bolt-2", ".worktrees/other-bolt"); err != nil {
		t.Fatalf("distinct sandbox should be available: %v", err)
	}
}

func TestAuthorizeWriteBlocksImplementationChangesDuringVerification(t *testing.T) {
	root, engine, _ := startAtVerifyStage(t)
	target := filepath.Join(root, ".worktrees", "bolt", "internal", "example.go")
	if err := engine.AuthorizeWrite(target); !errors.Is(err, ErrWorkflowVerificationWriteBlocked) {
		t.Fatalf("verification implementation write = %v, want ErrWorkflowVerificationWriteBlocked", err)
	}
}

func TestAuthorizeWriteBlocksTamperedArtifactAndArtifactRootSymlink(t *testing.T) {
	root, engine, state := startAtImplementStage(t)
	artifactPath := filepath.Join(root, filepath.FromSlash(state.Artifacts[0].Path))
	if err := os.WriteFile(artifactPath, []byte("tampered specification\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := engine.AuthorizeWrite(filepath.Join(root, ".worktrees", "bolt", "internal", "example.go")); !errors.Is(err, ErrStaleEvidence) {
		t.Fatalf("write after specification tampering = %v, want ErrStaleEvidence", err)
	}

	root, engine = newWorkflowTestEngine(t)
	state, _, err := engine.Start(StartRequest{Intent: "reject artifact symlinks", Scope: ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	artifactRoot := filepath.Join(root, ".aidd", "workflows", state.ID, "artifacts")
	outside := filepath.Join(t.TempDir(), "artifact-outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, artifactRoot); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	if err := engine.AuthorizeWrite(filepath.Join(artifactRoot, "requirements.md")); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("artifact-root symlink = %v, want ErrWorkflowWriteBlocked", err)
	}
}

func startAtImplementStage(t *testing.T) (string, *Engine, WorkflowState) {
	t.Helper()
	root, engine := newWorkflowTestEngine(t)
	state := startAtInceptionApproval(t, engine)
	approveTestGate(t, engine, state.ID)
	approveTestGate(t, engine, state.ID)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	if err := os.MkdirAll(filepath.Dir(sandbox), 0o700); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, root, "worktree", "add", "-b", "workflow-policy-bolt", sandbox, "HEAD")
	if _, err := engine.Report(state.ID, StageResult{Stage: StagePrepareSandbox, Outcome: ResultComplete, SandboxPath: ".worktrees/bolt"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return root, engine, loadTestState(t, engine, state.ID)
}

func TestPolicyPathsNormalizePortableSeparators(t *testing.T) {
	if got := normalizePolicyPath(`internal\\example.go`); got != "internal/example.go" {
		t.Fatalf("normalized policy path = %q", got)
	}
	if strings.TrimSpace(normalizePolicyPath(" internal/example.go ")) != "internal/example.go" {
		t.Fatal("policy path should trim surrounding whitespace")
	}
}
