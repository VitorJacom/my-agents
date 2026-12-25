package metrics

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

// GroupQualityMetrics holds aggregate quality indicators for a runtime or delegation profile.
type GroupQualityMetrics struct {
	Workflows          int      `json:"workflows"`
	Bolts              int      `json:"bolts"`
	Contexts           int      `json:"contexts"`
	AvgContextsPerBolt *float64 `json:"avg_contexts_per_bolt"`
	ReviewRework       int      `json:"review_rework"`
	HumanRevisions     int      `json:"human_revisions"`
	HumanRejections    int      `json:"human_rejections"`
}

// RepoQualityReport aggregates engineering quality indicators across all local workflows.
type RepoQualityReport struct {
	WorkflowsTotal     int                            `json:"workflows_total"`
	ByStatus           map[string]int                 `json:"by_status"`
	BoltsTotal         int                            `json:"bolts_total"`
	GateEvaluatedBolts int                            `json:"gate_evaluated_bolts"`
	GateFirstPassCount int                            `json:"gate_first_pass_count"`
	GateFirstPassRate  *float64                       `json:"gate_first_pass_rate"`
	ReviewReworkCount  int                            `json:"review_rework_count"`
	TotalFindings      int                            `json:"total_findings"`
	AvgFindingsPerBolt *float64                       `json:"avg_findings_per_bolt"`
	HumanRevisions     int                            `json:"human_revisions"`
	HumanRejections    int                            `json:"human_rejections"`
	AvgContextsPerBolt *float64                       `json:"avg_contexts_per_bolt"`
	ByRuntime          map[string]GroupQualityMetrics `json:"by_runtime"`
	ByProfile          map[string]GroupQualityMetrics `json:"by_profile"`
	Gaps               []string                       `json:"gaps"`
}

// QualityReport scans .mya/workflows/*/events.jsonl under repoDir on demand
// and computes aggregate workflow quality indicators.
func QualityReport(repoDir string) (RepoQualityReport, error) {
	report := RepoQualityReport{
		ByStatus:  make(map[string]int),
		ByRuntime: make(map[string]GroupQualityMetrics),
		ByProfile: make(map[string]GroupQualityMetrics),
		Gaps:      []string{},
	}

	engine, err := workflow.Open(repoDir)
	if err != nil {
		return RepoQualityReport{}, err
	}

	workflowsDir := filepath.Join(repoDir, ".mya", "workflows")
	entries, err := os.ReadDir(workflowsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			report.Gaps = append(report.Gaps, "no workflows found in .mya/workflows")
			return report, nil
		}
		return RepoQualityReport{}, fmt.Errorf("metrics: read workflows directory: %w", err)
	}

	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		ids = append(ids, entry.Name())
	}
	sort.Strings(ids)

	if len(ids) == 0 {
		report.Gaps = append(report.Gaps, "no workflows found in .mya/workflows")
		return report, nil
	}

	totalContexts := 0
	for _, id := range ids {
		events, err := engine.Events(id)
		if err != nil {
			if errors.Is(err, workflow.ErrInvalidRequest) {
				continue
			}
			report.Gaps = append(report.Gaps, fmt.Sprintf("workflow %s: %v", id, err))
			continue
		}
		if len(events) == 0 {
			report.Gaps = append(report.Gaps, fmt.Sprintf("workflow %s: empty event log", id))
			continue
		}
		totalContexts += report.accumulateWorkflow(events)
	}

	if report.WorkflowsTotal == 0 && len(report.Gaps) == 0 {
		report.Gaps = append(report.Gaps, "no workflows found in .mya/workflows")
		return report, nil
	}

	if report.GateEvaluatedBolts > 0 {
		rate := float64(report.GateFirstPassCount) / float64(report.GateEvaluatedBolts) * 100
		report.GateFirstPassRate = &rate
	}
	if report.BoltsTotal > 0 {
		avgFindings := float64(report.TotalFindings) / float64(report.BoltsTotal)
		report.AvgFindingsPerBolt = &avgFindings
		avgContexts := float64(totalContexts) / float64(report.BoltsTotal)
		report.AvgContextsPerBolt = &avgContexts
	}

	finalizeGroupMetrics(report.ByRuntime)
	finalizeGroupMetrics(report.ByProfile)

	return report, nil
}

