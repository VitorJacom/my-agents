// Package e2ehook implements the deterministic local pre-push evidence gate.
package e2ehook

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

const (
	RuntimeHooks  = "runtime-hooks"
	AgentWorkflow = "agent-workflow"
)

// RequiredProfiles maps changed repository paths to live E2E profiles. A nil
// result means ordinary deterministic checks are sufficient for those paths.
func RequiredProfiles(paths []string) []string {
	profiles := make(map[string]struct{})
	for _, raw := range paths {
		name := cleanGitPath(raw)
		if name == "" {
			continue
		}
		if agentWorkflowPath(name) {
			profiles[AgentWorkflow] = struct{}{}
		}
		if runtimeHooksPath(name) {
			profiles[RuntimeHooks] = struct{}{}
		}
	}
	out := make([]string, 0, len(profiles))
	for profile := range profiles {
		out = append(out, profile)
	}
	sort.Strings(out)
	return out
}

func cleanGitPath(raw string) string {
	name := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	name = strings.TrimPrefix(name, "./")
	if name == "." || name == "" || strings.HasPrefix(name, "/") {
		return ""
	}
	clean := path.Clean(name)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return ""
	}
	return clean
}

func agentWorkflowPath(name string) bool {
	return under(name, "agents") || under(name, "skills") ||
		name == "rules/AGENTS.md" || under(name, "internal/workflow") ||
		name == "cmd/aidd/cmd_workflow.go" ||
		name == "cmd/aidd/e2e_live_agent_workflow_test.go" ||
		name == "assets.go" ||
		name == "internal/ctxloader/workflow_context.go" ||
		name == "internal/ctxloader/workflow_context_test.go"
}

func runtimeHooksPath(name string) bool {
	if name == "hooks.json" || name == "plugin.json" || under(name, "adapters") ||
		name == ".aidd.json" || under(name, "internal/adapter") || under(name, "internal/guard") || under(name, "internal/installer") ||
		under(name, "internal/ctxloader") || under(name, "internal/cli") || name == "cmd/aidd/main.go" || name == "assets.go" {
		return true
	}
	switch name {
	case "cmd/aidd/cmd_guard.go", "cmd/aidd/cmd_context.go", "cmd/aidd/cmd_install.go",
		"cmd/aidd/e2e_live_runtime_isolated_test.go",
		"cmd/aidd/e2e_live_runtime_test.go":
		return true
	default:
		return false
	}
}

func under(name, directory string) bool {
	return name == directory || strings.HasPrefix(name, directory+"/")
}

// ValidateSupported rejects a path policy that requires a profile without an
// implemented live scenario. Never substitute a different profile.
func ValidateSupported(profiles []string) error {
	for _, profile := range profiles {
		if profile != RuntimeHooks && profile != AgentWorkflow {
			return fmt.Errorf("required live profile %q is not available; supported profiles are %q and %q", profile, RuntimeHooks, AgentWorkflow)
		}
	}
	return nil
}
