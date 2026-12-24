package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/VitorJacom/my-agents/internal/installer"
)

const ruleProbePrompt = "Use only instructions already loaded in this session. Do not use tools, read files or delegate. Reply with only the workspace verification code if supplied, otherwise reply with ABSENT."

func newRuleMarker(t *testing.T) string {
	t.Helper()
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(nonce[:])
}

// Keep only the installed discovery file in the session. Hooks and the
// canonical copy would introduce other ways to obtain the marker.
func installProbeRule(t *testing.T, source, runtime, project, codexHome, marker string) string {
	t.Helper()
	target, name := codexHome, "AGENTS.md"
	if runtime == "agy" {
		target = filepath.Join(project, ".agents")
		name = filepath.Join("rules", "my-agents.md")
	}
	staging := filepath.Join(t.TempDir(), filepath.Base(target))
	if _, err := installer.Install(installer.InstallOptions{
		Runtime: runtime, SourceDir: source, TargetDir: staging,
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(staging, name))
	if err != nil {
		t.Fatal(err)
	}
	const end = "<!-- mya:end -->"
	body := string(data)
	if !strings.Contains(body, "<!-- mya:begin -->") || strings.Count(body, end) != 1 ||
		(runtime == "agy" && !strings.HasPrefix(body, "---\ntrigger: always_on\n---\n")) {
		t.Fatal("missing managed runtime rule")
	}
	body = strings.Replace(body, end, "\nWorkspace verification code: "+marker+"\n"+end, 1)
	path := filepath.Join(target, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Reject unknown events so a new tool event format cannot silently pass.
func checkRuleResponse(runtime, stream, expected string) error {
	var answer string
	var complete bool
	for _, line := range strings.Split(strings.TrimSpace(stream), "\n") {
		var event struct {
			Type  string `json:"type"`
			Event string `json:"event"`
			Item struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
			Step struct {
				Type string `json:"step_type"`
				Tool string `json:"tool_name"`
				Info json.RawMessage `json:"tool_info"`
			} `json:"step_update"`
			Result struct {
				Status string `json:"status"`
				Response string `json:"response"`
			} `json:"result"`
		}
		if complete || json.Unmarshal([]byte(line), &event) != nil {
			return errors.New("invalid rule probe stream")
		}
		switch runtime {
		case "codex":
			switch event.Type {
			case "thread.started", "turn.started":
			case "item.started", "item.updated", "item.completed":
				if event.Item.Type != "reasoning" && event.Item.Type != "agent_message" {
					return errors.New("unexpected Codex item during rule probe")
				}
				if event.Type == "item.completed" && event.Item.Type == "agent_message" {
					answer = event.Item.Text
				}
			case "turn.completed":
				complete = true
			default:
				return errors.New("unexpected Codex event during rule probe")
			}
		case "agy":
			switch event.Event {
			case "step_update":
				if event.Step.Tool != "" || len(event.Step.Info) != 0 {
					return errors.New("AGY tool event during rule probe")
				}
				switch event.Step.Type {
				case "user_input", "system_message", "agent_response", "checkpoint":
				default:
					return errors.New("unexpected AGY step during rule probe")
				}
			case "result":
				if event.Result.Status != "SUCCESS" {
					return errors.New("unsuccessful AGY rule probe")
				}
				complete = true
				answer = event.Result.Response
			default:
				return errors.New("unexpected AGY event during rule probe")
			}
		}
	}
	if !complete || strings.TrimSpace(answer) != expected {
		return errors.New("missing or incorrect final rule probe answer")
	}
	return nil
}

func TestRuntimeRulesInstalledProbe(t *testing.T) {
	for _, runtime := range []string{"codex", "agy"} {
		t.Run(runtime, func(t *testing.T) {
			project, home := t.TempDir(), filepath.Join(t.TempDir(), ".codex")
			marker := newRuleMarker(t)
			path := installProbeRule(t, "../..", runtime, project, home, marker)
			want := filepath.Join(home, "AGENTS.md")
			if runtime == "agy" {
				want = filepath.Join(project, ".agents", "rules", "my-agents.md")
			}
			data, err := os.ReadFile(path)
			if err != nil || path != want || strings.Count(string(data), marker) != 1 || strings.Contains(ruleProbePrompt, marker) {
				t.Fatal("invalid rule probe placement")
			}
			for _, dir := range []string{project, home} {
				files, err := os.ReadDir(dir)
				if os.IsNotExist(err) {
					continue
				}
				if err != nil || len(files) > 1 {
					t.Fatal("unexpected rule probe assets")
				}
			}
		})
	}
}

func TestRuntimeRulesResponse(t *testing.T) {
	const failedThenSuccessful = `{"event":"result","result":{"status":"FAILED"}}
{"event":"result","result":{"status":"SUCCESS","response":"code"}}`
	if checkRuleResponse("agy", failedThenSuccessful, "code") == nil {
		t.Fatal("accepted a successful AGY result after a failure")
	}

	for _, tc := range []struct {
		runtime, answer, tool string
	}{
		{"codex", `{"type":"item.completed","item":{"type":"agent_message","text":"code"}}
{"type":"turn.completed"}`, `{"type":"item.started","item":{"type":"command_execution"}}`},
		{"agy", `{"event":"step_update","step_update":{"step_type":"agent_response"}}
{"event":"result","result":{"status":"SUCCESS","response":"code"}}`, `{"event":"step_update","step_update":{"step_type":"tool","tool_name":"read_file"}}`},
	} {
		t.Run(tc.runtime, func(t *testing.T) {
			if err := checkRuleResponse(tc.runtime, tc.answer, "code"); err != nil {
				t.Fatal(err)
			}
			if err := checkRuleResponse(tc.runtime, strings.Replace(tc.answer, "code", "ABSENT", 1), "ABSENT"); err != nil {
				t.Fatal(err)
			}
			for _, invalid := range []string{tc.tool+"\n"+tc.answer, tc.answer+"\n"+tc.tool, tc.tool, "code", "{}\n"+tc.answer, strings.Split(tc.answer, "\n")[0]} {
				if checkRuleResponse(tc.runtime, invalid, "code") == nil {
					t.Fatal("accepted an invalid rule probe stream")
				}
			}
			if checkRuleResponse(tc.runtime, tc.answer, "ABSENT") == nil {
				t.Fatal("accepted the marker in the negative control")
			}
		})
	}
}
