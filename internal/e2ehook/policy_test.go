package e2ehook

import (
	"reflect"
	"testing"
)

func TestRequiredProfiles(t *testing.T) {
	tests := []struct {
		name  string
		paths []string
		want  []string
	}{
		{name: "docs only", paths: []string{"README.md", "docs/testing/usage.md"}, want: []string{}},
		{name: "runtime hooks", paths: []string{"hooks.json", ".aidd.json", "internal/guard/guard.go", "internal/installer/install.go"}, want: []string{RuntimeHooks}},
		{name: "shared CLI dispatch", paths: []string{"cmd/aidd/main.go", "internal/cli/registry.go"}, want: []string{RuntimeHooks}},
		{name: "agent workflow", paths: []string{"internal/workflow/engine.go"}, want: []string{AgentWorkflow}},
		{name: "embedding manifest conservatively covers both", paths: []string{"assets.go"}, want: []string{AgentWorkflow, RuntimeHooks}},
		{name: "mixed paths sorted and unique", paths: []string{"skills/planner/SKILL.md", "hooks.json", "agents/planner/agent.md"}, want: []string{AgentWorkflow, RuntimeHooks}},
		{name: "runtime file renamed out is still represented by git diff", paths: []string{"adapters/codex/hooks.json", "docs/hooks.md"}, want: []string{RuntimeHooks}},
		{name: "unsafe path ignored", paths: []string{"../outside.go", "/absolute/path"}, want: []string{}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := RequiredProfiles(test.paths); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("RequiredProfiles(%v) = %v, want %v", test.paths, got, test.want)
			}
		})
	}
}

func TestValidateSupported(t *testing.T) {
	if err := ValidateSupported([]string{RuntimeHooks}); err != nil {
		t.Fatalf("runtime-hooks rejected: %v", err)
	}
	if err := ValidateSupported([]string{AgentWorkflow}); err != nil {
		t.Fatalf("agent-workflow rejected: %v", err)
	}
	if err := ValidateSupported([]string{"unknown"}); err == nil {
		t.Fatal("unknown profile unexpectedly accepted")
	}
}
