package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestWorkflowMetricsCLI(t *testing.T) {
	t.Setenv("MYA_DEV_MODE", "")
	t.Setenv("MYA_BRAIN_DIR", t.TempDir())
	repo := t.TempDir()
	store, err := workflow.NewStore(repo)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	state := workflow.WorkflowState{
		ID: "wf-0123456789abcdef01234567", Intent: "private intent", Scope: workflow.ScopeQuick,
		Stage: workflow.StageInitialize, Phase: workflow.PhaseInitialization, Status: workflow.StatusActive,
		CreatedAt: now, Bolts: []workflow.Bolt{{ID: "B1"}, {ID: "B2\n\x1b[2J"}},
		ExecutionContexts: []workflow.ExecutionContext{
			{BoltID: "B1", Role: "implementer", ContextID: "worker1"},
			{BoltID: "B1", Role: "reviewer", ContextID: "worker2"},
		},
	}
	if err := store.Commit(state, "workflow_started", now); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"mapping.json":     `{"worker1":{"runtime":"agy","path":"agy.jsonl"},"worker2":{"runtime":"codex","path":"codex.jsonl"}}`,
		"agy.jsonl":        `{"conversation_id":"worker1","input_tokens":10,"output_tokens":2,"cache_read_tokens":1,"text":"private transcript"}`,
		"codex.jsonl":      `{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":20,"output_tokens":3,"cached_input_tokens":2,"total_tokens":23}}}}`,
		".mya/audit.jsonl": `{"workflow_id":"wf-0123456789abcdef01234567","decision":"block"}`,
	} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	auditLog, _ := dispatchCoverageCLI(t, 0, "audit", "tail", "--repo", repo, "--json")
	var entries []struct{ ID string }
	if err := json.Unmarshal([]byte(auditLog), &entries); err != nil || len(entries) != 1 {
		t.Fatalf("unexpected audit log %s: %v", auditLog, err)
	}
	dispatchCoverageCLI(t, 0, "audit", "label", entries[0].ID, "fp", "--repo", repo)
	snapshot := filepath.Join(repo, ".mya", "workflows", state.ID, "state.json")
	if err := os.Remove(snapshot); err != nil {
		t.Fatal(err)
	}
	args := []string{"metrics", "--workflow", state.ID, "--repo", repo}
	out, _ := dispatchCoverageCLI(t, 0, args...)
	if !strings.Contains(out, `Bolt B2\n\x1b[2J | devoluções`) || strings.Contains(out, "\x1b") {
		t.Fatalf("unsafe Bolt ID in workflow report %q", out)
	}
	if !strings.Contains(out, state.ID) || !strings.Contains(out, "Tokens indisponíveis") || strings.Contains(out, "private") {
		t.Fatal(out)
	}
	out, _ = dispatchCoverageCLI(t, 0, append(args, "--json")...)
	var report struct {
		ID     string                     `json:"workflow_id"`
		Bolts  map[string]json.RawMessage `json:"bolts"`
		Tokens *struct {
			Total int `json:"total_tokens"`
		} `json:"tokens"`
		Labeled        *int `json:"labeled"`
		FalsePositives *int `json:"false_positives"`
		Gaps           []string
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil || report.ID != state.ID || report.Tokens != nil || report.Labeled != nil || len(report.Gaps) == 0 {
		t.Fatalf("unexpected report %s: %v", out, err)
	}
	if _, ok := report.Bolts[state.Bolts[1].ID]; !ok {
		t.Fatalf("missing original Bolt ID in JSON report %q", out)
	}
	linked := append(args, "--token-map", "mapping.json", "--audit", ".mya/audit.jsonl", "--labels", ".mya/audit-labels.jsonl")
	out, _ = dispatchCoverageCLI(t, 0, append(linked, "--json")...)
	if err := json.Unmarshal([]byte(out), &report); err != nil || report.Tokens == nil || report.Tokens.Total != 35 ||
		report.Labeled == nil || *report.Labeled != 1 || report.FalsePositives == nil || *report.FalsePositives != 1 || strings.Contains(out, "private") {
		t.Fatalf("unexpected linked report %s: %v", out, err)
	}
	out, _ = dispatchCoverageCLI(t, 0, linked...)
	if !strings.Contains(out, "total 35") || !strings.Contains(out, "falsos positivos 1") || strings.Contains(out, "private") {
		t.Fatal(out)
	}
	if _, err := os.Stat(snapshot); !os.IsNotExist(err) {
		t.Fatalf("workflow metrics repaired the snapshot: %v", err)
	}
}

func TestWorkflowMetricsCLIRejectsMixedModes(t *testing.T) {
	t.Setenv("MYA_DEV_MODE", "")
	for _, flags := range [][]string{
		{"--workflow", "id", "--agents", "{}"},
		{"--workflow", "id", "--markdown=false"},
		{"--workflow", "id", "--brain-dir", "."},
		{"--agents", "{}", "--json"},
		{"--workflow", "id", "--audit", "audit.jsonl"},
		{"--workflow", "id", "--labels", "labels.jsonl"},
		{"--workflow", ""},
		{"--workflow", "../outside", "--repo", t.TempDir()},
	} {
		out, stderr := dispatchCoverageCLI(t, 1, append([]string{"metrics"}, flags...)...)
		if out != "" || stderr == "" {
			t.Fatalf("flags %v: stdout=%q stderr=%q", flags, out, stderr)
		}
	}
}
