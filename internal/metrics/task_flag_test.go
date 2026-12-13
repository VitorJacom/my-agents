package metrics

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunCLI_TaskFlagTerminalAndMarkdown(t *testing.T) {
	brainDir := t.TempDir()
	writeTranscript(t, brainDir, "c1", strings.Join([]string{
		`{"created_at":"2026-01-10T10:00:00Z","input_tokens":1200,"output_tokens":300,"cache_read_tokens":400}`,
		`{"created_at":"2026-01-10T10:00:15Z","input_tokens":0,"output_tokens":0,"cache_read_tokens":0}`,
	}, "\n"))

	t.Run("task_flag_terminal_mode", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI([]string{
			"--agents", `{"Coder":"c1"}`,
			"--task", "TASK-42",
			"--brain-dir", brainDir,
		}, &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("expected exit 0, got %d; stderr: %s", rc, stderr.String())
		}
		if !strings.Contains(stdout.String(), "ISSUE #TASK-42") {
			t.Errorf("terminal output missing task identifier:\n%s", stdout.String())
		}
	})

	t.Run("task_flag_markdown_mode", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI([]string{
			"--agents", `{"Coder":"c1"}`,
			"--task", "TASK-42",
			"--markdown",
			"--brain-dir", brainDir,
		}, &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("expected exit 0, got %d; stderr: %s", rc, stderr.String())
		}
		if !strings.Contains(stdout.String(), "### 📊 Telemetria de Execução dos Agentes - Issue #TASK-42") {
			t.Errorf("markdown output missing task identifier:\n%s", stdout.String())
		}
	})
}

func TestRunCLI_IssueFlagBackwardCompatibleAlias(t *testing.T) {
	brainDir := t.TempDir()
	writeTranscript(t, brainDir, "c1", `{"created_at":"2026-01-10T10:00:00Z","input_tokens":500,"output_tokens":100}`+"\n")

	var stdout, stderr bytes.Buffer
	rc := RunCLI([]string{
		"--agents", `{"Planner":"c1"}`,
		"--issue", "77",
		"--brain-dir", brainDir,
	}, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("expected exit 0, got %d; stderr: %s", rc, stderr.String())
	}
	if !strings.Contains(stdout.String(), "ISSUE #77") {
		t.Errorf("terminal output missing legacy --issue identifier:\n%s", stdout.String())
	}
}

func TestRunCLI_TaskFlagTakesPrecedenceOverIssueFlag(t *testing.T) {
	brainDir := t.TempDir()
	writeTranscript(t, brainDir, "c1", `{"created_at":"2026-01-10T10:00:00Z","input_tokens":500,"output_tokens":100}`+"\n")

	t.Run("non_empty_task_overrides_issue", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI([]string{
			"--agents", `{"Planner":"c1"}`,
			"--task", "CANONICAL-99",
			"--issue", "LEGACY-11",
			"--brain-dir", brainDir,
		}, &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("expected exit 0, got %d; stderr: %s", rc, stderr.String())
		}
		out := stdout.String()
		if !strings.Contains(out, "ISSUE #CANONICAL-99") {
			t.Errorf("expected --task value in output, got:\n%s", out)
		}
		if strings.Contains(out, "LEGACY-11") {
			t.Errorf("did not expect --issue value when --task is set, got:\n%s", out)
		}
	})

	t.Run("whitespace_only_task_falls_back_to_issue", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI([]string{
			"--agents", `{"Planner":"c1"}`,
			"--task", "   ",
			"--issue", "FALLBACK-12",
			"--brain-dir", brainDir,
		}, &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("expected exit 0, got %d; stderr: %s", rc, stderr.String())
		}
		if !strings.Contains(stdout.String(), "ISSUE #FALLBACK-12") {
			t.Errorf("expected fallback to --issue when --task is whitespace, got:\n%s", stdout.String())
		}
	})
}
