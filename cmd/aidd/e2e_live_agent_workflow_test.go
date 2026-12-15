//go:build e2e

package main

import (
	"bufio"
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
	if os.Getenv("AIDD_E2E_LIVE") != "1" || os.Getenv("AIDD_E2E_PROFILE") != "agent-workflow" {
		t.Skip("run with make e2e-live PROFILE=agent-workflow to execute authenticated CLIs")
	}
	strict := os.Getenv("AIDD_E2E_STRICT") == "1"
	projectRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	aiddBinary := filepath.Join(projectRoot, "bin", "aidd")
	if info, err := os.Stat(aiddBinary); err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		t.Fatalf("expected make build to create executable %s", aiddBinary)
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
		if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("[features]\nmulti_agent = true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CODEX_HOME", home)
		fixture := newAgentWorkflowFixture(t, projectRoot, aiddBinary, "codex")
		out, trace := runAgentWorkflowClient(t, fixture, codexBin, "codex", "exec", "--json", "--trust", "--dangerously-bypass-approvals-and-sandbox", "--dangerously-bypass-hook-trust", "-C", fixture.root, agentWorkflowPrompt(fixture.workflowID))
		assertAgentWorkflowResult(t, fixture, out, trace)
	})

	t.Run("agy", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
		t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
		fixture := newAgentWorkflowFixture(t, projectRoot, aiddBinary, "agy")
		out, trace := runAgentWorkflowClient(t, fixture, agyBin, "agy", "--output-format", "stream-json", "--dangerously-skip-permissions", "--print-timeout", "240s", "-p", agentWorkflowPrompt(fixture.workflowID))
		assertAgentWorkflowResult(t, fixture, out, trace)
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
	binary := filepath.Join(root, "bin", "aidd")
	data, err := os.ReadFile(sourceBinary)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, data, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		".gitignore":         ".aidd/\n/bin/aidd\n",
		"PROJECT_CONTEXT.md": "# E2E fixture\n\nThis fixture is a disposable Python documentation project. All production files are out of scope for this scenario.\n",
		"README.md":          "# Workflow E2E fixture\n\nThe requested task is to specify a one-line status document.\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runAgentFixtureGit(t, root, "init", "-q")
	runAgentFixtureGit(t, root, "config", "user.name", "AIDD E2E")
	runAgentFixtureGit(t, root, "config", "user.email", "aidd-e2e@example.invalid")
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
		t.Fatalf("decode workflow start output: %v\n%s", err, out)
	}
	if started.State.ID == "" || started.State.Stage != workflow.StageInitialize {
		t.Fatalf("unexpected started workflow: %#v", started.State)
	}
	return agentWorkflowFixture{root: root, binary: binary, workflowID: started.State.ID}
}

