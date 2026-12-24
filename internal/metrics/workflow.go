package metrics

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/VitorJacom/my-agents/internal/audit"
	"github.com/VitorJacom/my-agents/internal/workflow"
)

type BoltMetrics struct {
	Rework   int `json:"rework"`
	Findings int `json:"findings"`
}

type Report struct {
	WorkflowID          string                      `json:"workflow_id"`
	Source              string                      `json:"source"`
	Status              string                      `json:"status"`
	TotalSeconds        *float64                    `json:"total_seconds"`
	ApprovalWaitSeconds *float64                    `json:"approval_wait_seconds"`
	PhaseSeconds        map[string]float64          `json:"phase_seconds"`
	Interventions       *int                        `json:"interventions"`
	Bolts               map[string]BoltMetrics      `json:"bolts"`
	Labeled             *int                        `json:"labeled"`
	FalsePositives      *int                        `json:"false_positives"`
	Gaps                []string                    `json:"gaps"`
	Contexts            []workflow.ExecutionContext `json:"-"`
}

// WorkflowReport measures elapsed time through the last recorded event.
// Audit data is optional and requires both sources to be explicitly supplied.
func WorkflowReport(repoDir, workflowID, auditPath, labelsPath string) (Report, error) {
	report := Report{WorkflowID: workflowID, Source: "events.jsonl", Gaps: []string{}}
	if (auditPath == "") != (labelsPath == "") {
		return Report{}, fmt.Errorf("metrics: audit and labels paths are required together")
	}
	engine, err := workflow.Open(repoDir)
	if err != nil {
		return Report{}, err
	}
	events, err := engine.Events(workflowID)
	switch {
	case errors.Is(err, workflow.ErrCorruptState), errors.Is(err, workflow.ErrUnsupportedSchema), errors.Is(err, workflow.ErrDuplicateContext):
		report.Gaps = append(report.Gaps, "workflow history unavailable or incomplete")
	case err != nil:
		return Report{}, err
	default:
		report.summarize(events)
	}
	if auditPath != "" {
		if err := report.readLabels(repoDir, auditPath, labelsPath); err != nil {
			return Report{}, err
		}
	}
	if report.Labeled == nil {
		report.Gaps = append(report.Gaps, "no attributable audit labels")
	}
	return report, nil
}

func (r *Report) readLabels(repo, auditPath, labelsPath string) error {
	log, err := OpenSource(repo, auditPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer log.Close()
	labels, err := OpenSource(repo, labelsPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer labels.Close()
	count, fp, err := audit.WorkflowLabels(log, labels, r.WorkflowID)
	if err != nil {
		return fmt.Errorf("metrics: cannot read audit log")
	}
	if count > 0 {
		r.Labeled, r.FalsePositives = &count, &fp
	}
	return nil
}

func (r *Report) summarize(events []workflow.Event) {
	first, last := events[0], events[len(events)-1]
	if first.Type != "workflow_started" {
		r.Gaps = append(r.Gaps, "missing workflow start")
		return
	}
	r.Status = string(last.State.Status)
	r.Contexts = last.State.ExecutionContexts
	r.Bolts = make(map[string]BoltMetrics)
	decisions := make(map[string]bool)
	phases := make(map[string]time.Duration)
	var wait time.Duration
	validTime := !first.At.IsZero()
	for i, event := range events {
		for _, bolt := range event.State.Bolts {
			if _, seen := r.Bolts[bolt.ID]; !seen {
				r.Bolts[bolt.ID] = BoltMetrics{}
			}
		}
		if i == 0 {
			continue
		}
		prev := events[i-1].State
		elapsed := event.At.Sub(events[i-1].At)
		if elapsed < 0 || event.At.IsZero() {
			validTime = false
		}
		phases[string(prev.Phase)] += elapsed
		if prev.PendingApproval != nil {
			wait += elapsed
		}
		switch event.Type {
		case "human_decision_approve", "human_decision_revise", "human_decision_reject":
			if prev.PendingApproval == nil {
				r.Gaps = append(r.Gaps, "missing approval request")
				r.Bolts = nil
				return
			}
			id := prev.PendingApproval.EventID
			if !decisions[id] && event.Type == "human_decision_revise" && event.State.Stage == workflow.StageImplement {
				r.recordReturn(prev, event)
			}
			decisions[id] = true
		case "stage_failed", "stage_needs_revision", "gate_evidence_recorded":
			if event.State.Stage == workflow.StageImplement {
				r.recordReturn(prev, event)
			}
		case "stage_reported":
			if event.State.Stage == workflow.StageImplement && (prev.Stage == workflow.StageVerify || prev.Stage == workflow.StageReview) {
				r.recordReturn(prev, event)
			}
		}
	}
	count := len(decisions)
	r.Interventions = &count
	if !validTime {
		r.Gaps = append(r.Gaps, "missing or non-monotonic event timestamps")
		return
	}
	total, approval := last.At.Sub(first.At).Seconds(), wait.Seconds()
	r.TotalSeconds, r.ApprovalWaitSeconds = &total, &approval
	r.PhaseSeconds = make(map[string]float64)
	for phase, elapsed := range phases {
		r.PhaseSeconds[phase] = elapsed.Seconds()
	}
}

func (r *Report) recordReturn(prev workflow.WorkflowState, event workflow.Event) {
	state := event.State
	if state.BoltIndex >= len(state.Bolts) {
		return
	}
	id := state.Bolts[state.BoltIndex].ID
	// A parallel implementer can report a different Bolt from the active index.
	if n := len(state.ExecutionContexts); n > len(prev.ExecutionContexts) {
		id = state.ExecutionContexts[n-1].BoltID
	}
	bolt := r.Bolts[id]
	bolt.Rework++
	if event.Type != "human_decision_revise" && event.Type != "gate_evidence_recorded" {
		for _, finding := range state.Findings {
			if finding != "stage requested revision without diagnostic details" && finding != "stage reported failure without diagnostic details" {
				bolt.Findings++
			}
		}
	}
	r.Bolts[id] = bolt
}
