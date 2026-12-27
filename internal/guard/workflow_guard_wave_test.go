package guard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/adapter"
	"github.com/VitorJacom/my-agents/internal/workflow"
)

func initWaveGitFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	git(t, root, "init")
	git(t, root, "config", "user.email", "test@example.com")
	git(t, root, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, root, "add", "README.md")
	git(t, root, "commit", "-m", "initial")
	return root
}

func waveGuardFixture(t *testing.T) (string, *workflow.Engine, workflow.WorkflowState, string, string) {
	t.Helper()
	root := initWaveGitFixture(t)
	engine, err := workflow.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	state, _, err := engine.Start(workflow.StartRequest{Intent: "two bolt wave guard", Scope: workflow.ScopeFeature}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageInitialize, Outcome: workflow.ResultComplete}, now); err != nil {
		t.Fatal(err)
	}

	artDir := filepath.Join(root, ".mya", "workflows", state.ID, "artifacts")
	if err := os.MkdirAll(artDir, 0o700); err != nil {
		t.Fatal(err)
	}
	var artifacts []workflow.Artifact
	for _, key := range []string{"requirements", "edge_cases", "architecture", "test_plan", "bolt_plan"} {
		rel := filepath.ToSlash(filepath.Join(".mya", "workflows", state.ID, "artifacts", key+".md"))
		data := []byte("# " + key + "\n")
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), data, 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		artifacts = append(artifacts, workflow.Artifact{Key: key, Path: rel, Fingerprint: hex.EncodeToString(sum[:])})
	}
	bolts := []workflow.Bolt{
		{
			ID:                 "bolt-a",
			Goal:               "module a",
			AcceptanceCriteria: []string{"a works"},
			EdgeCases:          []string{"a empty"},
			TargetFiles:        []string{"internal/a.go"},
			TestEvidence:       []string{"go test ./..."},
			DefinitionOfDone:   []string{"a done"},
		},
		{
			ID:                 "bolt-b",
			Goal:               "module b",
			AcceptanceCriteria: []string{"b works"},
			EdgeCases:          []string{"b empty"},
			TargetFiles:        []string{"internal/b.go"},
			TestEvidence:       []string{"go test ./..."},
			DefinitionOfDone:   []string{"b done"},
		},
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage:     workflow.StageSpecify,
		Outcome:   workflow.ResultComplete,
		Artifacts: artifacts,
		Bolts:     bolts,
	}, now); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		st, err := engine.State(state.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Approve(state.ID, workflow.HumanDecision{
			Kind:        workflow.DecisionApprove,
			Gate:        st.PendingApproval.Gate,
			EventID:     st.PendingApproval.EventID,
			Fingerprint: st.PendingApproval.Fingerprint,
		}, now); err != nil {
			t.Fatal(err)
		}
	}

	sbA := filepath.Join(root, ".worktrees", "bolt-a")
	sbB := filepath.Join(root, ".worktrees", "bolt-b")
	git(t, root, "worktree", "add", "-b", "sandbox/bolt-a", sbA, "HEAD")
	git(t, root, "worktree", "add", "-b", "sandbox/bolt-b", sbB, "HEAD")

	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage:   workflow.StagePrepareSandbox,
		Outcome: workflow.ResultComplete,
		SandboxPaths: map[string]string{
			"bolt-a": ".worktrees/bolt-a",
			"bolt-b": ".worktrees/bolt-b",
		},
	}, now); err != nil {
		t.Fatal(err)
	}
	st, err := engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	return root, engine, st, sbA, sbB
}

func TestWaveGuardRootCWDIsolationAndVerificationCommands(t *testing.T) {
	root, engine, state, sbA, sbB := waveGuardFixture(t)

	// AGY root-CWD writes inside each Bolt's own sandbox and target_files succeed.
	for _, target := range []string{
		filepath.Join(sbA, "internal", "a.go"),
		filepath.Join(sbB, "internal", "b.go"),
	} {
		res := checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{
			ToolName:   "edit_file",
			CWD:        root,
			TargetPath: target,
		}, DefaultTimeout)
		if !res.Allowed {
			t.Errorf("expected AGY root-CWD write %s to be allowed, got denied: %s", target, res.Reason)
		}
	}

	// Cross-bolt leakage MUST be denied: bolt-b's target inside bolt-a's sandbox.
	for _, target := range []string{
		filepath.Join(sbA, "internal", "b.go"),
		filepath.Join(sbB, "internal", "a.go"),
	} {
		res := checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{
			ToolName:   "edit_file",
			CWD:        root,
			TargetPath: target,
		}, DefaultTimeout)
		if res.Allowed {
			t.Errorf("expected cross-bolt write %s to be denied", target)
		}
	}

	active, err := engine.ListActive()
	if err != nil {
		t.Fatal(err)
	}
	// 2nd Bolt in wave can run verification commands from root (-C) and from its own sandbox CWD.
	for _, tc := range []struct {
		command string
		cwd     string
	}{
		{"go test -C " + sbB + " ./...", root},
		{"make -C " + sbB + " vet", root},
		{"go test ./...", sbB},
		{"mya workflow amend-targets " + state.ID + " --bolt bolt-b --add internal/b2.go", root},
	} {
		res := authorizeWorkflowCommand(engine, tc.command, tc.cwd, root, active)
		if !res.Allowed {
			t.Errorf("expected command %q from %q to be allowed, got denied: %s", tc.command, tc.cwd, res.Reason)
		}
	}
	if res := authorizeWorkflowCommand(engine, "mya workflow cancel "+state.ID, root, root, active); res.Allowed || res.Rule != "workflow-cancel" {
		t.Errorf("expected post-approval cancel to be denied with rule workflow-cancel, got allowed=%v rule=%q reason=%q", res.Allowed, res.Rule, res.Reason)
	}

	// Active/unapproved Bolts and unknown sandboxes MUST remain blocked for integrate/clean.
	for _, cmd := range []string{
		"mya sandbox integrate --target integration bolt-a",
		"mya sandbox integrate --target integration bolt-b",
		"mya sandbox clean bolt-b",
		"mya sandbox clean unknown",
	} {
		res := authorizeWorkflowCommand(engine, cmd, root, root, active)
		if res.Allowed {
			t.Errorf("expected unapproved sandbox lifecycle command %q to be denied", cmd)
		}
	}
}

