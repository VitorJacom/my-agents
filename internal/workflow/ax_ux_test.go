package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestDirectiveHATEOASAffordancesAcrossStages(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	now := time.Now().UTC()

	state, dir, err := engine.Start(StartRequest{Intent: "test HATEOAS affordances", Scope: ScopeQuick}, now)
	if err != nil {
		t.Fatal(err)
	}
	if dir.ReportSchema == "" || strings.Contains(dir.ReportSchema, "\n") {
		t.Fatalf("initialize directive should have 1-line report_schema, got %q", dir.ReportSchema)
	}

	// initialize -> specify
	dir, err = engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, now)
	if err != nil {
		t.Fatal(err)
	}
	if dir.Stage != StageSpecify {
		t.Fatalf("expected specify stage, got %s", dir.Stage)
	}
	wantArtifactDir := ".mya/workflows/" + state.ID + "/artifacts/"
	if !strings.Contains(dir.CommandHint, wantArtifactDir) {
		t.Fatalf("specify command_hint %q missing %q", dir.CommandHint, wantArtifactDir)
	}
	for _, key := range []string{"requirements", "edge_cases", "architecture", "test_plan", "bolt_plan"} {
		if !strings.Contains(dir.CommandHint, key) {
			t.Fatalf("specify command_hint %q missing artifact key %q", dir.CommandHint, key)
		}
	}
	if dir.ReportSchema == "" || strings.Contains(dir.ReportSchema, "\n") {
		t.Fatalf("specify directive should have 1-line report_schema, got %q", dir.ReportSchema)
	}

	// specify -> ask-human (GateInception): must omit report_schema
	dir, err = engine.Report(state.ID, StageResult{
		Stage:     StageSpecify,
		Outcome:   ResultComplete,
		Artifacts: requiredTestArtifacts(t, engine, state.ID),
		Bolts:     []Bolt{validTestBolt()},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if dir.Kind != DirectiveAskHuman {
		t.Fatalf("expected ask-human directive, got %s", dir.Kind)
	}
	if dir.ReportSchema != "" {
		t.Fatalf("ask-human directive must omit report_schema, got %q", dir.ReportSchema)
	}
	rawAskHuman, err := json.Marshal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawAskHuman), "report_schema") {
		t.Fatalf("ask-human JSON must omit report_schema: %s", string(rawAskHuman))
	}

	approveTestGate(t, engine, state.ID)
	approveTestGate(t, engine, state.ID)

	// prepare_sandbox
	dir, err = engine.Next(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if dir.Stage != StagePrepareSandbox {
		t.Fatalf("expected prepare_sandbox, got %s", dir.Stage)
	}
	if !strings.Contains(dir.CommandHint, "mya sandbox create --json") || !strings.Contains(dir.CommandHint, "bolt-1") {
		t.Fatalf("prepare_sandbox command_hint = %q", dir.CommandHint)
	}
	if dir.ReportSchema == "" || strings.Contains(dir.ReportSchema, "\n") {
		t.Fatalf("prepare_sandbox directive should have 1-line report_schema, got %q", dir.ReportSchema)
	}

	// Check text mode rendering of CommandHint on prepare_sandbox
	var stdout, stderr bytes.Buffer
	if rc := RunCLI(context.Background(), []string{"next", "--repo", root, state.ID}, nil, &stdout, &stderr); rc != 0 {
		t.Fatalf("next text failed: rc=%d stderr=%s", rc, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Hint: mya sandbox create --json") {
		t.Fatalf("text mode next missing Hint line: %s", stdout.String())
	}

	sandboxPath := filepath.Join(root, ".worktrees", "bolt-ax")
	if err := os.MkdirAll(filepath.Dir(sandboxPath), 0o755); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, root, "worktree", "add", "-b", "workflow-ax-bolt", sandboxPath, "HEAD")

	// prepare_sandbox -> implement
	dir, err = engine.Report(state.ID, StageResult{
		Stage:       StagePrepareSandbox,
		Outcome:     ResultComplete,
		SandboxPath: ".worktrees/bolt-ax",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if dir.Stage != StageImplement || dir.SandboxPath != ".worktrees/bolt-ax" {
		t.Fatalf("implement directive = %+v", dir)
	}
	if !strings.Contains(dir.ReportSchema, "context_id") || strings.Contains(dir.ReportSchema, "\n") {
		t.Fatalf("implement report_schema = %q", dir.ReportSchema)
	}

	// Check text mode rendering of SandboxPath on implement
	stdout.Reset()
	stderr.Reset()
	if rc := RunCLI(context.Background(), []string{"next", "--repo", root, state.ID}, nil, &stdout, &stderr); rc != 0 {
		t.Fatalf("next implement text failed: rc=%d stderr=%s", rc, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Sandbox: .worktrees/bolt-ax") {
		t.Fatalf("text mode implement missing Sandbox line: %s", stdout.String())
	}

	// implement -> verify
	dir, err = engine.Report(state.ID, StageResult{
		Stage:     StageImplement,
		Outcome:   ResultComplete,
		ContextID: "impl-ax-1",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if dir.Stage != StageVerify || dir.SandboxPath != ".worktrees/bolt-ax" {
		t.Fatalf("verify directive = %+v", dir)
	}
	if !strings.Contains(dir.ReportSchema, "context_id") || strings.Contains(dir.ReportSchema, "\n") {
		t.Fatalf("verify report_schema = %q", dir.ReportSchema)
	}

	// verify -> review
	dir, err = engine.Report(state.ID, StageResult{
		Stage:     StageVerify,
		Outcome:   ResultComplete,
		ContextID: "qa-ax-1",
		Evidence:  []Evidence{{Gate: "unit-tests", Verdict: "PASS", Checks: []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}}},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if dir.Stage != StageReview || dir.SandboxPath != ".worktrees/bolt-ax" {
		t.Fatalf("review directive = %+v", dir)
	}
	for _, want := range []string{
		"mya contract-integration-gate",
		"--workflow-id " + state.ID,
		"--workflow-repo ",
		"--repo ",
		".worktrees/bolt-ax",
	} {
		if !strings.Contains(dir.CommandHint, want) {
			t.Fatalf("review command_hint %q missing %q", dir.CommandHint, want)
		}
	}
	if !strings.Contains(dir.ReportSchema, "context_id") || strings.Contains(dir.ReportSchema, "\n") {
		t.Fatalf("review report_schema = %q", dir.ReportSchema)
	}

	// Check text mode rendering of both SandboxPath and CommandHint on review
	stdout.Reset()
	stderr.Reset()
	if rc := RunCLI(context.Background(), []string{"next", "--repo", root, state.ID}, nil, &stdout, &stderr); rc != 0 {
		t.Fatalf("next review text failed: rc=%d stderr=%s", rc, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Sandbox: .worktrees/bolt-ax") || !strings.Contains(stdout.String(), "Hint: mya contract-integration-gate") {
		t.Fatalf("text mode review missing Sandbox/Hint: %s", stdout.String())
	}

	// review -> approve -> operation_summary
	if _, err := engine.Report(state.ID, StageResult{Stage: StageReview, Outcome: ResultComplete, ContextID: "rev-ax-1"}, now); err != nil {
		t.Fatal(err)
	}
	approveTestGate(t, engine, state.ID)

	dir, err = engine.Next(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if dir.Stage != StageOperationSummary {
		t.Fatalf("expected operation_summary, got %s", dir.Stage)
	}
	if dir.ReportSchema == "" || strings.Contains(dir.ReportSchema, "\n") || !strings.Contains(dir.ReportSchema, "operation_summary") {
		t.Fatalf("operation_summary report_schema = %q", dir.ReportSchema)
	}

	// operation_summary -> approve -> finish (must omit report_schema)
	opArt := writeTestArtifact(t, engine, state.ID, "operation_summary", "operation_summary.md", "# Summary\nDone.\n")
	if _, err := engine.Report(state.ID, StageResult{Stage: StageOperationSummary, Outcome: ResultComplete, Artifacts: []Artifact{opArt}}, now); err != nil {
		t.Fatal(err)
	}
	approveTestGate(t, engine, state.ID)

	dir, err = engine.Next(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if dir.Kind != DirectiveFinish || dir.ReportSchema != "" {
		t.Fatalf("finish directive must omit report_schema: %+v", dir)
	}

	// wait (StatusBlocked) must omit report_schema
	waitDir, err := engine.directiveFor(WorkflowState{
		ID:     state.ID,
		Phase:  PhaseConstruction,
		Stage:  StageImplement,
		Status: StatusBlocked,
	})
	if err != nil {
		t.Fatal(err)
	}
	if waitDir.Kind != DirectiveWait || waitDir.ReportSchema != "" {
		t.Fatalf("wait directive must omit report_schema: %+v", waitDir)
	}
}

func TestDirectiveSandboxPathAccurateInMultiBoltWave(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	now := time.Now().UTC()

	state, _, err := engine.Start(StartRequest{
		Intent:       "multi-bolt wave sandbox path",
		Scope:        ScopeFeature,
		TwoDecisions: true,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, now); err != nil {
		t.Fatal(err)
	}

	b1 := validTestBolt()
	b1.ID = "B1"
	b1.TargetFiles = []string{"a.txt"}
	b2 := validTestBolt()
	b2.ID = "B2"
	b2.TargetFiles = []string{"b.txt"}

	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageSpecify,
		Outcome:   ResultComplete,
		Artifacts: requiredTestArtifacts(t, engine, state.ID),
		Bolts:     []Bolt{b1, b2},
	}, now); err != nil {
		t.Fatal(err)
	}
	approveTestGate(t, engine, state.ID)

	wt1 := filepath.Join(root, ".worktrees", "wave-b1")
	wt2 := filepath.Join(root, ".worktrees", "wave-b2")
	if err := os.MkdirAll(filepath.Dir(wt1), 0o755); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, root, "worktree", "add", "-b", "wave-b1", wt1, "HEAD")
	runGitTest(t, root, "worktree", "add", "-b", "wave-b2", wt2, "HEAD")

	dir, err := engine.Report(state.ID, StageResult{
		Stage:   StagePrepareSandbox,
		Outcome: ResultComplete,
		SandboxPaths: map[string]string{
			"B1": ".worktrees/wave-b1",
			"B2": ".worktrees/wave-b2",
		},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if dir.Stage != StageImplement || dir.SandboxPath != ".worktrees/wave-b1" {
		t.Fatalf("initial implement directive = %+v", dir)
	}

	// Report B1 implement -> remaining pending task is B2, so SandboxPath must point to wave-b2.
	dir, err = engine.Report(state.ID, StageResult{
		Stage:     StageImplement,
		BoltID:    "B1",
		Outcome:   ResultComplete,
		ContextID: "impl-b1",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if dir.Stage != StageImplement || dir.SandboxPath != ".worktrees/wave-b2" {
		t.Fatalf("after B1 implement, expected SandboxPath .worktrees/wave-b2, got %+v", dir)
	}

	// Report B2 implement -> transitions to StageVerify with both B1 and B2 pending.
	dir, err = engine.Report(state.ID, StageResult{
		Stage:     StageImplement,
		BoltID:    "B2",
		Outcome:   ResultComplete,
		ContextID: "impl-b2",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if dir.Stage != StageVerify || dir.SandboxPath != ".worktrees/wave-b1" {
		t.Fatalf("initial verify directive = %+v", dir)
	}

	// Report B1 verify -> remaining pending task is B2, so SandboxPath must point to wave-b2.
	dir, err = engine.Report(state.ID, StageResult{
		Stage:     StageVerify,
		BoltID:    "B1",
		Outcome:   ResultComplete,
		ContextID: "qa-b1",
		Evidence:  []Evidence{{Gate: "unit-tests", Verdict: "PASS", Checks: []EvidenceCheck{{Command: "true", ExitCode: 0}}}},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if dir.Stage != StageVerify || dir.SandboxPath != ".worktrees/wave-b2" {
		t.Fatalf("after B1 verify, expected SandboxPath .worktrees/wave-b2, got %+v", dir)
	}
}

func decodeCLIErrorJSON(t *testing.T, stderr string) CLIError {
	t.Helper()
	var env struct {
		Error CLIError `json:"error"`
	}
	if err := json.Unmarshal([]byte(stderr), &env); err != nil {
		t.Fatalf("expected structured CLIError JSON on stderr, got err=%v raw=%q", err, stderr)
	}
	return env.Error
}

func TestCLIErrorStructuredJSONAndPlainText(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	now := time.Now().UTC()

	state, _, err := engine.Start(StartRequest{
		Intent:       "test structured AX errors",
		Scope:        ScopeQuick,
		OwnerSession: "owner-session-1",
	}, now)
	if err != nil {
		t.Fatal(err)
	}

	// 1. ErrOwnerMismatch (with --json and without --json)
	t.Setenv("MYA_SESSION_ID", "other-session-2")
	var stdout, stderr bytes.Buffer
	rc := RunCLI(context.Background(), []string{"report", "--repo", root, "--json", state.ID}, strings.NewReader(`{"stage":"initialize","outcome":"complete"}`), &stdout, &stderr)
	if rc == 0 || stdout.Len() != 0 {
		t.Fatalf("owner mismatch json: rc=%d stdout=%q stderr=%q", rc, stdout.String(), stderr.String())
	}
	cliErr := decodeCLIErrorJSON(t, stderr.String())
	if cliErr.Code != "owner_mismatch" || cliErr.Action != "report" || cliErr.Recovery == "" {
		t.Fatalf("unexpected owner_mismatch CLIError: %+v", cliErr)
	}

	stdout.Reset()
	stderr.Reset()
	rc = RunCLI(context.Background(), []string{"report", "--repo", root, state.ID}, strings.NewReader(`{"stage":"initialize","outcome":"complete"}`), &stdout, &stderr)
	if rc == 0 || stdout.Len() != 0 || !strings.HasPrefix(stderr.String(), "FAIL [workflow/report]:") {
		t.Fatalf("owner mismatch plain text: rc=%d stdout=%q stderr=%q", rc, stdout.String(), stderr.String())
	}

	// Switch to owning session for remaining checks.
	t.Setenv("MYA_SESSION_ID", "owner-session-1")

	// 2. io.EOF (empty stdin and nil stdin)
	for _, tc := range []struct {
		name  string
		stdin *strings.Reader
	}{
		{name: "empty", stdin: strings.NewReader("")},
		{name: "nil", stdin: nil},
	} {
		stdout.Reset()
		stderr.Reset()
		var reader = tc.stdin
		var rc int
		if reader == nil {
			rc = RunCLI(context.Background(), []string{"report", "--repo", root, "--json", state.ID}, nil, &stdout, &stderr)
		} else {
			rc = RunCLI(context.Background(), []string{"report", "--repo", root, "--json", state.ID}, reader, &stdout, &stderr)
		}
		if rc == 0 || stdout.Len() != 0 {
			t.Fatalf("eof (%s): rc=%d stdout=%q stderr=%q", tc.name, rc, stdout.String(), stderr.String())
		}
		cliErr = decodeCLIErrorJSON(t, stderr.String())
		if cliErr.Code != "empty_input" || cliErr.Recovery == "" {
			t.Fatalf("eof (%s) CLIError = %+v", tc.name, cliErr)
		}
	}

	// 3. Unknown JSON field
	stdout.Reset()
	stderr.Reset()
	rc = RunCLI(context.Background(), []string{"report", "--repo", root, "--json", state.ID}, strings.NewReader(`{"stage":"initialize","status":"complete"}`), &stdout, &stderr)
	if rc == 0 || stdout.Len() != 0 {
		t.Fatalf("unknown field: rc=%d stdout=%q stderr=%q", rc, stdout.String(), stderr.String())
	}
	cliErr = decodeCLIErrorJSON(t, stderr.String())
	if cliErr.Code != "unknown_json_field" || !strings.Contains(cliErr.Recovery, "outcome") {
		t.Fatalf("unknown_json_field CLIError = %+v", cliErr)
	}

	// 4. ErrInvalidTransition (wrong stage)
	stdout.Reset()
	stderr.Reset()
	rc = RunCLI(context.Background(), []string{"report", "--repo", root, "--json", state.ID}, strings.NewReader(`{"stage":"specify","outcome":"complete"}`), &stdout, &stderr)
	if rc == 0 || stdout.Len() != 0 {
		t.Fatalf("invalid transition: rc=%d stdout=%q stderr=%q", rc, stdout.String(), stderr.String())
	}
	cliErr = decodeCLIErrorJSON(t, stderr.String())
	if cliErr.Code != "invalid_transition" || !strings.Contains(cliErr.Recovery, "mya workflow next") {
		t.Fatalf("invalid_transition CLIError = %+v", cliErr)
	}

	// 5. ErrApprovalMismatch (approve when no approval pending)
	stdout.Reset()
	stderr.Reset()
	rc = RunCLI(context.Background(), []string{"approve", "--repo", root, "--json", "--yes", state.ID}, nil, &stdout, &stderr)
	if rc == 0 || stdout.Len() != 0 {
		t.Fatalf("approval mismatch: rc=%d stdout=%q stderr=%q", rc, stdout.String(), stderr.String())
	}
	cliErr = decodeCLIErrorJSON(t, stderr.String())
	if cliErr.Code != "approval_mismatch" || cliErr.Action != "approve" || cliErr.Recovery == "" {
		t.Fatalf("approval_mismatch CLIError = %+v", cliErr)
	}

	// Advance to specify.
	if _, err := engine.ReportAs(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, "owner-session-1", now); err != nil {
		t.Fatal(err)
	}

	// 6. ErrMissingArtifacts
	stdout.Reset()
	stderr.Reset()
	rc = RunCLI(context.Background(), []string{"report", "--repo", root, "--json", state.ID}, strings.NewReader(`{"stage":"specify","outcome":"complete"}`), &stdout, &stderr)
	if rc == 0 || stdout.Len() != 0 {
		t.Fatalf("missing artifacts: rc=%d stdout=%q stderr=%q", rc, stdout.String(), stderr.String())
	}
	cliErr = decodeCLIErrorJSON(t, stderr.String())
	if cliErr.Code != "missing_artifacts" || !strings.Contains(cliErr.Recovery, "artifacts") {
		t.Fatalf("missing_artifacts CLIError = %+v", cliErr)
	}

	// Complete specify, approve gates, prepare sandbox.
	if _, err := engine.ReportAs(state.ID, StageResult{
		Stage:     StageSpecify,
		Outcome:   ResultComplete,
		Artifacts: requiredTestArtifacts(t, engine, state.ID),
		Bolts:     []Bolt{validTestBolt()},
	}, "owner-session-1", now); err != nil {
		t.Fatal(err)
	}
	approveTestGate(t, engine, state.ID)
	approveTestGate(t, engine, state.ID)

	wt := filepath.Join(root, ".worktrees", "err-bolt")
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, root, "worktree", "add", "-b", "err-bolt", wt, "HEAD")
	if _, err := engine.ReportAs(state.ID, StageResult{Stage: StagePrepareSandbox, Outcome: ResultComplete, SandboxPath: ".worktrees/err-bolt"}, "owner-session-1", now); err != nil {
		t.Fatal(err)
	}

	// 7. ErrStaleEvidence (mismatched implementation_fingerprint)
	stdout.Reset()
	stderr.Reset()
	stalePayload := `{"stage":"implement","outcome":"complete","context_id":"impl-stale","implementation_fingerprint":"` + strings.Repeat("a", 64) + `"}`
	rc = RunCLI(context.Background(), []string{"report", "--repo", root, "--json", state.ID}, strings.NewReader(stalePayload), &stdout, &stderr)
	if rc == 0 || stdout.Len() != 0 {
		t.Fatalf("stale evidence: rc=%d stdout=%q stderr=%q", rc, stdout.String(), stderr.String())
	}
	cliErr = decodeCLIErrorJSON(t, stderr.String())
	if cliErr.Code != "stale_evidence" || cliErr.Recovery == "" {
		t.Fatalf("stale_evidence CLIError = %+v", cliErr)
	}

	// Complete implement with context_id "ctx-reused-42".
	if _, err := engine.ReportAs(state.ID, StageResult{Stage: StageImplement, Outcome: ResultComplete, ContextID: "ctx-reused-42"}, "owner-session-1", now); err != nil {
		t.Fatal(err)
	}

	// 8. ErrDuplicateContext (reuse "ctx-reused-42" in verify)
	stdout.Reset()
	stderr.Reset()
	dupPayload := `{"stage":"verify","outcome":"complete","context_id":"ctx-reused-42","evidence":[{"gate":"unit-tests","verdict":"PASS","checks":[{"command":"true","exit_code":0}]}]}`
	rc = RunCLI(context.Background(), []string{"report", "--repo", root, "--json", state.ID}, strings.NewReader(dupPayload), &stdout, &stderr)
	if rc == 0 || stdout.Len() != 0 {
		t.Fatalf("duplicate context: rc=%d stdout=%q stderr=%q", rc, stdout.String(), stderr.String())
	}
	cliErr = decodeCLIErrorJSON(t, stderr.String())
	if cliErr.Code != "duplicate_context" {
		t.Fatalf("duplicate_context CLIError = %+v", cliErr)
	}
	if !strings.Contains(cliErr.Message, "ctx-reused-42") || !strings.Contains(cliErr.Recovery, "ctx-reused-42") {
		t.Fatalf("duplicate_context must include duplicate context_id in message and recovery: %+v", cliErr)
	}

	// 9. ErrMissingEvidence (verify without evidence)
	stdout.Reset()
	stderr.Reset()
	rc = RunCLI(context.Background(), []string{"report", "--repo", root, "--json", state.ID}, strings.NewReader(`{"stage":"verify","outcome":"complete","context_id":"qa-no-ev"}`), &stdout, &stderr)
	if rc == 0 || stdout.Len() != 0 {
		t.Fatalf("missing evidence: rc=%d stdout=%q stderr=%q", rc, stdout.String(), stderr.String())
	}
	cliErr = decodeCLIErrorJSON(t, stderr.String())
	if cliErr.Code != "missing_evidence" || cliErr.Recovery == "" {
		t.Fatalf("missing_evidence CLIError = %+v", cliErr)
	}
}

func TestRecordGateEvidenceWithFindings(t *testing.T) {
	setupAtReview := func(t *testing.T) (*Engine, string, string, string) {
		t.Helper()
		root, engine := newWorkflowTestEngine(t)
		now := time.Now().UTC()
		state, _, err := engine.Start(StartRequest{Intent: "gate findings hook", Scope: ScopeQuick}, now)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, now); err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Report(state.ID, StageResult{
			Stage:     StageSpecify,
			Outcome:   ResultComplete,
			Artifacts: requiredTestArtifacts(t, engine, state.ID),
			Bolts:     []Bolt{validTestBolt()},
		}, now); err != nil {
			t.Fatal(err)
		}
		approveTestGate(t, engine, state.ID)
		approveTestGate(t, engine, state.ID)

		wt := filepath.Join(root, ".worktrees", "gate-bolt")
		if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
			t.Fatal(err)
		}
		runGitTest(t, root, "worktree", "add", "-b", "gate-bolt", wt, "HEAD")
		if _, err := engine.Report(state.ID, StageResult{Stage: StagePrepareSandbox, Outcome: ResultComplete, SandboxPath: ".worktrees/gate-bolt"}, now); err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Report(state.ID, StageResult{Stage: StageImplement, Outcome: ResultComplete, ContextID: "impl-1"}, now); err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Report(state.ID, StageResult{
			Stage:     StageVerify,
			Outcome:   ResultComplete,
			ContextID: "qa-1",
			Evidence:  []Evidence{{Gate: "unit-tests", Verdict: "PASS", Checks: []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}}},
		}, now); err != nil {
			t.Fatal(err)
		}
		st := loadTestState(t, engine, state.ID)
		commitOut, err := runGit(context.Background(), wt, "rev-parse", "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		commit := strings.TrimSpace(commitOut)
		return engine, state.ID, st.Bolts[0].ImplementationFingerprint, commit
	}

	checksFail := []EvidenceCheck{{Command: "go test ./...", ExitCode: 1}}
	checksPass := []EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}

	t.Run("normal findings trimmed and persisted", func(t *testing.T) {
		engine, id, fp, commit := setupAtReview(t)
		st, err := engine.RecordGateEvidenceWithFindings(id, fp, commit, "FAIL", checksFail, nil, nil, []string{"  test Foo failed  ", "", "   ", "coverage 70% < 85%"}, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		if st.Stage != StageImplement {
			t.Fatalf("expected StageImplement after FAIL, got %s", st.Stage)
		}
		if len(st.Findings) != 2 || st.Findings[0] != "test Foo failed" || st.Findings[1] != "coverage 70% < 85%" {
			t.Fatalf("unexpected findings: %#v", st.Findings)
		}
	})

	t.Run("caps at 10 items and truncates over 240 chars", func(t *testing.T) {
		engine, id, fp, commit := setupAtReview(t)
		longASCII := strings.Repeat("x", 300)
		longUTF8 := strings.Repeat("é", 260)
		inputs := []string{"", longASCII, longUTF8}
		for i := 0; i < 12; i++ {
			inputs = append(inputs, "finding item")
		}
		st, err := engine.RecordGateEvidenceWithFindings(id, fp, commit, "FAIL", checksFail, nil, nil, inputs, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		if len(st.Findings) != 10 {
			t.Fatalf("expected 10 findings cap, got %d", len(st.Findings))
		}
		if utf8.RuneCountInString(st.Findings[0]) != 240 {
			t.Fatalf("expected first finding truncated to 240 chars, got %d", utf8.RuneCountInString(st.Findings[0]))
		}
		if utf8.RuneCountInString(st.Findings[1]) != 240 || !utf8.ValidString(st.Findings[1]) {
			t.Fatalf("expected UTF-8 finding truncated cleanly to 240 runes, got len=%d valid=%v", utf8.RuneCountInString(st.Findings[1]), utf8.ValidString(st.Findings[1]))
		}
	})

	t.Run("empty and whitespace findings fall back to default", func(t *testing.T) {
		engine, id, fp, commit := setupAtReview(t)
		st, err := engine.RecordGateEvidenceWithFindings(id, fp, commit, "FAIL", checksFail, nil, nil, []string{"", "   ", "\t\n"}, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		if len(st.Findings) != 1 || st.Findings[0] != defaultGateFailFinding {
			t.Fatalf("expected fallback finding, got %#v", st.Findings)
		}
	})

	t.Run("backward compatible RecordGateEvidence uses fallback on FAIL", func(t *testing.T) {
		engine, id, fp, commit := setupAtReview(t)
		st, err := engine.RecordGateEvidence(id, fp, commit, "FAIL", checksFail, nil, nil, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		if len(st.Findings) != 1 || st.Findings[0] != defaultGateFailFinding {
			t.Fatalf("expected fallback finding from RecordGateEvidence, got %#v", st.Findings)
		}
	})

	t.Run("PASS verdict does not set failure findings", func(t *testing.T) {
		engine, id, fp, commit := setupAtReview(t)
		st, err := engine.RecordGateEvidenceWithFindings(id, fp, commit, "PASS", checksPass, nil, nil, []string{"ignored on pass"}, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		if st.Stage != StageReview || len(st.Findings) != 0 {
			t.Fatalf("unexpected state on PASS: stage=%s findings=%#v", st.Stage, st.Findings)
		}
	})
}
