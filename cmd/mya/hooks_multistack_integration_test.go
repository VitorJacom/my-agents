package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegration_AllowCmdAndMCPPassThrough(t *testing.T) {
	binPath := buildMyaBinary(t)
	tempRepo := createTempGitRepo(t)

	// 1. mya allow-cmd rejects forbidden binary and accepts an existing safe binary.
	rc, _, errOut := runCmd(t, tempRepo, "", binPath, "allow-cmd", "--repo", tempRepo, "sh")
	if rc == 0 {
		t.Fatalf("expected mya allow-cmd sh to fail")
	}
	if !strings.Contains(errOut, "forbidden") {
		t.Fatalf("expected forbidden message, got %q", errOut)
	}

	rc, out, errOut := runCmd(t, tempRepo, "", binPath, "allow-cmd", "--repo", tempRepo, "--json", "go")
	if rc != 0 {
		t.Fatalf("expected mya allow-cmd go to succeed (rc=%d)\nstdout=%s\nstderr=%s", rc, out, errOut)
	}
	cfgBytes, err := os.ReadFile(filepath.Join(tempRepo, ".mya.json"))
	if err != nil {
		t.Fatalf("read .mya.json: %v", err)
	}
	if !strings.Contains(string(cfgBytes), `"go"`) {
		t.Fatalf("expected go in .mya.json, got %s", string(cfgBytes))
	}

	// 2. Unified guard mode passes MCP tool calls through on both AGY and Codex.
	agyPayload := mustJSON(t, map[string]any{
		"hookEventName": "PreToolUse",
		"cwd":           tempRepo,
		"toolCall": map[string]any{
			"id":   "mcp-1",
			"name": "mcp__playwright__browser_snapshot",
			"args": map[string]any{},
		},
	})
	rc, stdout, stderr := runCmd(t, tempRepo, agyPayload, binPath, "guard", "--runtime", "agy", "--workflow", "--golden-rule")
	if rc != 0 {
		t.Fatalf("AGY MCP pass-through rc=%d stderr=%s stdout=%s", rc, stderr, stdout)
	}
	var agyDec struct {
		Decision string `json:"decision"`
	}
	if err := json.Unmarshal([]byte(stdout), &agyDec); err != nil {
		t.Fatalf("decode AGY decision %q: %v", stdout, err)
	}
	if agyDec.Decision != "allow" {
		t.Fatalf("expected AGY allow for MCP tool, got %+v", agyDec)
	}

	codexPayload := mustJSON(t, map[string]any{
		"tool_name":  "mcp__godot__inspect_scene",
		"tool_input": map[string]any{"scene": "res://main.tscn"},
		"cwd":        tempRepo,
	})
	rc, stdout, stderr = runCmd(t, tempRepo, codexPayload, binPath, "guard", "--runtime", "codex", "--workflow", "--golden-rule")
	if rc != 0 {
		t.Fatalf("Codex MCP pass-through rc=%d stderr=%s stdout=%s", rc, stderr, stdout)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Fatalf("expected empty stdout for Codex allow, got %q", stdout)
	}
}
