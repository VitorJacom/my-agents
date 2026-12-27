package workflow

import (
	"context"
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
	artifact := filepath.Join(root, ".mya", "workflows", state.ID, "artifacts", "requirements.md")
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
	if err := engine.AuthorizeWrite(filepath.Join(root, ".mya", "workflows", state.ID, "artifacts", "new.md")); !errors.Is(err, ErrWorkflowWriteBlocked) {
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
	artifactRoot := filepath.Join(root, ".mya", "workflows", state.ID, "artifacts")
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

func TestNormalizeTargetPathAndCleanTargetPaths(t *testing.T) {
	valid := map[string]string{
		"internal/example.go": "internal/example.go",
		`src\core\main.go`:    "src/core/main.go",
		"src/core/":           "src/core/",
		"src/core/**":         "src/core/",
		"src/core/**/*":       "src/core/",
		`src\core\**`:         "src/core/",
		"src/core///":         "src/core/",
	}
	for raw, want := range valid {
		got, err := normalizeTargetPath(raw)
		if err != nil {
			t.Errorf("normalizeTargetPath(%q) error = %v, want %q", raw, err, want)
			continue
		}
		if got != want {
			t.Errorf("normalizeTargetPath(%q) = %q, want %q", raw, got, want)
		}
	}

	invalid := []string{
		"",
		"   ",
		".",
		"./",
		"/",
		"/etc/passwd",
		"..",
		"../foo",
		"a/../b",
		`C:\foo\bar.go`,
		"a/*/b",
		"*.go",
		"a?.go",
		"a[0].go",
		"**",
		"**/*",
		".git",
		".git/",
		".git/config",
		".mya",
		".mya/workflows/wf-1/state.json",
		".worktrees",
		".worktrees/b1/file.go",
		".mya.json",
		".mya.json/extra",
	}
	for _, raw := range invalid {
		if got, err := normalizeTargetPath(raw); err == nil {
			t.Errorf("normalizeTargetPath(%q) = %q, want error", raw, got)
		}
	}

	cleaned := cleanTargetPaths([]string{"src/core/**", "src/core/", "README.md", "src/core/**/*", "../bad"})
	want := []string{"README.md", "src/core/"}
	if len(cleaned) != len(want) || cleaned[0] != want[0] || cleaned[1] != want[1] {
		t.Fatalf("cleanTargetPaths() = %v, want %v", cleaned, want)
	}
}

func TestAuthorizeWriteCanonicalDirectoryTargetNonExistentAndSiblingBlocked(t *testing.T) {
	root, engine, state := startTwoDecisionsImplementation(t, "yes")
	bolt := state.Bolts[0]
	sandbox := filepath.Join(root, bolt.SandboxPath)

	if _, err := engine.AmendBoltTargets(state.ID, bolt.ID, []string{"src/newdir/**", "src/versioned.dir/"}, "directory targets", time.Now()); err != nil {
		t.Fatal(err)
	}
	// Brand-new directory that does not exist yet on disk must allow writes inside it.
	if err := engine.AuthorizeWrite(filepath.Join(sandbox, "src", "newdir", "a.go")); err != nil {
		t.Fatalf("brand-new dir target write = %v, want nil", err)
	}
	if err := engine.AuthorizeWrite(filepath.Join(sandbox, "src", "versioned.dir", "b.go")); err != nil {
		t.Fatalf("dotted non-existent dir target write = %v, want nil", err)
	}
	// Sibling prefix must be blocked.
	if err := engine.AuthorizeWrite(filepath.Join(sandbox, "src", "newdir2", "a.go")); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("sibling dir write = %v, want ErrWorkflowWriteBlocked", err)
	}
	// Writing the directory path itself as a file when target is canonical dir/ must be blocked.
	if err := engine.AuthorizeWrite(filepath.Join(sandbox, "src", "newdir")); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("file write at dir/ path = %v, want ErrWorkflowWriteBlocked", err)
	}
}

