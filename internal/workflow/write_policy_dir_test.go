package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAuthorizeWriteSupportsDirectoryTargetsSafely(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	now := time.Now().UTC()
	state, _, err := engine.Start(StartRequest{Intent: "directory target boundary", Scope: ScopeQuick}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, now); err != nil {
		t.Fatal(err)
	}
	keys := []string{"requirements", "edge_cases", "architecture", "test_plan", "bolt_plan"}
	artifacts := make([]Artifact, 0, len(keys))
	for _, key := range keys {
		rel := filepath.Join(".mya", "workflows", state.ID, "artifacts", key+".md")
		abs := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
			t.Fatal(err)
		}
		data := []byte("# " + key + "\n")
		if err := os.WriteFile(abs, data, 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		artifacts = append(artifacts, Artifact{Key: key, Path: filepath.ToSlash(rel), Fingerprint: hex.EncodeToString(sum[:])})
	}
	bolt := Bolt{
		ID:                 "B1",
		Goal:               "Implement files inside target directories",
		AcceptanceCriteria: []string{"allows files inside declared directories"},
		EdgeCases:          []string{"new dir, sibling prefix, symlink escape"},
		TargetFiles: []string{
			"src/existing",
			"src/newpkg",
			"src/versioned.dir",
			"src/single.go",
			"src/missing.go",
		},
		TestEvidence:     []string{"go test ./..."},
		DefinitionOfDone: []string{"tests pass"},
	}
	if _, err := engine.Report(state.ID, StageResult{
		Stage: StageSpecify, Outcome: ResultComplete, Artifacts: artifacts, Bolts: []Bolt{bolt},
	}, now); err != nil {
		t.Fatal(err)
	}
	approveTestGate(t, engine, state.ID)
	approveTestGate(t, engine, state.ID)

	sandbox := filepath.Join(root, ".worktrees", "dir-bolt")
	if err := os.MkdirAll(filepath.Dir(sandbox), 0o700); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, root, "worktree", "add", "-b", "sandbox/dir-bolt", sandbox, "HEAD")
	if _, err := engine.Report(state.ID, StageResult{
		Stage: StagePrepareSandbox, Outcome: ResultComplete, SandboxPath: ".worktrees/dir-bolt",
	}, now); err != nil {
		t.Fatal(err)
	}

	// Create existing directories and a regular file inside sandbox.
	for _, dir := range []string{"src/existing", "src/versioned.dir"} {
		if err := os.MkdirAll(filepath.Join(sandbox, filepath.FromSlash(dir)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(sandbox, "src", "single.go"), []byte("package src\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Existing directory targets (including dotted names) and brand-new directories allow nested files.
	for _, rel := range []string{
		"src/existing/view.go",
		"src/existing/nested/helper.go",
		"src/newpkg/created.go",
		"src/versioned.dir/item.go",
		"src/single.go",
	} {
		target := filepath.Join(sandbox, filepath.FromSlash(rel))
		if err := engine.AuthorizeWrite(target); err != nil {
			t.Errorf("AuthorizeWrite(%q) = %v, want nil", rel, err)
		}
	}

	// 2. Sibling prefix, main checkout, and nested path under file targets must be denied.
	for _, target := range []string{
		filepath.Join(sandbox, "src", "existing2", "escape.go"),
		filepath.Join(sandbox, "src", "newpkg-other", "escape.go"),
		filepath.Join(sandbox, "src", "missing.go", "nested.go"),
		filepath.Join(root, "src", "existing", "view.go"),
	} {
		if err := engine.AuthorizeWrite(target); !errors.Is(err, ErrWorkflowWriteBlocked) {
			t.Errorf("AuthorizeWrite(%q) = %v, want ErrWorkflowWriteBlocked", target, err)
		}
	}
	if err := engine.AuthorizeWrite(filepath.Join(sandbox, "src", "single.go", "nested.go")); err == nil {
		t.Fatal("nested write beneath an existing regular file target must fail")
	}

	// 3. Symlinked directory pointing outside sandbox must be denied.
	outside := filepath.Join(t.TempDir(), "outside-dir")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(sandbox, "src", "newpkg")
	if err := os.Symlink(outside, linkDir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := engine.AuthorizeWrite(filepath.Join(linkDir, "escape.go")); !errors.Is(err, ErrWorkflowWriteBlocked) {
		t.Fatalf("symlinked directory target = %v, want ErrWorkflowWriteBlocked", err)
	}
}
