package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHasApprovedPlanAcrossPhases(t *testing.T) {
	approvedInception := HumanDecision{
		Kind: DecisionApprove,
		Gate: GateInception,
		At:   time.Now().UTC(),
	}
	approvedBoltPlan := HumanDecision{
		Kind: DecisionApprove,
		Gate: GateBoltPlan,
		At:   time.Now().UTC(),
	}

	cases := []struct {
		name  string
		state WorkflowState
		want  bool
	}{
		{
			name:  "initialization returns false",
			state: WorkflowState{Phase: PhaseInitialization, Stage: StageInitialize},
			want:  false,
		},
		{
			name:  "ideation returns false",
			state: WorkflowState{Phase: PhaseIdeation, Stage: StageIdeate},
			want:  false,
		},
		{
			name:  "inception specify returns false even with historical approval",
			state: WorkflowState{Phase: PhaseInception, Stage: StageSpecify, Decisions: []HumanDecision{approvedInception}},
			want:  false,
		},
		{
			name:  "construction without approval returns false",
			state: WorkflowState{Phase: PhaseConstruction, Stage: StageImplement},
			want:  false,
		},
		{
			name:  "construction with GateInception approval returns true",
			state: WorkflowState{Phase: PhaseConstruction, Stage: StageImplement, Decisions: []HumanDecision{approvedInception}},
			want:  true,
		},
		{
			name:  "construction with GateBoltPlan approval returns true",
			state: WorkflowState{Phase: PhaseConstruction, Stage: StageImplement, Decisions: []HumanDecision{approvedBoltPlan}},
			want:  true,
		},
		{
			name:  "operation with GateInception approval returns true",
			state: WorkflowState{Phase: PhaseOperation, Stage: StageOperationSummary, Decisions: []HumanDecision{approvedInception}},
			want:  true,
		},
		{
			name: "revised back to specify returns false",
			state: WorkflowState{
				Phase: PhaseInception,
				Stage: StageSpecify,
				Decisions: []HumanDecision{
					approvedInception,
					{Kind: DecisionRevise, Gate: GateInception, At: time.Now().UTC()},
				},
			},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.state.HasApprovedPlan(); got != tc.want {
				t.Fatalf("HasApprovedPlan() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDetectSessionIDPrecedence(t *testing.T) {
	t.Setenv("MYA_SESSION_ID", "")
	t.Setenv("CODEX_THREAD_ID", "")
	t.Setenv("ANTIGRAVITY_SESSION_ID", "")
	t.Setenv("AGY_SESSION_ID", "")

	if got := detectSessionID(); got != "" {
		t.Fatalf("empty env: got %q, want empty", got)
	}

	t.Setenv("AGY_SESSION_ID", "  agy-1  ")
	if got := detectSessionID(); got != "agy-1" {
		t.Fatalf("AGY_SESSION_ID: got %q, want agy-1", got)
	}

	t.Setenv("ANTIGRAVITY_SESSION_ID", "antigravity-2")
	if got := detectSessionID(); got != "antigravity-2" {
		t.Fatalf("ANTIGRAVITY_SESSION_ID: got %q, want antigravity-2", got)
	}

	t.Setenv("CODEX_THREAD_ID", "codex-3")
	if got := detectSessionID(); got != "codex-3" {
		t.Fatalf("CODEX_THREAD_ID: got %q, want codex-3", got)
	}

	t.Setenv("MYA_SESSION_ID", "mya-4")
	if got := detectSessionID(); got != "mya-4" {
		t.Fatalf("MYA_SESSION_ID: got %q, want mya-4", got)
	}
}

func TestValidRuntime(t *testing.T) {
	for _, valid := range []string{"agy", "codex", " AGY ", "Codex"} {
		if !validRuntime(valid) {
			t.Fatalf("validRuntime(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{"", " ", "claude", "vscode"} {
		if validRuntime(invalid) {
			t.Fatalf("validRuntime(%q) = true, want false", invalid)
		}
	}
}

func TestEngineHandoffLifecycleAndErrors(t *testing.T) {
	repo := t.TempDir()
	engine, err := Open(repo)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	now := time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC)

	state, _, err := engine.Start(StartRequest{
		Intent:            "Test handoff",
		Scope:             ScopeQuick,
		TwoDecisions:      true,
		Runtime:           "agy",
		DelegationProfile: DelegationStandard,
		OwnerSession:      "sess-a",
	}, now)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Foreign session cannot hand off.
	if _, _, err := engine.HandoffAs(state.ID, HandoffRequest{ReleaseOwner: true}, "sess-b", now.Add(time.Second)); !errors.Is(err, ErrOwnerMismatch) {
		t.Fatalf("foreign session handoff: got %v, want ErrOwnerMismatch", err)
	}

	// Validation errors.
	if _, _, err := engine.HandoffAs(state.ID, HandoffRequest{}, "sess-a", now); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty handoff: got %v, want ErrInvalidRequest", err)
	}
	if _, _, err := engine.HandoffAs(state.ID, HandoffRequest{ReleaseOwner: true, OwnerSession: "sess-b"}, "sess-a", now); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("conflicting release+owner: got %v, want ErrInvalidRequest", err)
	}
	if _, _, err := engine.HandoffAs(state.ID, HandoffRequest{Runtime: "unknown"}, "sess-a", now); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("invalid runtime: got %v, want ErrInvalidRequest", err)
	}
	if _, _, err := engine.HandoffAs(state.ID, HandoffRequest{DelegationProfile: "extreme"}, "sess-a", now); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("invalid delegation: got %v, want ErrInvalidRequest", err)
	}

	// Release ownership and switch runtime + delegation.
	updated, directive, err := engine.HandoffAs(state.ID, HandoffRequest{
		ReleaseOwner:      true,
		Runtime:           "CODEX",
		DelegationProfile: DelegationLean,
		Comment:           "moving to codex",
	}, "sess-a", now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("HandoffAs release: %v", err)
	}
	if updated.OwnerSession != "" || updated.Runtime != "codex" || updated.DelegationProfile != DelegationLean {
		t.Fatalf("unexpected state after release handoff: %+v", updated)
	}
	if directive.Stage != StageInitialize {
		t.Fatalf("unexpected directive stage: %+v", directive)
	}

	// Unowned workflow can be claimed by sess-b.
	claimed, _, err := engine.HandoffAs(state.ID, HandoffRequest{OwnerSession: "sess-b"}, "sess-b", now.Add(3*time.Second))
	if err != nil {
		t.Fatalf("HandoffAs claim: %v", err)
	}
	if claimed.OwnerSession != "sess-b" {
		t.Fatalf("OwnerSession = %q, want sess-b", claimed.OwnerSession)
	}

	// Verify event type was recorded.
	events, err := engine.store.Events(state.ID)
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if events[len(events)-1].Type != "workflow_handed_off" {
		t.Fatalf("last event type = %q, want workflow_handed_off", events[len(events)-1].Type)
	}

	// Terminal workflow rejects handoff.
	if _, err := engine.CancelAs(state.ID, "done", "sess-b", now.Add(4*time.Second)); err != nil {
		t.Fatalf("CancelAs: %v", err)
	}
	if _, _, err := engine.HandoffAs(state.ID, HandoffRequest{ReleaseOwner: true}, "sess-b", now.Add(5*time.Second)); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("terminal handoff: got %v, want ErrInvalidTransition", err)
	}
}