func TestAuthorizeWriteMergeHeadConflictExemption(t *testing.T) {
	root, engine, state := startTwoDecisionsImplementation(t, "yes")
	bolt := state.Bolts[0]
	sandbox := filepath.Join(root, bolt.SandboxPath)

	// Create a common base file and .mya.json on main and on the Bolt branch with conflicting edits.
	runGitTest(t, root, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(root, "conflict.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".mya.json"), []byte("{\"v\":1}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, root, "add", "conflict.txt", ".mya.json")
	runGitTest(t, root, "commit", "-m", "chore: add base conflict files")

	// Fast-forward sandbox to that base, then diverge both main and sandbox.
	runGitTest(t, sandbox, "merge", "--ff-only", "main")
	if err := os.WriteFile(filepath.Join(root, "conflict.txt"), []byte("main-version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".mya.json"), []byte("{\"v\":2}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, root, "add", "conflict.txt", ".mya.json")
	runGitTest(t, root, "commit", "-m", "chore: main change")

	if err := os.WriteFile(filepath.Join(sandbox, "conflict.txt"), []byte("bolt-version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sandbox, ".mya.json"), []byte("{\"v\":3}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, sandbox, "add", "conflict.txt", ".mya.json")
	runGitTest(t, sandbox, "commit", "-m", "chore: bolt change")

	// Without MERGE_HEAD, conflict.txt is outside TargetFiles ([README.md]) and must be blocked.
	conflictPath := filepath.Join(sandbox, "conflict.txt")
	if err := engine.AuthorizeWrite(conflictPath); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("conflict.txt before MERGE_HEAD = %v, want ErrWorkflowWriteBlocked", err)
	}

	// Trigger a real git merge conflict in the Bolt sandbox (MERGE_HEAD present).
	_, _ = runGit(context.Background(), sandbox, "merge", "main")
	files, active := activeMergeConflictFiles(sandbox)
	if !active {
		t.Fatal("expected MERGE_HEAD to be active")
	}
	if len(files) != 1 || files[0] != "conflict.txt" {
		t.Fatalf("activeMergeConflictFiles() = %v, want [conflict.txt] (reserved .mya.json filtered out)", files)
	}

	// Unmerged non-reserved file is allowed inside the Bolt sandbox (and from sandbox CWD).
	if err := engine.AuthorizeWrite(conflictPath); err != nil {
		t.Fatalf("AuthorizeWrite(conflict.txt) during MERGE_HEAD = %v, want nil", err)
	}
	if err := engine.AuthorizeWriteFromCWD(conflictPath, sandbox); err != nil {
		t.Fatalf("AuthorizeWriteFromCWD(conflict.txt, sandbox) = %v, want nil", err)
	}
	if err := engine.AuthorizeWriteFromCWD(conflictPath, root); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("AuthorizeWriteFromCWD(conflict.txt, root) = %v, want ErrWorkflowWriteBlocked", err)
	}

	// Reserved conflicted file (.mya.json) and non-conflicted unrelated file must remain blocked.
	if err := engine.AuthorizeWrite(filepath.Join(sandbox, ".mya.json")); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("reserved conflicted .mya.json = %v, want ErrWorkflowWriteBlocked", err)
	}
	if err := engine.AuthorizeWrite(filepath.Join(sandbox, "unrelated.txt")); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("unrelated file during MERGE_HEAD = %v, want ErrWorkflowWriteBlocked", err)
	}

	// Resolve and commit the merge -> MERGE_HEAD vanishes -> exemption closes immediately.
	if err := os.WriteFile(conflictPath, []byte("resolved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sandbox, ".mya.json"), []byte("{\"v\":2}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, sandbox, "add", "conflict.txt", ".mya.json")
	runGitTest(t, sandbox, "commit", "--no-edit")
	if _, active := activeMergeConflictFiles(sandbox); active {
		t.Fatal("MERGE_HEAD should be cleared after commit")
	}
	if err := engine.AuthorizeWrite(conflictPath); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("conflict.txt after merge commit = %v, want ErrWorkflowWriteBlocked", err)
	}
}