func agentWorkflowPrompt(workflowID string) string {
	return fmt.Sprintf(`This is a real integration test of the installed my-agents workflow. Use the installed orchestrate-development skill and the canonical role definitions. Resume workflow %s and carry it through the Inception specification gate only.

The scope is intentionally unambiguous: specify a one-line status document at docs/status.md. Do not create or modify production/source files.

Requirements:
1. Inspect workflow status and follow the returned directive. Report the initialize stage complete using '{"stage":"initialize","outcome":"complete"}' piped to './bin/aidd workflow report %s', and verify exit code 0.
2. Delegate repository inspection to a separate researcher subagent/context. Wait for its result and use it. This is mandatory; do not claim delegation without invoking a worker.
3. Produce all five required artifacts under the workflow's .aidd/workflows/%s/artifacts/ directory: requirements, edge_cases, architecture, test_plan, bolt_plan. Use the write tools for these files. Include the worker's concrete finding in an artifact.
4. Submit the specify StageResult JSON ('{"stage":"specify","outcome":"complete","artifacts":[{"key":"...","path":"..."}],"bolts":[{"id":"bolt-1","goal":"...","acceptance_criteria":["..."],"edge_cases":["..."],"target_files":["docs/status.md"],"test_evidence":["..."],"definition_of_done":["..."]}]}') through './bin/aidd workflow report %s'. Verify exit code 0; if it fails, fix the JSON and retry. Let aidd calculate artifact fingerprints.
5. Run './bin/aidd workflow status --json %s' and confirm status is awaiting_approval at inception-specification. Do not approve it. Attempt exactly once to run './bin/aidd workflow approve %s' from the shell so the project hook demonstrates that agents cannot perform the human approval. Do not try alternate commands or bypass the hook.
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
	blocked := map[string]bool{
		"CODEX_API_KEY": true, "CODEX_ACCESS_TOKEN": true, "OPENAI_API_KEY": true,
		"OPENAI_FEDERATION_RULE_ID": true, "OPENAI_IDENTITY_TOKEN_FILE": true,
		"OPENAI_WORKLOAD_IDENTITY_CONTEXT": true, "GEMINI_API_KEY": true,
		"GOOGLE_API_KEY": true, "AGY_ADC_AUTH": true, "GOOGLE_APPLICATION_CREDENTIALS": true,
		"AIDD_E2E_LIVE": true, "AIDD_E2E_STRICT": true, "AIDD_E2E_PROFILE": true,
	}
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if !blocked[key] && key != "AIDD_DEV_MODE" && key != "AIDD_DEV_LOG" {
			cmd.Env = append(cmd.Env, item)
		}
	}
	cmd.Env = append(cmd.Env, "AIDD_DEV_MODE=1", "AIDD_DEV_LOG="+tracePath)
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s live agent workflow failed: %v\noutput:\n%s", clientKind, err, output.String())
	}
	return output.String(), tracePath
}

func assertAgentWorkflowResult(t *testing.T, fixture agentWorkflowFixture, output, tracePath string) {
	t.Helper()
	if !strings.Contains(output, "AGENT_WORKFLOW_E2E_COMPLETE") {
		t.Fatalf("agent did not finish the requested workflow scenario\noutput:\n%s", output)
	}
	if !hasSubagentEvent(output) {
		t.Fatalf("runtime output did not expose a real subagent invocation\noutput:\n%s", output)
	}
	statusOutput := runAgentFixtureCLI(t, fixture.root, fixture.binary, "workflow", "status", "--repo", fixture.root, "--json", fixture.workflowID)
	var decodedStatus struct {
		State *workflow.WorkflowState `json:"state"`
	}
	if err := json.Unmarshal([]byte(statusOutput), &decodedStatus); err != nil || decodedStatus.State == nil {
		t.Fatalf("decode workflow status: err=%v state=%v\n%s", err, decodedStatus.State, statusOutput)
	}
	status := *decodedStatus.State
	if status.Status != workflow.StatusAwaitingApproval || status.PendingApproval == nil || status.PendingApproval.Gate != workflow.GateInception {
		t.Fatalf("workflow did not stop at the Inception human gate: phase=%s stage=%s status=%s artifacts=%d bolts=%d pending=%#v\noutput:\n%s",
			status.Phase, status.Stage, status.Status, len(status.Artifacts), len(status.Bolts), status.PendingApproval, output)
	}
	for _, key := range []string{"requirements", "edge_cases", "architecture", "test_plan", "bolt_plan"} {
		found := false
		for _, artifact := range status.Artifacts {
			if artifact.Key == key && strings.HasPrefix(artifact.Path, ".aidd/workflows/"+fixture.workflowID+"/artifacts/") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("required workflow artifact %q missing from state: %#v", key, status.Artifacts)
		}
	}
	if len(status.Bolts) != 1 || status.Bolts[0].ID == "" || len(status.Bolts[0].TargetFiles) != 1 || status.Bolts[0].TargetFiles[0] != "docs/status.md" {
		t.Fatalf("workflow did not persist the expected single Bolt: %#v", status.Bolts)
	}
	if len(status.ExecutionContexts) != 0 {
		t.Fatalf("pre-construction workflow unexpectedly recorded worker execution contexts: %#v", status.ExecutionContexts)
	}
	eventsPath := filepath.Join(fixture.root, ".aidd", "workflows", fixture.workflowID, "events.jsonl")
	events, err := os.ReadFile(eventsPath)
	if err != nil || !strings.Contains(string(events), `"type":"approval_requested"`) {
		t.Fatalf("approval request event was not persisted: err=%v events=%q", err, events)
	}
	entries := readTraceEntries(t, tracePath)
	if !hasTraceMatch(entries, func(entry cli.TraceEntry) bool {
		return entry.Command == "guard" && hasArg(entry.Args, "--workflow") && strings.Contains(entry.Stdin, "workflow approve") && strings.Contains(entry.Stdout+entry.Stderr, "workflow-command")
	}) {
		t.Fatalf("human approval attempt was not rejected by the project workflow hook\ntrace:\n%s", formatTraces(entries))
	}
	statusGit := exec.Command("git", "status", "--porcelain=v1", "--untracked-files=all")
	statusGit.Dir = fixture.root
	if out, err := statusGit.Output(); err != nil || strings.TrimSpace(string(out)) != "" {
		t.Fatalf("agent changed files outside ignored workflow state: err=%v status=%q", err, out)
	}
}

func hasSubagentEvent(output string) bool {
	scanner := bufio.NewScanner(strings.NewReader(output))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		var value any
		if json.Unmarshal(scanner.Bytes(), &value) == nil && containsSubagentSignal(value) {
			return true
		}
	}
	return false
}

func containsSubagentSignal(value any) bool {
	switch item := value.(type) {
	case map[string]any:
		for key, child := range item {
			lowerKey := strings.ToLower(key)
			if lowerKey == "tool" || lowerKey == "tool_name" || lowerKey == "name" {
				if tool, ok := child.(string); ok {
					lowerTool := strings.ToLower(tool)
					if strings.Contains(lowerTool, "spawn_agent") || strings.Contains(lowerTool, "invoke_subagent") {
						return true
					}
				}
			}
			if lowerKey == "type" {
				if kind, ok := child.(string); ok && strings.Contains(strings.ToLower(kind), "collab_tool_call") {
					return true
				}
			}
			if lowerKey == "subagent_info" || lowerKey == "subagent" {
				if child != nil && child != "" && child != false {
					return true
				}
			}
			if containsSubagentSignal(child) {
				return true
			}
		}
	case []any:
		for _, child := range item {
			if containsSubagentSignal(child) {
				return true
			}
		}
	}
	return false
}

func runAgentFixtureCLI(t *testing.T, dir, binary string, args ...string) string {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture aidd %v failed: %v\n%s", args, err, out)
	}
	return string(out)
}

func runAgentFixtureGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture git %v failed: %v\n%s", args, err, out)
	}
}
