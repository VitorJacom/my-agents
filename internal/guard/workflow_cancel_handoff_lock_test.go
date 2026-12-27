package guard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func setupApprovedWorkflowFixture(t *testing.T, ownerSession string, approvalMode string) (string, *workflow.Engine, workflow.WorkflowState) {
	t.Helper()
	root := initWaveGitFixture(t)
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module github.com/VitorJacom/my-agents\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "cmd", "mya"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cmd", "mya", "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if approvalMode != "" {
		cfg := map[string]any{"approval_mode": approvalMode}
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ".mya.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	engine, err := workflow.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	state, _, err := engine.Start(workflow.StartRequest{
		Intent:       "test cancel handoff lock",
		Scope:        workflow.ScopeFeature,
		OwnerSession: ownerSession,
		TwoDecisions: true,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage:   workflow.StageInitialize,
		Outcome: workflow.ResultComplete,
	}, now); err != nil {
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
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage:     workflow.StageSpecify,
		Outcome:   workflow.ResultComplete,
		Artifacts: artifacts,
		Bolts: []workflow.Bolt{
			{
				ID:                 "B1",
				Goal:               "implement feature",
				AcceptanceCriteria: []string{"works"},
				EdgeCases:          []string{"empty"},
				TargetFiles:        []string{"main.go"},
				TestEvidence:       []string{"go test ./..."},
				DefinitionOfDone:   []string{"done"},
			},
		},
	}, now); err != nil {
		t.Fatal(err)
	}
	pending, err := engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pending.PendingApproval == nil {
		t.Fatalf("expected pending approval after specify, got stage=%s", pending.Stage)
	}
	if _, err := engine.Approve(state.ID, workflow.HumanDecision{
		Gate:        pending.PendingApproval.Gate,
		Kind:        workflow.DecisionApprove,
		EventID:     pending.PendingApproval.EventID,
		Fingerprint: pending.PendingApproval.Fingerprint,
	}, now); err != nil {
		t.Fatal(err)
	}
	updated, err := engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	return root, engine, updated
}

func TestPostApprovalCancelDeniedInTerminalAndChatModes(t *testing.T) {
	for _, mode := range []string{"terminal", "chat"} {
		t.Run("approval_mode_"+mode, func(t *testing.T) {
			root, engine, state := setupApprovedWorkflowFixture(t, "sess-owner", mode)
			active, err := engine.ListActive()
			if err != nil {
				t.Fatal(err)
			}
			cases := []string{
				"mya workflow cancel " + state.ID,
				"mya workflow cancel --id " + state.ID,
				"mya workflow cancel --repo " + root + " " + state.ID,
				"printf 'yes\\n' | mya workflow cancel " + state.ID,
				"go run ./cmd/mya workflow cancel " + state.ID,
			}
			for _, cmd := range cases {
				res := authorizeWorkflowCommandWithSession(engine, cmd, root, root, active, "sess-owner")
				if res.Allowed {
					t.Errorf("mode=%s cmd=%q: expected denied, got allowed", mode, cmd)
					continue
				}
				if res.Rule != "workflow-cancel" {
					t.Errorf("mode=%s cmd=%q: rule=%q, want workflow-cancel", mode, cmd, res.Rule)
				}
				if !strings.Contains(res.Hint, "mya workflow handoff") || !strings.Contains(res.Hint, "do not ask the user") {
					t.Errorf("mode=%s cmd=%q: hint must be recovery-first and anti-babysitting, got %q", mode, cmd, res.Hint)
				}
			}
		})
	}
}

