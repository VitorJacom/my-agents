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
	for _, raw := range []string{"turbo", "", "   "} {
		rc, _, stderr := runStartCLI(t, repo, "--scope", "quick", "--delegation", raw)
		if rc == 0 {
			t.Fatalf("expected nonzero exit for invalid --delegation %q", raw)
		}
		if !strings.Contains(stderr, "delegation_profile") {
			t.Fatalf("expected delegation_profile error in stderr for %q, got %q", raw, stderr)
		}
	}

	// Reject --delegation on non-start actions.
	var stdout, errBuf bytes.Buffer
	rc := RunCLI(context.Background(), []string{"list", "--repo", repo, "--delegation", "lean"}, nil, &stdout, &errBuf)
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

func TestTwoDecisionsMultiBoltAmendTargetsAdvancesToNextBolt(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	now := time.Now().UTC()

	state, _, err := engine.Start(StartRequest{
		Intent:            "multi-bolt two-decisions amend-targets regression",
		Scope:             ScopeFeature,
		TwoDecisions:      true,
		Runtime:           "codex",
		DelegationProfile: DelegationLean,
	}, now)
	if err != nil {
		t.Fatalf("start workflow: %v", err)
	}
	id := state.ID

	if _, err := engine.Report(id, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, now); err != nil {
		t.Fatalf("report initialize: %v", err)
	}

	bolt1 := validTestBolt()
	bolt1.ID = "bolt-1"
	bolt1.TargetFiles = []string{"README.md"}

	bolt2 := validTestBoltWithID("bolt-2")
	bolt2.TargetFiles = []string{"README.md"}

	if _, err := engine.Report(id, StageResult{
		Stage:     StageSpecify,
		Outcome:   ResultComplete,
		Artifacts: requiredTestArtifacts(t, engine, id),
		Bolts:     []Bolt{bolt1, bolt2},
	}, now); err != nil {
		t.Fatalf("report specify: %v", err)
	}

	// Approve GateInception.
	approveTestGate(t, engine, id)

	sb1 := createWaveTestWorktree(t, root, ".worktrees/bolt-1", "sandbox/bolt-1")
	if _, err := engine.Report(id, StageResult{
		Stage:       StagePrepareSandbox,
		Outcome:     ResultComplete,
		BoltID:      "bolt-1",
		SandboxPath: ".worktrees/bolt-1",
	}, now); err != nil {
		t.Fatalf("report prepare sandbox bolt 0: %v", err)
	}

	// Amend targets on Bolt 0: non-blocking in two_decisions, preserving GateInception via OriginalTargetFiles.
	if _, err := engine.AmendBoltTargets(id, "bolt-1", []string{"extra.go"}, "need extra file", now); err != nil {
		t.Fatalf("amend targets on bolt 0: %v", err)
	}

	state = loadTestState(t, engine, id)
	if state.BoltIndex != 0 || state.Stage != StageImplement || state.Status != StatusActive || state.PendingApproval != nil {
		t.Fatalf("expected Bolt 0 at active StageImplement after non-blocking amend, got bolt=%d stage=%q status=%q pending=%+v", state.BoltIndex, state.Stage, state.Status, state.PendingApproval)
	}

	commit := commitSandboxChange(t, sb1, "extra.go", "package main\n", "feat: add extra.go")
	dir, err := engine.Report(id, StageResult{
		Stage:     StageImplement,
		BoltID:    "bolt-1",
		Outcome:   ResultComplete,
		ContextID: "ctx-b1-impl",
	}, now)
	if err != nil {
		t.Fatalf("report implement bolt 0: %v", err)
	}
	if dir.Stage != StageReview {
		t.Fatalf("expected StageReview for lean bolt 0, got %q", dir.Stage)
	}

	fp, _, err := engine.VerifyImplementationFingerprint(id)
	if err != nil {
		t.Fatalf("verify implementation fingerprint: %v", err)
	}
	if _, err := engine.RecordGateEvidence(
		id, fp, commit, "PASS",
		[]EvidenceCheck{{Command: "go test ./...", ExitCode: 0}},
		nil, nil, now,
	); err != nil {
		t.Fatalf("record gate evidence bolt 0: %v", err)
	}

	// Completing Bolt 0 review must advance cleanly to Bolt 1 without ErrCorruptState.
	dir, err = engine.Report(id, StageResult{
		Stage:     StageReview,
		BoltID:    "bolt-1",
		Outcome:   ResultComplete,
		ContextID: "ctx-b1-review",
	}, now)
	if err != nil {
		t.Fatalf("report review bolt 0: %v", err)
	}
	if dir.Stage != StagePrepareSandbox {
		t.Fatalf("expected StagePrepareSandbox for Bolt 1, got %q", dir.Stage)
	}

	state = loadTestState(t, engine, id)
	if state.BoltIndex != 1 || state.Stage != StagePrepareSandbox || state.PendingApproval != nil {
		t.Fatalf("expected Bolt 1 at StagePrepareSandbox without pending approval, got bolt=%d stage=%q pending=%+v", state.BoltIndex, state.Stage, state.PendingApproval)
	}
}

