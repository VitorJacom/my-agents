package e2ehook

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestAgentWorkflowProfileIsSupported(t *testing.T) {
	if err := ValidateSupported([]string{AgentWorkflow, RuntimeHooks}); err != nil {
		t.Fatalf("ValidateSupported() = %v", err)
	}
	if err := ValidateSupported([]string{"unknown"}); err == nil {
		t.Fatal("unknown profile unexpectedly accepted")
	}
}

func TestCheckPushReportsExactAgentWorkflowCommandWhenEvidenceMissing(t *testing.T) {
	repo := newHookRepo(t)
	base := gitHook(t, repo, "rev-parse", "HEAD")
	target := commitHookFile(t, repo, "agents/new/agent.md", "role\n", "add agent")
	checked := ""
	err := CheckPush(context.Background(), repo, "origin", []RefUpdate{{
		LocalRef: "refs/heads/feature", LocalSHA: target,
		RemoteRef: "refs/heads/feature", RemoteSHA: base,
	}}, func(profile string) error {
		checked = profile
		return errors.New("missing evidence")
	})
	if checked != AgentWorkflow {
		t.Fatalf("checked profile = %q, want %q", checked, AgentWorkflow)
	}
	if err == nil || !strings.Contains(err.Error(), "PROFILE=agent-workflow") {
		t.Fatalf("CheckPush() error = %v, want exact agent-workflow command", err)
	}
}

func TestAgentWorkflowScenarioFileRequiresAgentWorkflowProfile(t *testing.T) {
	got := RequiredProfiles([]string{"cmd/aidd/e2e_live_agent_workflow_test.go"})
	if len(got) != 1 || got[0] != AgentWorkflow {
		t.Fatalf("RequiredProfiles(e2e_live_agent_workflow_test.go) = %v, want [%s]", got, AgentWorkflow)
	}
	mixed := RequiredProfiles([]string{"assets.go"})
	if len(mixed) != 2 || mixed[0] != AgentWorkflow || mixed[1] != RuntimeHooks {
		t.Fatalf("RequiredProfiles(assets.go) = %v, want [%s %s]", mixed, AgentWorkflow, RuntimeHooks)
	}
}
