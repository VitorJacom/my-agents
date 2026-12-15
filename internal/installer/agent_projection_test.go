package installer

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
)

func TestCopyCodexAgentFilesProjectsSubagentsFromMarkdown(t *testing.T) {
	source := fstest.MapFS{
		"agents/implementer/agent.md": &fstest.MapFile{Data: []byte("---\nname: implementer\ndescription: Writes one approved Bolt.\nsubagent: true\n---\n# Implementer\n\nFollow the approved contract.\n")},
		"agents/legacy/agent.md":      &fstest.MapFile{Data: []byte("---\nname: legacy\ndescription: Legacy role.\nhidden: true\n---\nLegacy body.\n")},
	}
	target := t.TempDir()
	updated, err := copyCodexAgentFiles(source, target, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated) != 1 || updated[0] != "agents/implementer.toml" {
		t.Fatalf("updated files = %v", updated)
	}
	got, err := os.ReadFile(filepath.Join(target, "agents", "implementer.toml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`name = "implementer"`, `description = "Writes one approved Bolt."`, `developer_instructions = "# Implementer\n\nFollow the approved contract."`} {
		if !strings.Contains(string(got), want) {
			t.Errorf("projection missing %q:\n%s", want, got)
		}
	}
	if _, err := os.Stat(filepath.Join(target, "agents", "legacy.toml")); !os.IsNotExist(err) {
		t.Fatalf("legacy agent was projected: err=%v", err)
	}
}

func TestCopyCodexAgentFilesDryRunAndMalformedSource(t *testing.T) {
	target := filepath.Join(t.TempDir(), "not-created")
	source := fstest.MapFS{"agents/a/agent.md": &fstest.MapFile{Data: []byte("---\nname: a\ndescription: A role.\nsubagent: true\n---\nInstructions.\n")}}
	updated, err := copyCodexAgentFiles(source, target, true)
	if err != nil || len(updated) != 1 {
		t.Fatalf("dry run = %v, %v", updated, err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("dry run created target: %v", err)
	}
	bad := fstest.MapFS{"agents/a/agent.md": &fstest.MapFile{Data: []byte("---\nnot a field\n---\nInstructions.\n")}}
	if _, err := copyCodexAgentFiles(bad, target, false); err == nil {
		t.Fatal("expected malformed agent to fail projection")
	}
}

func TestCopyCodexAgentFilesMissingAgentsIsOptional(t *testing.T) {
	updated, err := copyCodexAgentFiles(fstest.MapFS{}, t.TempDir(), false)
	if err != nil || len(updated) != 0 {
		t.Fatalf("missing agents = %v, %v", updated, err)
	}
}

func TestCanonicalAgentInventoryMatchesAGYAndCodex(t *testing.T) {
	repoFS := os.DirFS(filepath.Join("..", ".."))
	wantIDs := []string{
		"implementer",
		"planner",
		"quality-engineer",
		"researcher",
		"reviewer",
		"software-architect",
	}

	agyTarget := t.TempDir()
	agyUpdated, err := copyAgentFiles(repoFS, agyTarget, false)
	if err != nil {
		t.Fatalf("copyAgentFiles() error = %v", err)
	}
	sort.Strings(agyUpdated)
	wantAGY := make([]string, len(wantIDs))
	for i, id := range wantIDs {
		wantAGY[i] = "agents/" + id + "/agent.md"
	}
	if !reflect.DeepEqual(agyUpdated, wantAGY) {
		t.Fatalf("AGY agent inventory = %v, want %v", agyUpdated, wantAGY)
	}

	codexTarget := t.TempDir()
	codexUpdated, err := copyCodexAgentFiles(repoFS, codexTarget, false)
	if err != nil {
		t.Fatalf("copyCodexAgentFiles() error = %v", err)
	}
	sort.Strings(codexUpdated)
	wantCodex := make([]string, len(wantIDs))
	for i, id := range wantIDs {
		wantCodex[i] = "agents/" + id + ".toml"
	}
	if !reflect.DeepEqual(codexUpdated, wantCodex) {
		t.Fatalf("Codex agent inventory = %v, want %v", codexUpdated, wantCodex)
	}

	for _, legacy := range []string{"coder", "gatekeeper", "qa-engineer", "system-architect"} {
		if _, err := os.Stat(filepath.Join(agyTarget, "agents", legacy)); !os.IsNotExist(err) {
			t.Errorf("legacy agent %q should not be installed for AGY", legacy)
		}
		if _, err := os.Stat(filepath.Join(codexTarget, "agents", legacy+".toml")); !os.IsNotExist(err) {
			t.Errorf("legacy agent %q should not be projected for Codex", legacy)
		}
	}
}
