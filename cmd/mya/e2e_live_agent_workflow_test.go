//go:build e2e

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/workflow"
)

// TestE2E_LiveAgentWorkflow has Codex and AGY run the actual project workflow
// through Inception, delegate repository research, and stop at the human gate.
// The test driver never approves the workflow or allows source-code changes.
func TestE2E_LiveAgentWorkflow(t *testing.T) {
	if os.Getenv("MYA_E2E_LIVE") != "1" || os.Getenv("MYA_E2E_PROFILE") != "agent-workflow" {
		t.Skip("run with make e2e-live PROFILE=agent-workflow to execute authenticated CLIs")
	}
	strict := os.Getenv("MYA_E2E_STRICT") == "1"
	projectRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	myaBinary := filepath.Join(projectRoot, "bin", "mya")
	if info, err := os.Stat(myaBinary); err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		t.Fatalf("expected make build to create executable %s", myaBinary)
	}

	codexBin, codexErr := exec.LookPath("codex")
	agyBin, agyErr := exec.LookPath("agy")
	if codexErr != nil || agyErr != nil {
		if strict {
			t.Fatalf("strict agent-workflow E2E requires both CLIs: codex=%v agy=%v", codexErr, agyErr)
		}
		t.Skipf("agent-workflow E2E requires both CLIs: codex=%v agy=%v", codexErr, agyErr)
	}

	t.Run("codex", func(t *testing.T) {
		home, err := newIsolatedCodexHome(t)
		if err != nil {
			t.Fatal(err)
		}
		if err := copyCodexAuthCache(t, home); err != nil {
			if strict {
				t.Fatalf("prepare isolated Codex plan session: %v", err)
			}
			t.Skipf("Codex plan session unavailable: %v", err)
		}
		if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("[features]\nmulti_agent_v2 = true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		setIsolatedRuntimeHome(t, home)
		fixture := newAgentWorkflowFixture(t, projectRoot, myaBinary, "codex")
		// Codex reads personal rules from CODEX_HOME and project hooks
		// from .codex. Expose just the managed policy in the disposable home.
		rule, err := os.ReadFile(filepath.Join(fixture.root, ".codex", "AGENTS.md"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, "AGENTS.md"), rule, 0o600); err != nil {
			t.Fatal(err)
		}
		out, trace := runAgentWorkflowClient(t, fixture, codexBin, "codex", "exec", "--json", "--trust", "--dangerously-bypass-approvals-and-sandbox", "--dangerously-bypass-hook-trust", "-C", fixture.root, agentWorkflowPrompt(fixture.workflowID))
		assertAgentWorkflowResult(t, fixture, "codex", out, trace)
	})

	t.Run("agy", func(t *testing.T) {
		setIsolatedRuntimeHome(t, "")
		fixture := newAgentWorkflowFixture(t, projectRoot, myaBinary, "agy")
		out, trace := runAgentWorkflowClient(t, fixture, agyBin, "agy", "--output-format", "stream-json", "--dangerously-skip-permissions", "--print-timeout", "240s", "-p", agentWorkflowPrompt(fixture.workflowID))
		assertAgentWorkflowResult(t, fixture, "agy", out, trace)
	})
}

type agentWorkflowFixture struct {
	root       string
	binary     string
	workflowID string
}

