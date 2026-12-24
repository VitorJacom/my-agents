package guard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestSandboxFastForwardGuidance(t *testing.T) {
	root, engine, operation := workflowReviewFixture(t)
	const branch = "sandbox/main"
	git(t, root, "branch", branch)
	commit, err := runGit(context.Background(), root, DefaultTimeout, "rev-parse", branch)
	if err != nil {
		t.Fatal(err)
	}
	_, err = engine.RecordGateEvidence(operation.ID, operation.Bolts[0].ImplementationFingerprint,
		commit, "PASS", []workflow.EvidenceCheck{{Command: "go test ./..."}}, nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, err = engine.Report(operation.ID, workflow.StageResult{
		Stage: workflow.StageReview, Outcome: workflow.ResultComplete, ContextID: "ff-review",
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	approveCurrent(t, engine, operation.ID)
	path := filepath.Join(".mya", "workflows", operation.ID, "artifacts", "operation_summary.md")
	summary := []byte(branch + " " + commit)
	if err := os.WriteFile(filepath.Join(root, path), summary, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = engine.Report(operation.ID, workflow.StageResult{
		Stage: workflow.StageOperationSummary, Outcome: workflow.ResultComplete,
		Artifacts: []workflow.Artifact{{Key: "operation_summary", Path: filepath.ToSlash(path), Fingerprint: fmt.Sprintf("%x", sha256.Sum256(summary))}},
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := engine.Start(workflow.StartRequest{Intent: "second workflow", Scope: workflow.ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	canceled := startIdeatingWorkflow(t, root, engine, "canceled workflow")
	if _, err := engine.Cancel(canceled.ID, "canceled", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package p\n// Local edits\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, runtime := range []string{"agy", "codex"} {
		t.Run(runtime, func(t *testing.T) {
			reason := fastForwardHookReason(t, runtime, root, "git merge --ff-only "+branch, true)
			for _, want := range []string{
				operation.ID + " (operation_summary)", "operation-result", "human approval",
				other.ID + " (initialize)", "mya workflow next " + other.ID,
				"sandbox/main is a legacy", "--base main", "--target integration",
				"Finish Operation for each workflow with its own reviewed integration SHA while main stays at its base",
				"all workflows close", "explicitly approves the merge", "verify the destination branch",
				"For the requested merge, compare git rev-parse sandbox/main with the approved SHA",
				"git status --short", "preserve local edits", "git merge-base --is-ancestor HEAD <approved-SHA>",
			} {
				if !strings.Contains(reason, want) {
					t.Errorf("missing %q in %q", want, reason)
				}
			}
			if strings.Count(reason, "git rev-parse sandbox/main") != 1 {
				t.Errorf("expected the requested branch lookup only for the merge comparison: %q", reason)
			}
			if strings.Contains(reason, canceled.ID) || strings.Contains(reason, "second workflow") {
				t.Errorf("unexpected workflow data in %q", reason)
			}
		})
	}
	approveCurrent(t, engine, operation.ID)
	reason := fastForwardHookReason(t, "codex", root, "git merge --ff-only sandbox/master", true)
	if strings.Contains(reason, operation.ID) || !strings.Contains(reason, other.ID) || !strings.Contains(reason, "sandbox/master is a legacy") {
		t.Fatalf("unexpected blockers after Operation: %q", reason)
	}
	if _, err := engine.Cancel(other.ID, "canceled", time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, runtime := range []string{"agy", "codex"} {
		fastForwardHookReason(t, runtime, root, "git merge --ff-only "+branch, false)
	}
}

func fastForwardHookReason(t *testing.T, runtime, root, command string, denied bool) string {
	t.Helper()
	payload := fmt.Sprintf(`{"tool_name":"Bash","tool_input":{"command":%q},"cwd":%q}`, command, root)
	if runtime == "agy" {
		payload = fmt.Sprintf(`{"hookEventName":"PreToolUse","toolCall":{"name":"run_command","args":{"CommandLine":%q}},"cwd":%q}`, command, root)
	}
	var stdout, stderr bytes.Buffer
	code := RunCLI(context.Background(), []string{"--workflow", "--runtime", runtime}, strings.NewReader(payload), &stdout, &stderr)
	if runtime == "codex" && !denied && code == 0 && stdout.Len() == 0 {
		return ""
	}
	var response map[string]string
	if err := json.Unmarshal(stdout.Bytes(), &response); err != nil {
		t.Fatalf("%s exit %d, stdout %q, stderr %q", runtime, code, stdout.String(), stderr.String())
	}
	wantDecision, wantCode := "allow", 0
	if denied {
		wantDecision = "deny"
		if runtime == "codex" {
			wantDecision = "block"
			wantCode = 2
		}
	}
	if code != wantCode || response["decision"] != wantDecision {
		t.Fatalf("%s exit %d, response %v, stderr %q", runtime, code, response, stderr.String())
	}
	return response["reason"]
}

func TestSandboxFastForwardGuidanceBoundaries(t *testing.T) {
	root, engine, state := workflowFixture(t, false)
	active := []workflow.WorkflowState{state}
	result := authorizeWorkflowCommand(engine, "git merge --ff-only 'sandbox/integration'", root, root, active)
	if result.Allowed || !strings.Contains(result.Hint, "git rev-parse sandbox/integration") || strings.Contains(result.Hint, "legacy") {
		t.Fatalf("unexpected integration result: %+v", result)
	}
	for _, command := range []string{
		"git merge sandbox/main", "git merge --ff-only feature", "git merge --ff-only sandbox/",
		"git merge --ff-only sandbox/main other", "git merge --ff-only sandbox/main; git status",
		"git merge --ff-only sandbox/main | cat",
	} {
		result := authorizeWorkflowCommand(engine, command, root, root, active)
		if result.Allowed || result.Rule != "workflow-command" || strings.Contains(result.Hint, "approved SHA") {
			t.Errorf("%s: unexpected result %+v", command, result)
		}
	}
	result = authorizeWorkflowCommand(engine, "git status && git merge --ff-only sandbox/main", root, root, active)
	if result.Allowed || !strings.Contains(result.Hint, state.ID) {
		t.Errorf("unexpected chained result: %+v", result)
	}
}