func TestPreApprovalDraftCancelOwnerVsForeign(t *testing.T) {
	root := initWaveGitFixture(t)
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module github.com/VitorJacom/my-agents\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "cmd", "mya"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cmd", "mya", "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	engine, err := workflow.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	state, _, err := engine.Start(workflow.StartRequest{
		Intent:       "draft workflow",
		Scope:        workflow.ScopeFeature,
		OwnerSession: "sess-owner",
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	active, err := engine.ListActive()
	if err != nil {
		t.Fatal(err)
	}

	// Owner can cancel a pre-approval draft.
	res := authorizeWorkflowCommandWithSession(engine, "mya workflow cancel "+state.ID, root, root, active, "sess-owner")
	if !res.Allowed {
		t.Fatalf("expected owner to cancel pre-approval draft, got denied: rule=%q reason=%q", res.Rule, res.Reason)
	}

	// Foreign session is denied with workflow-owner.
	res = authorizeWorkflowCommandWithSession(engine, "mya workflow cancel "+state.ID, root, root, active, "sess-foreign")
	if res.Allowed || res.Rule != "workflow-owner" {
		t.Fatalf("expected foreign session cancel to be denied with workflow-owner, got allowed=%v rule=%q reason=%q", res.Allowed, res.Rule, res.Reason)
	}
	if !strings.Contains(res.Hint, "mya workflow handoff") {
		t.Errorf("expected handoff hint on owner mismatch, got %q", res.Hint)
	}
}

func TestRunRuntimeGuardForwardsSessionIDAndEnforcesOwnership(t *testing.T) {
	root := initWaveGitFixture(t)
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module github.com/VitorJacom/my-agents\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "cmd", "mya"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cmd", "mya", "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	engine, err := workflow.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	state, _, err := engine.Start(workflow.StartRequest{
		Intent:       "session ownership test",
		Scope:        workflow.ScopeFeature,
		OwnerSession: "sess-owner",
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	commands := []string{
		"mya workflow cancel " + state.ID,
		"mya workflow amend-targets " + state.ID + " --bolt B1 --add a.go",
		"mya workflow handoff " + state.ID + " --release",
		"mya workflow handoff -comment take --release " + state.ID,
		`printf '{"stage":"initialize","outcome":"complete"}' | mya workflow report -repo ` + root + " " + state.ID,
	}

	for _, rt := range []struct {
		name    string
		payload func(cmd, sess string) string
	}{
		{
			name: "agy",
			payload: func(cmd, sess string) string {
				b, _ := json.Marshal(map[string]any{
					"conversation_id": sess,
					"cwd":             root,
					"toolCall": map[string]any{
						"name": "run_command",
						"args": map[string]any{"CommandLine": cmd},
					},
				})
				return string(b)
			},
		},
		{
			name: "codex",
			payload: func(cmd, sess string) string {
				b, _ := json.Marshal(map[string]any{
					"tool_name":  "Bash",
					"session_id": sess,
					"cwd":        root,
					"tool_input": map[string]any{"command": cmd},
				})
				return string(b)
			},
		},
	} {
		for _, cmd := range commands {
			var out, errBuf bytes.Buffer
			_ = runRuntimeGuard(
				context.Background(),
				rt.name,
				"",
				false,
				true,
				root,
				"",
				DefaultProtectedPrefix,
				DefaultTimeout,
				strings.NewReader(rt.payload(cmd, "sess-foreign")),
				&out,
				&errBuf,
			)
			if !strings.Contains(errBuf.String(), "workflow-owner") {
				t.Errorf("runtime=%s cmd=%q: expected workflow-owner in stderr, got %q (stdout=%s)", rt.name, cmd, errBuf.String(), out.String())
			}
			if !strings.Contains(out.String(), "deny") && !strings.Contains(out.String(), "block") {
				t.Errorf("runtime=%s cmd=%q: expected deny/block decision in stdout, got %q", rt.name, cmd, out.String())
			}
		}
	}
}

func TestMYALockAllowlistAndUnwrapping(t *testing.T) {
	root, engine, state := setupApprovedWorkflowFixture(t, "sess-owner", "terminal")
	active, err := engine.ListActive()
	if err != nil {
		t.Fatal(err)
	}

	// Allowed lock commands inside workflow.
	for _, cmd := range []string{
		"mya lock list",
		"mya lock list --json",
		"mya lock wait build",
		"mya lock clean",
		"mya lock run build -- mya workflow status " + state.ID,
		"mya lock --help",
		"mya lock run --help",
	} {
		res := authorizeWorkflowCommandWithSession(engine, cmd, root, root, active, "sess-owner")
		if !res.Allowed {
			t.Errorf("expected %q to be allowed, got denied: rule=%q reason=%q", cmd, res.Rule, res.Reason)
		}
	}

	// Blocked lock commands inside workflow.
	for _, cmd := range []string{
		"mya lock run outer -- mya lock run inner -- echo hi",
		"mya lock run bad -- rm -rf /",
		"mya lock run bad -- mya audit clear",
		"mya lock run bad -- mya workflow cancel " + state.ID,
		"mya lock run --repo /tmp bad -- mya workflow status " + state.ID,
		"mya lock list --repo /tmp",
	} {
		res := authorizeWorkflowCommandWithSession(engine, cmd, root, root, active, "sess-owner")
		if res.Allowed {
			t.Errorf("expected %q to be denied inside workflow, got allowed", cmd)
		}
	}

	// Blocked lock commands outside workflow (via CheckCommandInDir).
	for _, cmd := range []string{
		"mya lock run outer -- mya lock run inner -- echo hi",
		"mya lock run bad -- rm -rf /",
		"mya lock run bad -- mya audit clear",
		"mya lock run bad -- git push --force origin main",
		"true && mya lock run bad -- mya audit clear",
		"true && mya lock run outer -- mya lock run inner -- echo hi",
		"mya lock run bad -- mya audit clear || true",
		"mya lock run bad -- mya audit clear > /dev/null",
	} {
		res := CheckCommandInDir(cmd, root)
		if res.Allowed {
			t.Errorf("expected %q to be denied outside workflow, got allowed", cmd)
		}
	}
}
