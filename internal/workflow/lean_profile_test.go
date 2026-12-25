package workflow

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setupLeanBoltAtImplement(t *testing.T, twoDecisions bool, profile DelegationProfile) (string, *Engine, WorkflowState, string) {
	t.Helper()
	root, engine := newWorkflowTestEngine(t)
	now := time.Now().UTC()

	state, _, err := engine.Start(StartRequest{
		Intent:            "test lean delegation profile",
		Scope:             ScopeQuick,
		TwoDecisions:      twoDecisions,
		Runtime:           "codex",
		DelegationProfile: profile,
	}, now)
	if err != nil {
		t.Fatalf("start workflow: %v", err)
	}

	if _, err := engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, now); err != nil {
		t.Fatalf("report initialize: %v", err)
	}
	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageSpecify,
		Outcome:   ResultComplete,
		Artifacts: requiredTestArtifacts(t, engine, state.ID),
		Bolts:     []Bolt{validTestBolt()},
	}, now); err != nil {
		t.Fatalf("report specify: %v", err)
	}

	state, err = engine.State(state.ID)
	if err != nil {
		t.Fatalf("load state after specify: %v", err)
	}
	if _, err := engine.Approve(state.ID, HumanDecision{
		Kind:        DecisionApprove,
		Gate:        state.PendingApproval.Gate,
		EventID:     state.PendingApproval.EventID,
		Fingerprint: state.PendingApproval.Fingerprint,
	}, now); err != nil {
		t.Fatalf("approve inception: %v", err)
	}

	if !twoDecisions {
		state, err = engine.State(state.ID)
		if err != nil {
			t.Fatalf("load state before bolt plan approval: %v", err)
		}
		if _, err := engine.Approve(state.ID, HumanDecision{
			Kind:        DecisionApprove,
			Gate:        state.PendingApproval.Gate,
			EventID:     state.PendingApproval.EventID,
			Fingerprint: state.PendingApproval.Fingerprint,
		}, now); err != nil {
			t.Fatalf("approve bolt plan: %v", err)
		}
	}

	sandboxRel := ".worktrees/lean-bolt"
	sandboxAbs := filepath.Join(root, filepath.FromSlash(sandboxRel))
	runGitTest(t, root, "worktree", "add", "-b", "lean-bolt", sandboxAbs)

	if _, err := engine.Report(state.ID, StageResult{
		Stage:       StagePrepareSandbox,
		Outcome:     ResultComplete,
		SandboxPath: sandboxRel,
	}, now); err != nil {
		t.Fatalf("report prepare sandbox: %v", err)
	}

	state, err = engine.State(state.ID)
	if err != nil {
		t.Fatalf("load state at implement: %v", err)
	}
	return root, engine, state, sandboxAbs
}

func commitSandboxChange(t *testing.T, sandboxAbs, filename, content, msg string) string {
	t.Helper()
	target := filepath.Join(sandboxAbs, filename)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}
	runGitTest(t, sandboxAbs, "add", filename)
	runGitTest(t, sandboxAbs, "commit", "-m", msg)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	head, err := runGit(ctx, sandboxAbs, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	return strings.TrimSpace(head)
}

