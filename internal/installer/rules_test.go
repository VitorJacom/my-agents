package installer

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testRulesBegin = "<!-- mya:begin -->"
	testRulesEnd = "<!-- mya:end -->"
)

func TestInstallCodexManagedRules(t *testing.T) {
	const oldBlock = testRulesBegin + "\r\nold rules\r\n" + testRulesEnd
	codexBody := strings.ReplaceAll(strings.TrimRight(projectedRulesBody("codex", "# Harness Rules\n"), "\n"), "\n", "\r\n")
	newBlock := testRulesBegin + "\r\n" + codexBody + "\r\n" + testRulesEnd
	const prefix = "Instruções pessoais  \r\n\r\n"
	const suffix = "\r\n\r\nFinal sem quebra"
	for _, tc := range []struct{ name, original, expected string }{
		{"empty", "", strings.ReplaceAll(newBlock, "\r\n", "\n")+"\n"},
		{"append", "Minha regra", "Minha regra\n"+strings.ReplaceAll(newBlock, "\r\n", "\n")+"\n"},
		{"replace CRLF", prefix+oldBlock+suffix, prefix+newBlock+suffix},
		{"no final newline", oldBlock, newBlock},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := t.TempDir()
			path := filepath.Join(target, "AGENTS.md")
			writeFixtureFile(t, path, tc.original)
			if err := os.Chmod(path, 0o640); err != nil {
				t.Fatal(err)
			}
			opts := InstallOptions{Runtime: "codex", SourceFS: createFixtureMapFS(), TargetDir: target, DryRun: true}
			if _, err := Install(opts); err != nil {
				t.Fatal(err)
			}
			if got := readFileString(t, path); got != tc.original {
				t.Fatalf("dry-run changed rules to %q", got)
			}
			opts.DryRun = false
			for i := 0; i < 2; i++ {
				if _, err := Install(opts); err != nil {
					t.Fatal(err)
				}
				if got := readFileString(t, path); got != tc.expected {
					t.Fatalf("install %d: rules = %q, want %q", i+1, got, tc.expected)
				}
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode().Perm() != 0o640 {
					t.Fatalf("permissions changed to %v", info.Mode())
				}
			}
		})
	}
}

func TestInstallCodexRejectsAmbiguousRules(t *testing.T) {
	const block = testRulesBegin + "\nold\n" + testRulesEnd + "\n"
	for name, original := range map[string]string{
		"missing end": testRulesBegin,
		"missing begin": testRulesEnd,
		"reversed": testRulesEnd+"\n"+testRulesBegin,
		"duplicate": block+block,
		"inline": "text "+block,
	} {
		t.Run(name, func(t *testing.T) {
			target := t.TempDir()
			path := filepath.Join(target, "AGENTS.md")
			writeFixtureFile(t, path, original)
			for _, dryRun := range []bool{true, false} {
				if _, err := Install(InstallOptions{Runtime: "codex", SourceFS: createFixtureMapFS(), TargetDir: target, DryRun: dryRun}); err == nil {
					t.Fatalf("accepted invalid markers with dry-run=%v", dryRun)
				}
			}
			if got := readFileString(t, path); got != original {
				t.Fatalf("changed rules to %q", got)
			}
			if _, err := os.Lstat(filepath.Join(target, "hooks.json")); !os.IsNotExist(err) {
				t.Fatalf("unexpected hooks: %v", err)
			}
		})
	}
}