func TestApprovedBoltSandboxIntegrateAndCleanAllowed(t *testing.T) {
	root := initWaveGitFixture(t)
	engine, err := workflow.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	state, _, err := engine.Start(workflow.StartRequest{Intent: "two sequential bolts", Scope: workflow.ScopeFeature}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageInitialize, Outcome: workflow.ResultComplete}, now); err != nil {
		t.Fatal(err)
	}
	artDir := filepath.Join(root, ".mya", "workflows", state.ID, "artifacts")
	if err := os.MkdirAll(artDir, 0o700); err != nil {
		t.Fatal(err)
	}
	var artifacts []workflow.Artifact
	for _, key := range []string{"requirements", "edge_cases", "architecture", "test_plan", "bolt_plan"} {
		rel := filepath.ToSlash(filepath.Join(".mya", "workflows", state.ID, "artifacts", key+".md"))
		data := []byte("# " + key + "\n")
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), data, 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		artifacts = append(artifacts, workflow.Artifact{Key: key, Path: rel, Fingerprint: hex.EncodeToString(sum[:])})
	}
	// bolt-2 depends on bolt-1 so bolt-1 is approved before bolt-2 starts.
	bolts := []workflow.Bolt{
		{
			ID:                 "bolt-1",
			Goal:               "first",
			AcceptanceCriteria: []string{"1 works"},
			EdgeCases:          []string{"1 empty"},
			TargetFiles:        []string{"one.go"},
			TestEvidence:       []string{"go test ./..."},
			DefinitionOfDone:   []string{"1 done"},
		},
		{
			ID:                 "bolt-2",
			Goal:               "second",
			AcceptanceCriteria: []string{"2 works"},
			EdgeCases:          []string{"2 empty"},
			Dependencies:       []string{"bolt-1"},
			TargetFiles:        []string{"two.go"},
			TestEvidence:       []string{"go test ./..."},
			DefinitionOfDone:   []string{"2 done"},
		},
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage:     workflow.StageSpecify,
		Outcome:   workflow.ResultComplete,
		Artifacts: artifacts,
		Bolts:     bolts,
	}, now); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		st, _ := engine.State(state.ID)
		if _, err := engine.Approve(state.ID, workflow.HumanDecision{
			Kind: workflow.DecisionApprove, Gate: st.PendingApproval.Gate,
			EventID: st.PendingApproval.EventID, Fingerprint: st.PendingApproval.Fingerprint,
		}, now); err != nil {
			t.Fatal(err)
		}
	}
	sb1 := filepath.Join(root, ".worktrees", "bolt-1")
	git(t, root, "worktree", "add", "-b", "sandbox/bolt-1", sb1, "HEAD")
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StagePrepareSandbox, Outcome: workflow.ResultComplete, SandboxPath: ".worktrees/bolt-1"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageImplement, Outcome: workflow.ResultComplete, ContextID: "ctx-impl-1"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage:     workflow.StageVerify,
		Outcome:   workflow.ResultComplete,
		ContextID: "ctx-verify-1",
		Evidence: []workflow.Evidence{{
			Gate:    "unit",
			Verdict: "PASS",
			Checks:  []workflow.EvidenceCheck{{Command: "go test ./...", ExitCode: 0}},
		}},
	}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageReview, Outcome: workflow.ResultComplete, ContextID: "ctx-review-1"}, now); err != nil {
		t.Fatal(err)
	}
	st, _ := engine.State(state.ID)
	if _, err := engine.Approve(state.ID, workflow.HumanDecision{
		Kind: workflow.DecisionApprove, Gate: workflow.GateBoltResult,
		EventID: st.PendingApproval.EventID, Fingerprint: st.PendingApproval.Fingerprint,
	}, now); err != nil {
		t.Fatal(err)
	}

	active, err := engine.ListActive()
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{
		"mya sandbox integrate --target integration bolt-1",
		"mya sandbox clean bolt-1",
	} {
		if res := authorizeWorkflowCommand(engine, cmd, root, root, active); !res.Allowed {
			t.Errorf("expected approved sandbox command %q to be allowed, got denied: %s", cmd, res.Reason)
		}
	}
	for _, cmd := range []string{
		"mya sandbox integrate --target integration bolt-2",
		"mya sandbox clean bolt-2",
	} {
		if res := authorizeWorkflowCommand(engine, cmd, root, root, active); res.Allowed {
			t.Errorf("expected unapproved sandbox command %q to be denied", cmd)
		}
	}
}