func TestLeanProfileSkipsVerifyAndEnforcesDeterministicGate(t *testing.T) {
	for _, twoDecisions := range []bool{false, true} {
		name := "standard_gates"
		if twoDecisions {
			name = "two_decisions"
		}
		t.Run(name, func(t *testing.T) {
			_, engine, state, sandboxAbs := setupLeanBoltAtImplement(t, twoDecisions, DelegationLean)
			now := time.Now().UTC()

			commit := commitSandboxChange(t, sandboxAbs, "README.md", "lean change 1\n", "feat: lean change 1")

			dir, err := engine.Report(state.ID, StageResult{
				Stage:     StageImplement,
				BoltID:    "bolt-1",
				Outcome:   ResultComplete,
				ContextID: "ctx-impl-1",
			}, now)
			if err != nil {
				t.Fatalf("report implement: %v", err)
			}
			if dir.Stage != StageReview || dir.Role != "reviewer" {
				t.Fatalf("expected lean implement to skip StageVerify and enter StageReview, got stage=%q role=%q", dir.Stage, dir.Role)
			}

			// Review without deterministic contract-integration gate must fail closed.
			_, err = engine.Report(state.ID, StageResult{
				Stage:     StageReview,
				Outcome:   ResultComplete,
				ContextID: "ctx-review-no-gate",
			}, now)
			if !errors.Is(err, ErrMissingEvidence) {
				t.Fatalf("expected ErrMissingEvidence without contract-integration gate, got %v", err)
			}

			// Record deterministic passing gate evidence.
			fp, _, err := engine.VerifyImplementationFingerprint(state.ID)
			if err != nil {
				t.Fatalf("verify implementation fingerprint: %v", err)
			}
			if _, err := engine.RecordGateEvidence(
				state.ID,
				fp,
				commit,
				"PASS",
				[]EvidenceCheck{{Command: "go test ./...", ExitCode: 0}},
				nil,
				nil,
				now,
			); err != nil {
				t.Fatalf("record gate evidence: %v", err)
			}

			// Review now succeeds.
			dir, err = engine.Report(state.ID, StageResult{
				Stage:     StageReview,
				Outcome:   ResultComplete,
				ContextID: "ctx-review-1",
			}, now)
			if err != nil {
				t.Fatalf("report review after verified gate: %v", err)
			}
			if twoDecisions {
				if dir.Stage != StageOperationSummary {
					t.Fatalf("expected StageOperationSummary after two-decisions lean review, got %q", dir.Stage)
				}
			} else {
				if dir.Kind != DirectiveAskHuman || dir.Stage != StageReview {
					t.Fatalf("expected GateBoltResult ask-human after non-two-decisions lean review, got kind=%q stage=%q", dir.Kind, dir.Stage)
				}
			}
		})
	}
}

func TestLeanProfileReviewFindingsRequireFreshContextAndFreshGate(t *testing.T) {
	_, engine, state, sandboxAbs := setupLeanBoltAtImplement(t, true, DelegationLean)
	now := time.Now().UTC()

	commit1 := commitSandboxChange(t, sandboxAbs, "README.md", "lean v1\n", "feat: lean v1")
	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageImplement,
		BoltID:    "bolt-1",
		Outcome:   ResultComplete,
		ContextID: "ctx-impl-1",
	}, now); err != nil {
		t.Fatalf("report implement 1: %v", err)
	}

	fp1, _, err := engine.VerifyImplementationFingerprint(state.ID)
	if err != nil {
		t.Fatalf("verify fp1: %v", err)
	}
	if _, err := engine.RecordGateEvidence(
		state.ID, fp1, commit1, "PASS",
		[]EvidenceCheck{{Command: "go test ./...", ExitCode: 0}},
		nil, nil, now,
	); err != nil {
		t.Fatalf("record gate 1: %v", err)
	}

	// Reviewer reports findings -> loops back to StageImplement.
	dir, err := engine.Report(state.ID, StageResult{
		Stage:     StageReview,
		Outcome:   ResultComplete,
		ContextID: "ctx-review-1",
		Findings:  []string{"missing edge case handling"},
	}, now)
	if err != nil {
		t.Fatalf("report review findings: %v", err)
	}
	if dir.Stage != StageImplement {
		t.Fatalf("expected StageImplement after review findings, got %q", dir.Stage)
	}

	commit2 := commitSandboxChange(t, sandboxAbs, "README.md", "lean v2\n", "fix: address review findings")

	// Reusing previous context_id must fail with ErrDuplicateContext.
	_, err = engine.Report(state.ID, StageResult{
		Stage:     StageImplement,
		BoltID:    "bolt-1",
		Outcome:   ResultComplete,
		ContextID: "ctx-impl-1",
	}, now)
	if !errors.Is(err, ErrDuplicateContext) {
		t.Fatalf("expected ErrDuplicateContext when reusing implementer context_id, got %v", err)
	}

	// Fresh context_id succeeds and skips StageVerify again.
	dir, err = engine.Report(state.ID, StageResult{
		Stage:     StageImplement,
		BoltID:    "bolt-1",
		Outcome:   ResultComplete,
		ContextID: "ctx-impl-2",
	}, now)
	if err != nil {
		t.Fatalf("report implement 2: %v", err)
	}
	if dir.Stage != StageReview {
		t.Fatalf("expected StageReview after retry implement in lean mode, got %q", dir.Stage)
	}

	// Old gate evidence was cleared; review without fresh gate must fail closed.
	_, err = engine.Report(state.ID, StageResult{
		Stage:     StageReview,
		Outcome:   ResultComplete,
		ContextID: "ctx-review-2",
	}, now)
	if !errors.Is(err, ErrMissingEvidence) {
		t.Fatalf("expected ErrMissingEvidence before fresh gate after retry, got %v", err)
	}

	fp2, _, err := engine.VerifyImplementationFingerprint(state.ID)
	if err != nil {
		t.Fatalf("verify fp2: %v", err)
	}
	if _, err := engine.RecordGateEvidence(
		state.ID, fp2, commit2, "PASS",
		[]EvidenceCheck{{Command: "go test ./...", ExitCode: 0}},
		nil, nil, now,
	); err != nil {
		t.Fatalf("record gate 2: %v", err)
	}

	// Fresh reviewer context_id succeeds.
	dir, err = engine.Report(state.ID, StageResult{
		Stage:     StageReview,
		Outcome:   ResultComplete,
		ContextID: "ctx-review-3",
	}, now)
	if err != nil {
		t.Fatalf("report review 3: %v", err)
	}
	if dir.Stage != StageOperationSummary {
		t.Fatalf("expected StageOperationSummary, got %q", dir.Stage)
	}
}

