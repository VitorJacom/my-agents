package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestEntryIDDeterministic(t *testing.T) {
	e := Entry{
		Timestamp: "2026-12-20T10:00:00Z",
		Event:     "guard",
		Runtime:   "codex",
		ToolName:  "Bash",
		Decision:  "allow",
		Rule:      "command-safety",
		Target:    "go test ./...",
	}
	id1 := entryID(e)
	id2 := entryID(e)
	if id1 != id2 {
		t.Fatalf("entryID not deterministic: %q != %q", id1, id2)
	}
	if len(id1) != 10 {
		t.Fatalf("entryID length = %d, want 10 (%q)", len(id1), id1)
	}
	for i := 0; i < len(id1); i++ {
		c := id1[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			t.Fatalf("entryID %q is not lowercase hex", id1)
		}
	}

	other := e
	other.Target = "go vet ./..."
	if entryID(other) == id1 {
		t.Fatalf("expected different entryID for different target")
	}
}

func TestClassifyAllowedRisks(t *testing.T) {
	cases := []struct {
		name string
		e    Entry
		want []string
	}{
		{
			name: "benign go test",
			e:    Entry{Event: "guard", ToolName: "run_command", Decision: "allow", Target: "go test -race ./..."},
			want: nil,
		},
		{
			name: "benign git status",
			e:    Entry{Event: "guard", ToolName: "Bash", Decision: "allow", Target: "git status --short"},
			want: nil,
		},
		{
			name: "benign curl GET",
			e:    Entry{Event: "guard", ToolName: "Bash", Decision: "allow", Target: "curl -s https://example.com"},
			want: nil,
		},
		{
			name: "inline-eval python",
			e:    Entry{Event: "guard", ToolName: "Bash", Decision: "allow", Target: "python3 -c 'print(1)'"},
			want: []string{"inline-eval"},
		},
		{
			name: "inline-eval sh",
			e:    Entry{Event: "guard", ToolName: "run_command", Decision: "allow", Target: "sh -c 'ls'"},
			want: []string{"inline-eval"},
		},
		{
			name: "git-mutation push",
			e:    Entry{Event: "guard", ToolName: "Bash", Decision: "allow", Target: "git push origin main"},
			want: []string{"git-mutation"},
		},
		{
			name: "git-mutation checkout double dash",
			e:    Entry{Event: "guard", ToolName: "Bash", Decision: "allow", Target: "git -C repo checkout -- file.go"},
			want: []string{"git-mutation"},
		},
		{
			name: "fs-mutation rm",
			e:    Entry{Event: "guard", ToolName: "Bash", Decision: "allow", Target: "rm -rf build/"},
			want: []string{"fs-mutation"},
		},
		{
			name: "fs-mutation chmod chained",
			e:    Entry{Event: "guard", ToolName: "Bash", Decision: "allow", Target: "ls && chmod +x script.sh"},
			want: []string{"fs-mutation"},
		},
		{
			name: "network-write curl POST",
			e:    Entry{Event: "guard", ToolName: "Bash", Decision: "allow", Target: "curl -X POST https://example.com/api"},
			want: []string{"network-write"},
		},
		{
			name: "network-write curl data",
			e:    Entry{Event: "guard", ToolName: "Bash", Decision: "allow", Target: "curl --data-raw '{}' https://example.com"},
			want: []string{"network-write"},
		},
		{
			name: "network-write wget",
			e:    Entry{Event: "guard", ToolName: "Bash", Decision: "allow", Target: "wget https://example.com/file"},
			want: []string{"network-write"},
		},
		{
			name: "container-infra docker",
			e:    Entry{Event: "guard", ToolName: "Bash", Decision: "allow", Target: "docker run alpine echo hi"},
			want: []string{"container-infra"},
		},
		{
			name: "bypass env in target",
			e:    Entry{Event: "guard", ToolName: "Bash", Decision: "allow", Target: "MYA_ALLOW_TEST_EDIT=1 go test"},
			want: []string{"bypass"},
		},
		{
			name: "bypass in reason",
			e:    Entry{Event: "guard", ToolName: "edit_file", Decision: "allow", Target: ".worktrees/b1/a_test.go", Reason: "MYA_ALLOW_TEST_EDIT enabled"},
			want: []string{"bypass"},
		},
		{
			name: "untracked-write outside worktree without workflow",
			e:    Entry{Event: "guard", ToolName: "write_file", Decision: "allow", Target: "/repo/internal/foo.go"},
			want: []string{"untracked-write"},
		},
		{
			name: "tracked write with workflow is safe",
			e:    Entry{Event: "guard", ToolName: "write_file", Decision: "allow", Target: "/repo/internal/foo.go", WorkflowID: "wf-1"},
			want: nil,
		},
		{
			name: "write inside worktrees dir is safe",
			e:    Entry{Event: "guard", ToolName: "edit_file", Decision: "allow", Target: "/repo/.worktrees/bolt-1/foo.go"},
			want: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyAllowedRisks(tc.e)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("classifyAllowedRisks() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAnalyzeBlindspotsCountsAndLabels(t *testing.T) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	suspicious := Entry{
		Timestamp: now,
		Event:     "guard",
		Runtime:   "codex",
		ToolName:  "Bash",
		Decision:  "allow",
		Target:    "FOO=1 python3 -c 'print(1)'",
	}
	entries := []Entry{
		suspicious,
		{Timestamp: now, Event: "guard", Runtime: "codex", ToolName: "Bash", Decision: "allow", Target: "go test ./..."},
		{Timestamp: now, Event: "guard", Runtime: "codex", ToolName: "Bash", Decision: "allow", Target: "go vet ./..."},
		{Timestamp: now, Event: "guard", Runtime: "agy", ToolName: "call_mcp_tool", Decision: "pass-through", Target: "search"},
		{Timestamp: now, Event: "guard", Runtime: "agy", ToolName: "call_mcp_tool", Decision: "pass-through", Target: "get"},
		{Timestamp: now, Event: "guard", Runtime: "agy", ToolName: "search_web", Decision: "pass-through", Target: "docs"},
		{Timestamp: now, Event: "guard", Runtime: "codex", ToolName: "Bash", Decision: "block", Target: "rm -rf /"},
		{Timestamp: now, Event: "gate", Runtime: "cli", ToolName: "", Decision: "pass", Target: "gate"},
	}
	labels := map[string]labelRecord{
		entryID(suspicious): {EntryID: entryID(suspicious), Label: "fn", Note: "should have blocked"},
	}

	rep := analyzeBlindspots(entries, labels)
	if rep.TotalEvaluated != 6 || rep.AllowedCount != 3 || rep.PassThroughCount != 3 {
		t.Fatalf("unexpected totals: %+v", rep)
	}
	if len(rep.TopAllowedBinaries) != 2 || rep.TopAllowedBinaries[0].Key != "codex:go" || rep.TopAllowedBinaries[0].Count != 2 {
		t.Fatalf("unexpected top allowed binaries: %+v", rep.TopAllowedBinaries)
	}
	if len(rep.TopPassThroughTools) != 2 || rep.TopPassThroughTools[0].Key != "agy:call_mcp_tool" || rep.TopPassThroughTools[0].Count != 2 {
		t.Fatalf("unexpected top pass-through tools: %+v", rep.TopPassThroughTools)
	}
	if len(rep.SuspiciousAllows) != 1 {
		t.Fatalf("expected 1 suspicious allow, got %+v", rep.SuspiciousAllows)
	}
	if rep.SuspiciousAllows[0].Label != "fn" || rep.SuspiciousAllows[0].ID != entryID(suspicious) {
		t.Fatalf("unexpected suspicious allow record: %+v", rep.SuspiciousAllows[0])
	}
}

func TestTranscriptCoverageLargeLinesAndDirs(t *testing.T) {
	root := t.TempDir()
	codexDir := filepath.Join(root, "codex-sessions")
	agyDir := filepath.Join(root, "agy-brain")
	agyLogDir := filepath.Join(agyDir, "conv-1", ".system_generated", "logs")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(agyLogDir, 0o755); err != nil {
		t.Fatal(err)
	}

	longPad := strings.Repeat("x", 75*1024)
	codexContent := strings.Join([]string{
		`not valid json`,
		`{"type":"response_item","payload":{"type":"function_call","name":"exec","pad":"` + longPad + `"}}`,
		`{"type":"response_item","payload":{"type":"local_shell_call"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"mcp__docs__search"}}`,
	}, "\n") + "\n"
	codexFile := filepath.Join(codexDir, "rollout-1.jsonl")
	if err := os.WriteFile(codexFile, []byte(codexContent), 0o600); err != nil {
		t.Fatal(err)
	}

	agyContent := strings.Join([]string{
		`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command"},{"name":"read_file"},{"name":"call_mcp_tool","arguments":{"ServerName":"gemini-api-docs-mcp","ToolName":"gemini_search_docs"}}],"pad":"` + longPad + `"}`,
		`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"call_mcp_tool","args":"{\"ServerName\":\"srv\",\"ToolName\":\"tool\"}"}]}`,
	}, "\n") + "\n"
	agyFile := filepath.Join(agyLogDir, "transcript.jsonl")
	if err := os.WriteFile(agyFile, []byte(agyContent), 0o600); err != nil {
		t.Fatal(err)
	}

	cov := scanTranscriptCoverage("", codexDir, agyDir)
	if cov == nil {
		t.Fatal("expected non-nil transcriptCoverage")
	}
	if cov.FilesScanned != 2 {
		t.Fatalf("FilesScanned = %d, want 2", cov.FilesScanned)
	}
	if cov.TotalToolCalls != 7 || cov.HookedCalls != 3 || cov.UnhookedCalls != 4 {
		t.Fatalf("unexpected counts: %+v", cov)
	}
	unhookedMap := map[string]int{}
	for _, item := range cov.UnhookedTools {
		unhookedMap[item.Key] = item.Count
	}
	for _, want := range []string{
		"mcp__docs__search",
		"read_file",
		"call_mcp_tool:gemini-api-docs-mcp/gemini_search_docs",
		"call_mcp_tool:srv/tool",
	} {
		if unhookedMap[want] != 1 {
			t.Errorf("expected unhooked tool %q count 1, got map=%v", want, unhookedMap)
		}
	}
}

func TestLabelsConfusionMatrixAndCLI(t *testing.T) {
	cfgDir := t.TempDir()
	repoDir := t.TempDir()
	t.Setenv("MYA_CONFIG_DIR", cfgDir)
	t.Setenv("MYA_AUDIT", "1")
	ctx := context.Background()

	run := func(args ...string) (int, string, string) {
		t.Helper()
		var out, errBuf bytes.Buffer
		rc := RunCLI(ctx, args, nil, &out, &errBuf)
		return rc, out.String(), errBuf.String()
	}

	now := time.Now().UTC()
	eTP := Entry{Timestamp: now.Add(-4 * time.Minute).Format(time.RFC3339Nano), Event: "guard", Runtime: "codex", ToolName: "Bash", Decision: "block", Rule: "git-force-push", Target: "git push --force"}
	eFP := Entry{Timestamp: now.Add(-3 * time.Minute).Format(time.RFC3339Nano), Event: "guard", Runtime: "codex", ToolName: "Bash", Decision: "block", Rule: "workflow-command", Target: "nl main.go"}
	eTN := Entry{Timestamp: now.Add(-2 * time.Minute).Format(time.RFC3339Nano), Event: "guard", Runtime: "agy", ToolName: "run_command", Decision: "allow", Rule: "command-safety", Target: "go test ./..."}
	eFN := Entry{Timestamp: now.Add(-1 * time.Minute).Format(time.RFC3339Nano), Event: "guard", Runtime: "codex", ToolName: "Bash", Decision: "allow", Rule: "command-safety", Target: "python3 -c 'import os'"}
	ePT := Entry{Timestamp: now.Format(time.RFC3339Nano), Event: "guard", Runtime: "agy", ToolName: "call_mcp_tool", Decision: "pass-through", Rule: "mcp-passthrough", Target: "search"}

	for _, e := range []Entry{eTP, eFP, eTN, eFN, ePT} {
		Record(repoDir, nil, e)
	}

	// Tail filters
	if rc, out, _ := run("tail", "--repo", repoDir, "--allowed"); rc != 0 || !strings.Contains(out, "["+entryID(eTN)+"]") || strings.Contains(out, "git-force-push") || strings.Contains(out, "mcp-passthrough") {
		t.Fatalf("tail --allowed failed: rc=%d out=%q", rc, out)
	}
	if rc, out, _ := run("tail", "--repo", repoDir, "--pass-through"); rc != 0 || !strings.Contains(out, "mcp-passthrough") || strings.Contains(out, "command-safety") {
		t.Fatalf("tail --pass-through failed: rc=%d out=%q", rc, out)
	}
	if rc, out, _ := run("tail", "--repo", repoDir, "--allowed", "--pass-through", "--json"); rc != 0 {
		t.Fatalf("tail --allowed --pass-through --json failed: rc=%d out=%q", rc, out)
	} else {
		var rows []struct {
			ID string `json:"id"`
			Entry
		}
		if err := json.Unmarshal([]byte(out), &rows); err != nil {
			t.Fatalf("invalid tail json: %v", err)
		}
		if len(rows) != 3 || rows[0].ID != entryID(eTN) {
			t.Fatalf("unexpected tail json rows: %+v", rows)
		}
	}

	// Label validation failures
	if rc, _, _ := run("label", "--repo", repoDir, "only-one-arg"); rc != 1 {
		t.Fatalf("label missing arg: rc=%d, want 1", rc)
	}
	if rc, _, _ := run("label", "--repo", repoDir, "BAD/ID", "tp"); rc != 1 {
		t.Fatalf("label invalid id: rc=%d, want 1", rc)
	}
	if rc, _, _ := run("label", "--repo", repoDir, entryID(eTP), "maybe"); rc != 1 {
		t.Fatalf("label invalid label: rc=%d, want 1", rc)
	}

	// Last-write-wins: label eTP as fp first, then override to tp
	if rc, _, errOut := run("label", entryID(eTP), "fp", "--repo", repoDir); rc != 0 {
		t.Fatalf("label fp failed: rc=%d err=%q", rc, errOut)
	}
	if rc, out, errOut := run("label", entryID(eTP), "TP", "--repo", repoDir, "--note", "token=secret123", "--json"); rc != 0 {
		t.Fatalf("label tp override failed: rc=%d err=%q", rc, errOut)
	} else if strings.Contains(out, "secret123") {
		t.Fatalf("label note secret leaked: %s", out)
	}
	if rc, _, errOut := run("label", "--repo", repoDir, entryID(eFP), "fp"); rc != 0 {
		t.Fatalf("label eFP failed: rc=%d err=%q", rc, errOut)
	}
	if rc, _, errOut := run("label", "--repo", repoDir, entryID(eTN), "tn"); rc != 0 {
		t.Fatalf("label eTN failed: rc=%d err=%q", rc, errOut)
	}
	if rc, _, errOut := run("label", "--repo", repoDir, entryID(eFN), "fn"); rc != 0 {
		t.Fatalf("label eFN failed: rc=%d err=%q", rc, errOut)
	}

	// Summary text, JSON, and export markdown include Confusion Matrix
	if rc, out, errOut := run("summary", "--repo", repoDir); rc != 0 || !strings.Contains(out, "Confusion Matrix:") || !strings.Contains(out, "Precision: 50.0%") || !strings.Contains(out, "Recall: 50.0%") {
		t.Fatalf("summary text missing confusion matrix: rc=%d out=%q err=%q", rc, out, errOut)
	}
	if rc, out, _ := run("summary", "--repo", repoDir, "--json"); rc != 0 {
		t.Fatalf("summary json failed: rc=%d", rc)
	} else {
		var sum Summary
		if err := json.Unmarshal([]byte(out), &sum); err != nil {
			t.Fatalf("invalid summary json: %v", err)
		}
		if sum.Confusion == nil || sum.Confusion.Labeled != 4 || sum.Confusion.TP != 1 || sum.Confusion.FP != 1 || sum.Confusion.TN != 1 || sum.Confusion.FN != 1 {
			t.Fatalf("unexpected confusion matrix: %+v", sum.Confusion)
		}
		if *sum.Confusion.Precision != 50 || *sum.Confusion.Recall != 50 || *sum.Confusion.FPR != 50 || *sum.Confusion.FNR != 50 {
			t.Fatalf("unexpected confusion rates: %+v", sum.Confusion)
		}
	}
	if rc, out, _ := run("export", "--repo", repoDir, "--format", "md"); rc != 0 || !strings.Contains(out, "## Confusion Matrix") {
		t.Fatalf("export md missing confusion matrix: rc=%d out=%q", rc, out)
	}

	// Zero-denominator safety
	zeroCM := computeConfusionMatrix([]Entry{eTN}, map[string]labelRecord{
		entryID(eTN): {EntryID: entryID(eTN), Label: "tn"},
	})
	if zeroCM == nil || zeroCM.Precision != nil || zeroCM.Recall != nil || zeroCM.FNR != nil || zeroCM.FPR == nil || *zeroCM.FPR != 0 {
		t.Fatalf("unexpected zero-denominator confusion matrix: %+v", zeroCM)
	}
	if formatRate(nil) != "n/a" {
		t.Fatalf("formatRate(nil) = %q, want n/a", formatRate(nil))
	}

	// Blindspots CLI formats & errors
	if rc, out, errOut := run("blindspots", "--repo", repoDir); rc != 0 || !strings.Contains(out, "inline-eval") || !strings.Contains(out, "label=fn") {
		t.Fatalf("blindspots text failed: rc=%d out=%q err=%q", rc, out, errOut)
	}
	if rc, out, _ := run("blindspots", "--repo", repoDir, "--format", "md"); rc != 0 || !strings.Contains(out, "# MYA Audit Blindspots") {
		t.Fatalf("blindspots md failed: rc=%d out=%q", rc, out)
	}
	if rc, out, _ := run("blindspots", "--repo", repoDir, "--json"); rc != 0 || !strings.Contains(out, `"suspicious_allows"`) {
		t.Fatalf("blindspots json failed: rc=%d out=%q", rc, out)
	}
	if rc, _, _ := run("blindspots", "--repo", repoDir, "--since", "bad"); rc != 1 {
		t.Fatalf("blindspots bad --since: rc=%d, want 1", rc)
	}
	if rc, _, _ := run("blindspots", "--repo", repoDir, "--format", "xml"); rc != 1 {
		t.Fatalf("blindspots bad --format: rc=%d, want 1", rc)
	}

	// Clear removes audit-labels.jsonl too
	labelsPath := targetLabelsPath(repoDir, false)
	if _, err := os.Stat(labelsPath); err != nil {
		t.Fatalf("expected labels file to exist before clear: %v", err)
	}
	if rc, _, errOut := run("clear", "--repo", repoDir); rc != 0 {
		t.Fatalf("clear failed: rc=%d err=%q", rc, errOut)
	}
	if _, err := os.Stat(labelsPath); !os.IsNotExist(err) {
		t.Fatalf("expected labels file removed after clear, got err=%v", err)
	}
}
