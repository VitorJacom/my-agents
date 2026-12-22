package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestTailRuntimeFilter(t *testing.T) {
	repo := t.TempDir()
	cfgDir := filepath.Join(t.TempDir(), "mya-config")
	t.Setenv("MYA_CONFIG_DIR", cfgDir)
	t.Setenv("MYA_AUDIT", "1")

	entries := []Entry{
		{Timestamp: "2026-12-22T01:00:00Z", Event: "guard", Runtime: "agy", ToolName: "run_command", Decision: "block", Rule: "workflow-command", Target: "cmd-agy-block"},
		{Timestamp: "2026-12-22T01:01:00Z", Event: "guard", Runtime: "codex", ToolName: "bash", Decision: "block", Rule: "workflow-command", Target: "cmd-codex-block"},
		{Timestamp: "2026-12-22T01:02:00Z", Event: "guard", Runtime: "codex", ToolName: "bash", Decision: "allow", Rule: "workflow-command", Target: "cmd-codex-allow"},
		{Timestamp: "2026-12-22T01:03:00Z", Event: "guard", Runtime: "cli", ToolName: "bash", Decision: "allow", Rule: "workflow-command", Target: "cmd-cli-allow"},
	}
	for _, e := range entries {
		Record(repo, nil, e)
	}

	var stdout, stderr bytes.Buffer
	code := RunCLI(context.Background(), []string{"tail", "--repo", repo, "--runtime", "codex", "--json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("tail --runtime codex exited %d: %s", code, stderr.String())
	}
	var got []Entry
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("decode tail output: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 codex entries, got %d: %+v", len(got), got)
	}
	for _, e := range got {
		if e.Runtime != "codex" {
			t.Fatalf("expected runtime codex, got %q", e.Runtime)
		}
	}

	stdout.Reset()
	stderr.Reset()
	code = RunCLI(context.Background(), []string{"tail", "--repo", repo, "--runtime", "codex", "--blocked", "--json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("tail --runtime codex --blocked exited %d: %s", code, stderr.String())
	}
	got = nil
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("decode filtered tail output: %v", err)
	}
	if len(got) != 1 || got[0].Target != "cmd-codex-block" {
		t.Fatalf("expected only cmd-codex-block, got %+v", got)
	}

	stdout.Reset()
	stderr.Reset()
	code = RunCLI(context.Background(), []string{"tail", "--repo", repo, "--runtime", "codex", "--allowed", "--json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("tail --runtime codex --allowed exited %d: %s", code, stderr.String())
	}
	got = nil
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("decode allowed tail output: %v", err)
	}
	if len(got) != 1 || got[0].Target != "cmd-codex-allow" {
		t.Fatalf("expected only cmd-codex-allow, got %+v", got)
	}
}