func TestCLIWorkflowHandoffAndAudit(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".mya.json"), []byte(`{"audit_log":true}`), 0o600); err != nil {
		t.Fatalf("write .mya.json: %v", err)
	}
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	cfgDir := filepath.Join(xdg, "mya")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(`{"runtime_defaults":{"codex":{"delegation_profile":"lean"}}}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	t.Setenv("MYA_SESSION_ID", "sess-1")
	t.Setenv("CODEX_THREAD_ID", "")
	t.Setenv("ANTIGRAVITY_SESSION_ID", "")
	t.Setenv("AGY_SESSION_ID", "")

	var out, errBuf bytes.Buffer
	if rc := RunCLI(context.Background(), []string{"start", "--repo", repo, "--intent", "CLI handoff", "--scope", "quick", "--runtime", "agy", "--json"}, nil, &out, &errBuf); rc != 0 {
		t.Fatalf("start rc=%d stderr=%s", rc, errBuf.String())
	}
	var started cliOutput
	if err := json.Unmarshal(out.Bytes(), &started); err != nil {
		t.Fatalf("unmarshal start: %v", err)
	}
	id := started.State.ID

	// Release + switch to codex (should pick up codex lean default).
	out.Reset()
	errBuf.Reset()
	if rc := RunCLI(context.Background(), []string{"handoff", "--repo", repo, "--release", "--runtime", "codex", "--comment", "handoff to codex", "--json", id}, nil, &out, &errBuf); rc != 0 {
		t.Fatalf("handoff release rc=%d stderr=%s", rc, errBuf.String())
	}
	var released cliOutput
	if err := json.Unmarshal(out.Bytes(), &released); err != nil {
		t.Fatalf("unmarshal release: %v", err)
	}
	if released.State.OwnerSession != "" || released.State.Runtime != "codex" || released.State.DelegationProfile != DelegationLean {
		t.Fatalf("unexpected released state: %+v", released.State)
	}

	// Claim from a new session via CODEX_THREAD_ID.
	t.Setenv("MYA_SESSION_ID", "")
	t.Setenv("CODEX_THREAD_ID", "codex-thread-9")
	out.Reset()
	errBuf.Reset()
	if rc := RunCLI(context.Background(), []string{"handoff", "--repo", repo, "--claim", "--json", id}, nil, &out, &errBuf); rc != 0 {
		t.Fatalf("handoff claim rc=%d stderr=%s", rc, errBuf.String())
	}
	var claimed cliOutput
	if err := json.Unmarshal(out.Bytes(), &claimed); err != nil {
		t.Fatalf("unmarshal claim: %v", err)
	}
	if claimed.State.OwnerSession != "codex-thread-9" {
		t.Fatalf("claimed OwnerSession = %q, want codex-thread-9", claimed.State.OwnerSession)
	}

	// --claim with no session ID fails.
	t.Setenv("CODEX_THREAD_ID", "")
	out.Reset()
	errBuf.Reset()
	if rc := RunCLI(context.Background(), []string{"handoff", "--repo", repo, "--claim", id}, nil, &out, &errBuf); rc == 0 {
		t.Fatalf("expected --claim without session to fail")
	}

	// --claim combined with --release fails.
	t.Setenv("CODEX_THREAD_ID", "codex-thread-9")
	out.Reset()
	errBuf.Reset()
	if rc := RunCLI(context.Background(), []string{"handoff", "--repo", repo, "--claim", "--release", id}, nil, &out, &errBuf); rc == 0 {
		t.Fatalf("expected --claim --release to fail")
	}

	// Verify audit entry exists for workflow-handoff.
	auditData, err := os.ReadFile(filepath.Join(repo, ".mya", "audit.jsonl"))
	if err != nil {
		t.Fatalf("read audit.jsonl: %v", err)
	}
	if !strings.Contains(string(auditData), `"rule":"workflow-handoff"`) {
		t.Fatalf("audit.jsonl missing workflow-handoff rule:\n%s", string(auditData))
	}
}

func TestStoreListActiveReadOnlyFallback(t *testing.T) {
	repo := t.TempDir()
	engine, err := Open(repo)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	state, _, err := engine.Start(StartRequest{
		Intent: "Read-only fallback test",
		Scope:  ScopeQuick,
	}, time.Now().UTC())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Remove state.json so loadSnapshotFast fails and ListActive falls back to WAL.
	statePath := filepath.Join(engine.store.root, state.ID, stateFileName)
	if err := os.Remove(statePath); err != nil {
		t.Fatalf("remove state.json: %v", err)
	}

	active, err := engine.store.ListActive()
	if err != nil {
		t.Fatalf("ListActive with missing state.json: %v", err)
	}
	if len(active) != 1 || active[0].ID != state.ID {
		t.Fatalf("ListActive returned %+v, want [%s]", active, state.ID)
	}
	// Verify state.json was NOT recreated by ListActive.
	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ListActive must not mutate state.json; stat err = %v", err)
	}

	// Corrupt events.jsonl and verify ListActive still fails closed.
	eventsPath := filepath.Join(engine.store.root, state.ID, eventsFileName)
	if err := os.WriteFile(eventsPath, []byte("{corrupt\n"), 0o600); err != nil {
		t.Fatalf("corrupt events.jsonl: %v", err)
	}
	if _, err := engine.store.ListActive(); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("ListActive on corrupt state: got %v, want ErrCorruptState", err)
	}
}
