package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func decodeCompactState(data []byte) (compactStateSummary, error) {
	var output struct {
		State compactStateSummary `json:"state"`
	}
	err := json.Unmarshal(data, &output)
	return output.State, err
}

func TestRunCLIStartStatusAndListJSON(t *testing.T) {
	root, _ := newWorkflowTestEngine(t)
	var stdout, stderr bytes.Buffer
	code := RunCLI(context.Background(), []string{"start", "--repo", root, "--json", "--intent", "make a small change", "--scope", "quick"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("start exit = %d, stderr=%s", code, stderr.String())
	}
	var output cliOutput
	if err := json.Unmarshal(stdout.Bytes(), &output); err != nil {
		t.Fatalf("decode start JSON: %v\n%s", err, stdout.String())
	}
	if output.State == nil || output.State.ID == "" || output.State.Stage != StageInitialize || output.Directive == nil || output.Directive.Stage != StageInitialize {
		t.Fatalf("unexpected start JSON: %+v", output)
	}
	if !strings.Contains(stdout.String(), `"intent":"make a small change"`) || strings.Contains(stdout.String(), "schema_version") {
		t.Fatalf("start JSON was not compact: %s", stdout.String())
	}
	startSummary, err := decodeCompactState(stdout.Bytes())
	if err != nil || startSummary.ID != output.State.ID {
		t.Fatalf("unexpected compact start JSON: err=%v output=%+v", err, startSummary)
	}
	var compactFields map[string]json.RawMessage
	if err := json.Unmarshal(stdout.Bytes(), &compactFields); err != nil {
		t.Fatalf("decode compact fields: %v", err)
	}
	var stateFields map[string]json.RawMessage
	if err := json.Unmarshal(compactFields["state"], &stateFields); err != nil {
		t.Fatalf("decode compact state fields: %v", err)
	}
	for _, field := range []string{"scope", "intent"} {
		if _, ok := stateFields[field]; !ok {
			t.Errorf("compact start JSON omitted scalar field %q: %s", field, stdout.String())
		}
	}
	for _, field := range []string{"bolts", "workers", "artifacts", "decisions", "evidence", "execution_contexts", "execution_waves"} {
		if _, ok := stateFields[field]; ok {
			t.Errorf("compact start JSON included heavy field %q: %s", field, stdout.String())
		}
	}
	stdout.Reset()
	stderr.Reset()
	code = RunCLI(context.Background(), []string{"status", "--repo", root, "--json", output.State.ID}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("status exit = %d, stderr=%s", code, stderr.String())
	}
	var status cliOutput
	if err := json.Unmarshal(stdout.Bytes(), &status); err != nil {
		t.Fatalf("decode status JSON: %v", err)
	}
	if status.State == nil || status.State.ID != output.State.ID || status.State.Stage != StageInitialize || status.State.Intent != "make a small change" {
		t.Fatalf("unexpected status JSON: %+v", status)
	}
	if !strings.Contains(stdout.String(), `"schema_version"`) {
		t.Fatalf("status JSON omitted schema_version: %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = RunCLI(context.Background(), []string{"next", "--repo", root, "--json", output.State.ID}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("next exit = %d, stderr=%s", code, stderr.String())
	}
	var nextFields map[string]json.RawMessage
	if err := json.Unmarshal(stdout.Bytes(), &nextFields); err != nil {
		t.Fatalf("decode next JSON: %v", err)
	}
	var nextStateFields map[string]json.RawMessage
	if err := json.Unmarshal(nextFields["state"], &nextStateFields); err != nil {
		t.Fatalf("decode next state JSON: %v", err)
	}
	for _, field := range []string{"bolts", "artifacts"} {
		if _, ok := nextStateFields[field]; ok {
			t.Errorf("next JSON included heavy field %q: %s", field, stdout.String())
		}
	}

	stdout.Reset()
	stderr.Reset()
	code = RunCLI(context.Background(), []string{"list", "--repo", root, "--json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("list exit = %d, stderr=%s", code, stderr.String())
	}
	var states []WorkflowState
	if err := json.Unmarshal(stdout.Bytes(), &states); err != nil {
		t.Fatalf("decode list JSON: %v", err)
	}
	if len(states) != 1 || states[0].ID != output.State.ID {
		t.Fatalf("unexpected workflow list: %+v", states)
	}
}

func TestRunCLIRejectsMalformedAndUnknownJSONFieldsWithoutTransition(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	state, _, err := engine.Start(StartRequest{Intent: "reject malformed JSON", Scope: ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{`{"stage":"initialize","outcome":`, `{"stage":"initialize","outcome":"complete","unexpected":true}`} {
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"report", "--repo", root, state.ID}, strings.NewReader(input), &stdout, &stderr)
		if code == 0 || !strings.Contains(stderr.String(), "invalid JSON input") {
			t.Fatalf("input %q: exit=%d stderr=%s", input, code, stderr.String())
		}
		if got := loadTestState(t, engine, state.ID).Stage; got != StageInitialize {
			t.Fatalf("invalid input changed workflow stage to %q", got)
		}
	}
	var stdout, stderr bytes.Buffer
	code := RunCLI(context.Background(), []string{"report", "--repo", root, state.ID}, strings.NewReader(`{"stage":"initialize","outcome":"complete"} {}`), &stdout, &stderr)
	if code == 0 || !strings.Contains(stderr.String(), "exactly one value") {
		t.Fatalf("trailing JSON: exit=%d stderr=%s", code, stderr.String())
	}
}

func TestWorkflowJSONOutputReportsWriterFailure(t *testing.T) {
	var stderr bytes.Buffer
	code := encodeWorkflowJSON(errorWriter{}, &stderr, map[string]string{"state": "active"})
	if code == 0 || !strings.Contains(stderr.String(), "workflow/output") {
		t.Fatalf("encode exit=%d stderr=%s", code, stderr.String())
	}
}

func TestRunCLIHumanOutputAndLifecycleActions(t *testing.T) {
	root, _ := newWorkflowTestEngine(t)
	var stdout, stderr bytes.Buffer

	// Empty list in human mode.
	if code := RunCLI(context.Background(), []string{"list", "--repo", root}, nil, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "No workflows.") {
		t.Fatalf("empty list: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// Start with ideation in human mode.
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(context.Background(), []string{"start", "--repo", root, "--intent", "compare approaches", "--scope", "feature", "--ideation"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("start human: code=%d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "PASS [workflow/start]:") || !strings.Contains(stdout.String(), "Next:") {
		t.Fatalf("unexpected start human output: %q", stdout.String())
	}

	// List in human mode and extract workflow ID.
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(context.Background(), []string{"list", "--repo", root}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("list human: code=%d stderr=%q", code, stderr.String())
	}
	id := strings.Fields(stdout.String())[0]

	// Next in human mode.
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(context.Background(), []string{"next", "--repo", root, id}, nil, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "PASS [workflow/next]:") {
		t.Fatalf("next human: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// Report initialize -> advances to ideate.
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(context.Background(), []string{"report", "--repo", root, id}, strings.NewReader(`{"stage":"initialize","outcome":"complete"}`), &stdout, &stderr); code != 0 {
		t.Fatalf("report initialize: code=%d stderr=%q", code, stderr.String())
	}

	// Report ideate -> asks human for approval (human output prints Approval event).
	engine, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	intentArtifact := writeTestArtifact(t, engine, id, "intent", "intent.md", "# Intent\nCompare options A and B.\n")
	ideatePayload, _ := json.Marshal(StageResult{
		Stage:     StageIdeate,
		Outcome:   ResultComplete,
		Artifacts: []Artifact{intentArtifact},
	})
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(context.Background(), []string{"report", "--repo", root, id}, bytes.NewReader(ideatePayload), &stdout, &stderr); code != 0 {
		t.Fatalf("report ideate: code=%d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Approval event:") {
		t.Fatalf("expected approval event in human output: %q", stdout.String())
	}

	// Inspect pending approval via JSON status, then approve via CLI.
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(context.Background(), []string{"status", "--repo", root, "--json", id}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("status json: code=%d stderr=%q", code, stderr.String())
	}
	var st cliOutput
	if err := json.Unmarshal(stdout.Bytes(), &st); err != nil || st.State == nil || st.State.PendingApproval == nil {
		t.Fatalf("unexpected status before approve: err=%v out=%+v", err, st)
	}
	decisionBytes, _ := json.Marshal(HumanDecision{
		Kind:        DecisionApprove,
		Gate:        st.State.PendingApproval.Gate,
		EventID:     st.State.PendingApproval.EventID,
		Fingerprint: st.State.PendingApproval.Fingerprint,
	})
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(context.Background(), []string{"approve", "--repo", root, id}, bytes.NewReader(decisionBytes), &stdout, &stderr); code != 0 {
		t.Fatalf("approve human: code=%d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "PASS [workflow/approve]:") {
		t.Fatalf("unexpected approve human output: %q", stdout.String())
	}

	// Status in human mode.
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(context.Background(), []string{"status", "--repo", root, id}, nil, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "PASS [workflow/status]:") {
		t.Fatalf("status human: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestRunCLIUsageAndErrorPaths(t *testing.T) {
	root, _ := newWorkflowTestEngine(t)

	// Nil stdout/stderr and missing action.
	if code := RunCLI(context.Background(), nil, nil, nil, nil); code == 0 {
		t.Fatal("expected non-zero exit for empty args")
	}

	cases := []struct {
		name string
		args []string
		in   *strings.Reader
	}{
		{name: "unknown action", args: []string{"bogus", "--repo", root}},
		{name: "bad flag", args: []string{"start", "--unknown-flag"}},
		{name: "bad repo", args: []string{"list", "--repo", root + "/does-not-exist"}},
		{name: "start extra positional", args: []string{"start", "--repo", root, "--intent", "x", "extra-id"}},
		{name: "start empty intent", args: []string{"start", "--repo", root}},
		{name: "list extra positional", args: []string{"list", "--repo", root, "extra-id"}},
		{name: "next missing id", args: []string{"next", "--repo", root}},
		{name: "next unknown id", args: []string{"next", "--repo", root, "wf-000000000000000000000000"}},
		{name: "status unknown id", args: []string{"status", "--repo", root, "wf-000000000000000000000000"}},
		{name: "report nil stdin", args: []string{"report", "--repo", root, "wf-000000000000000000000000"}},
		{name: "approve nil stdin", args: []string{"approve", "--repo", root, "wf-000000000000000000000000"}},
		{name: "approve bad json", args: []string{"approve", "--repo", root, "wf-000000000000000000000000"}, in: strings.NewReader("{")},
	}
	for _, tc := range cases {
		var stdout, stderr bytes.Buffer
		var r *strings.Reader
		if tc.in != nil {
			r = tc.in
		}
		var code int
		if r == nil {
			code = RunCLI(context.Background(), tc.args, nil, &stdout, &stderr)
		} else {
			code = RunCLI(context.Background(), tc.args, r, &stdout, &stderr)
		}
		if code == 0 {
			t.Errorf("%s: expected non-zero exit", tc.name)
		}
	}

	// Nil state branch in emitWorkflowOutput.
	var stdout, stderr bytes.Buffer
	if code := emitWorkflowOutput(&stdout, &stderr, false, "noop", cliOutput{}); code != 0 || !strings.Contains(stdout.String(), "PASS [workflow/noop]") {
		t.Fatalf("emitWorkflowOutput nil state: code=%d stdout=%q", code, stdout.String())
	}
}

type errorWriter struct{}

func (errorWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestReorderInterspersedFlags(t *testing.T) {
	valueFlags := map[string]bool{"repo": true, "comment": true}

	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "bool flag after positional",
			in:   []string{"wf-123", "--json"},
			want: []string{"--json", "wf-123"},
		},
		{
			name: "value and bool flags after positional",
			in:   []string{"wf-123", "--repo", "/path/to/repo", "--json"},
			want: []string{"--repo", "/path/to/repo", "--json", "wf-123"},
		},
		{
			name: "equals value flag after positional",
			in:   []string{"wf-123", "--repo=/path", "--json"},
			want: []string{"--repo=/path", "--json", "wf-123"},
		},
		{
			name: "value flag taking dash-prefixed value",
			in:   []string{"wf-123", "--comment", "-not-a-flag", "--json"},
			want: []string{"--comment", "-not-a-flag", "--json", "wf-123"},
		},
		{
			name: "stops reordering at double-dash terminator",
			in:   []string{"wf-123", "--", "--json"},
			want: []string{"--", "wf-123", "--json"},
		},
		{
			name: "flags before terminator preserved and after untouched",
			in:   []string{"--repo", "/path", "--", "-weird-id", "--json"},
			want: []string{"--repo", "/path", "--", "-weird-id", "--json"},
		},
		{
			name: "bare dash is positional",
			in:   []string{"-", "--json"},
			want: []string{"--json", "-"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := reorderInterspersedFlags(tc.in, valueFlags)
			if len(got) != len(tc.want) {
				t.Fatalf("reorderInterspersedFlags(%v) = %v, want %v", tc.in, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("reorderInterspersedFlags(%v) = %v, want %v", tc.in, got, tc.want)
				}
			}
		})
	}
}

func TestRunCLIInterspersedFlagsAndTerminator(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	state, _, err := engine.Start(StartRequest{Intent: "interspersed flags", Scope: ScopeQuick}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	// status <id> --repo <root> --json
	var stdout, stderr bytes.Buffer
	rc := RunCLI(context.Background(), []string{"status", state.ID, "--repo", root, "--json"}, nil, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("status interspersed rc=%d stderr=%s", rc, stderr.String())
	}
	var statusOut cliOutput
	if err := json.Unmarshal(stdout.Bytes(), &statusOut); err != nil || statusOut.State == nil || statusOut.State.ID != state.ID {
		t.Fatalf("unexpected interspersed status JSON: err=%v out=%+v raw=%s", err, statusOut, stdout.String())
	}

	// report <id> --repo <root> --json
	stdout.Reset()
	stderr.Reset()
	rc = RunCLI(context.Background(), []string{"report", state.ID, "--repo", root, "--json"}, strings.NewReader(`{"stage":"initialize","outcome":"complete"}`), &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("report interspersed rc=%d stderr=%s", rc, stderr.String())
	}
	var reportOut cliOutput
	if err := json.Unmarshal(stdout.Bytes(), &reportOut); err != nil || reportOut.State == nil || reportOut.State.Stage != StageSpecify {
		t.Fatalf("unexpected interspersed report JSON: err=%v out=%+v raw=%s", err, reportOut, stdout.String())
	}

	// -- terminator prevents --json from being parsed as a flag (becomes extra positional).
	stdout.Reset()
	stderr.Reset()
	rc = RunCLI(context.Background(), []string{"status", "--repo", root, state.ID, "--", "--json"}, nil, &stdout, &stderr)
	if rc == 0 {
		t.Fatalf("expected non-zero exit when --json follows -- terminator, got stdout=%s", stdout.String())
	}
}

func TestDecodeWorkflowInputUnknownFieldSuggestions(t *testing.T) {
	cases := []struct {
		payload string
		want    string
	}{
		{`{"phase":"initialize","outcome":"complete"}`, `did you mean "stage"?`},
		{`{"stage":"review","outcome":"complete","summary":["ok"]}`, `did you mean "findings"?`},
		{`{"stage":"review","outcome":"complete","notes":["ok"]}`, `did you mean "findings"?`},
		{`{"stage":"review","outcome":"complete","message":"ok"}`, `did you mean "findings"?`},
		{`{"stage":"initialize","status":"complete"}`, `did you mean "outcome"?`},
		{`{"stage":"initialize","result":"complete"}`, `did you mean "outcome"?`},
		{`{"stage":"implement","outcome":"complete","bolt":"bolt-1"}`, `did you mean "bolt_id"?`},
		{`{"stage":"prepare_sandbox","outcome":"complete","sandbox":".worktrees/b1"}`, `did you mean "sandbox_path"?`},
		{`{"stage":"implement","outcome":"complete","context":"ctx-1"}`, `did you mean "context_id"?`},
		{`{"stage":"verify","outcome":"complete","checks":[]}`, `did you mean "evidence"?`},
		{`{"stage":"specify","outcome":"complete","bolts":[{"id":"b1","depends_on":["b0"]}]}`, `did you mean "dependencies"?`},
		{`{"stage":"verify","outcome":"complete","evidence":[{"gate":"unit","verdict":"PASS","checks":[{"name":"go test","exit_code":0}]}]}`, `did you mean "command" (for EvidenceCheck)?`},
	}

	for _, tc := range cases {
		var result StageResult
		err := decodeWorkflowInput(strings.NewReader(tc.payload), &result)
		if err == nil {
			t.Fatalf("payload %s: expected error", tc.payload)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("payload %s: error %q missing suggestion %q", tc.payload, err.Error(), tc.want)
		}
	}

	// Unmapped unknown field does not emit a false suggestion.
	var result StageResult
	err := decodeWorkflowInput(strings.NewReader(`{"stage":"initialize","outcome":"complete","totally_bogus":1}`), &result)
	if err == nil || strings.Contains(err.Error(), "did you mean") {
		t.Fatalf("unmapped field: got err=%v", err)
	}
}

func TestCLIStatusPrintsTargetAmendments(t *testing.T) {
	root, engine, state, _ := setupLeanBoltAtImplement(t, true, DelegationLean)
	now := time.Now().UTC()

	// Before any amendment, text status omits Target amendments section.
	var stdout, stderr bytes.Buffer
	rc := RunCLI(context.Background(), []string{"status", state.ID, "--repo", root}, nil, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("status before amend rc=%d stderr=%s", rc, stderr.String())
	}
	if strings.Contains(stdout.String(), "Target amendments:") {
		t.Fatalf("unexpected Target amendments section before any amendment: %s", stdout.String())
	}

	// Amend targets mid-flight.
	if _, err := engine.AmendBoltTargets(state.ID, "bolt-1", []string{"internal/extra.go", "internal/extra_test.go"}, "cover edge case", now); err != nil {
		t.Fatalf("AmendBoltTargets error = %v", err)
	}

	// Text status now displays Bolt ID, added paths, and reason.
	stdout.Reset()
	stderr.Reset()
	rc = RunCLI(context.Background(), []string{"status", state.ID, "--repo", root}, nil, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("status after amend rc=%d stderr=%s", rc, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{"Target amendments:", "bolt-1", "internal/extra.go, internal/extra_test.go", "cover edge case"} {
		if !strings.Contains(out, want) {
			t.Errorf("status output missing %q:\n%s", want, out)
		}
	}
}
