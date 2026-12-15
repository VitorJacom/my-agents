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
	if output.State == nil || output.State.Intent != "make a small change" || output.Directive == nil || output.Directive.Stage != StageInitialize {
		t.Fatalf("unexpected start JSON: %+v", output)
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
	if status.State == nil || status.State.ID != output.State.ID || status.State.Stage != StageInitialize {
		t.Fatalf("unexpected status JSON: %+v", status)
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

type errorWriter struct{}

func (errorWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }
