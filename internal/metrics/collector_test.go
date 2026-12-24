package metrics

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTranscript(t *testing.T, brainDir, cid, content string) string {
	t.Helper()
	dir := filepath.Join(brainDir, cid, ".system_generated", "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("failed to create transcript dir: %v", err)
	}
	path := filepath.Join(dir, "transcript.jsonl")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("failed to write transcript: %v", err)
	}
	return path
}

// =============================================================================
// HAPPY PATH TESTS
// =============================================================================

func TestParseAgentsJSON_PreservesDeterministicOrder(t *testing.T) {
	raw := `{"Zeta":"c1","Alpha":"c2","Planner":"c3","Coder":"c4"}`
	entries, err := ParseAgentsJSON(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := []AgentEntry{
		{Role: "Zeta", ConversationID: "c1"},
		{Role: "Alpha", ConversationID: "c2"},
		{Role: "Planner", ConversationID: "c3"},
		{Role: "Coder", ConversationID: "c4"},
	}

	if len(entries) != len(want) {
		t.Fatalf("got %d entries, want %d", len(entries), len(want))
	}
	for i := range want {
		if entries[i] != want[i] {
			t.Errorf("entry[%d] = %+v, want %+v", i, entries[i], want[i])
		}
	}
}

func TestParseAgentsJSON_EmptyObject(t *testing.T) {
	entries, err := ParseAgentsJSON(`{}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 entries, got %d", len(entries))
	}
}

func TestParseTranscript_ValidMultiLine(t *testing.T) {
	brainDir := t.TempDir()
	content := strings.Join([]string{
		`{"created_at":"2026-01-10T10:00:00Z","input_tokens":1000,"output_tokens":250,"cache_read_tokens":500}`,
		`{"created_at":"2026-01-10T10:01:15.5Z","input_tokens":2000,"output_tokens":750,"cache_read_tokens":1500}`,
	}, "\n") + "\n"
	path := writeTranscript(t, brainDir, "c1", content)

	m, err := ParseTranscript(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m.InputTokens != 3000 || m.OutputTokens != 1000 || m.CacheTokens != 2000 || m.TotalTokens != 4000 {
		t.Errorf("unexpected token metrics: %+v", m)
	}
	if m.DurationSeconds != 75.5 {
		t.Errorf("got duration %.2f, want 75.5", m.DurationSeconds)
	}
}

func TestParseTranscript_NaiveTimestampFallback(t *testing.T) {
	brainDir := t.TempDir()
	content := strings.Join([]string{
		`{"created_at":"2026-01-10T10:00:00","input_tokens":10,"output_tokens":5}`,
		`{"created_at":"2026-01-10T10:00:12.5","input_tokens":20,"output_tokens":15}`,
	}, "\n")
	path := writeTranscript(t, brainDir, "naive", content)

	m, err := ParseTranscript(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m.DurationSeconds != 12.5 {
		t.Errorf("got duration %.2f, want 12.5", m.DurationSeconds)
	}
	if m.TotalTokens != 50 {
		t.Errorf("got total %d, want 50", m.TotalTokens)
	}
}

func TestFormatDuration(t *testing.T) {
	tests := []struct {
		seconds float64
		want    string
	}{
		{0, "0.0s"},
		{5.25, "5.2s"},
		{59.9, "59.9s"},
		{60.0, "1m 0.0s"},
		{75.5, "1m 15.5s"},
		{125.0, "2m 5.0s"},
	}

	for _, tc := range tests {
		got := FormatDuration(tc.seconds)
		if got != tc.want {
			t.Errorf("FormatDuration(%v) = %q, want %q", tc.seconds, got, tc.want)
		}
	}
}

func TestFormatThousands(t *testing.T) {
	tests := []struct {
		n    int
		want string
	}{
		{0, "0"},
		{42, "42"},
		{999, "999"},
		{1000, "1,000"},
		{1250, "1,250"},
		{123456, "123,456"},
		{1234567, "1,234,567"},
		{-1250, "-1,250"},
		{-999, "-999"},
	}

	for _, tc := range tests {
		got := FormatThousands(tc.n)
		if got != tc.want {
			t.Errorf("FormatThousands(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}
}

func TestCollectAndRender_TerminalAndMarkdown(t *testing.T) {
	brainDir := t.TempDir()
	writeTranscript(t, brainDir, "c1", strings.Join([]string{
		`{"created_at":"2026-01-10T10:00:00Z","input_tokens":1000,"output_tokens":250,"cache_read_tokens":500}`,
		`{"created_at":"2026-01-10T10:00:45.0Z","input_tokens":500,"output_tokens":100,"cache_read_tokens":200}`,
	}, "\n"))
	writeTranscript(t, brainDir, "c2", strings.Join([]string{
		`{"created_at":"2026-01-10T11:00:00Z","input_tokens":10000,"output_tokens":2000,"cache_read_tokens":4000}`,
		`{"created_at":"2026-01-10T11:01:30.5Z","input_tokens":5000,"output_tokens":500,"cache_read_tokens":1000}`,
	}, "\n"))

	entries := []AgentEntry{
		{Role: "Planner", ConversationID: "c1"},
		{Role: "Coder", ConversationID: "c2"},
	}

	report := CollectMetrics(entries, brainDir, "42")
	if len(report.Agents) != 2 {
		t.Fatalf("got %d agents, want 2", len(report.Agents))
	}
	if report.Totals.InputTokens != 16500 || report.Totals.OutputTokens != 2850 || report.Totals.CacheTokens != 5700 || report.Totals.TotalTokens != 19350 {
		t.Errorf("unexpected totals: %+v", report.Totals)
	}

	term := RenderTerminal(report)
	if !strings.Contains(term, "📊 RELATÓRIO DE TELEMETRIA DA ESTEIRA (ISSUE #42)") {
		t.Errorf("terminal output missing issue header:\n%s", term)
	}
	if !strings.Contains(term, strings.Repeat("=", 82)) {
		t.Errorf("terminal output missing 82-char border:\n%s", term)
	}
	if !strings.Contains(term, "TOTAL ESTEIRA") {
		t.Errorf("terminal output missing TOTAL ESTEIRA:\n%s", term)
	}
	if !strings.Contains(term, "16,500") || !strings.Contains(term, "19,350") {
		t.Errorf("terminal output missing comma-formatted numbers:\n%s", term)
	}
	plannerIdx := strings.Index(term, "Planner")
	coderIdx := strings.Index(term, "Coder")
	if plannerIdx == -1 || coderIdx == -1 || plannerIdx > coderIdx {
		t.Errorf("terminal output did not preserve agent order:\n%s", term)
	}

	md := RenderMarkdown(report)
	if !strings.Contains(md, "### 📊 Telemetria de Execução dos Agentes - Issue #42") {
		t.Errorf("markdown output missing header:\n%s", md)
	}
	if !strings.Contains(md, "| **Planner** | 45.0s | 1,500 | 350 | 700 | 1,850 |") {
		t.Errorf("markdown output missing Planner row:\n%s", md)
	}
	if !strings.Contains(md, "| **Coder** | 1m 30.5s | 15,000 | 2,500 | 5,000 | 17,500 |") {
		t.Errorf("markdown output missing Coder row:\n%s", md)
	}
	if !strings.Contains(md, "| **TOTAL** | **2m 15.5s** | **16,500** | **2,850** | **5,700** | **19,350** |") {
		t.Errorf("markdown output missing TOTAL row:\n%s", md)
	}
}

func TestRunCLI_HappyPathTerminalAndMarkdown(t *testing.T) {
	brainDir := t.TempDir()
	writeTranscript(t, brainDir, "c1", strings.Join([]string{
		`{"created_at":"2026-01-10T10:00:00Z","input_tokens":1250,"output_tokens":250,"cache_read_tokens":100}`,
		`{"created_at":"2026-01-10T10:00:10Z","input_tokens":0,"output_tokens":0,"cache_read_tokens":0}`,
	}, "\n"))

	var stdout, stderr bytes.Buffer
	rc := RunCLI([]string{
		"--agents", `{"Planner":"c1"}`,
		"--issue", "98",
		"--brain-dir", brainDir,
	}, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("expected exit 0, got %d; stderr: %s", rc, stderr.String())
	}
	if !strings.Contains(stdout.String(), "ISSUE #98") || !strings.Contains(stdout.String(), "1,250") {
		t.Errorf("unexpected terminal output:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	t.Setenv("MYA_BRAIN_DIR", brainDir)
	rc = RunCLI([]string{
		"--agents", `{"Planner":"c1"}`,
		"--markdown",
	}, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("expected exit 0 for markdown, got %d; stderr: %s", rc, stderr.String())
	}
	if !strings.Contains(stdout.String(), "### 📊 Telemetria de Execução dos Agentes\n") {
		t.Errorf("unexpected markdown output:\n%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "| **Planner** | 10.0s | 1,250 | 250 | 100 | 1,500 |") {
		t.Errorf("unexpected markdown row:\n%s", stdout.String())
	}
}

func TestRunCLI_HelpReturnsZero(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rc := RunCLI([]string{"--help"}, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("expected exit 0 for --help, got %d", rc)
	}
}

// =============================================================================
// EDGE CASES & FAILURE MODES
// =============================================================================

func TestParseAgentsJSON_InvalidInputs(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"whitespace", "   "},
		{"malformed", "{bad"},
		{"array", "[]"},
		{"primitive_int", "123"},
		{"primitive_string", `"hello"`},
		{"primitive_null", "null"},
		{"non_string_int_value", `{"Planner": 123}`},
		{"non_string_bool_value", `{"Planner": true}`},
		{"non_string_null_value", `{"Planner": null}`},
		{"non_string_object_value", `{"Planner": {}}`},
		{"non_string_array_value", `{"Planner": []}`},
		{"trailing_garbage", `{"Planner": "c1"} extra`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseAgentsJSON(tc.raw)
			if err == nil {
				t.Fatalf("expected error for %q, got nil", tc.raw)
			}
			if !errors.Is(err, ErrInvalidAgentsJSON) {
				t.Errorf("expected ErrInvalidAgentsJSON, got %v", err)
			}
		})
	}
}

func TestParseTranscript_CorruptedLinesAndTimestamps(t *testing.T) {
	brainDir := t.TempDir()
	content := strings.Join([]string{
		"",
		"not valid json at all",
		`{"created_at":"invalid-timestamp","input_tokens":9999,"output_tokens":9999}`,
		`{"created_at":"2026-01-10T10:00:00Z","input_tokens":100,"output_tokens":50,"cache_read_tokens":25}`,
		`{truncated`,
		`{"created_at":"2026-01-10T10:00:20Z","input_tokens":200,"output_tokens":75,"cache_read_tokens":50}`,
		`[1, 2, 3]`,
	}, "\n")
	path := writeTranscript(t, brainDir, "corrupt", content)

	m, err := ParseTranscript(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m.InputTokens != 300 || m.OutputTokens != 125 || m.CacheTokens != 75 || m.TotalTokens != 425 {
		t.Errorf("unexpected metrics after skipping corrupt lines: %+v", m)
	}
	if m.DurationSeconds != 20.0 {
		t.Errorf("got duration %.2f, want 20.0", m.DurationSeconds)
	}
}

func TestParseTranscript_ZeroOrOneTimestamp(t *testing.T) {
	brainDir := t.TempDir()

	pathZero := writeTranscript(t, brainDir, "zero-ts", `{"input_tokens":100,"output_tokens":50}`+"\n")
	mZero, err := ParseTranscript(pathZero)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if mZero.DurationSeconds != 0.0 {
		t.Errorf("expected 0.0s for 0 timestamps, got %v", mZero.DurationSeconds)
	}

	pathOne := writeTranscript(t, brainDir, "one-ts", `{"created_at":"2026-01-10T10:00:00Z","input_tokens":100,"output_tokens":50}`+"\n")
	mOne, err := ParseTranscript(pathOne)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if mOne.DurationSeconds != 0.0 {
		t.Errorf("expected 0.0s for 1 timestamp, got %v", mOne.DurationSeconds)
	}
}

func TestParseTranscript_MissingFile(t *testing.T) {
	_, err := ParseTranscript(filepath.Join(t.TempDir(), "does-not-exist.jsonl"))
	if err == nil {
		t.Fatal("expected error for missing transcript, got nil")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected os.ErrNotExist, got %v", err)
	}
}

func TestCollectMetrics_MissingTranscriptsProduceZeroTotals(t *testing.T) {
	brainDir := t.TempDir()
	entries := []AgentEntry{
		{Role: "Planner", ConversationID: "missing-1"},
		{Role: "Coder", ConversationID: "missing-2"},
	}

	report := CollectMetrics(entries, brainDir, "")
	if len(report.Agents) != 0 {
		t.Errorf("expected 0 agents, got %d", len(report.Agents))
	}
	if report.Totals.TotalTokens != 0 || report.Totals.DurationSeconds != 0 {
		t.Errorf("expected zero totals, got %+v", report.Totals)
	}

	term := RenderTerminal(report)
	if !strings.Contains(term, "TOTAL ESTEIRA") || !strings.Contains(term, "0.0s") {
		t.Errorf("expected valid empty terminal table, got:\n%s", term)
	}
}

func TestRunCLI_ErrorCases(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantSub  string
	}{
		{"missing_agents", []string{}, "--agents"},
		{"unknown_flag", []string{"--nonexistent"}, "flag provided but not defined"},
		{"malformed_json", []string{"--agents", "{bad"}, "Erro ao parsear --agents JSON:"},
		{"array_json", []string{"--agents", "[]"}, "Erro ao parsear --agents JSON:"},
		{"non_string_value", []string{"--agents", `{"Planner": 123}`}, "Erro ao parsear --agents JSON:"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			rc := RunCLI(tc.args, &stdout, &stderr)
			if rc != 1 {
				t.Fatalf("expected exit 1, got %d", rc)
			}
			if !strings.Contains(stderr.String(), tc.wantSub) {
				t.Errorf("stderr = %q, want substring %q", stderr.String(), tc.wantSub)
			}
		})
	}
}

func TestRunCLI_NilWritersAndExplicitBrainDir(t *testing.T) {
	t.Setenv("MYA_BRAIN_DIR", "")
	args := []string{"--agents", `{"Planner":"nonexistent-cid"}`}
	if rc := RunCLI(args, nil, nil); rc != 1 {
		t.Fatalf("expected exit 1 without an explicit brain dir, got %d", rc)
	}
	if rc := RunCLI(append(args, "--brain-dir", t.TempDir()), nil, nil); rc != 0 {
		t.Fatalf("expected exit 0 with nil writers and explicit brain dir, got %d", rc)
	}
}
