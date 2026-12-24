package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallerCLIIncompleteAssets(t *testing.T) {
	for _, tc := range []struct {
		runtime string
		file    string
		content string
		want    string
	}{
		{"agy", "", "", "read source hooks"},
		{"codex", "adapters/codex/hooks.json", `{"hooks":[]}`, "must be a JSON object"},
		{"agy", "plugin.json", "", "read \"plugin.json\""},
		{"codex", "agents/broken/agent.md", "---\nsubagent: true\n---\nBody\n", "requires name and description"},
	} {
		source, target := t.TempDir(), t.TempDir()
		for name, content := range map[string]string{"hooks.json": "{}", "adapters/codex/hooks.json": `{"hooks":{}}`} {
			if tc.file == "" || tc.file == name {
				continue
			}
			writeInstallerFixture(t, filepath.Join(source, name), content)
		}
		if tc.file != "" {
			path := filepath.Join(source, tc.file)
			if tc.content == "" {
				if err := os.MkdirAll(path, 0o755); err != nil {
					t.Fatal(err)
				}
			} else {
				writeInstallerFixture(t, path, tc.content)
			}
		}
		out, stderr := dispatchCoverageCLI(t, 1, "install", "--runtime", tc.runtime, "--source", source, "--target", target, "--json")
		if out != "" || !strings.Contains(stderr, "FAIL [install]") || !strings.Contains(stderr, tc.want) {
			t.Errorf("%s %s: %s %s", tc.runtime, tc.file, out, stderr)
		}
	}
}

func writeInstallerFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInstallerCLIBlockedTarget(t *testing.T) {
	for _, runtime := range []string{"agy", "codex"} {
		target := t.TempDir()
		path := filepath.Join(target, "agents")
		writeInstallerFixture(t, path, "existing file")
		out, stderr := dispatchCoverageCLI(t, 1, "install", "--runtime", runtime, "--target", target)
		if out != "" || !strings.Contains(stderr, "FAIL [install]") || !strings.Contains(stderr, path) {
			t.Errorf("%s: %s %s", runtime, out, stderr)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "existing file" {
			t.Errorf("blocked target modified: %q %v", data, err)
		}
	}
}

func TestInstallerCLIExplicitDuplicateCleanup(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("PATH", bin)
	duplicate := filepath.Join(bin, "aidd")
	if err := os.WriteFile(duplicate, []byte("fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	args := []string{"install", "--runtime", "agy", "--target", t.TempDir(), "--clean-duplicates"}
	out, _ := dispatchCoverageCLI(t, 0, append(args, "--dry-run")...)
	if !strings.Contains(out, duplicate) {
		t.Fatal(out)
	}
	if _, err := os.Stat(duplicate); err != nil {
		t.Fatal(err)
	}
	out, _ = dispatchCoverageCLI(t, 0, args...)
	if !strings.Contains(out, duplicate) {
		t.Fatal(out)
	}
	if _, err := os.Stat(duplicate); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("duplicate residue: %v", err)
	}
}
