package main

import (
	"testing"

	"github.com/VitorJacom/my-agents/internal/e2evidence"
)

func TestLiveE2EProfileDispatch(t *testing.T) {
	tests := map[string]string{
		e2evidence.RuntimeHooks:  "TestE2E_LiveRuntimeIsolated",
		e2evidence.AgentWorkflow: "TestE2E_LiveAgentWorkflow",
	}
	for profile, want := range tests {
		if got := liveE2ETestName(profile); got != want {
			t.Errorf("liveE2ETestName(%q) = %q, want %q", profile, got, want)
		}
	}
	if got := liveE2ETestName("unknown"); got != "" {
		t.Errorf("liveE2ETestName(unknown) = %q, want empty", got)
	}
}

func TestLiveE2EEnvironmentPinsProfileAndStrictMode(t *testing.T) {
	got := liveE2EEnvironmentForProfile([]string{"PATH=/bin", "AIDD_E2E_LIVE=0", "AIDD_E2E_STRICT=0", "AIDD_E2E_PROFILE=wrong", "OTHER=value"}, e2evidence.AgentWorkflow)
	want := []string{"PATH=/bin", "OTHER=value", "AIDD_E2E_LIVE=1", "AIDD_E2E_STRICT=1", "AIDD_E2E_PROFILE=agent-workflow"}
	if len(got) != len(want) {
		t.Fatalf("liveE2EEnvironment() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("liveE2EEnvironment() = %v, want %v", got, want)
		}
	}
}