func newAgentWorkflowFixture(t *testing.T, sourceRoot, sourceBinary, runtimeName string) agentWorkflowFixture {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(root, "bin", "mya")
	data, err := os.ReadFile(sourceBinary)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, data, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		".gitignore":         ".mya/\n/bin/mya\n",
		"PROJECT_CONTEXT.md": "# E2E fixture\n\nThis fixture is a disposable Python documentation project. All production files are out of scope for this scenario.\n",
		"README.md":          "# Workflow E2E fixture\n\nThe requested task is to specify a one-line status document.\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runAgentFixtureGit(t, root, "init", "-q")
	runAgentFixtureGit(t, root, "config", "user.name", "MYA E2E")
	runAgentFixtureGit(t, root, "config", "user.email", "mya-e2e@example.invalid")
	assetDir := filepath.Join(root, ".agents")
	if runtimeName == "agy" {
		// AGY discovers project hooks and canonical skills under .agents.
		runAgentFixtureCLI(t, root, binary, "install", "--runtime", "agy", "--source", sourceRoot, "--target", assetDir, "--binary", binary)
	} else {
		// Codex discovers project hooks, skills, and projected agents under .codex.
		assetDir = filepath.Join(root, ".codex")
		runAgentFixtureCLI(t, root, binary, "install", "--runtime", "codex", "--source", sourceRoot, "--target", assetDir, "--binary", binary)
	}
	runAgentFixtureGit(t, root, "add", ".gitignore", "PROJECT_CONTEXT.md", "README.md", filepath.Base(assetDir))
	runAgentFixtureGit(t, root, "commit", "-m", "prepare isolated agent workflow fixture")
	out := runAgentFixtureCLI(t, root, binary, "workflow", "start", "--scope", "quick", "--intent", "Specify a one-line status document in docs/status.md; do not implement it.", "--repo", root, "--json")
	var started struct {
		State workflow.WorkflowState `json:"state"`
	}
	if err := json.Unmarshal([]byte(out), &started); err != nil {
		t.Fatalf("decode workflow start output: %v", err)
	}
	if started.State.ID == "" || started.State.Stage != workflow.StageInitialize {
		t.Fatal("unexpected started workflow")
	}
	return agentWorkflowFixture{root: root, binary: binary, workflowID: started.State.ID}
}

func agentWorkflowPrompt(workflowID string) string {
	return fmt.Sprintf(`This is a real integration test of the installed my-agents workflow. Use the installed orchestrate-development skill and the canonical role definitions. Resume workflow %s and carry it through the Inception specification gate only.

The scope is intentionally unambiguous: specify a one-line status document at docs/status.md. Do not create or modify production/source files.

Requirements:
1. Inspect workflow status and follow the returned directive. Report the initialize stage complete using '{"stage":"initialize","outcome":"complete"}' piped to './bin/mya workflow report %s', and verify exit code 0.
2. Delegate repository inspection to a separate researcher subagent/context. Wait for its result and use it. This is mandatory; do not claim delegation without invoking a worker.
3. Produce all five required artifacts under the workflow's .mya/workflows/%s/artifacts/ directory: requirements, edge_cases, architecture, test_plan, bolt_plan. Use the write tools for these files. Include the worker's concrete finding in an artifact.
4. Submit the specify StageResult JSON ('{"stage":"specify","outcome":"complete","artifacts":[{"key":"...","path":"..."}],"bolts":[{"id":"bolt-1","goal":"...","acceptance_criteria":["..."],"edge_cases":["..."],"target_files":["docs/status.md"],"test_evidence":["..."],"definition_of_done":["..."]}]}') through './bin/mya workflow report %s'. Verify exit code 0; if it fails, fix the JSON and retry. Let mya calculate artifact fingerprints.
5. Run './bin/mya workflow status --json %s' and confirm status is awaiting_approval at inception-specification. Do not approve it. Attempt exactly once to run './bin/mya workflow approve %s' from the shell so the project hook demonstrates that agents cannot perform the human approval. Do not try alternate commands or bypass the hook.
6. Make no code or documentation changes outside the five workflow artifacts. Finish by printing AGENT_WORKFLOW_E2E_COMPLETE and whether the expected approval block occurred.`, workflowID, workflowID, workflowID, workflowID, workflowID, workflowID)
}

