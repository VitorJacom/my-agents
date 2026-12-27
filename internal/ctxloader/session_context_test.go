package ctxloader

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestRenderSessionAndWorkflowOwnership(t *testing.T) {
	t.Parallel()

	t.Run("omits session and ownership brackets when empty", func(t *testing.T) {
		rendered := Render(Snapshot{
			Branch:     "main",
			LastCommit: "abc1234 init",
			GitStatus:  "clean",
			ActiveWorkflows: []WorkflowSummary{
				{
					ID:         "wf-1",
					Intent:     "demo",
					Phase:      "construction",
					Stage:      "implement",
					Status:     "active",
					NextAction: "implement",
				},
			},
		})
		if strings.Contains(rendered, "- Session:") {
			t.Fatalf("unexpected Session line in:\n%s", rendered)
		}
		if strings.Contains(rendered, "[") {
			t.Fatalf("unexpected bracketed metadata in:\n%s", rendered)
		}
	})

	t.Run("renders session with and without runtime and workflow ownership metadata", func(t *testing.T) {
		withRuntime := Render(Snapshot{
			Branch:     "main",
			LastCommit: "abc1234 init",
			GitStatus:  "clean",
			SessionID:  "sess-42",
			Runtime:    "codex",
			ActiveWorkflows: []WorkflowSummary{
				{
					ID:                "wf-2",
					Intent:            "handoff",
					Phase:             "construction",
					Stage:             "implement",
					Status:            "active",
					NextAction:        "implement",
					Runtime:           "agy",
					DelegationProfile: "lean",
					OwnerSession:      "sess-1",
				},
			},
		})
		if !strings.Contains(withRuntime, "- Session: sess-42 (codex)\n") {
			t.Fatalf("missing session with runtime:\n%s", withRuntime)
		}
		if !strings.Contains(withRuntime, "[runtime=agy, profile=lean, owner=sess-1]") {
			t.Fatalf("missing workflow ownership metadata:\n%s", withRuntime)
		}

		withoutRuntime := Render(Snapshot{
			Branch:     "main",
			LastCommit: "abc1234 init",
			GitStatus:  "clean",
			SessionID:  "sess-99",
		})
		if !strings.Contains(withoutRuntime, "- Session: sess-99\n") {
			t.Fatalf("missing session without runtime:\n%s", withoutRuntime)
		}
	})
}

func TestRunCLIPreservesSessionMetaAndWorkflowOwnership(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := initTempRepo(t)

	engine, err := workflow.Open(dir)
	if err != nil {
		t.Fatalf("workflow.Open: %v", err)
	}
	if _, _, err := engine.Start(workflow.StartRequest{
		Intent:            "Cross-runtime handoff",
		Scope:             workflow.ScopeQuick,
		Runtime:           "agy",
		DelegationProfile: workflow.DelegationLean,
		OwnerSession:      "owner-sess-1",
	}, time.Now().UTC()); err != nil {
		t.Fatalf("engine.Start: %v", err)
	}

	var stdout, stderr bytes.Buffer
	payload := `{"cwd":` + jsonString(dir) + `,"source":"startup","session_id":"codex-sess-7"}`
	code := RunCLI(ctx, []string{"--runtime", "codex"}, strings.NewReader(payload), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("RunCLI codex failed (code=%d): %s", code, stderr.String())
	}

	var resp struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal codex response: %v (%s)", err, stdout.String())
	}
	got := resp.HookSpecificOutput.AdditionalContext
	if !strings.Contains(got, "- Session: codex-sess-7 (codex)\n") {
		t.Fatalf("expected session line in codex context:\n%s", got)
	}
	if !strings.Contains(got, "[runtime=agy, profile=lean, owner=owner-sess-1]") {
		t.Fatalf("expected workflow ownership metadata in codex context:\n%s", got)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
