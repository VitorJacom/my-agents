package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestTwoDecisionsAmendTargetsPreservesGateBoltPlanApproval(t *testing.T) {
	now := time.Date(2026, 12, 27, 5, 0, 0, 0, time.UTC)
	repo := t.TempDir()
	runGitCmd := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGitCmd("init", "-b", "main")
	runGitCmd("config", "user.email", "test@example.com")
	runGitCmd("config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("init\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runGitCmd("add", ".")
	runGitCmd("commit", "-m", "init")
	runGitCmd("worktree", "add", "-b", "sandbox/wf-b4", filepath.Join(repo, ".worktrees", "wf-b4"), "main")

	engine, err := Open(repo)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	state, _, err := engine.Start(StartRequest{
		Intent:       "Quick feature with legacy GateBoltPlan approval",
		Scope:        ScopeQuick,
		TwoDecisions: true,
	}, now)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	artifactKeys := []string{"requirements", "edge_cases", "architecture", "test_plan", "bolt_plan"}
	artifacts := make([]Artifact, 0, len(artifactKeys))
	for _, key := range artifactKeys {
		rel := ".mya/workflows/" + state.ID + "/artifacts/" + key + ".md"
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		content := []byte("# " + key + "\n")
		if err := os.WriteFile(full, content, 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
		sum := sha256.Sum256(content)
		artifacts = append(artifacts, Artifact{
			Key:         key,
			Path:        rel,
			Fingerprint: hex.EncodeToString(sum[:]),
		})
	}

	// Simulate a two-decisions workflow that previously passed through a legacy
	// GateBoltPlan approval after an earlier target amendment (so GateInception
	// no longer matches TargetFiles, while GateBoltPlan matches the current
	// TargetFiles and OriginalTargetFiles was not yet populated).
	state.Phase = PhaseConstruction
	state.Stage = StageImplement
	state.Status = StatusActive
	state.Artifacts = artifacts
	if err := os.MkdirAll(filepath.Join(repo, ".worktrees", "wf-b4"), 0o755); err != nil {
		t.Fatalf("mkdir sandbox: %v", err)
	}
	state.Bolts = []Bolt{{
		ID:                 "B4",
		Goal:               "Implement B4",
		AcceptanceCriteria: []string{"Works"},
		EdgeCases:          []string{"Handles edge"},
		TargetFiles:        []string{"src/ui/App.tsx", "src/ui/styles/theme.css"},
		TestEvidence:       []string{"npm test"},
		DefinitionOfDone:   []string{"Tests pass"},
		SandboxPath:        ".worktrees/wf-b4",
		BaseCommit:         "deadbeef",
	}}
	state.ExecutionWaves = [][]string{{"B4"}}

	boltPlanFP, err := gateFingerprint(state, GateBoltPlan)
	if err != nil {
		t.Fatalf("gateFingerprint(GateBoltPlan): %v", err)
	}
	state.Decisions = []HumanDecision{
		{
			Kind:        DecisionApprove,
			Gate:        GateInception,
			EventID:     "ev-inception-old",
			Fingerprint: "0000000000000000000000000000000000000000000000000000000000000000",
			At:          now.Add(-2 * time.Hour),
		},
		{
			Kind:        DecisionApprove,
			Gate:        GateBoltPlan,
			EventID:     "ev-bolt-plan-legacy",
			Fingerprint: boltPlanFP,
			At:          now.Add(-1 * time.Hour),
		},
	}

	if err := engine.store.Commit(state, "legacy_bolt_plan_state", now); err != nil {
		t.Fatalf("Commit legacy state: %v", err)
	}

	resultFPBefore, err := gateFingerprint(state, GateBoltResult)
	if err != nil {
		t.Fatalf("gateFingerprint(GateBoltResult) before: %v", err)
	}

	// Non-blocking amend-targets in two-decisions mode must succeed without
	// failing with ErrCorruptState ("missing two-decisions plan approval").
	directive, err := engine.AmendBoltTargets(state.ID, "B4", []string{"src/ui/screens/ShopScreen.tsx"}, "needed for shop notice", now.Add(time.Minute))
	if err != nil {
		t.Fatalf("AmendBoltTargets failed: %v", err)
	}
	if directive.Stage != StageImplement {
		t.Fatalf("directive.Stage = %q, want %q", directive.Stage, StageImplement)
	}

	loaded, err := engine.store.Load(state.ID)
	if err != nil {
		t.Fatalf("Status after amend: %v", err)
	}
	if loaded.Status != StatusActive || loaded.PendingApproval != nil {
		t.Fatalf("expected active non-blocking state, got status=%s pending=%+v", loaded.Status, loaded.PendingApproval)
	}
	if len(loaded.Bolts[0].OriginalTargetFiles) != 2 {
		t.Fatalf("OriginalTargetFiles = %v, want 2 original entries", loaded.Bolts[0].OriginalTargetFiles)
	}
	if len(loaded.Bolts[0].TargetAmendments) != 1 || loaded.Bolts[0].TargetAmendments[0].Reason != "needed for shop notice" {
		t.Fatalf("TargetAmendments = %+v, want 1 amendment", loaded.Bolts[0].TargetAmendments)
	}

	// GateBoltResult (and thus GateOperation) must still change fingerprint when
	// targets are amended so final approval cryptographically covers amendments.
	resultFPAfter, err := gateFingerprint(loaded, GateBoltResult)
	if err != nil {
		t.Fatalf("gateFingerprint(GateBoltResult) after: %v", err)
	}
	if resultFPAfter == resultFPBefore {
		t.Fatalf("expected GateBoltResult fingerprint to change after target amendment")
	}
}