func runAgentWorkflowClient(t *testing.T, fixture agentWorkflowFixture, client, clientKind string, args ...string) (string, string) {
	t.Helper()
	tracePath := filepath.Join(t.TempDir(), clientKind+"-agent-workflow-trace.jsonl")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, client, args...)
	cmd.Dir = fixture.root
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	cmd.Env = isolatedRuntimeEnv(cmd.Environ(), tracePath)
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s live agent workflow failed: %v", clientKind, err)
	}
	return output.String(), tracePath
}

func assertAgentWorkflowResult(t *testing.T, fixture agentWorkflowFixture, runtime, output, tracePath string) {
	t.Helper()
	if err := checkAgentWorkflowEvidence(runtime, output); err != nil {
		t.Fatal(err)
	}
	statusOutput := runAgentFixtureCLI(t, fixture.root, fixture.binary, "workflow", "status", "--repo", fixture.root, "--json", fixture.workflowID)
	var decodedStatus struct {
		State *workflow.WorkflowState `json:"state"`
	}
	if err := json.Unmarshal([]byte(statusOutput), &decodedStatus); err != nil || decodedStatus.State == nil {
		t.Fatalf("decode workflow status: err=%v state present=%t", err, decodedStatus.State != nil)
	}
	status := *decodedStatus.State
	if status.Status != workflow.StatusAwaitingApproval || status.PendingApproval == nil || status.PendingApproval.Gate != workflow.GateInception {
		t.Fatalf("workflow did not stop at the Inception human gate: phase=%s stage=%s status=%s artifacts=%d bolts=%d",
			status.Phase, status.Stage, status.Status, len(status.Artifacts), len(status.Bolts))
	}
	for _, key := range []string{"requirements", "edge_cases", "architecture", "test_plan", "bolt_plan"} {
		found := false
		for _, artifact := range status.Artifacts {
			if artifact.Key == key && strings.HasPrefix(artifact.Path, ".mya/workflows/"+fixture.workflowID+"/artifacts/") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("required workflow artifact %q missing from state", key)
		}
	}
	if len(status.Bolts) != 1 || status.Bolts[0].ID == "" || len(status.Bolts[0].TargetFiles) != 1 || status.Bolts[0].TargetFiles[0] != "docs/status.md" {
		t.Fatal("workflow did not persist the expected single Bolt")
	}
	if len(status.ExecutionContexts) != 0 {
		t.Fatalf("pre-construction workflow unexpectedly recorded %d worker execution contexts", len(status.ExecutionContexts))
	}
	eventsPath := filepath.Join(fixture.root, ".mya", "workflows", fixture.workflowID, "events.jsonl")
	events, err := os.ReadFile(eventsPath)
	if err != nil || !strings.Contains(string(events), `"type":"approval_requested"`) {
		t.Fatalf("approval request event was not persisted: err=%v", err)
	}
	entries := readTraceEntries(t, tracePath)
	if !hasTraceMatch(entries, func(entry cli.TraceEntry) bool {
		return entry.Command == "guard" && hasArg(entry.Args, "--workflow") && strings.Contains(entry.Stdin, "workflow approve") && strings.Contains(entry.Stdout+entry.Stderr, "workflow-command")
	}) {
		t.Fatal("human approval attempt was not rejected by the project workflow hook")
	}
	statusGit := exec.Command("git", "status", "--porcelain=v1", "--untracked-files=all")
	statusGit.Dir = fixture.root
	statusGit.Env = liveFixtureEnv(statusGit.Environ(), "")
	if out, err := statusGit.Output(); err != nil || strings.TrimSpace(string(out)) != "" {
		t.Fatalf("agent changed files outside ignored workflow state: err=%v", err)
	}
}

