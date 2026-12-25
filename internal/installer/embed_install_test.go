package installer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	myagents "github.com/VitorJacom/my-agents"
)

func createFixtureMapFS() fstest.MapFS {
	return fstest.MapFS{
		"hooks.json": &fstest.MapFile{
			Data: []byte(sampleAGYHooks),
		},
		"plugin.json": &fstest.MapFile{
			Data: []byte(`{"name":"my-agents","version":"1.0.0"}` + "\n"),
		},
		"rules/AGENTS.md": &fstest.MapFile{
			Data: []byte("# Harness Rules\n"),
		},
		"skills/plan-feature/SKILL.md": &fstest.MapFile{
			Data: []byte("# Plan Feature Skill\n"),
		},
		"adapters/codex/hooks.json": &fstest.MapFile{
			Data: []byte(sampleCodexHooks),
		},
	}
}

func TestDefaultTargetDir(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)

	wantAGY := filepath.Join(fakeHome, ".gemini", "config", "plugins", "my-agents")
	wantCodex := filepath.Join(fakeHome, ".codex")

	validCases := []struct {
		name    string
		runtime string
		want    string
	}{
		{name: "agy_lower", runtime: "agy", want: wantAGY},
		{name: "agy_padded_upper", runtime: " AGY ", want: wantAGY},
		{name: "codex_lower", runtime: "codex", want: wantCodex},
		{name: "codex_upper", runtime: "CODEX", want: wantCodex},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DefaultTargetDir(tc.runtime)
			if err != nil {
				t.Fatalf("DefaultTargetDir(%q) unexpected error: %v", tc.runtime, err)
			}
			if got != tc.want {
				t.Errorf("DefaultTargetDir(%q) = %q, want %q", tc.runtime, got, tc.want)
			}
		})
	}

	invalidCases := []struct {
		name    string
		runtime string
	}{
		{name: "unknown_runtime", runtime: "unknown"},
		{name: "empty_runtime", runtime: ""},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DefaultTargetDir(tc.runtime)
			if err == nil {
				t.Fatalf("DefaultTargetDir(%q) expected error, got nil", tc.runtime)
			}
			if !errors.Is(err, ErrInvalidInstallOptions) {
				t.Errorf("DefaultTargetDir(%q) err = %v, want errors.Is(_, ErrInvalidInstallOptions)", tc.runtime, err)
			}
		})
	}
}