func TestTwoDecisionsSameWaveMultiBoltAdvancesToBolt1Review(t *testing.T) {
	for _, profile := range []DelegationProfile{DelegationLean, DelegationStandard} {
		t.Run(string(profile), func(t *testing.T) {
			root, engine := newWorkflowTestEngine(t)
			now := time.Now().UTC()

			state, _, err := engine.Start(StartRequest{
				Intent:            "same-wave multi-bolt two-decisions review progression",
				Scope:             ScopeFeature,
				TwoDecisions:      true,
				Runtime:           "codex",
				DelegationProfile: profile,
			}, now)
			if err != nil {
				t.Fatalf("start workflow: %v", err)
			}
			id := state.ID

			if _, err := engine.Report(id, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, now); err != nil {
				t.Fatalf("report initialize: %v", err)
			}

			bolt1 := validTestBolt()
			bolt1.ID = "bolt-1"
			bolt1.TargetFiles = []string{"pkg/a.go"}

			bolt2 := validTestBoltWithID("bolt-2")
			bolt2.TargetFiles = []string{"pkg/b.go"}

			if _, err := engine.Report(id, StageResult{
				Stage:     StageSpecify,
				Outcome:   ResultComplete,
				Artifacts: requiredTestArtifacts(t, engine, id),
				Bolts:     []Bolt{bolt1, bolt2},
			}, now); err != nil {
				t.Fatalf("report specify: %v", err)
			}

			approveTestGate(t, engine, id)

			state = loadTestState(t, engine, id)
			if len(state.ExecutionWaves) != 1 || len(state.ExecutionWaves[0]) != 2 {
				t.Fatalf("expected 1 wave with 2 disjoint bolts, got %#v", state.ExecutionWaves)
			}

			sb1 := createWaveTestWorktree(t, root, ".worktrees/bolt-1", "sandbox/bolt-1")
			sb2 := createWaveTestWorktree(t, root, ".worktrees/bolt-2", "sandbox/bolt-2")

			dir, err := engine.Report(id, StageResult{
				Stage:   StagePrepareSandbox,
				Outcome: ResultComplete,
				SandboxPaths: map[string]string{
					"bolt-1": ".worktrees/bolt-1",
					"bolt-2": ".worktrees/bolt-2",
				},
			}, now)
			if err != nil {
				t.Fatalf("report prepare sandbox: %v", err)
			}
			if dir.Stage != StageImplement {
				t.Fatalf("expected StageImplement, got %q", dir.Stage)
			}

			commit1 := commitSandboxChange(t, sb1, "pkg/a.go", "package pkg\n", "feat: bolt 1")
			commit2 := commitSandboxChange(t, sb2, "pkg/b.go", "package pkg\n", "feat: bolt 2")

			if _, err := engine.Report(id, StageResult{
				Stage:     StageImplement,
				BoltID:    "bolt-1",
				Outcome:   ResultComplete,
				ContextID: "ctx-b1-impl",
			}, now); err != nil {
				t.Fatalf("report implement bolt-1: %v", err)
			}
			dir, err = engine.Report(id, StageResult{
				Stage:     StageImplement,
				BoltID:    "bolt-2",
				Outcome:   ResultComplete,
				ContextID: "ctx-b2-impl",
			}, now)
			if err != nil {
				t.Fatalf("report implement bolt-2: %v", err)
			}

			if profile == DelegationStandard {
				if dir.Stage != StageVerify {
					t.Fatalf("expected StageVerify for standard wave, got %q", dir.Stage)
				}
				for _, boltID := range []string{"bolt-1", "bolt-2"} {
					dir, err = engine.Report(id, StageResult{
						Stage:     StageVerify,
						BoltID:    boltID,
						Outcome:   ResultComplete,
						ContextID: "ctx-qa-" + boltID,
						Evidence:  []Evidence{{Gate: "unit", Verdict: "PASS", Checks: []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}}},
					}, now)
					if err != nil {
						t.Fatalf("report verify %s: %v", boltID, err)
					}
				}
			}

			if dir.Stage != StageReview {
				t.Fatalf("expected StageReview after wave completion, got %q", dir.Stage)
			}

			fp1, _, err := engine.VerifyImplementationFingerprint(id)
			if err != nil {
				t.Fatalf("verify fingerprint bolt-1: %v", err)
			}
			if _, err := engine.RecordGateEvidence(
				id, fp1, commit1, "PASS",
				[]EvidenceCheck{{Command: "go test ./...", ExitCode: 0}},
				nil, nil, now,
			); err != nil {
				t.Fatalf("record gate evidence bolt-1: %v", err)
			}

			// Bolt 0 review must advance directly to Bolt 1 StageReview without deadlocking.
			dir, err = engine.Report(id, StageResult{
				Stage:     StageReview,
				BoltID:    "bolt-1",
				Outcome:   ResultComplete,
				ContextID: "ctx-b1-review",
			}, now)
			if err != nil {
				t.Fatalf("report review bolt-1: %v", err)
			}
			if dir.Stage != StageReview || dir.Role != "reviewer" {
				t.Fatalf("expected Bolt 1 at StageReview with reviewer role, got stage=%q role=%q", dir.Stage, dir.Role)
			}

			state = loadTestState(t, engine, id)
			if state.BoltIndex != 1 || state.Stage != StageReview {
				t.Fatalf("expected BoltIndex=1 StageReview, got bolt=%d stage=%q", state.BoltIndex, state.Stage)
			}

			// Bolt 1 review completes and transitions to StageOperationSummary.
			fp2, _, err := engine.VerifyImplementationFingerprint(id)
			if err != nil {
				t.Fatalf("verify fingerprint bolt-2: %v", err)
			}
			if _, err := engine.RecordGateEvidence(
				id, fp2, commit2, "PASS",
				[]EvidenceCheck{{Command: "go test ./...", ExitCode: 0}},
				nil, nil, now,
			); err != nil {
				t.Fatalf("record gate evidence bolt-2: %v", err)
			}

			dir, err = engine.Report(id, StageResult{
				Stage:     StageReview,
				BoltID:    "bolt-2",
				Outcome:   ResultComplete,
				ContextID: "ctx-b2-review",
			}, now)
			if err != nil {
				t.Fatalf("report review bolt-2: %v", err)
			}
			if dir.Stage != StageOperationSummary {
				t.Fatalf("expected StageOperationSummary after Bolt 1 review, got %q", dir.Stage)
			}
		})
	}
}
