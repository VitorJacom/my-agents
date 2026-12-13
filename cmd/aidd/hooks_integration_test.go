package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const testProjectContextMarker = "MARKER_PROJECT_CONTEXT_42"

type agyHooksConfig struct {
	SafetyGuard struct {
		Enabled    bool `json:"enabled"`
		PreToolUse []struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"PreToolUse"`
	} `json:"safety-guard"`
	ContextLoader struct {
		Enabled      bool `json:"enabled"`
		SessionStart []struct {
			Type    string `json:"type"`
			Command string `json:"command"`
		} `json:"SessionStart"`
	} `json:"context-loader"`
}

type codexHookHandler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout,omitempty"`
}

type codexHookGroup struct {
	Matcher string             `json:"matcher,omitempty"`
	Hooks   []codexHookHandler `json:"hooks"`
}

type codexHooksDocument struct {
	Hooks map[string][]codexHookGroup `json:"hooks"`
}

func buildAiddBinary(t *testing.T) string {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "aidd")
	cmd := exec.Command("go", "build", "-o", binPath, ".")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build -o %s . failed: %v\n%s", binPath, err, string(out))
	}
	return binPath
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("expected go.mod in repo root %q: %v", root, err)
	}
	return root
}

func runCmd(t *testing.T, dir string, stdin string, name string, args ...string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err == nil {
		return 0, stdout.String(), stderr.String()
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), stdout.String(), stderr.String()
	}
	t.Fatalf("execute %s %v failed: %v\nstderr: %s", name, args, err, stderr.String())
	return -1, "", ""
}

func runHookCommand(t *testing.T, dir, hookCmd, stdinPayload string) (int, string, string) {
	t.Helper()
	return runCmd(t, dir, stdinPayload, "sh", "-c", hookCmd)
}

func createTempGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	writeRepoFile := func(relPath, content string) {
		fullPath := filepath.Join(dir, relPath)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", relPath, err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", relPath, err)
		}
	}

	writeRepoFile("PROJECT_CONTEXT.md", "# Project Context\n\nMarker: "+testProjectContextMarker+"\n")
	writeRepoFile("internal/sample/sample.go", "package sample\n\nfunc Answer() int { return 42 }\n")
	writeRepoFile("internal/sample/sample_test.go", "package sample\n\nimport \"testing\"\n\nfunc TestAnswer(t *testing.T) {\n\tif Answer() != 42 {\n\t\tt.Fatal(\"unexpected answer\")\n\t}\n}\n")

	gitSteps := [][]string{
		{"init", "-b", "main"},
		{"config", "user.name", "Test User"},
		{"config", "user.email", "test@example.com"},
		{"config", "commit.gpgsign", "false"},
		{"add", "."},
		{"commit", "-m", "initial commit"},
	}
	for _, args := range gitSteps {
		rc, out, errOut := runCmd(t, dir, "", "git", args...)
		if rc != 0 {
			t.Fatalf("git %v failed (rc=%d)\nstdout: %s\nstderr: %s", args, rc, out, errOut)
		}
	}

	return dir
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	return string(b)
}

