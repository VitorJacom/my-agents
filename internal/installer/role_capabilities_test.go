package installer

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestInstalledCodexRoleCapabilities(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	target := t.TempDir()
	_, err := Install(InstallOptions{
		Runtime:    "codex",
		SourceDir:  filepath.Join("..", ".."),
		TargetDir:  target,
		BinaryPath: fixtureBinary(t),
	})
	if err != nil {
		t.Fatal(err)
	}

	const restrictedFeatures = `[features]
shell_tool = false
apps = false
plugins = false
request_permissions_tool = false
`
	for role, want := range map[string]string{
		"planner":            "sandbox_mode = \"read-only\"\nmodel_reasoning_effort = \"low\"\n" + restrictedFeatures,
		"researcher":         "sandbox_mode = \"read-only\"\nmodel_reasoning_effort = \"low\"\n" + restrictedFeatures,
		"reviewer":           "sandbox_mode = \"read-only\"\nmodel_reasoning_effort = \"medium\"\n" + restrictedFeatures,
		"software-architect": "sandbox_mode = \"read-only\"\nmodel_reasoning_effort = \"low\"\n" + restrictedFeatures,
		"implementer":        "sandbox_mode = \"workspace-write\"\nmodel_reasoning_effort = \"medium\"\n",
		"quality-engineer":   "sandbox_mode = \"workspace-write\"\nmodel_reasoning_effort = \"medium\"\n",
	} {
		t.Run(role, func(t *testing.T) {
			config := readFileString(t, filepath.Join(target, "agents", role+".toml"))
			// Inspect TOML keys, ignoring the quoted instructions.
			var settings strings.Builder
			for _, line := range strings.Split(config, "\n") {
				if line == "" || strings.HasPrefix(line, "name = ") ||
					strings.HasPrefix(line, "description = ") ||
					strings.HasPrefix(line, "developer_instructions = ") {
					continue
				}
				settings.WriteString(line + "\n")
			}
			if got := settings.String(); got != want {
				t.Errorf("additional settings = %q, want %q", got, want)
			}
		})
	}
}