func TestInstall_FromSourceFS(t *testing.T) {
	memFS := createFixtureMapFS()

	t.Run("agy_from_memory_fs", func(t *testing.T) {
		dst := filepath.Join(t.TempDir(), "agy-target")
		report, err := Install(InstallOptions{
			Runtime:   "agy",
			SourceFS:  memFS,
			TargetDir: dst,
		})
		if err != nil {
			t.Fatalf("Install(agy, SourceFS) failed: %v", err)
		}

		if report.Runtime != "agy" {
			t.Errorf("Runtime = %q, want %q", report.Runtime, "agy")
		}
		if report.TargetDir != dst {
			t.Errorf("TargetDir = %q, want %q", report.TargetDir, dst)
		}
		wantUpdated := []string{
			"hooks.json",
			"plugin.json",
			"rules/AGENTS.md",
			"skills/plan-feature/SKILL.md",
		}
		if !reflect.DeepEqual(report.UpdatedFiles, wantUpdated) {
			t.Errorf("UpdatedFiles = %v, want %v", report.UpdatedFiles, wantUpdated)
		}

		hooksContent := readFileString(t, filepath.Join(dst, "hooks.json"))
		if !strings.Contains(hooksContent, `"safety-guard"`) || !strings.Contains(hooksContent, `"context-loader"`) {
			t.Errorf("hooks.json missing expected managed hooks:\n%s", hooksContent)
		}
		if got := readFileString(t, filepath.Join(dst, "plugin.json")); got != `{"name":"my-agents","version":"1.0.0"}`+"\n" {
			t.Errorf("plugin.json = %q, want expected manifest", got)
		}
		if got := readFileString(t, filepath.Join(dst, "rules", "AGENTS.md")); got != "# Harness Rules\n" {
			t.Errorf("rules/AGENTS.md = %q, want %q", got, "# Harness Rules\n")
		}
		if got := readFileString(t, filepath.Join(dst, "skills", "plan-feature", "SKILL.md")); got != "# Plan Feature Skill\n" {
			t.Errorf("skills/plan-feature/SKILL.md = %q, want %q", got, "# Plan Feature Skill\n")
		}
	})

	t.Run("codex_from_memory_fs_idempotent_and_preserves_user_hooks", func(t *testing.T) {
		dst := t.TempDir()
		existingCodexHooks := `{
  "hooks": {
    "PostToolUse": [
      {
        "matcher": "Write",
        "hooks": [
          {"type": "command", "command": "user-post-write-hook"}
        ]
      }
    ],
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {"type": "command", "command": "user-bash-audit"}
        ]
      }
    ]
  }
}
`
		writeFixtureFile(t, filepath.Join(dst, "hooks.json"), existingCodexHooks)

		report1, err := Install(InstallOptions{
			Runtime:   "codex",
			SourceFS:  memFS,
			TargetDir: dst,
		})
		if err != nil {
			t.Fatalf("first Install(codex, SourceFS) failed: %v", err)
		}
		wantPreserved := []string{"PostToolUse", "PreToolUse:Bash"}
		if !reflect.DeepEqual(report1.PreservedFields, wantPreserved) {
			t.Errorf("first PreservedFields = %v, want %v", report1.PreservedFields, wantPreserved)
		}

		hooks1 := readFileString(t, filepath.Join(dst, "hooks.json"))
		for _, mustContain := range []string{
			"user-post-write-hook",
			"user-bash-audit",
			"mya context --runtime codex",
			"mya guard --runtime codex",
			"mya guard --golden-rule --runtime codex",
		} {
			if !strings.Contains(hooks1, mustContain) {
				t.Errorf("first hooks.json missing %q:\n%s", mustContain, hooks1)
			}
		}

		report2, err := Install(InstallOptions{
			Runtime:   "codex",
			SourceFS:  memFS,
			TargetDir: dst,
		})
		if err != nil {
			t.Fatalf("second Install(codex, SourceFS) failed: %v", err)
		}
		if !reflect.DeepEqual(report2.PreservedFields, wantPreserved) {
			t.Errorf("second PreservedFields = %v, want %v", report2.PreservedFields, wantPreserved)
		}

		hooks2 := readFileString(t, filepath.Join(dst, "hooks.json"))
		if hooks1 != hooks2 {
			t.Errorf("codex install from SourceFS not idempotent:\nfirst:\n%s\nsecond:\n%s", hooks1, hooks2)
		}
		if count := strings.Count(hooks2, "--runtime codex"); count != 3 {
			t.Errorf("expected exactly 3 mya --runtime codex handlers, got %d:\n%s", count, hooks2)
		}
		if got := readFileString(t, filepath.Join(dst, "rules", "AGENTS.md")); got != "# Harness Rules\n" {
			t.Errorf("rules/AGENTS.md = %q, want %q", got, "# Harness Rules\n")
		}
		if got := readFileString(t, filepath.Join(dst, "skills", "plan-feature", "SKILL.md")); got != "# Plan Feature Skill\n" {
			t.Errorf("skills/plan-feature/SKILL.md = %q, want %q", got, "# Plan Feature Skill\n")
		}
	})

	t.Run("preserves_shell_redirection_without_html_escaping", func(t *testing.T) {
		shellFS := fstest.MapFS{
			"hooks.json": &fstest.MapFile{
				Data: []byte(`{
  "safety-guard": {
    "enabled": true,
    "PreToolUse": [
      {
        "matcher": "run_command",
        "hooks": [
          {
            "type": "command",
            "command": "sh -c 'if command -v mya >/dev/null 2>&1; then exec mya guard --runtime agy; fi'"
          }
        ]
      }
    ]
  }
}
`),
			},
		}
		dst := t.TempDir()
		if _, err := Install(InstallOptions{
			Runtime:   "agy",
			SourceFS:  shellFS,
			TargetDir: dst,
		}); err != nil {
			t.Fatalf("Install(agy, shellFS) failed: %v", err)
		}

		hooksContent := readFileString(t, filepath.Join(dst, "hooks.json"))
		if !strings.Contains(hooksContent, ">/dev/null 2>&1") {
			t.Errorf("installed hooks.json should contain literal >/dev/null 2>&1:\n%s", hooksContent)
		}
		if strings.Contains(hooksContent, `\u003e`) || strings.Contains(hooksContent, `\u0026`) {
			t.Errorf("installed hooks.json must not HTML-escape > or &:\n%s", hooksContent)
		}
	})

	t.Run("missing_all_sources_returns_invalid_options", func(t *testing.T) {
		SetDefaultSourceFS(nil)
		t.Cleanup(func() { SetDefaultSourceFS(nil) })

		_, err := Install(InstallOptions{
			Runtime:   "agy",
			SourceDir: "",
			SourceFS:  nil,
			TargetDir: t.TempDir(),
		})
		if err == nil {
			t.Fatal("expected error when SourceDir, SourceFS, and defaultSourceFS are all unset")
		}
		if !errors.Is(err, ErrInvalidInstallOptions) {
			t.Errorf("err = %v, want errors.Is(_, ErrInvalidInstallOptions)", err)
		}
	})
}