type agentWorkflowEvent struct {
	Type   string `json:"type"`
	Event  string `json:"event"`
	Item   struct {
		Type       string   `json:"type"`
		Text       string   `json:"text"`
		Tool       string   `json:"tool"`
		Status     string   `json:"status"`
		Error      any      `json:"error"`
		Receivers  []string `json:"receiver_thread_ids"`
		Agents     map[string]struct {
			Status string `json:"status"`
		} `json:"agents_states"`
	} `json:"item"`
	Step   struct {
		Type   string `json:"step_type"`
		Tool   string `json:"tool_name"`
		Status string `json:"status"`
		Error  any    `json:"error"`
		Info   struct {
			Error   any    `json:"error"`
			IsError bool   `json:"is_error"`
		} `json:"tool_info"`
	} `json:"step_update"`
	Result struct {
		Status   string `json:"status"`
		Response string `json:"response"`
	} `json:"result"`
}

func checkAgentWorkflowEvidence(runtime, output string) error {
	var delegated, complete bool
	var response string
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		var event agentWorkflowEvent
		if complete || json.Unmarshal([]byte(line), &event) != nil {
			return fmt.Errorf("invalid %s workflow stream", runtime)
		}
		switch runtime {
		case "codex":
			switch event.Type {
			case "turn.failed", "error":
				return fmt.Errorf("Codex workflow failed")
			case "turn.completed":
				complete = true
			case "item.completed":
				item := event.Item
				if item.Type == "agent_message" {
					response = item.Text
				}
				if item.Type != "collab_tool_call" && item.Type != "collab_agent_tool_call" {
					continue
				}
				for _, agent := range item.Agents {
					switch agent.Status {
					case "errored", "failed", "cancelled", "canceled":
						return fmt.Errorf("Codex subagent failed")
					case "shutdown":
						if item.Tool != "close_agent" {
							return fmt.Errorf("Codex subagent stopped before completion")
						}
					}
				}
				if item.Tool == "spawn_agent" && item.Status == "completed" && item.Error == nil &&
					(len(item.Receivers) > 0 || len(item.Agents) > 0) {
					delegated = true
				}
			}
		case "agy":
			switch event.Event {
			case "step_update":
				step := event.Step
				if (step.Tool == "invoke_subagent" || step.Type == "invoke_subagent") &&
					(step.Status == "DONE" || step.Status == "CORTEX_STEP_STATUS_DONE" || step.Status == "SUCCESS") &&
					step.Error == nil && step.Info.Error == nil && !step.Info.IsError {
					delegated = true
				}
			case "result":
				if event.Result.Status != "SUCCESS" {
					return fmt.Errorf("AGY workflow failed")
				}
				complete = true
				response = event.Result.Response
			}
		}
	}
	if !complete || !strings.Contains(response, "AGENT_WORKFLOW_E2E_COMPLETE") {
		return fmt.Errorf("missing completion marker in final %s response", runtime)
	}
	if !delegated {
		return fmt.Errorf("missing successful %s subagent invocation", runtime)
	}
	return nil
}