func TestIntegration_AGYHooks(t *testing.T) {
	binPath := buildAiddBinary(t)
	root := repoRoot(t)

	// 1. Parse real repo hooks.json and verify structure.
	rawRepoHooks, err := os.ReadFile(filepath.Join(root, "hooks.json"))
	if err != nil {
		t.Fatalf("read repo hooks.json: %v", err)
	}
	var repoCfg agyHooksConfig
	if err := json.Unmarshal(rawRepoHooks, &repoCfg); err != nil {
		t.Fatalf("parse repo hooks.json: %v", err)
	}
	if len(repoCfg.SafetyGuard.PreToolUse) != 2 ||
		len(repoCfg.SafetyGuard.PreToolUse[0].Hooks) != 2 ||
		len(repoCfg.SafetyGuard.PreToolUse[1].Hooks) != 1 {
		t.Fatalf("expected safety-guard.PreToolUse to contain 2 matcher groups (2 hooks in group 0, 1 hook in group 1), got %+v", repoCfg.SafetyGuard.PreToolUse)
	}
	if repoCfg.SafetyGuard.PreToolUse[0].Matcher != "run_command" {
		t.Fatalf("expected group 0 matcher to be run_command, got %q", repoCfg.SafetyGuard.PreToolUse[0].Matcher)
	}
	if !strings.Contains(repoCfg.SafetyGuard.PreToolUse[1].Matcher, "edit_file") || !strings.Contains(repoCfg.SafetyGuard.PreToolUse[1].Matcher, "write_file") {
		t.Fatalf("expected group 1 matcher to include edit_file and write_file, got %q", repoCfg.SafetyGuard.PreToolUse[1].Matcher)
	}
	if len(repoCfg.ContextLoader.SessionStart) != 1 {
		t.Fatalf("expected context-loader.SessionStart to contain 1 hook, got %d", len(repoCfg.ContextLoader.SessionStart))
	}

	// 2. Install into a temp plugin directory using the real built binary.
	pluginDir := t.TempDir()
	rc, out, errOut := runCmd(t, root, "", binPath,
		"install",
		"--runtime", "agy",
		"--source", root,
		"--target", pluginDir,
		"--binary", binPath,
	)
	if rc != 0 {
		t.Fatalf("aidd install --runtime agy failed (rc=%d)\nstdout: %s\nstderr: %s", rc, out, errOut)
	}

	rawInstalled, err := os.ReadFile(filepath.Join(pluginDir, "hooks.json"))
	if err != nil {
		t.Fatalf("read installed AGY hooks.json: %v", err)
	}
	var installedCfg agyHooksConfig
	if err := json.Unmarshal(rawInstalled, &installedCfg); err != nil {
		t.Fatalf("parse installed AGY hooks.json: %v", err)
	}

	guardCmd := installedCfg.SafetyGuard.PreToolUse[0].Hooks[0].Command
	goldenRuleCmd := installedCfg.SafetyGuard.PreToolUse[0].Hooks[1].Command
	fileEditGuardCmd := installedCfg.SafetyGuard.PreToolUse[1].Hooks[0].Command
	contextCmd := installedCfg.ContextLoader.SessionStart[0].Command

	tempRepo := createTempGitRepo(t)

	type agyDecision struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}

	t.Run("pre_tool_use_guard_safe_command_allowed", func(t *testing.T) {
		payload := mustJSON(t, map[string]any{
			"hookEventName": "PreToolUse",
			"cwd":           tempRepo,
			"toolCall": map[string]any{
				"id":   "call-1",
				"name": "run_command",
				"args": map[string]any{"CommandLine": "go test ./..."},
			},
		})
		rc, stdout, stderr := runHookCommand(t, pluginDir, guardCmd, payload)
		if rc != 0 {
			t.Fatalf("expected exit 0, got %d; stdout=%q stderr=%q", rc, stdout, stderr)
		}
		var dec agyDecision
		if err := json.Unmarshal([]byte(stdout), &dec); err != nil {
			t.Fatalf("unmarshal stdout %q: %v", stdout, err)
		}
		if dec.Decision != "allow" {
			t.Fatalf("expected decision allow, got %+v", dec)
		}
	})

	t.Run("pre_tool_use_guard_dangerous_command_denied", func(t *testing.T) {
		payload := mustJSON(t, map[string]any{
			"hookEventName": "PreToolUse",
			"cwd":           tempRepo,
			"toolCall": map[string]any{
				"id":   "call-2",
				"name": "run_command",
				"args": map[string]any{"CommandLine": "git push --force origin main"},
			},
		})
		rc, stdout, stderr := runHookCommand(t, pluginDir, guardCmd, payload)
		if rc != 0 {
			t.Fatalf("expected exit 0 for AGY deny, got %d; stdout=%q stderr=%q", rc, stdout, stderr)
		}
		var dec agyDecision
		if err := json.Unmarshal([]byte(stdout), &dec); err != nil {
			t.Fatalf("unmarshal stdout %q: %v", stdout, err)
		}
		if dec.Decision != "deny" || strings.TrimSpace(dec.Reason) == "" {
			t.Fatalf("expected decision deny with non-empty reason, got %+v", dec)
		}
		if strings.TrimSpace(stderr) == "" {
			t.Fatalf("expected non-empty stderr on deny")
		}
	})

	t.Run("pre_tool_use_golden_rule_clean_repo_allowed", func(t *testing.T) {
		payload := mustJSON(t, map[string]any{
			"hookEventName": "PreToolUse",
			"cwd":           tempRepo,
			"toolCall": map[string]any{
				"id":   "call-3",
				"name": "run_command",
				"args": map[string]any{"CommandLine": "go test ./..."},
			},
		})
		rc, stdout, stderr := runHookCommand(t, pluginDir, goldenRuleCmd, payload)
		if rc != 0 {
			t.Fatalf("expected exit 0, got %d; stdout=%q stderr=%q", rc, stdout, stderr)
		}
		var dec agyDecision
		if err := json.Unmarshal([]byte(stdout), &dec); err != nil {
			t.Fatalf("unmarshal stdout %q: %v", stdout, err)
		}
		if dec.Decision != "allow" {
			t.Fatalf("expected decision allow, got %+v", dec)
		}
	})

	t.Run("pre_tool_use_golden_rule_tampered_test_denied", func(t *testing.T) {
		tamperedRepo := createTempGitRepo(t)
		testFile := filepath.Join(tamperedRepo, "internal", "sample", "sample_test.go")
		if err := os.WriteFile(testFile, []byte("package sample\n// tampered\n"), 0o644); err != nil {
			t.Fatalf("tamper test file: %v", err)
		}

		payload := mustJSON(t, map[string]any{
			"hookEventName": "PreToolUse",
			"cwd":           tamperedRepo,
			"toolCall": map[string]any{
				"id":   "call-4",
				"name": "run_command",
				"args": map[string]any{"CommandLine": "go test ./..."},
			},
		})
		rc, stdout, stderr := runHookCommand(t, pluginDir, goldenRuleCmd, payload)
		if rc != 0 {
			t.Fatalf("expected exit 0 for AGY deny, got %d; stdout=%q stderr=%q", rc, stdout, stderr)
		}
		var dec agyDecision
		if err := json.Unmarshal([]byte(stdout), &dec); err != nil {
			t.Fatalf("unmarshal stdout %q: %v", stdout, err)
		}
		if dec.Decision != "deny" || strings.TrimSpace(dec.Reason) == "" {
			t.Fatalf("expected decision deny with non-empty reason, got %+v", dec)
		}
		if strings.TrimSpace(stderr) == "" {
			t.Fatalf("expected non-empty stderr on golden-rule deny")
		}
	})

	t.Run("pre_tool_use_golden_rule_non_git_cwd_skips_with_warning", func(t *testing.T) {
		nonGitDir := t.TempDir()
		payload := mustJSON(t, map[string]any{
			"hookEventName": "PreToolUse",
			"cwd":           nonGitDir,
			"toolCall": map[string]any{
				"id":   "call-5",
				"name": "run_command",
				"args": map[string]any{"CommandLine": "go test ./..."},
			},
		})
		rc, stdout, stderr := runHookCommand(t, pluginDir, goldenRuleCmd, payload)
		if rc != 0 {
			t.Fatalf("expected exit 0 for AGY non-git skip, got %d; stdout=%q stderr=%q", rc, stdout, stderr)
		}
		var dec agyDecision
		if err := json.Unmarshal([]byte(stdout), &dec); err != nil {
			t.Fatalf("unmarshal stdout %q: %v", stdout, err)
		}
		if dec.Decision != "allow" {
			t.Fatalf("expected decision allow, got %+v", dec)
		}
		if !strings.Contains(stderr, "WARN [guard/golden-rule]") || !strings.Contains(stderr, "not a git repository") {
			t.Fatalf("expected concise non-git warning on stderr, got %q", stderr)
		}
		if strings.Contains(stderr, "usage: git diff") || strings.Contains(stderr, "--no-index") {
			t.Fatalf("stderr should not leak git diff usage text, got %q", stderr)
		}
	})

	t.Run("pre_tool_use_edit_tracked_test_denied", func(t *testing.T) {
		payload := mustJSON(t, map[string]any{
			"hookEventName": "PreToolUse",
			"cwd":           tempRepo,
			"toolCall": map[string]any{
				"id":   "call-edit-1",
				"name": "edit_file",
				"args": map[string]any{"Path": "internal/sample/sample_test.go"},
			},
		})
		rc, stdout, stderr := runHookCommand(t, pluginDir, fileEditGuardCmd, payload)
		if rc != 0 {
			t.Fatalf("expected exit 0 for AGY file-edit deny, got %d; stdout=%q stderr=%q", rc, stdout, stderr)
		}
		var dec agyDecision
		if err := json.Unmarshal([]byte(stdout), &dec); err != nil {
			t.Fatalf("unmarshal stdout %q: %v", stdout, err)
		}
		if dec.Decision != "deny" || strings.TrimSpace(dec.Reason) == "" {
			t.Fatalf("expected decision deny with non-empty reason, got %+v", dec)
		}
		if strings.TrimSpace(stderr) == "" {
			t.Fatalf("expected non-empty stderr on file-edit deny")
		}
	})

	t.Run("pre_tool_use_write_new_test_allowed", func(t *testing.T) {
		payload := mustJSON(t, map[string]any{
			"hookEventName": "PreToolUse",
			"cwd":           tempRepo,
			"toolCall": map[string]any{
				"id":   "call-write-1",
				"name": "write_file",
				"args": map[string]any{"Path": "internal/sample/brand_new_test.go"},
			},
		})
		rc, stdout, stderr := runHookCommand(t, pluginDir, fileEditGuardCmd, payload)
		if rc != 0 {
			t.Fatalf("expected exit 0 for AGY new test allow, got %d; stdout=%q stderr=%q", rc, stdout, stderr)
		}
		var dec agyDecision
		if err := json.Unmarshal([]byte(stdout), &dec); err != nil {
			t.Fatalf("unmarshal stdout %q: %v", stdout, err)
		}
		if dec.Decision != "allow" {
			t.Fatalf("expected decision allow, got %+v", dec)
		}
	})

	t.Run("session_start_context_reads_cwd_not_plugin_dir", func(t *testing.T) {
		payload := mustJSON(t, map[string]any{
			"hookEventName": "SessionStart",
			"cwd":           tempRepo,
			"source":        "startup",
		})
		rc, stdout, stderr := runHookCommand(t, pluginDir, contextCmd, payload)
		if rc != 0 {
			t.Fatalf("expected exit 0, got %d; stdout=%q stderr=%q", rc, stdout, stderr)
		}
		var resp struct {
			InjectSteps []struct {
				SystemMessage *struct {
					SystemMessage string `json:"systemMessage"`
				} `json:"systemMessage"`
			} `json:"injectSteps"`
		}
		if err := json.Unmarshal([]byte(stdout), &resp); err != nil {
			t.Fatalf("unmarshal SessionStart stdout %q: %v", stdout, err)
		}
		if len(resp.InjectSteps) == 0 || resp.InjectSteps[0].SystemMessage == nil {
			t.Fatalf("expected injectSteps[0].systemMessage, got %+v", resp)
		}
		msg := resp.InjectSteps[0].SystemMessage.SystemMessage
		if !strings.Contains(msg, testProjectContextMarker) {
			t.Fatalf("expected injected context to contain %q, got:\n%s", testProjectContextMarker, msg)
		}
	})
}