func TestInstallCodexProtectsUserRules(t *testing.T) {
	for _, name := range []string{"override", "symlink", "read-only"} {
		t.Run(name, func(t *testing.T) {
			target := t.TempDir()
			path := filepath.Join(target, "AGENTS.md")
			const original = "Personal rules\n"
			switch name {
			case "override":
				path = filepath.Join(target, "AGENTS.override.md")
				writeFixtureFile(t, path, original)
			case "symlink":
				external := filepath.Join(t.TempDir(), "external.md")
				writeFixtureFile(t, external, original)
				if err := os.Symlink(external, path); err != nil {
					t.Fatal(err)
				}
			case "read-only":
				writeFixtureFile(t, path, original)
				if err := os.Chmod(path, 0o444); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := Install(InstallOptions{Runtime: "codex", SourceFS: createFixtureMapFS(), TargetDir: target}); err == nil {
				t.Fatal("expected rules conflict")
			}
			if got := readFileString(t, path); got != original {
				t.Fatalf("changed user rules to %q", got)
			}
			if name == "symlink" {
				if _, err := os.Readlink(path); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestReinstallAGYPreservesDisabledGroup(t *testing.T) {
	target := t.TempDir()
	path := filepath.Join(target, "hooks.json")
	opts := InstallOptions{Runtime: "agy", SourceFS: createFixtureMapFS(), TargetDir: target}
	if _, err := Install(opts); err != nil {
		t.Fatal(err)
	}
	disabled := strings.Replace(readFileString(t, path), `"enabled": true`, `"enabled": false`, 1)
	writeFixtureFile(t, path, disabled)
	if _, err := Install(opts); err != nil {
		t.Fatal(err)
	}
	var groups map[string]struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal([]byte(readFileString(t, path)), &groups); err != nil {
		t.Fatal(err)
	}
	enabled := groups["context-loader"].Enabled
	if enabled == nil || *enabled {
		t.Fatal("reinstall lost the disabled context-loader setting")
	}
}

func TestInstallPreservesUnrelatedHooks(t *testing.T) {
	for _, tc := range []struct{ runtime, hooks, managed, personal string }{
		{"agy", sampleAGYHooks, "guard", "sh -c 'if [ -x ./bin/personal ]; then exec ./bin/personal guard; fi'"},
		{"codex", sampleCodexHooks, "guard --runtime codex", "sh -c 'if [ -x ./bin/personal ]; then exec ./bin/personal guard --runtime codex; fi'"},
		{"codex", sampleCodexHooks, "guard --runtime codex", "sh -c 'if [ -x /opt/pessoal/mya ]; then exec /opt/pessoal/mya guard --runtime codex; fi'"},
		{"codex", sampleCodexHooks, "guard --runtime codex", "/opt/pessoal/mya guard --runtime codex"},
	} {
		t.Run(tc.runtime+" "+tc.personal, func(t *testing.T) {
			target := t.TempDir()
			path := filepath.Join(target, "hooks.json")
			managed := "sh -c 'if [ -x ./bin/mya ]; then exec ./bin/mya " + tc.managed + "; fi'"
			personal := tc.personal
			writeFixtureFile(t, path, strings.Replace(tc.hooks, managed, personal, 1))
			opts := InstallOptions{Runtime: tc.runtime, SourceFS: createFixtureMapFS(), TargetDir: target}
			for i := 0; i < 2; i++ {
				if _, err := Install(opts); err != nil {
					t.Fatal(err)
				}
				got := readFileString(t, path)
				if strings.Count(got, personal) != 1 || strings.Count(got, managed) != 1 {
					t.Fatalf("install %d: expected one personal and one managed hook, got %s", i+1, got)
				}
			}
		})
	}
}

func TestInstallRejectsSymlinkHooks(t *testing.T) {
	for runtime, original := range map[string]string{"agy": sampleAGYHooks, "codex": sampleCodexHooks} {
		t.Run(runtime, func(t *testing.T) {
			target := t.TempDir()
			path := filepath.Join(target, "hooks.json")
			external := filepath.Join(t.TempDir(), "external.json")
			writeFixtureFile(t, external, original)
			if err := os.Symlink(external, path); err != nil {
				t.Fatal(err)
			}
			for _, dryRun := range []bool{true, false} {
				opts := InstallOptions{Runtime: runtime, SourceFS: createFixtureMapFS(), TargetDir: target, DryRun: dryRun}
				if _, err := Install(opts); err == nil {
					t.Fatalf("accepted symlink hooks with dry-run=%v", dryRun)
				}
				if link, err := os.Readlink(path); err != nil || link != external {
					t.Fatalf("changed hooks symlink to %q: %v", link, err)
				}
				if got := readFileString(t, external); got != original {
					t.Fatalf("changed external hooks to %q", got)
				}
			}
		})
	}
}

func TestInstallCodexRulesTargetPrecedence(t *testing.T) {
	home, _, binary := setupIsolatedInstallEnv(t)
	codex := filepath.Join(home, "custom codex")
	t.Setenv("CODEX_HOME", codex)
	project := filepath.Join(home, "project")
	for _, target := range []string{project, codex} {
		args := []string{"--runtime", "codex", "--binary", binary}
		if target == project {
			args = append(args, "--target", project)
		}
		var stderr bytes.Buffer
		if code := RunCLI(context.Background(), args, nil, io.Discard, &stderr); code != 0 {
			t.Fatalf("install returned %d, stderr %q", code, stderr.String())
		}
		wantBlock := testRulesBegin + "\n" + strings.TrimRight(projectedRulesBody("codex", "# Harness Rules\n"), "\n") + "\n" + testRulesEnd
		if got := readFileString(t, filepath.Join(target, "AGENTS.md")); !strings.Contains(got, wantBlock) {
			t.Fatalf("unexpected rules in %q: %q", target, got)
		}
		if target == project {
			if _, err := os.Lstat(codex); !os.IsNotExist(err) {
				t.Fatalf("explicit target also touched CODEX_HOME: %v", err)
			}
		}
	}
	if _, err := os.Lstat(filepath.Join(home, ".codex")); !os.IsNotExist(err) {
		t.Fatalf("unexpected default Codex home: %v", err)
	}
}

func TestInstallAGYRulesDestinations(t *testing.T) {
	home, _, _ := setupIsolatedInstallEnv(t)
	plugin, err := DefaultTargetDir("agy")
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(home, "project", ".agents")
	const canonical = "# Harness Rules\n"
	for _, target := range []string{plugin, workspace} {
		opts := InstallOptions{Runtime: "agy", SourceFS: createFixtureMapFS(), TargetDir: target}
		for i := 0; i < 2; i++ {
			if _, err := Install(opts); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := readFileString(t, filepath.Join(plugin, "rules", "AGENTS.md")); got != canonical {
		t.Fatalf("plugin rules = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(plugin, "rules", "my-agents.md")); !os.IsNotExist(err) {
		t.Fatalf("unexpected workspace rule in plugin: %v", err)
	}
	if got := readFileString(t, filepath.Join(workspace, "rules", "my-agents.md")); !strings.HasPrefix(got, "---\ntrigger: always_on\n---\n") || strings.Count(got, canonical) != 1 {
		t.Fatalf("workspace rules = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(workspace, "rules", "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatalf("unexpected plugin rule in workspace: %v", err)
	}
}

func TestInstallAGYWorkspaceRulesCRLF(t *testing.T) {
	home, _, _ := setupIsolatedInstallEnv(t)
	workspace := filepath.Join(home, "project", ".agents")
	dst := filepath.Join(workspace, "rules", "my-agents.md")
	const existing = "---\r\ntrigger: always_on\r\n---\r\n" + testRulesBegin + "\r\nold rules\r\n" + testRulesEnd + "\r\n"
	writeFixtureFile(t, dst, existing)

	opts := InstallOptions{Runtime: "agy", SourceFS: createFixtureMapFS(), TargetDir: workspace}
	if _, err := Install(opts); err != nil {
		t.Fatalf("expected CRLF managed workspace rules to be accepted, got: %v", err)
	}
	agyBody := strings.ReplaceAll(strings.TrimRight(projectedRulesBody("agy", "# Harness Rules\n"), "\n"), "\n", "\r\n")
	want := "---\r\ntrigger: always_on\r\n---\r\n" + testRulesBegin + "\r\n" + agyBody + "\r\n" + testRulesEnd + "\r\n"
	if got := readFileString(t, dst); got != want {
		t.Fatalf("workspace rules = %q, want %q", got, want)
	}
}
