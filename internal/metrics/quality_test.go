package metrics

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func writeWorkflowEvents(t *testing.T, repoDir, id string, events []workflow.Event) {
	t.Helper()
	dir := filepath.Join(repoDir, ".mya", "workflows", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir workflow dir: %v", err)
	}
	var buf bytes.Buffer
	for _, ev := range events {
		raw, err := json.Marshal(ev)
		if err != nil {
			t.Fatalf("marshal event: %v", err)
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write events.jsonl: %v", err)
	}
}

func makeEvent(seq uint64, typ string, at time.Time, state workflow.WorkflowState) workflow.Event {
	state.SchemaVersion = workflow.CurrentSchemaVersion
	state.Sequence = seq
	if state.Intent == "" {
		state.Intent = "test intent"
	}
	if state.Scope == "" {
		state.Scope = workflow.ScopeFeature
	}
	if state.Phase == "" {
		state.Phase = workflow.PhaseInception
	}
	if state.Stage == "" {
		state.Stage = workflow.StageSpecify
	}
	if state.Status == "" {
		state.Status = workflow.StatusActive
	}
	return workflow.Event{
		Sequence: seq,
		ID:       typ,
		Type:     typ,
		At:       at,
		State:    state,
	}
}

func TestQualityReport_EmptyAndMissingWorkflows(t *testing.T) {
	missingRepo := t.TempDir()
	report, err := QualityReport(missingRepo)
	if err != nil {
		t.Fatalf("QualityReport(missing) error = %v, want nil", err)
	}
	if report.WorkflowsTotal != 0 || report.BoltsTotal != 0 {
		t.Fatalf("got workflows=%d bolts=%d, want 0/0", report.WorkflowsTotal, report.BoltsTotal)
	}
	if report.GateFirstPassRate != nil || report.AvgFindingsPerBolt != nil || report.AvgContextsPerBolt != nil {
		t.Fatalf("expected nil rates on empty repo, got %+v", report)
	}
	if len(report.Gaps) == 0 {
		t.Fatalf("expected non-empty gaps for missing .mya/workflows")
	}

	emptyRepo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(emptyRepo, ".mya", "workflows"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	report2, err := QualityReport(emptyRepo)
	if err != nil {
		t.Fatalf("QualityReport(empty) error = %v, want nil", err)
	}
	if report2.WorkflowsTotal != 0 || len(report2.Gaps) == 0 {
		t.Fatalf("expected zeroed report with gap for empty .mya/workflows, got %+v", report2)
	}
}

func TestQualityReport_MultiWorkflowAggregation(t *testing.T) {
	repo := t.TempDir()
	base := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)

	// Workflow 1: complete, agy, lean, 2 bolts:
	//   - B1: first verified contract-integration PASS
	//   - B2: first verified contract-integration FAIL, then PASS on retry; plus 1 review rework with 2 findings
	//   - 1 human revise decision
	//   - 4 execution contexts
	wf1ID := "wf-000000000000000000000001"
	wf2ID := "wf-000000000000000000000002"
	wf3ID := "wf-000000000000000000000003"

	validFP := strings.Repeat("a", 64)
	validChecks := []workflow.EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}

	wf1Start := workflow.WorkflowState{
		ID:                wf1ID,
		Status:            workflow.StatusActive,
		Phase:             workflow.PhaseInception,
		Stage:             workflow.StageSpecify,
		Runtime:           "agy",
		DelegationProfile: workflow.DelegationLean,
		Bolts:             []workflow.Bolt{{ID: "B1"}, {ID: "B2"}},
	}
	wf1Gate1 := wf1Start
	wf1Gate1.Evidence = []workflow.Evidence{
		{BoltID: "B1", Gate: "contract-integration", Verdict: "PASS", VerificationStatus: "verified", Commit: "abc123", Fingerprint: validFP, Checks: validChecks, RecordedAt: base.Add(time.Minute)},
		{BoltID: "B2", Gate: "contract-integration", Verdict: "FAIL", VerificationStatus: "verified", Commit: "abc124", Fingerprint: validFP, Checks: validChecks, RecordedAt: base.Add(2 * time.Minute)},
	}
	wf1Gate2 := wf1Gate1
	wf1Gate2.Evidence = []workflow.Evidence{
		{BoltID: "B1", Gate: "contract-integration", Verdict: "PASS", VerificationStatus: "verified", Commit: "abc123", Fingerprint: validFP, Checks: validChecks, RecordedAt: base.Add(time.Minute)},
		// Even if earlier FAIL was replaced in latest state, first event saw FAIL.
		{BoltID: "B2", Gate: "contract-integration", Verdict: "PASS", VerificationStatus: "verified", Commit: "abc125", Fingerprint: validFP, Checks: validChecks, RecordedAt: base.Add(3 * time.Minute)},
	}
	wf1Done := wf1Gate2
	wf1Done.Status = workflow.StatusComplete
	wf1Done.Decisions = []workflow.HumanDecision{
		{Kind: workflow.DecisionApprove, Gate: workflow.GateInception},
		{Kind: workflow.DecisionRevise, Gate: workflow.GateBoltResult},
	}
	wf1Done.ExecutionContexts = []workflow.ExecutionContext{
		{BoltID: "B1", Role: "implementer", ContextID: "c1"},
		{BoltID: "B1", Role: "reviewer", ContextID: "c2"},
		{BoltID: "B2", Role: "implementer", ContextID: "c3"},
		{BoltID: "B2", Role: "reviewer", ContextID: "c4"},
	}

	writeWorkflowEvents(t, repo, wf1ID, []workflow.Event{
		makeEvent(1, "workflow_started", base, wf1Start),
		makeEvent(2, "gate_evidence_recorded", base.Add(2*time.Minute), wf1Gate1),
		makeEvent(3, "gate_evidence_recorded", base.Add(3*time.Minute), wf1Gate2),
		makeEvent(4, "human_decision_approve", base.Add(5*time.Minute), wf1Done),
	})

	// Workflow 2: rejected, codex, standard (empty defaults to standard), 1 bolt:
	//   - B1: unverified FAIL ignored, verified PASS counted
	//   - 1 human reject decision
	//   - 2 execution contexts
	wf2Start := workflow.WorkflowState{
		ID:      wf2ID,
		Status:  workflow.StatusActive,
		Phase:   workflow.PhaseInception,
		Stage:   workflow.StageSpecify,
		Runtime: "codex",
		Bolts:   []workflow.Bolt{{ID: "B1"}},
	}
	wf2End := wf2Start
	wf2End.Status = workflow.StatusRejected
	wf2End.Evidence = []workflow.Evidence{
		{BoltID: "B1", Gate: "contract-integration", Verdict: "FAIL", VerificationStatus: "reported_unverified", Fingerprint: validFP, RecordedAt: base.Add(time.Minute)},
		{BoltID: "B1", Gate: "contract-integration", Verdict: "PASS", VerificationStatus: "verified", Commit: "def456", Fingerprint: validFP, Checks: validChecks, RecordedAt: base.Add(2 * time.Minute)},
	}
	wf2End.Decisions = []workflow.HumanDecision{
		{Kind: workflow.DecisionReject, Gate: workflow.GateOperation},
	}
	wf2End.ExecutionContexts = []workflow.ExecutionContext{
		{BoltID: "B1", Role: "implementer", ContextID: "c5"},
		{BoltID: "B1", Role: "reviewer", ContextID: "c6"},
	}
	writeWorkflowEvents(t, repo, wf2ID, []workflow.Event{
		makeEvent(1, "workflow_started", base, wf2Start),
		makeEvent(2, "human_decision_reject", base.Add(3*time.Minute), wf2End),
	})

	// Workflow 3: canceled, empty runtime (-> "unknown"), explicit standard profile, 1 bolt, 0 gate evidence
	wf3Start := workflow.WorkflowState{
		ID:                wf3ID,
		Status:            workflow.StatusCanceled,
		Phase:             workflow.PhaseInception,
		Stage:             workflow.StageSpecify,
		DelegationProfile: workflow.DelegationStandard,
		Bolts:             []workflow.Bolt{{ID: "B1"}},
		ExecutionContexts: []workflow.ExecutionContext{
			{BoltID: "B1", Role: "implementer", ContextID: "c7"},
		},
	}
	writeWorkflowEvents(t, repo, wf3ID, []workflow.Event{
		makeEvent(1, "workflow_started", base, wf3Start),
	})

	report, err := QualityReport(repo)
	if err != nil {
		t.Fatalf("QualityReport error = %v", err)
	}

	if report.WorkflowsTotal != 3 {
		t.Errorf("WorkflowsTotal = %d, want 3", report.WorkflowsTotal)
	}
	if report.ByStatus["complete"] != 1 || report.ByStatus["rejected"] != 1 || report.ByStatus["canceled"] != 1 {
		t.Errorf("ByStatus = %+v, want complete=1 rejected=1 canceled=1", report.ByStatus)
	}
	if report.BoltsTotal != 4 {
		t.Errorf("BoltsTotal = %d, want 4", report.BoltsTotal)
	}
	if report.GateEvaluatedBolts != 3 || report.GateFirstPassCount != 2 {
		t.Errorf("Gate first-pass = %d/%d, want 2/3", report.GateFirstPassCount, report.GateEvaluatedBolts)
	}
	if report.GateFirstPassRate == nil || *report.GateFirstPassRate < 66.6 || *report.GateFirstPassRate > 66.7 {
		t.Errorf("GateFirstPassRate = %v, want ~66.67", report.GateFirstPassRate)
	}
	if report.HumanRevisions != 1 || report.HumanRejections != 1 {
		t.Errorf("Human decisions = rev:%d rej:%d, want 1/1", report.HumanRevisions, report.HumanRejections)
	}
	if report.AvgContextsPerBolt == nil || *report.AvgContextsPerBolt != 1.75 {
		t.Errorf("AvgContextsPerBolt = %v, want 1.75", report.AvgContextsPerBolt)
	}

	// Verify runtime breakdown: agy, codex, unknown
	if len(report.ByRuntime) != 3 {
		t.Fatalf("ByRuntime len = %d, want 3: %+v", len(report.ByRuntime), report.ByRuntime)
	}
	if rt := report.ByRuntime["agy"]; rt.Workflows != 1 || rt.Bolts != 2 || rt.Contexts != 4 || rt.HumanRevisions != 1 {
		t.Errorf("ByRuntime[agy] = %+v", rt)
	}
	if rt := report.ByRuntime["codex"]; rt.Workflows != 1 || rt.Bolts != 1 || rt.Contexts != 2 || rt.HumanRejections != 1 {
		t.Errorf("ByRuntime[codex] = %+v", rt)
	}
	if rt := report.ByRuntime["unknown"]; rt.Workflows != 1 || rt.Bolts != 1 || rt.Contexts != 1 {
		t.Errorf("ByRuntime[unknown] = %+v", rt)
	}

	// Verify profile breakdown: lean, standard
	if len(report.ByProfile) != 2 {
		t.Fatalf("ByProfile len = %d, want 2: %+v", len(report.ByProfile), report.ByProfile)
	}
	if p := report.ByProfile["lean"]; p.Workflows != 1 || p.Bolts != 2 || p.Contexts != 4 {
		t.Errorf("ByProfile[lean] = %+v", p)
	}
	if p := report.ByProfile["standard"]; p.Workflows != 2 || p.Bolts != 2 || p.Contexts != 3 {
		t.Errorf("ByProfile[standard] = %+v", p)
	}

	rendered := RenderQualityReport(report)
	for _, want := range []string{"Workflow Quality Report", "Workflows: 3 | Bolts: 4", "Gate first-pass: 2/3", "By runtime:", "By profile:"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("RenderQualityReport missing %q:\n%s", want, rendered)
		}
	}
}