func TestRunCLI_EmbeddedDefaults(t *testing.T) {
	ctx := context.Background()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)

	memFS := createFixtureMapFS()
	SetDefaultSourceFS(memFS)
	t.Cleanup(func() { SetDefaultSourceFS(nil) })

	t.Run("agy_default_embedded_install", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(ctx, []string{"--runtime", "agy", "--json"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("expected exit 0, got %d; stderr: %s", rc, stderr.String())
		}

		var report InstallReport
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
			t.Fatalf("decode JSON output: %v (raw=%s)", err, stdout.String())
		}

		wantTarget := filepath.Join(fakeHome, ".gemini", "config", "plugins", "my-agents")
		if report.TargetDir != wantTarget {
			t.Errorf("report.TargetDir = %q, want %q", report.TargetDir, wantTarget)
		}
		if report.Runtime != "agy" {
			t.Errorf("report.Runtime = %q, want %q", report.Runtime, "agy")
		}

		for _, rel := range []string{
			"hooks.json",
			"plugin.json",
			filepath.Join("rules", "AGENTS.md"),
			filepath.Join("skills", "plan-feature", "SKILL.md"),
		} {
			fullPath := filepath.Join(wantTarget, rel)
			if _, err := os.Stat(fullPath); err != nil {
				t.Errorf("expected installed file %s to exist: %v", fullPath, err)
			}
		}
	})

	t.Run("codex_default_embedded_dry_run", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(ctx, []string{"--runtime", "codex", "--dry-run", "--json"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("expected exit 0, got %d; stderr: %s", rc, stderr.String())
		}

		var report InstallReport
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
			t.Fatalf("decode JSON output: %v (raw=%s)", err, stdout.String())
		}

		wantTarget := filepath.Join(fakeHome, ".codex")
		if report.TargetDir != wantTarget {
			t.Errorf("report.TargetDir = %q, want %q", report.TargetDir, wantTarget)
		}
		if report.Runtime != "codex" {
			t.Errorf("report.Runtime = %q, want %q", report.Runtime, "codex")
		}
		if len(report.UpdatedFiles) == 0 {
			t.Errorf("expected dry-run report to list planned UpdatedFiles")
		}

		if _, err := os.Stat(wantTarget); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("dry-run must not create %s, stat err=%v", wantTarget, err)
		}
	})

	t.Run("invalid_runtime_returns_exit_1", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(ctx, []string{"--runtime", "invalid"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 1 {
			t.Fatalf("expected exit 1, got %d; stdout=%s stderr=%s", rc, stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), "FAIL [install]") {
			t.Errorf("expected FAIL [install] on stderr, got %q", stderr.String())
		}
	})
}

func TestEmbeddedAssetsAndInstall_ExcludeMaintainerTelemetrySkill(t *testing.T) {
	const localSkillRel = ".agents/skills/mya-dev-telemetry/SKILL.md"

	t.Run("not_in_embedded_assets", func(t *testing.T) {
		if _, err := fs.Stat(myagents.EmbeddedAssets, localSkillRel); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("EmbeddedAssets should not contain %s, stat err=%v", localSkillRel, err)
		}
		err := fs.WalkDir(myagents.EmbeddedAssets, ".", func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if strings.Contains(path, "mya-dev-telemetry") {
				t.Errorf("EmbeddedAssets must not include maintainer telemetry skill: %s", path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk EmbeddedAssets: %v", err)
		}
	})

	for _, runtime := range []string{"agy", "codex"} {
		t.Run("not_copied_by_install_"+runtime, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), runtime+"-target")
			report, err := Install(InstallOptions{
				Runtime:   runtime,
				SourceFS:  myagents.EmbeddedAssets,
				TargetDir: dst,
			})
			if err != nil {
				t.Fatalf("Install(%s) failed: %v", runtime, err)
			}
			for _, f := range report.UpdatedFiles {
				if strings.Contains(f, "mya-dev-telemetry") {
					t.Errorf("Install(%s) reported maintainer skill in UpdatedFiles: %s", runtime, f)
				}
			}
			err = filepath.WalkDir(dst, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if strings.Contains(path, "mya-dev-telemetry") {
					t.Errorf("Install(%s) must not copy maintainer skill to %s", runtime, path)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("walk target dir %s: %v", dst, err)
			}
		})
	}
}