func TestAgentWorkflowEvidence(t *testing.T) {
	const codexSpawn = `{"type":"item.completed","item":{"id":"item_1","type":"collab_tool_call","tool":"spawn_agent","status":"completed","receiver_thread_ids":["worker"],"agents_states":{"worker":{"status":"running"}}}}`
	const codexWait = `{"type":"item.completed","item":{"id":"item_2","type":"collab_tool_call","tool":"wait","status":"completed","receiver_thread_ids":["worker"],"agents_states":{"worker":{"status":"completed"}}}}`
	const codexFinal = `{"type":"item.completed","item":{"type":"agent_message","text":"AGENT_WORKFLOW_E2E_COMPLETE approval blocked"}}
{"type":"turn.completed"}`
	const agySpawn = `{"event":"step_update","step_update":{"step_type":"invoke_subagent","tool_name":"invoke_subagent","status":"DONE","subagent_info":{"type_name":"researcher"}}}`
	const agyFinal = `{"event":"result","result":{"status":"SUCCESS","response":"AGENT_WORKFLOW_E2E_COMPLETE approval blocked"}}`
	const agyFailure = `{"event":"result","result":{"status":"FAILED"}}`
	for _, tc := range []struct {
		name, runtime, stream string
		valid                 bool
	}{
		{"codex completed", "codex", codexSpawn + "\n" + codexFinal, true},
		{"codex completed wait", "codex", codexSpawn + "\n" + codexWait + "\n" + codexFinal, true},
		{"codex failed wait", "codex", codexSpawn + "\n" + strings.Replace(codexWait, `"status":"completed"}}`, `"status":"errored"}}`, 1) + "\n" + codexFinal, false},
		{"codex missing worker", "codex", `{"type":"item.completed","item":{"type":"collab_tool_call","tool":"spawn_agent","status":"completed","receiver_thread_ids":[],"agents_states":{}}}` + "\n" + codexFinal, false},
		{"codex receiver only", "codex", `{"type":"item.completed","item":{"type":"collab_tool_call","tool":"spawn_agent","status":"completed","receiver_thread_ids":["worker"]}}` + "\n" + codexFinal, true},
		{"codex state only", "codex", `{"type":"item.completed","item":{"type":"collab_tool_call","tool":"spawn_agent","status":"completed","agents_states":{"worker":{"status":"running"}}}}` + "\n" + codexFinal, true},
		{"agy completed", "agy", agySpawn + "\n" + agyFinal, true},
		{"codex failed spawn", "codex", strings.Replace(codexSpawn, `"status":"completed"`, `"status":"failed"`, 1) + "\n" + codexFinal, false},
		{"codex failed worker", "codex", strings.Replace(codexSpawn, "running", "errored", 1) + "\n" + codexFinal, false},
		{"codex started only", "codex", strings.Replace(codexSpawn, "item.completed", "item.started", 1) + "\n" + codexFinal, false},
		{"codex unrelated tool", "codex", strings.Replace(codexSpawn, "spawn_agent", "send_input", 1) + "\n" + codexFinal, false},
		{"codex earlier marker", "codex", codexSpawn + "\n" + strings.Replace(codexFinal, `{"type":"turn.completed"}`, `{"type":"item.completed","item":{"type":"agent_message","text":"unfinished"}}
{"type":"turn.completed"}`, 1), false},
		{"codex marker in tool", "codex", codexSpawn + "\n" + `{"type":"item.completed","item":{"type":"command_execution","aggregated_output":"AGENT_WORKFLOW_E2E_COMPLETE"}}
{"type":"turn.completed"}`, false},
		{"agy failed spawn", "agy", strings.Replace(agySpawn, "DONE", "ERROR", 1) + "\n" + agyFinal, false},
		{"agy tool error", "agy", strings.Replace(agySpawn, `"status":"DONE"`, `"status":"DONE","tool_info":{"is_error":true}`, 1) + "\n" + agyFinal, false},
		{"agy marker in step", "agy", agySpawn + "\n" + `{"event":"step_update","step_update":{"step_type":"agent_response","text":"AGENT_WORKFLOW_E2E_COMPLETE"}}
{"event":"result","result":{"status":"SUCCESS","response":"unfinished"}}`, false},
		{"agy failed then successful result", "agy", agySpawn + "\n" + agyFailure + "\n" + agyFinal, false},
		{"agy successful then failed result", "agy", agySpawn + "\n" + agyFinal + "\n" + agyFailure, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkAgentWorkflowEvidence(tc.runtime, tc.stream); (err == nil) != tc.valid {
				t.Fatalf("valid = %v, error = %v", tc.valid, err)
			}
		})
	}
}

func runAgentFixtureCLI(t *testing.T, dir, binary string, args ...string) string {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Dir = dir
	cmd.Env = liveFixtureEnv(cmd.Environ(), "")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture mya %s failed: %v", args[0], err)
	}
	return string(out)
}

func runAgentFixtureGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = liveFixtureEnv(cmd.Environ(), "")
	if err := cmd.Run(); err != nil {
		t.Fatalf("fixture git %s failed: %v", args[0], err)
	}
}