func TestQualityReport_CorruptWorkflowRecordedInGaps(t *testing.T) {
	repo := t.TempDir()
	base := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)

	validID := "wf-000000000000000000000010"
	corruptID := "wf-000000000000000000000011"

	// Valid workflow
	writeWorkflowEvents(t, repo, validID, []workflow.Event{
		makeEvent(1, "workflow_started", base, workflow.WorkflowState{
			ID:      validID,
			Status:  workflow.StatusComplete,
			Runtime: "agy",
			Bolts:   []workflow.Bolt{{ID: "B1"}},
		}),
	})

	// Corrupt workflow
	corruptDir := filepath.Join(repo, ".mya", "workflows", corruptID)
	if err := os.MkdirAll(corruptDir, 0o755); err != nil {
		t.Fatalf("mkdir corrupt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(corruptDir, "events.jsonl"), []byte("{not-json\n"), 0o644); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}

	report, err := QualityReport(repo)
	if err != nil {
		t.Fatalf("QualityReport error = %v, want nil", err)
	}
	if report.WorkflowsTotal != 1 {
		t.Errorf("WorkflowsTotal = %d, want 1", report.WorkflowsTotal)
	}
	if len(report.Gaps) != 1 || !strings.Contains(report.Gaps[0], corruptID) {
		t.Errorf("Gaps = %+v, want gap mentioning %s", report.Gaps, corruptID)
	}
}

func TestRunCLI_AllFlagAndMutualExclusion(t *testing.T) {
	repo := t.TempDir()
	base := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	cliID := "wf-000000000000000000000020"
	writeWorkflowEvents(t, repo, cliID, []workflow.Event{
		makeEvent(1, "workflow_started", base, workflow.WorkflowState{
			ID:      cliID,
			Status:  workflow.StatusComplete,
			Runtime: "agy",
			Bolts:   []workflow.Bolt{{ID: "B1"}},
		}),
	})

	// Text output
	var out, errBuf bytes.Buffer
	code := RunCLI([]string{"--all", "--repo", repo}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("RunCLI(--all) exit = %d, stderr = %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Workflows: 1 | Bolts: 1") {
		t.Errorf("unexpected text output:\n%s", out.String())
	}

	// JSON output
	out.Reset()
	errBuf.Reset()
	code = RunCLI([]string{"--all", "--repo", repo, "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("RunCLI(--all --json) exit = %d, stderr = %s", code, errBuf.String())
	}
	var decoded RepoQualityReport
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("json.Unmarshal failed: %v\nraw: %s", err, out.String())
	}
	if decoded.WorkflowsTotal != 1 || decoded.BoltsTotal != 1 {
		t.Errorf("decoded = %+v, want workflows=1 bolts=1", decoded)
	}

	// Mutual exclusion checks
	conflicts := [][]string{
		{"--all", "--workflow", "wf-cli"},
		{"--all", "--agents", `{"Planner":"c1"}`},
		{"--all", "--audit", "a.jsonl"},
		{"--all", "--labels", "l.jsonl"},
		{"--all", "--token-map", "{}"},
		{"--all", "--brain-dir", "/tmp"},
		{"--all", "--task", "123"},
		{"--all", "--issue", "123"},
		{"--all", "--markdown"},
	}
	for _, args := range conflicts {
		out.Reset()
		errBuf.Reset()
		if got := RunCLI(args, &out, &errBuf); got != 1 {
			t.Errorf("RunCLI(%v) exit = %d, want 1", args, got)
		}
		if errBuf.Len() == 0 {
			t.Errorf("RunCLI(%v) expected error message on stderr", args)
		}
	}
}

func TestQualityReport_ReviewReworkAndFindings(t *testing.T) {
	base := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	report := RepoQualityReport{
		ByStatus:  make(map[string]int),
		ByRuntime: make(map[string]GroupQualityMetrics),
		ByProfile: make(map[string]GroupQualityMetrics),
		Gaps:      []string{},
	}

	s1 := workflow.WorkflowState{
		ID:                "wf-000000000000000000000099",
		Status:            workflow.StatusActive,
		Phase:             workflow.PhaseConstruction,
		Stage:             workflow.StageReview,
		Runtime:           "agy",
		DelegationProfile: workflow.DelegationLean,
		Bolts:             []workflow.Bolt{{ID: "B1"}, {ID: "B2"}},
	}
	s2 := s1
	s2.Stage = workflow.StageImplement
	s2.Findings = []string{"missing nil check", "missing edge test", "stage requested revision without diagnostic details"}
	s3 := s2
	s3.Stage = workflow.StageReview
	s4 := s3
	s4.Stage = workflow.StageImplement
	s4.Findings = []string{"race condition in handler"}
	s4.Status = workflow.StatusComplete

	report.accumulateWorkflow([]workflow.Event{
		makeEvent(1, "workflow_started", base, s1),
		makeEvent(2, "stage_needs_revision", base.Add(time.Minute), s2),
		makeEvent(3, "stage_reported", base.Add(2*time.Minute), s3),
		makeEvent(4, "stage_reported", base.Add(3*time.Minute), s4),
	})

	if report.ReviewReworkCount != 2 {
		t.Errorf("ReviewReworkCount = %d, want 2", report.ReviewReworkCount)
	}
	if report.TotalFindings != 3 {
		t.Errorf("TotalFindings = %d, want 3", report.TotalFindings)
	}
	if report.ByRuntime["agy"].ReviewRework != 2 {
		t.Errorf("ByRuntime[agy].ReviewRework = %d, want 2", report.ByRuntime["agy"].ReviewRework)
	}
	if report.ByProfile["lean"].ReviewRework != 2 {
		t.Errorf("ByProfile[lean].ReviewRework = %d, want 2", report.ByProfile["lean"].ReviewRework)
	}
}