func (r *RepoQualityReport) accumulateWorkflow(events []workflow.Event) int {
	last := events[len(events)-1].State
	r.WorkflowsTotal++

	status := string(last.Status)
	if status == "" {
		status = "unknown"
	}
	r.ByStatus[status]++

	boltsCount := len(last.Bolts)
	contextsCount := len(last.ExecutionContexts)
	r.BoltsTotal += boltsCount

	// Track first verified contract-integration evidence per Bolt in chronological order.
	firstGateVerdict := make(map[string]string)
	reviewRework := 0
	findings := 0

	for i, event := range events {
		for _, ev := range event.State.Evidence {
			if ev.Gate != "contract-integration" || ev.VerificationStatus != "verified" || ev.BoltID == "" {
				continue
			}
			if _, seen := firstGateVerdict[ev.BoltID]; !seen {
				firstGateVerdict[ev.BoltID] = ev.Verdict
			}
		}

		if i == 0 {
			continue
		}
		prev := events[i-1].State

		if prev.Stage == workflow.StageReview &&
			(event.Type == "stage_needs_revision" ||
				((event.Type == "stage_reported" || event.Type == "stage_failed") && event.State.Stage == workflow.StageImplement)) {
			reviewRework++
		}

		isReturn := false
		switch event.Type {
		case "stage_failed", "stage_needs_revision":
			if event.State.Stage == workflow.StageImplement {
				isReturn = true
			}
		case "stage_reported":
			if event.State.Stage == workflow.StageImplement && (prev.Stage == workflow.StageVerify || prev.Stage == workflow.StageReview) {
				isReturn = true
			}
		}
		if isReturn {
			for _, finding := range event.State.Findings {
				if finding != "stage requested revision without diagnostic details" &&
					finding != "stage reported failure without diagnostic details" {
					findings++
				}
			}
		}
	}

	for _, verdict := range firstGateVerdict {
		r.GateEvaluatedBolts++
		if verdict == "PASS" {
			r.GateFirstPassCount++
		}
	}

	revisions := 0
	rejections := 0
	for _, d := range last.Decisions {
		switch d.Kind {
		case workflow.DecisionRevise:
			revisions++
		case workflow.DecisionReject:
			rejections++
		}
	}

	r.ReviewReworkCount += reviewRework
	r.TotalFindings += findings
	r.HumanRevisions += revisions
	r.HumanRejections += rejections

	runtimeKey := strings.TrimSpace(last.Runtime)
	if runtimeKey == "" {
		runtimeKey = "unknown"
	}
	rt := r.ByRuntime[runtimeKey]
	rt.Workflows++
	rt.Bolts += boltsCount
	rt.Contexts += contextsCount
	rt.ReviewRework += reviewRework
	rt.HumanRevisions += revisions
	rt.HumanRejections += rejections
	r.ByRuntime[runtimeKey] = rt

	profileKey := strings.TrimSpace(string(last.DelegationProfile))
	if profileKey == "" {
		profileKey = string(workflow.DelegationStandard)
	}
	prof := r.ByProfile[profileKey]
	prof.Workflows++
	prof.Bolts += boltsCount
	prof.Contexts += contextsCount
	prof.ReviewRework += reviewRework
	prof.HumanRevisions += revisions
	prof.HumanRejections += rejections
	r.ByProfile[profileKey] = prof

	return contextsCount
}

func finalizeGroupMetrics(groups map[string]GroupQualityMetrics) {
	for key, group := range groups {
		if group.Bolts > 0 {
			avg := float64(group.Contexts) / float64(group.Bolts)
			group.AvgContextsPerBolt = &avg
		}
		groups[key] = group
	}
}

func formatFloatPtr(v *float64, suffix string) string {
	if v == nil {
		return "n/a"
	}
	return fmt.Sprintf("%.1f%s", *v, suffix)
}

// RenderQualityReport formats a RepoQualityReport as human-readable text.
func RenderQualityReport(r RepoQualityReport) string {
	var out strings.Builder
	fmt.Fprintf(&out, "Workflow Quality Report\n")
	fmt.Fprintf(&out, "Workflows: %d | Bolts: %d\n", r.WorkflowsTotal, r.BoltsTotal)

	if len(r.ByStatus) > 0 {
		parts := make([]string, 0, len(r.ByStatus))
		for _, status := range metricKeys(r.ByStatus) {
			parts = append(parts, fmt.Sprintf("%s=%d", workflowText(status), r.ByStatus[status]))
		}
		fmt.Fprintf(&out, "Status: %s\n", strings.Join(parts, ", "))
	}

	fmt.Fprintf(&out, "Gate first-pass: %d/%d (%s)\n",
		r.GateFirstPassCount, r.GateEvaluatedBolts, formatFloatPtr(r.GateFirstPassRate, "%"))
	fmt.Fprintf(&out, "Review rework: %d | Findings: %d (avg/bolt: %s)\n",
		r.ReviewReworkCount, r.TotalFindings, formatFloatPtr(r.AvgFindingsPerBolt, ""))
	fmt.Fprintf(&out, "Human decisions: revisions=%d, rejections=%d\n",
		r.HumanRevisions, r.HumanRejections)
	fmt.Fprintf(&out, "Avg contexts/bolt: %s\n", formatFloatPtr(r.AvgContextsPerBolt, ""))

	if len(r.ByRuntime) > 0 {
		fmt.Fprintln(&out, "By runtime:")
		for _, key := range metricKeys(r.ByRuntime) {
			g := r.ByRuntime[key]
			fmt.Fprintf(&out, "  %s: workflows=%d bolts=%d contexts=%d avg_contexts/bolt=%s review_rework=%d revisions=%d rejections=%d\n",
				workflowText(key), g.Workflows, g.Bolts, g.Contexts,
				formatFloatPtr(g.AvgContextsPerBolt, ""), g.ReviewRework, g.HumanRevisions, g.HumanRejections)
		}
	}

	if len(r.ByProfile) > 0 {
		fmt.Fprintln(&out, "By profile:")
		for _, key := range metricKeys(r.ByProfile) {
			g := r.ByProfile[key]
			fmt.Fprintf(&out, "  %s: workflows=%d bolts=%d contexts=%d avg_contexts/bolt=%s review_rework=%d revisions=%d rejections=%d\n",
				workflowText(key), g.Workflows, g.Bolts, g.Contexts,
				formatFloatPtr(g.AvgContextsPerBolt, ""), g.ReviewRework, g.HumanRevisions, g.HumanRejections)
		}
	}

	for _, gap := range r.Gaps {
		fmt.Fprintf(&out, "Gap: %s\n", workflowText(gap))
	}

	return out.String()
}