func TestInvalidDelegationProfileFailsClosed(t *testing.T) {
	_, engine := newWorkflowTestEngine(t)
	_, _, err := engine.Start(StartRequest{
		Intent:            "bad profile",
		Scope:             ScopeQuick,
		DelegationProfile: DelegationProfile("turbo"),
	}, time.Now().UTC())
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest for invalid delegation_profile, got %v", err)
	}

	repo := t.TempDir()
	rc, _, stderr := runStartCLI(t, repo, "--scope", "quick", "--delegation", "turbo")
	if rc == 0 {
		t.Fatalf("expected nonzero exit for invalid --delegation")
	}
	if !strings.Contains(stderr, "delegation_profile") {
		t.Fatalf("expected delegation_profile error in stderr, got %q", stderr)
	}

	// Reject --delegation on non-start actions.
	var stdout, errBuf bytes.Buffer
	rc = RunCLI(context.Background(), []string{"list", "--repo", repo, "--delegation", "lean"}, nil, &stdout, &errBuf)
	if rc == 0 {
		t.Fatalf("expected nonzero exit for --delegation on list action")
	}
	if !strings.Contains(errBuf.String(), "--delegation requires workflow start") {
		t.Fatalf("expected --delegation requires workflow start, got %q", errBuf.String())
	}
}

func TestLegacyStateEmptyDelegationProfileBehavesAsStandard(t *testing.T) {
	_, engine, state, sandboxAbs := setupLeanBoltAtImplement(t, false, "")
	now := time.Now().UTC()

	// Simulate legacy persisted state with empty DelegationProfile.
	state.DelegationProfile = ""
	if err := engine.store.Commit(state, "legacy_compat_test", now); err != nil {
		t.Fatalf("commit legacy state: %v", err)
	}

	commitSandboxChange(t, sandboxAbs, "README.md", "legacy change\n", "feat: legacy change")
	dir, err := engine.Report(state.ID, StageResult{
		Stage:     StageImplement,
		BoltID:    "bolt-1",
		Outcome:   ResultComplete,
		ContextID: "ctx-legacy-impl",
	}, now)
	if err != nil {
		t.Fatalf("report implement on legacy state: %v", err)
	}
	if dir.Stage != StageVerify || dir.Role != "quality-engineer" {
		t.Fatalf("expected legacy empty delegation_profile to transition to StageVerify, got stage=%q role=%q", dir.Stage, dir.Role)
	}
}
