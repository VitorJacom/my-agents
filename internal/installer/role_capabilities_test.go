package installer

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestInstalledCodexRoleCapabilities(t *testing.T) {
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

	const restricted = `[features]
shell_tool = false
apps = false
plugins = false
request_permissions_tool = false
`
	for role, want := range map[string]string{
		"planner":            restricted,
		"researcher":         restricted,
		"reviewer":           restricted,
		"software-architect": restricted,
		"implementer":        "",
		"quality-engineer":   "",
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
