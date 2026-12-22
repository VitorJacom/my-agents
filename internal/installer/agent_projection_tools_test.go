package installer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestCopyCodexAgentFilesOmitsAGYFrontmatterKeys(t *testing.T) {
	repoDir := filepath.Join("..", "..")
	repoFS := os.DirFS(repoDir)
	codexTarget := t.TempDir()

	updated, err := copyCodexAgentFiles(repoFS, codexTarget, false)
	if err != nil {
		t.Fatalf("copyCodexAgentFiles() error = %v", err)
	}
	if len(updated) != 6 {
		t.Fatalf("projected %d Codex agents, want 6: %v", len(updated), updated)
	}

	for _, rel := range updated {
		raw, err := os.ReadFile(filepath.Join(codexTarget, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		text := string(raw)
		for _, wantKey := range []string{"name = ", "description = ", "developer_instructions = "} {
			if !strings.Contains(text, wantKey) {
				t.Errorf("%s missing %q:\n%s", rel, wantKey, text)
			}
		}
		for _, forbidden := range []string{"mainAgent", "tools = ", "tools:"} {
			if strings.Contains(text, forbidden) {
				t.Errorf("%s leaked AGY frontmatter %q:\n%s", rel, forbidden, text)
			}
		}
	}
}

func TestParseAgentMarkdownSkipsMainAgentAndBlockTools(t *testing.T) {
	cases := []struct {
		name string
		data string
	}{
		{
			name: "inline tools list",
			data: "---\nname: role\ndescription: Inline.\nsubagent: true\nmainAgent: false\ntools: [read_file, run_command]\n---\nBody.\n",
		},
		{
			name: "indented block tools list",
			data: "---\nname: role\ndescription: Indented.\nsubagent: true\nmainAgent: false\ntools:\n  - read_file\n  - run_command\n---\nBody.\n",
		},
		{
			name: "unindented block tools list",
			data: "---\nname: role\ndescription: Unindented.\nsubagent: true\nmainAgent: false\ntools:\n- read_file\n- run_command\n---\nBody.\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := fstest.MapFS{
				"agents/role/agent.md": &fstest.MapFile{Data: []byte(tc.data)},
			}
			target := t.TempDir()
			if _, err := copyCodexAgentFiles(source, target, false); err != nil {
				t.Fatalf("copyCodexAgentFiles() error = %v", err)
			}
			raw, err := os.ReadFile(filepath.Join(target, "agents", "role.toml"))
			if err != nil {
				t.Fatalf("read role.toml: %v", err)
			}
			text := string(raw)
			if strings.Contains(text, "mainAgent") || strings.Contains(text, "tools") {
				t.Fatalf("role.toml leaked AGY frontmatter:\n%s", text)
			}
		})
	}
}

func TestInstallAGYPreservesLeastPrivilegeFrontmatter(t *testing.T) {
	repoDir := filepath.Join("..", "..")
	targetDir := t.TempDir()

	if _, err := Install(InstallOptions{
		Runtime:    "agy",
		SourceDir:  repoDir,
		TargetDir:  targetDir,
		BinaryPath: filepath.Join(t.TempDir(), "mya"),
	}); err != nil {
		t.Fatalf("Install(agy) error = %v", err)
	}

	wantTools := map[string]string{
		"implementer":        "tools: [read_file, edit_file, write_file, run_command, manage_task]",
		"quality-engineer":   "tools: [read_file, write_file, run_command, manage_task]",
		"reviewer":           "tools: [read_file, run_command]",
		"researcher":         "tools: [read_file, search_web, run_command]",
		"software-architect": "tools: [read_file, search_web]",
		"planner":            "tools: [read_file, search_web]",
	}

	for agent, wantLine := range wantTools {
		path := filepath.Join(targetDir, "agents", agent, "agent.md")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read installed %s: %v", agent, err)
		}
		text := string(raw)
		if !strings.Contains(text, "mainAgent: false") {
			t.Errorf("%s missing mainAgent: false", agent)
		}
		if !strings.Contains(text, wantLine) {
			t.Errorf("%s missing %q", agent, wantLine)
		}
	}
}
