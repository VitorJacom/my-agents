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

func TestOwnerEnforcement(t *testing.T) {
	repo := t.TempDir()
	engine, err := Open(repo)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	now := time.Now().UTC()

	owned, _, err := engine.Start(StartRequest{
		Intent:       "owned workflow",
		Scope:        ScopeFeature,
		OwnerSession: "  sess-a  ",
	}, now)
	if err != nil {
		t.Fatalf("Start owned: %v", err)
	}
	if owned.OwnerSession != "sess-a" {
		t.Fatalf("expected trimmed OwnerSession %q, got %q", "sess-a", owned.OwnerSession)
	}

	if err := engine.CheckOwner(owned.ID, "sess-b"); !errors.Is(err, ErrOwnerMismatch) {
		t.Fatalf("CheckOwner mismatch: expected ErrOwnerMismatch, got %v", err)
	}
	if err := engine.CheckOwner(owned.ID, "sess-a"); err != nil {
		t.Fatalf("CheckOwner match: unexpected error %v", err)
	}
	if err := engine.CheckOwner(owned.ID, ""); err != nil {
		t.Fatalf("CheckOwner human empty session: unexpected error %v", err)
	}

	// Spoofed ReportAs, CancelAs, and AmendBoltTargetsAs must all fail with ErrOwnerMismatch.
	if _, err := engine.ReportAs(owned.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, "sess-b", now); !errors.Is(err, ErrOwnerMismatch) {
		t.Fatalf("ReportAs mismatch: expected ErrOwnerMismatch, got %v", err)
	}
	if _, err := engine.CancelAs(owned.ID, "hijack", "sess-b", now); !errors.Is(err, ErrOwnerMismatch) {
		t.Fatalf("CancelAs mismatch: expected ErrOwnerMismatch, got %v", err)
	}
	if _, err := engine.AmendBoltTargetsAs(owned.ID, "B1", []string{"a.go"}, "hijack", "sess-b", now); !errors.Is(err, ErrOwnerMismatch) {
		t.Fatalf("AmendBoltTargetsAs mismatch: expected ErrOwnerMismatch, got %v", err)
	}

	// Matching owner can report.
	if _, err := engine.ReportAs(owned.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, "sess-a", now); err != nil {
		t.Fatalf("ReportAs matching owner: unexpected error %v", err)
	}
	// Human terminal (empty callerSession) can cancel an owned workflow.
	canceled, err := engine.Cancel(owned.ID, "human stop", now)
	if err != nil {
		t.Fatalf("Cancel human: unexpected error %v", err)
	}
	if canceled.Status != StatusCanceled {
		t.Fatalf("expected StatusCanceled, got %s", canceled.Status)
	}

	// Legacy workflow with empty OwnerSession allows any callerSession.
	legacy, _, err := engine.Start(StartRequest{Intent: "legacy workflow", Scope: ScopeQuick}, now)
	if err != nil {
		t.Fatalf("Start legacy: %v", err)
	}
	if err := engine.CheckOwner(legacy.ID, "sess-any"); err != nil {
		t.Fatalf("CheckOwner legacy: unexpected error %v", err)
	}
	if _, err := engine.ReportAs(legacy.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, "sess-any", now); err != nil {
		t.Fatalf("ReportAs legacy: unexpected error %v", err)
	}
}

func TestValidateDependencies(t *testing.T) {
	repo := t.TempDir()
	engine, err := Open(repo)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	now := time.Now().UTC()

	// Self-dependency rejected.
	if _, err := validateDependencies(engine.store, "wf-self", []string{"wf-self"}); !errors.Is(err, ErrCyclicDependency) {
		t.Fatalf("self-dependency: expected ErrCyclicDependency, got %v", err)
	}

	// Missing ID rejected.
	if _, _, err := engine.Start(StartRequest{
		Intent:    "missing dep",
		Scope:     ScopeQuick,
		DependsOn: []string{"wf-000000000000000000000000"},
	}, now); !errors.Is(err, ErrWorkflowNotFound) {
		t.Fatalf("missing dep: expected ErrWorkflowNotFound, got %v", err)
	}

	// Valid DAG: A -> B -> C with duplicate and whitespace entries.
	wfA, _, err := engine.Start(StartRequest{Intent: "A", Scope: ScopeQuick}, now)
	if err != nil {
		t.Fatalf("Start A: %v", err)
	}
	wfB, _, err := engine.Start(StartRequest{Intent: "B", Scope: ScopeQuick, DependsOn: []string{" " + wfA.ID + " ", wfA.ID, ""}}, now)
	if err != nil {
		t.Fatalf("Start B: %v", err)
	}
	if len(wfB.DependsOn) != 1 || wfB.DependsOn[0] != wfA.ID {
		t.Fatalf("expected deduplicated DependsOn [%s], got %v", wfA.ID, wfB.DependsOn)
	}
	wfC, _, err := engine.Start(StartRequest{Intent: "C", Scope: ScopeQuick, DependsOn: []string{wfB.ID}}, now)
	if err != nil {
		t.Fatalf("Start C: %v", err)
	}

	// Multi-hop cycle check: adding C as a dependency of A would form A -> C -> B -> A.
	if _, err := validateDependencies(engine.store, wfA.ID, []string{wfC.ID}); !errors.Is(err, ErrCyclicDependency) {
		t.Fatalf("multi-hop cycle: expected ErrCyclicDependency, got %v", err)
	}

	statuses, err := engine.DependenciesStatus(wfC.ID)
	if err != nil {
		t.Fatalf("DependenciesStatus: %v", err)
	}
	if len(statuses) != 1 || statuses[0].ID != wfB.ID || statuses[0].Terminal {
		t.Fatalf("unexpected DependenciesStatus: %+v", statuses)
	}
}

