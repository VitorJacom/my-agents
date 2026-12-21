package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/VitorJacom/my-agents/internal/installer"
)

func TestCodexApplyPatchHookBlocksTrackedTestEdit(t *testing.T) {
	root := repoRoot(t)
	sourceHooksPath := filepath.Join(root, "adapters", "codex", "hooks.json")
	raw, err := os.ReadFile(sourceHooksPath)
	if err != nil {
		t.Fatal(err)
	}
	var source codexHooksDocument
	if err := json.Unmarshal(raw, &source); err != nil {
		t.Fatalf("parse Codex hooks: %v", err)
	}
	var sourceMatchesApplyPatch bool
	for _, group := range source.Hooks["PreToolUse"] {
		matched, err := regexp.MatchString(group.Matcher, "apply_patch")
		if err != nil {
			t.Fatalf("compile matcher %q: %v", group.Matcher, err)
		}
		if matched {
			sourceMatchesApplyPatch = true
		}
	}
	if !sourceMatchesApplyPatch {
		t.Fatal("no PreToolUse matcher group matches apply_patch")
	}

	installedDir := t.TempDir()
	binPath := buildMyaBinary(t)
	if _, err := installer.Install(installer.InstallOptions{
		Runtime: "codex", SourceDir: root, TargetDir: installedDir, BinaryPath: binPath,
	}); err != nil {
		t.Fatalf("install Codex hooks: %v", err)
	}
	installedRaw, err := os.ReadFile(filepath.Join(installedDir, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var installed codexHooksDocument
	if err := json.Unmarshal(installedRaw, &installed); err != nil {
		t.Fatalf("parse installed Codex hooks: %v", err)
	}
	hookCommand := ""
	for _, group := range installed.Hooks["PreToolUse"] {
		matched, err := regexp.MatchString(group.Matcher, "apply_patch")
		if err != nil {
			t.Fatalf("compile installed matcher %q: %v", group.Matcher, err)
		}
		if !matched {
			continue
		}
		for _, hook := range group.Hooks {
			if hook.Type == "command" && strings.Contains(hook.Command, "--golden-rule") {
				hookCommand = hook.Command
				break
			}
		}
	}
	if hookCommand == "" {
		t.Fatal("installed apply_patch matcher has no Golden Rule hook command")
	}

	tempRepo := createTempGitRepo(t)
	payload := mustJSON(t, map[string]any{
		"tool_name": "apply_patch",
		"cwd":       tempRepo,
		"tool_input": map[string]any{
			"command": "*** Begin Patch\n*** Update File: internal/sample/sample_test.go\n@@\n+// attempted edit\n*** End Patch",
		},
	})
	rc, stdout, stderr := runHookCommand(t, tempRepo, hookCommand, payload)
	if rc != 2 {
		t.Fatalf("hook exit code = %d, want 2; stdout=%q stderr=%q", rc, stdout, stderr)
	}
	var response struct {
		Decision string `json:"decision"`
	}
	if err := json.Unmarshal([]byte(stdout), &response); err != nil {
		t.Fatalf("parse hook response %q: %v", stdout, err)
	}
	if response.Decision != "block" {
		t.Fatalf("hook decision = %q, want block; stderr=%q", response.Decision, stderr)
	}
}
