package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	myagents "github.com/VitorJacom/my-agents"
	"github.com/VitorJacom/my-agents/internal/installer"
)

func runtimeHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("CODEX_HOME", filepath.Join(home, "custom codex"))
	return home
}

func installRuntime(t *testing.T, runtime, pin string) string {
	t.Helper()
	target, err := installer.DefaultTargetDir(runtime)
	if err != nil {
		t.Fatal(err)
	}
	binary, err := installer.CanonicalBinaryPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(binary), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = installer.Install(installer.InstallOptions{
		Runtime: runtime, TargetDir: target, SourceFS: myagents.EmbeddedAssets, BinaryPath: pin,
	})
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func TestDoctorRuntimeIntegrity(t *testing.T) {
	for _, runtime := range []string{"agy", "codex"} {
		t.Run(runtime, func(t *testing.T) {
			home := runtimeHome(t)
			repo := initTempGitRepo(t)
			target := installRuntime(t, runtime, "")
			hooksPath := filepath.Join(target, "hooks.json")
			installed, err := os.ReadFile(hooksPath)
			if err != nil {
				t.Fatal(err)
			}
			unifiedCommand := "guard --golden-rule --runtime " + runtime + " --workflow"
			if !strings.Contains(string(installed), unifiedCommand) {
				t.Fatalf("expected group 0 unified shell hook %q in %s", unifiedCommand, string(installed))
			}
			run := func() Report {
				return Run(context.Background(), Options{RepoDir: repo, HomeDir: home})
			}
			if report := run(); !report.OK || findCheck(t, report, "runtime-hooks/"+runtime).Status != StatusPass {
				t.Fatalf("single client: %+v", report)
			}
			other := "agy"
			if runtime == "agy" {
				other = "codex"
			}
			installRuntime(t, other, "")
			if report := run(); !report.OK {
				t.Fatalf("both clients: %+v", report)
			}
			hooks := hooksPath
			original, err := os.ReadFile(hooks)
			if err != nil {
				t.Fatal(err)
			}
			for name, body := range map[string]string{
				"empty":         "{}",
				"invalid":       "{",
				"third party":   strings.ReplaceAll(string(original), " --runtime ", " --other "),
				"missing event": strings.ReplaceAll(string(original), "SessionStart", "Other"),
				"matcher":       strings.ReplaceAll(string(original), "matcher", "other"),
				"disabled":      strings.Replace(string(original), "{", "{\"enabled\":false,", 1),
				"wrong handler": strings.Replace(string(original), "guard --golden-rule --runtime", "guard --bad --runtime", 1),
				"wrong type":    strings.Replace(string(original), "\"command\"", "\"other\"", 1),
			} {
				t.Run(name, func(t *testing.T) {
					if err := os.WriteFile(hooks, []byte(body), 0o644); err != nil {
						t.Fatal(err)
					}
					report := run()
					failed := findCheck(t, report, "runtime-hooks/"+runtime)
					if report.OK || failed.Status != StatusFail || failed.FixCmd == "" || findCheck(t, report, "runtime-hooks/"+other).Status != StatusPass {
						t.Fatalf("corrupt %s: %+v", runtime, report)
					}
				})
			}
			if err := os.WriteFile(hooks, original, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(target, "rules", "AGENTS.md")); err != nil {
				t.Fatal(err)
			}
			for _, format := range []string{"--quiet", "--json"} {
				var out, stderr bytes.Buffer
				code := RunCLI(context.Background(), []string{"--repo", repo, format}, nil, &out, &stderr)
				if code != 1 || !strings.Contains(out.String(), "runtime-hooks/"+runtime) || !strings.Contains(out.String(), "rules/AGENTS.md") {
					t.Fatalf("%s exit %d: %s", format, code, out.String())
				}
				if format == "--json" && !json.Valid(out.Bytes()) {
					t.Fatal("invalid JSON")
				}
			}
		})
	}
}

func TestDoctorPinnedBinaryAndThirdParty(t *testing.T) {
	home := runtimeHome(t)
	repo := initTempGitRepo(t)
	pin := filepath.Join(home, "my 'custom' $binary")
	marker := filepath.Join(home, "executed")
	if err := os.WriteFile(pin, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, runtime := range []string{"agy", "codex"} {
		target := installRuntime(t, runtime, pin)
		hooks := filepath.Join(target, "hooks.json")
		body, err := os.ReadFile(hooks)
		if err != nil {
			t.Fatal(err)
		}
		thirdParty := "{\"type\":\"command\",\"command\":\"touch "+marker+" --runtime custom\"},"
		updated := strings.Replace(string(body), "\"hooks\": [", "\"hooks\": ["+thirdParty, 1)
		if err := os.WriteFile(hooks, []byte(updated), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func() Report { return Run(context.Background(), Options{RepoDir: repo, HomeDir: home}) }
	if report := run(); !report.OK {
		t.Fatalf("valid pins and third-party hooks: %+v", report)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("doctor executed a command")
	}
	if err := os.Chmod(pin, 0o644); err != nil {
		t.Fatal(err)
	}
	report := run()
	for _, runtime := range []string{"agy", "codex"} {
		if findCheck(t, report, "runtime-hooks/"+runtime).Status != StatusFail {
			t.Fatalf("non-executable pin: %+v", report)
		}
	}
}

func TestDoctorRulesAndPartialInstall(t *testing.T) {
	home := runtimeHome(t)
	repo := initTempGitRepo(t)
	agy := installRuntime(t, "agy", "")
	codex := installRuntime(t, "codex", "")
	workspace := filepath.Join(repo, ".agents")
	if _, err := installer.Install(installer.InstallOptions{Runtime: "agy", TargetDir: workspace, SourceFS: myagents.EmbeddedAssets}); err != nil {
		t.Fatal(err)
	}
	run := func() Report { return Run(context.Background(), Options{RepoDir: repo, HomeDir: home}) }
	if report := run(); !report.OK {
		t.Fatalf("workspace: %+v", report)
	}
	for _, tc := range []struct{ runtime, path, content string }{
		{"codex", filepath.Join(codex, "AGENTS.override.md"), "personal"},
		{"codex", filepath.Join(codex, "AGENTS.md"), "<!-- mya:begin -->"},
		{"agy", filepath.Join(workspace, "rules", "my-agents.md"), "trigger: manual"},
		{"agy", filepath.Join(agy, "plugin.json"), "{\"name\":\"my-agents\",\"enabled\":false}"},
	} {
		old, err := os.ReadFile(tc.path)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.WriteFile(tc.path, []byte(tc.content), 0o644); err != nil {
			t.Fatal(err)
		}
		report := run()
		if report.OK || findCheck(t, report, "runtime-hooks/"+tc.runtime).Status != StatusFail {
			t.Fatalf("invalid %s: %+v", tc.path, report)
		}
		if old == nil {
			err = os.Remove(tc.path)
		} else {
			err = os.WriteFile(tc.path, old, 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	config, err := installer.InstallConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := installer.SaveInstallConfig(config, []string{"codex"}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(codex); err != nil {
		t.Fatal(err)
	}
	if report := run(); report.OK || findCheck(t, report, "runtime-hooks/codex").Status != StatusFail {
		t.Fatalf("partial install: %+v", report)
	}
}