func TestWaitDependencies(t *testing.T) {
	repo := t.TempDir()
	engine, err := Open(repo)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	now := time.Now().UTC()

	// Empty IDs rejected.
	if _, err := engine.WaitDependencies(context.Background(), nil, 10*time.Millisecond); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty ids: expected ErrInvalidRequest, got %v", err)
	}

	wfDone, _, err := engine.Start(StartRequest{Intent: "already done", Scope: ScopeQuick}, now)
	if err != nil {
		t.Fatalf("Start done: %v", err)
	}
	if _, err := engine.Cancel(wfDone.ID, "done", now); err != nil {
		t.Fatalf("Cancel done: %v", err)
	}

	// Immediate return when already terminal.
	start := time.Now()
	res, err := engine.WaitDependencies(context.Background(), []string{wfDone.ID}, 5*time.Second)
	if err != nil {
		t.Fatalf("WaitDependencies terminal: %v", err)
	}
	if !res.Completed || res.TimedOut || len(res.Dependencies) != 1 || !res.Dependencies[0].Terminal {
		t.Fatalf("unexpected immediate WaitResult: %+v", res)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("expected immediate return, took %s", time.Since(start))
	}

	// Async completion unblocks WaitDependencies quickly.
	wfAsync, _, err := engine.Start(StartRequest{Intent: "async", Scope: ScopeQuick}, now)
	if err != nil {
		t.Fatalf("Start async: %v", err)
	}
	go func() {
		time.Sleep(40 * time.Millisecond)
		_, _ = engine.Cancel(wfAsync.ID, "finished", time.Now().UTC())
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err = engine.WaitDependencies(ctx, []string{wfAsync.ID}, 15*time.Millisecond)
	if err != nil {
		t.Fatalf("WaitDependencies async: %v", err)
	}
	if !res.Completed || res.TimedOut {
		t.Fatalf("expected completed async wait, got %+v", res)
	}

	// Timeout returns TimedOut=true and context.DeadlineExceeded.
	wfOpen, _, err := engine.Start(StartRequest{Intent: "still open", Scope: ScopeQuick}, now)
	if err != nil {
		t.Fatalf("Start open: %v", err)
	}
	tCtx, tCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer tCancel()
	res, err = engine.WaitDependencies(tCtx, []string{wfOpen.ID}, 15*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitDependencies timeout: expected DeadlineExceeded, got %v", err)
	}
	if res.Completed || !res.TimedOut {
		t.Fatalf("expected TimedOut=true, Completed=false; got %+v", res)
	}
}

