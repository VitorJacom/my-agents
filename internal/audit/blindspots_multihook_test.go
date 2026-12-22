package audit

import "testing"

func TestAnalyzeBlindspotsMultiHookDeduplication(t *testing.T) {
	entries := []Entry{
		{
			Timestamp: "2026-12-22T05:00:00.100Z",
			Event:     "guard",
			Runtime:   "codex",
			CWD:       "/repo",
			ToolName:  "bash",
			Target:    "git push origin main",
			Decision:  "block",
			Rule:      "command-safety",
		},
		{
			Timestamp: "2026-12-22T05:00:00.112Z",
			Event:     "guard",
			Runtime:   "codex",
			CWD:       "/repo",
			ToolName:  "bash",
			Target:    "git push origin main",
			Decision:  "allow",
			Rule:      "golden-rule",
		},
		{
			Timestamp: "2026-12-22T05:00:10.000Z",
			Event:     "guard",
			Runtime:   "codex",
			CWD:       "/repo",
			ToolName:  "bash",
			Target:    "git push origin main",
			Decision:  "allow",
			Rule:      "golden-rule",
		},
		{
			Timestamp: "2026-12-22T05:01:00.000Z",
			Event:     "guard",
			Runtime:   "agy",
			CWD:       "/repo",
			ToolName:  "run_command",
			Target:    "git reset --hard HEAD",
			Decision:  "allow",
			Rule:      "workflow-command",
		},
	}

	rep := analyzeBlindspots(entries, nil)
	if rep.TotalEvaluated != 3 || rep.AllowedCount != 3 {
		t.Fatalf("expected counts unchanged (total=3 allowed=3), got total=%d allowed=%d", rep.TotalEvaluated, rep.AllowedCount)
	}
	if len(rep.SuspiciousAllows) != 2 {
		t.Fatalf("expected 2 suspicious allows (10s-later allow and unblocked git reset), got %d: %+v", len(rep.SuspiciousAllows), rep.SuspiciousAllows)
	}
	if rep.SuspiciousAllows[0].Timestamp != "2026-12-22T05:00:10.000Z" {
		t.Fatalf("expected >2s later allow to remain suspicious, got %+v", rep.SuspiciousAllows[0])
	}
	if rep.SuspiciousAllows[1].Target != "git reset --hard HEAD" {
		t.Fatalf("expected unblocked git reset to remain suspicious, got %+v", rep.SuspiciousAllows[1])
	}
}
