package metrics

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestWorkflowReportReadOnly(t *testing.T) {
	repo := t.TempDir()
	engine, err := workflow.Open(repo)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Unix(100, 0)
	state, _, err := engine.Start(workflow.StartRequest{Scope: workflow.ScopeQuick, Intent: "private"}, start)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageInitialize, Outcome: workflow.ResultComplete}, start.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Cancel(state.ID, "private", start.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(repo, ".mya", "workflows", state.ID)
	snapshot := filepath.Join(dir, "state.json")
	log := filepath.Join(dir, "events.jsonl")
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	if err := os.WriteFile(log, []byte(strings.Join(lines[:2], "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	report, err := WorkflowReport(repo, state.ID, "", "")
	if err != nil || report.TotalSeconds != nil || report.Interventions != nil || len(report.Gaps) == 0 {
		t.Fatalf("missing suffix: %+v, %v", report, err)
	}
	if err := os.WriteFile(log, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(snapshot); err != nil {
		t.Fatal(err)
	}
	report, err = WorkflowReport(repo, state.ID, "", "")
	if err != nil || report.TotalSeconds == nil || *report.TotalSeconds != 5 || report.PhaseSeconds["initialization"] != 2 || report.PhaseSeconds["inception"] != 3 || report.Labeled != nil {
		t.Fatalf("report: %+v, %v", report, err)
	}
	if _, err := os.Stat(snapshot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot recreated: %v", err)
	}
	if err := os.WriteFile(log, []byte(lines[0]+"\n"+lines[2]+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	report, err = WorkflowReport(repo, state.ID, "", "")
	if err != nil || report.TotalSeconds != nil || report.Bolts != nil || len(report.Gaps) == 0 {
		t.Fatalf("missing event: %+v, %v", report, err)
	}
	if _, err := WorkflowReport(repo, "../outside", "", ""); !errors.Is(err, workflow.ErrInvalidRequest) {
		t.Fatalf("invalid ID: %v", err)
	}
}

func TestWorkflowReportRejectsSymlinks(t *testing.T) {
	for _, name := range []string{"events.jsonl", "state.json", "workflow directory", "workflows", ".mya"} {
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir()
			engine, err := workflow.Open(repo)
			if err != nil {
				t.Fatal(err)
			}
			state, _, err := engine.Start(workflow.StartRequest{Scope: workflow.ScopeQuick, Intent: "private"}, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(repo, ".mya", "workflows", state.ID)
			path := filepath.Join(dir, name)
			switch name {
			case "workflow directory":
				path = dir
			case "workflows":
				path = filepath.Dir(dir)
			case ".mya":
				path = filepath.Join(repo, name)
			}
			target := filepath.Join(repo, "target")
			if err := os.Rename(path, target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
			report, err := WorkflowReport(repo, state.ID, "", "")
			if err != nil || report.TotalSeconds != nil || len(report.Gaps) == 0 {
				t.Fatalf("symlinked history: %+v, %v", report, err)
			}
			if link, err := os.Readlink(path); err != nil || link != target {
				t.Fatalf("symlink changed: %q, %v", link, err)
			}
		})
	}
}

func TestWorkflowReportDecisionsAndReturns(t *testing.T) {
	state := workflow.WorkflowState{Phase: workflow.PhaseInitialization}
	var events []workflow.Event
	add := func(kind string) {
		events = append(events, workflow.Event{Type: kind, At: time.Unix(int64(len(events)), 0), State: state})
	}
	add("workflow_started")
	state.Phase = workflow.PhaseInception
	state.PendingApproval = &workflow.ApprovalRequest{EventID: "first"}
	add("approval_requested")
	state.Decisions = []workflow.HumanDecision{{EventID: "first"}, {EventID: "first"}}
	state.Phase = workflow.PhaseConstruction
	state.Bolts = []workflow.Bolt{{ID: "B1"}, {ID: "B2"}}
	state.PendingApproval = &workflow.ApprovalRequest{EventID: "second"}
	add("human_decision_approve")
	state.PendingApproval = nil
	state.Stage = workflow.StageImplement
	add("human_decision_approve")
	state.ExecutionContexts = []workflow.ExecutionContext{{BoltID: "B2"}}
	state.Findings = []string{"first", "second"}
	add("stage_needs_revision")
	add("stage_reported")
	state.Stage = workflow.StageVerify
	add("stage_reported")
	state.Stage = workflow.StageImplement
	state.Findings = []string{"third"}
	add("stage_reported")
	state.Stage = workflow.StageReview
	state.PendingApproval = &workflow.ApprovalRequest{EventID: "third"}
	add("approval_requested")
	state.Stage = workflow.StageImplement
	state.PendingApproval = nil
	add("human_decision_revise")
	var report Report
	report.summarize(events)
	if *report.Interventions != 3 || *report.ApprovalWaitSeconds != 3 || *report.TotalSeconds != 9 || report.PhaseSeconds["construction"] != 7 {
		t.Fatalf("unexpected timing or decisions: %+v", report)
	}
	if report.Bolts["B1"] != (BoltMetrics{Rework: 2, Findings: 1}) || report.Bolts["B2"] != (BoltMetrics{Rework: 1, Findings: 2}) {
		t.Fatalf("unexpected Bolt totals: %+v", report.Bolts)
	}
	events[1].At = time.Time{}
	report = Report{}
	report.summarize(events)
	if report.TotalSeconds != nil || report.ApprovalWaitSeconds != nil || report.PhaseSeconds != nil || *report.Interventions != 3 {
		t.Fatalf("missing timestamp: %+v", report)
	}
}

func TestWorkflowReportAuditLabels(t *testing.T) {
	repo := t.TempDir()
	engine, err := workflow.Open(repo)
	if err != nil {
		t.Fatal(err)
	}
	state, _, err := engine.Start(workflow.StartRequest{Scope: workflow.ScopeQuick, Intent: "private"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var log, labels strings.Builder
	for _, timestamp := range []string{"a", "a", "b", "c", "d"} {
		id := state.ID
		if timestamp == "d" {
			id = "other"
		}
		fmt.Fprintf(&log, "{\"timestamp\":%q,\"workflow_id\":%q}\n", timestamp, id)
		hash := sha256.Sum256([]byte(timestamp + "||||||"))
		fmt.Fprintf(&labels, "{\"entry_id\":%q,\"label\":\"fp\"}\n", fmt.Sprintf("%x", hash[:5]))
	}
	log.WriteString("{\"timestamp\":\"c\",\"workflow_id\":\"other\"}\n")
	hash := sha256.Sum256([]byte("b||||||"))
	fmt.Fprintf(&labels, "{\"entry_id\":%q,\"label\":\"tp\"}\n", fmt.Sprintf("%x", hash[:5]))
	for path, content := range map[string]string{"audit.jsonl": log.String(), "labels.jsonl": labels.String()} {
		if err := os.WriteFile(filepath.Join(repo, path), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	report, err := WorkflowReport(repo, state.ID, "audit.jsonl", "labels.jsonl")
	if err != nil || report.Labeled == nil || *report.Labeled != 2 || *report.FalsePositives != 1 {
		t.Fatalf("labels: %+v, %v", report, err)
	}
	report, err = WorkflowReport(repo, state.ID, "audit.jsonl", "missing.jsonl")
	if err != nil || report.Labeled != nil || report.FalsePositives != nil {
		t.Fatalf("missing labels: %+v, %v", report, err)
	}
	if _, err := WorkflowReport(repo, state.ID, "audit.jsonl", ""); err == nil {
		t.Fatal("accepted unpaired source")
	}
}