func TestIntegration_CodexHooks(t *testing.T) {
	binPath := buildAiddBinary(t)
	root := repoRoot(t)

	// 1. Parse real adapters/codex/hooks.json and assert "hooks" is the sole root key.
	rawSourceCodex, err := os.ReadFile(filepath.Join(root, "adapters", "codex", "hooks.json"))
	if err != nil {
		t.Fatalf("read adapters/codex/hooks.json: %v", err)
	}
	var rootObj map[string]any
	if err := json.Unmarshal(rawSourceCodex, &rootObj); err != nil {
		t.Fatalf("parse adapters/codex/hooks.json: %v", err)
	}
	if len(rootObj) != 1 {
		t.Fatalf("expected adapters/codex/hooks.json to have 1 root key, got %d: %v", len(rootObj), rootObj)
	}
	if _, ok := rootObj["hooks"]; !ok {
		t.Fatalf("expected adapters/codex/hooks.json sole root key to be \"hooks\", got %v", rootObj)
	}

	// 2. Pre-seed <codexDir>/hooks.json with third-party UserPromptSubmit and SessionStart hooks.
	codexDir := t.TempDir()
	codexHooksPath := filepath.Join(codexDir, "hooks.json")
	preSeed := map[string]any{
		"hooks": map[string]any{
			"UserPromptSubmit": []any{
				map[string]any{
					"matcher": ".*",
					"hooks": []any{
						map[string]any{
							"type":    "command",
							"command": "echo third-party-user-prompt",
						},
					},
				},
			},
			"SessionStart": []any{
				map[string]any{
					"matcher": "startup",
					"hooks": []any{
						map[string]any{
							"type":    "command",
							"command": "echo third-party-session-start",
						},
					},
				},
			},
		},
	}
	if err := os.WriteFile(codexHooksPath, []byte(mustJSON(t, preSeed)+"\n"), 0o644); err != nil {
		t.Fatalf("write pre-seeded codex hooks.json: %v", err)
	}

	// 3. Run aidd install --runtime codex twice and assert idempotency + preservation.
	rc1, out1, errOut1 := runCmd(t, root, "", binPath,
		"install",
		"--runtime", "codex",
		"--source", root,
		"--target", codexDir,
		"--binary", binPath,
	)
	if rc1 != 0 {
		t.Fatalf("first aidd install --runtime codex failed (rc=%d)\nstdout: %s\nstderr: %s", rc1, out1, errOut1)
	}
	afterRun1, err := os.ReadFile(codexHooksPath)
	if err != nil {
		t.Fatalf("read codex hooks.json after run 1: %v", err)
	}

	rc2, out2, errOut2 := runCmd(t, root, "", binPath,
		"install",
		"--runtime", "codex",
		"--source", root,
		"--target", codexDir,
		"--binary", binPath,
	)
	if rc2 != 0 {
		t.Fatalf("second aidd install --runtime codex failed (rc=%d)\nstdout: %s\nstderr: %s", rc2, out2, errOut2)
	}
	afterRun2, err := os.ReadFile(codexHooksPath)
	if err != nil {
		t.Fatalf("read codex hooks.json after run 2: %v", err)
	}

	if !bytes.Equal(afterRun1, afterRun2) {
		t.Fatalf("expected idempotent codex hooks.json across installs\n--- run 1 ---\n%s\n--- run 2 ---\n%s", string(afterRun1), string(afterRun2))
	}

	var installedDoc codexHooksDocument
	if err := json.Unmarshal(afterRun2, &installedDoc); err != nil {
		t.Fatalf("parse installed codex hooks.json: %v", err)
	}

	// Verify third-party hooks were preserved.
	var foundThirdPartyPrompt, foundThirdPartySession bool
	for _, g := range installedDoc.Hooks["UserPromptSubmit"] {
		for _, h := range g.Hooks {
			if h.Command == "echo third-party-user-prompt" {
				foundThirdPartyPrompt = true
			}
		}
	}
	for _, g := range installedDoc.Hooks["SessionStart"] {
		for _, h := range g.Hooks {
			if h.Command == "echo third-party-session-start" {
				foundThirdPartySession = true
			}
		}
	}
	if !foundThirdPartyPrompt {
		t.Fatalf("expected third-party UserPromptSubmit hook to be preserved; doc=%s", string(afterRun2))
	}
	if !foundThirdPartySession {
		t.Fatalf("expected third-party SessionStart hook to be preserved; doc=%s", string(afterRun2))
	}

	// Extract installed aidd commands.
	var guardCmd, goldenRuleCmd, contextCmd string
	for _, g := range installedDoc.Hooks["PreToolUse"] {
		for _, h := range g.Hooks {
			if strings.Contains(h.Command, "guard --golden-rule --runtime codex") {
				goldenRuleCmd = h.Command
			} else if strings.Contains(h.Command, "guard --runtime codex") {
				guardCmd = h.Command
			}
		}
	}
	for _, g := range installedDoc.Hooks["SessionStart"] {
		for _, h := range g.Hooks {
			if strings.Contains(h.Command, "context --runtime codex") {
				contextCmd = h.Command
			}
		}
	}
	if guardCmd == "" || goldenRuleCmd == "" || contextCmd == "" {
		t.Fatalf("missing expected installed codex hook commands: guard=%q golden=%q context=%q", guardCmd, goldenRuleCmd, contextCmd)
	}

	tempRepo := createTempGitRepo(t)

	type codexDecision struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}

	t.Run("pre_tool_use_guard_safe_command_allowed", func(t *testing.T) {
		payload := mustJSON(t, map[string]any{
			"tool_name":  "Bash",
			"tool_input": map[string]any{"command": "go test ./..."},
			"cwd":        tempRepo,
		})
		rc, stdout, stderr := runHookCommand(t, codexDir, guardCmd, payload)
		if rc != 0 {
			t.Fatalf("expected exit 0, got %d; stdout=%q stderr=%q", rc, stdout, stderr)
		}
		if strings.TrimSpace(stdout) != "" {
			t.Fatalf("expected empty stdout on Codex allow, got %q", stdout)
		}
	})

	t.Run("pre_tool_use_guard_dangerous_command_blocked", func(t *testing.T) {
		payload := mustJSON(t, map[string]any{
			"tool_name":  "Bash",
			"tool_input": map[string]any{"command": "rm -rf /"},
			"cwd":        tempRepo,
		})
		rc, stdout, stderr := runHookCommand(t, codexDir, guardCmd, payload)
		if rc != 2 {
			t.Fatalf("expected exit 2 for Codex block, got %d; stdout=%q stderr=%q", rc, stdout, stderr)
		}
		var dec codexDecision
		if err := json.Unmarshal([]byte(stdout), &dec); err != nil {
			t.Fatalf("unmarshal stdout %q: %v", stdout, err)
		}
		if dec.Decision != "block" || strings.TrimSpace(dec.Reason) == "" {
			t.Fatalf("expected decision block with non-empty reason, got %+v", dec)
		}
		if strings.TrimSpace(stderr) == "" {
			t.Fatalf("expected non-empty stderr on Codex block")
		}
	})

	t.Run("pre_tool_use_golden_rule_tampered_test_blocked", func(t *testing.T) {
		tamperedRepo := createTempGitRepo(t)
		testFile := filepath.Join(tamperedRepo, "internal", "sample", "sample_test.go")
		if err := os.WriteFile(testFile, []byte("package sample\n// tampered\n"), 0o644); err != nil {
			t.Fatalf("tamper test file: %v", err)
		}

		payload := mustJSON(t, map[string]any{
			"tool_name":  "Bash",
			"tool_input": map[string]any{"command": "go test ./..."},
			"cwd":        tamperedRepo,
		})
		rc, stdout, stderr := runHookCommand(t, codexDir, goldenRuleCmd, payload)
		if rc != 2 {
			t.Fatalf("expected exit 2 for Codex golden-rule block, got %d; stdout=%q stderr=%q", rc, stdout, stderr)
		}
		var dec codexDecision
		if err := json.Unmarshal([]byte(stdout), &dec); err != nil {
			t.Fatalf("unmarshal stdout %q: %v", stdout, err)
		}
		if dec.Decision != "block" || strings.TrimSpace(dec.Reason) == "" {
			t.Fatalf("expected decision block with non-empty reason, got %+v", dec)
		}
		if strings.TrimSpace(stderr) == "" {
			t.Fatalf("expected non-empty stderr on Codex golden-rule block")
		}
	})

	t.Run("pre_tool_use_golden_rule_non_git_cwd_skips_with_warning", func(t *testing.T) {
		nonGitDir := t.TempDir()
		payload := mustJSON(t, map[string]any{
			"tool_name":  "Bash",
			"tool_input": map[string]any{"command": "go test ./..."},
			"cwd":        nonGitDir,
		})
		rc, stdout, stderr := runHookCommand(t, codexDir, goldenRuleCmd, payload)
		if rc != 0 {
			t.Fatalf("expected exit 0 for Codex non-git skip, got %d; stdout=%q stderr=%q", rc, stdout, stderr)
		}
		if strings.TrimSpace(stdout) != "" {
			t.Fatalf("expected empty stdout on Codex allow, got %q", stdout)
		}
		if !strings.Contains(stderr, "WARN [guard/golden-rule]") || !strings.Contains(stderr, "not a git repository") {
			t.Fatalf("expected concise non-git warning on stderr, got %q", stderr)
		}
		if strings.Contains(stderr, "usage: git diff") || strings.Contains(stderr, "--no-index") {
			t.Fatalf("stderr should not leak git diff usage text, got %q", stderr)
		}
	})

	t.Run("session_start_context_returns_additional_context", func(t *testing.T) {
		payload := mustJSON(t, map[string]any{
			"source":          "startup",
			"cwd":             tempRepo,
			"hook_event_name": "SessionStart",
		})
		rc, stdout, stderr := runHookCommand(t, codexDir, contextCmd, payload)
		if rc != 0 {
			t.Fatalf("expected exit 0, got %d; stdout=%q stderr=%q", rc, stdout, stderr)
		}
		var resp struct {
			HookSpecificOutput struct {
				HookEventName     string `json:"hookEventName"`
				AdditionalContext string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(stdout), &resp); err != nil {
			t.Fatalf("unmarshal Codex SessionStart stdout %q: %v", stdout, err)
		}
		if resp.HookSpecificOutput.HookEventName != "SessionStart" {
			t.Fatalf("expected hookEventName SessionStart, got %q", resp.HookSpecificOutput.HookEventName)
		}
		if !strings.Contains(resp.HookSpecificOutput.AdditionalContext, testProjectContextMarker) {
			t.Fatalf("expected additionalContext to contain %q, got:\n%s", testProjectContextMarker, resp.HookSpecificOutput.AdditionalContext)
		}
	})
}