func TestCLIOwnerDepsWaitAndReportDX(t *testing.T) {
	repo := t.TempDir()

	// Start wf1 with owner sess-1 via env.
	t.Setenv("MYA_SESSION_ID", "sess-1")
	var out, errBuf bytes.Buffer
	rc := RunCLI(context.Background(), []string{"start", "--repo", repo, "--intent", "first", "--scope", "quick", "--json"}, nil, &out, &errBuf)
	if rc != 0 {
		t.Fatalf("start wf1 failed (%d): %s", rc, errBuf.String())
	}
	var startOut1 cliOutput
	if err := json.Unmarshal(out.Bytes(), &startOut1); err != nil {
		t.Fatalf("unmarshal wf1: %v", err)
	}
	wf1 := startOut1.State.ID
	if startOut1.State.OwnerSession != "sess-1" {
		t.Fatalf("expected owner sess-1, got %q", startOut1.State.OwnerSession)
	}

	// Start wf2 with explicit --owner and --depends-on.
	out.Reset()
	errBuf.Reset()
	rc = RunCLI(context.Background(), []string{"start", "--repo", repo, "--intent", "second", "--scope", "feature", "--owner", "sess-2", "--depends-on", wf1, "--json"}, nil, &out, &errBuf)
	if rc != 0 {
		t.Fatalf("start wf2 failed (%d): %s", rc, errBuf.String())
	}
	var startOut2 cliOutput
	if err := json.Unmarshal(out.Bytes(), &startOut2); err != nil {
		t.Fatalf("unmarshal wf2: %v", err)
	}
	wf2 := startOut2.State.ID

	// List preserves first 4 tab-separated columns and appends owner= / deps=.
	out.Reset()
	errBuf.Reset()
	rc = RunCLI(context.Background(), []string{"list", "--repo", repo}, nil, &out, &errBuf)
	if rc != 0 {
		t.Fatalf("list failed (%d): %s", rc, errBuf.String())
	}
	listText := out.String()
	if !strings.Contains(listText, "owner=sess-2") || !strings.Contains(listText, "deps="+wf1) {
		t.Fatalf("expected owner and deps columns in list output, got:\n%s", listText)
	}
	for _, line := range strings.Split(strings.TrimSpace(listText), "\n") {
		cols := strings.Split(line, "\t")
		if len(cols) < 4 {
			t.Fatalf("expected at least 4 tab-separated columns in %q", line)
		}
	}

	// deps subcommand.
	out.Reset()
	errBuf.Reset()
	rc = RunCLI(context.Background(), []string{"deps", "--repo", repo, wf2}, nil, &out, &errBuf)
	if rc != 0 {
		t.Fatalf("deps failed (%d): %s", rc, errBuf.String())
	}
	if !strings.Contains(out.String(), wf1) || !strings.Contains(out.String(), "terminal=false") {
		t.Fatalf("unexpected deps output: %s", out.String())
	}

	// Spoofed MYA_SESSION_ID cannot cancel wf1.
	t.Setenv("MYA_SESSION_ID", "sess-spoof")
	out.Reset()
	errBuf.Reset()
	rc = RunCLI(context.Background(), []string{"cancel", "--repo", repo, wf1}, nil, &out, &errBuf)
	if rc == 0 || !strings.Contains(errBuf.String(), ErrOwnerMismatch.Error()) {
		t.Fatalf("expected spoofed cancel to fail with owner mismatch (rc=%d): %s", rc, errBuf.String())
	}

	// wait times out while wf1 is active.
	out.Reset()
	errBuf.Reset()
	rc = RunCLI(context.Background(), []string{"wait", "--repo", repo, "--timeout", "40ms", "--json", wf1}, nil, &out, &errBuf)
	if rc != 1 {
		t.Fatalf("expected wait timeout exit 1, got %d", rc)
	}
	var waitRes WaitResult
	if err := json.Unmarshal(out.Bytes(), &waitRes); err != nil {
		t.Fatalf("unmarshal wait timeout: %v (%s)", err, out.String())
	}
	if !waitRes.TimedOut || waitRes.Completed {
		t.Fatalf("unexpected wait timeout result: %+v", waitRes)
	}

	// Owner cancels wf1, then wait succeeds with exit 0.
	t.Setenv("MYA_SESSION_ID", "sess-1")
	out.Reset()
	errBuf.Reset()
	rc = RunCLI(context.Background(), []string{"cancel", "--repo", repo, wf1}, nil, &out, &errBuf)
	if rc != 0 {
		t.Fatalf("owner cancel failed (%d): %s", rc, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	rc = RunCLI(context.Background(), []string{"wait", "--repo", repo, "--timeout", "1s", wf1}, nil, &out, &errBuf)
	if rc != 0 || !strings.Contains(out.String(), "terminal=true") {
		t.Fatalf("expected wait pass (rc=%d): out=%s err=%s", rc, out.String(), errBuf.String())
	}

	// report --help shows valid outcomes and minimal JSON example.
	out.Reset()
	errBuf.Reset()
	rc = RunCLI(context.Background(), []string{"report", "--help"}, nil, &out, &errBuf)
	if rc != 0 {
		t.Fatalf("report --help failed (%d): %s", rc, errBuf.String())
	}
	helpText := errBuf.String()
	for _, want := range []string{"complete", "needs-revision", "failed", reportJSONExample} {
		if !strings.Contains(helpText, want) {
			t.Fatalf("expected %q in report --help output:\n%s", want, helpText)
		}
	}

	// report with invalid JSON shows valid outcomes and example.
	out.Reset()
	errBuf.Reset()
	rc = RunCLI(context.Background(), []string{"report", "--repo", repo, wf2}, strings.NewReader("{bad json"), &out, &errBuf)
	if rc == 0 {
		t.Fatalf("expected invalid JSON report to fail")
	}
	for _, want := range []string{"complete", "needs-revision", "failed", reportJSONExample} {
		if !strings.Contains(errBuf.String(), want) {
			t.Fatalf("expected %q in invalid JSON error:\n%s", want, errBuf.String())
		}
	}

	// report with unsupported outcome shows valid outcomes and example.
	t.Setenv("MYA_SESSION_ID", "sess-2")
	out.Reset()
	errBuf.Reset()
	rc = RunCLI(context.Background(), []string{"report", "--repo", repo, wf2}, strings.NewReader(`{"stage":"initialize","outcome":"bogus"}`), &out, &errBuf)
	if rc == 0 {
		t.Fatalf("expected unsupported outcome report to fail")
	}
	for _, want := range []string{"complete", "needs-revision", "failed", reportJSONExample} {
		if !strings.Contains(errBuf.String(), want) {
			t.Fatalf("expected %q in unsupported outcome error:\n%s", want, errBuf.String())
		}
	}
}
