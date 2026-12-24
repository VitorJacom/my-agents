package installer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const sampleAGYHooks = `{
  "safety-guard": {
    "enabled": true,
    "PreToolUse": [
      {
        "matcher": "run_command",
        "hooks": [
          {
            "type": "command",
            "command": "sh -c 'if [ -x ./bin/mya ]; then exec ./bin/mya guard; fi'"
          }
        ]
      }
    ]
  },
  "context-loader": {
    "enabled": true,
    "SessionStart": [
      {
        "type": "command",
        "command": "sh -c 'if [ -x ./bin/mya ]; then exec ./bin/mya context; fi'"
      }
    ]
  }
}
`

const sampleCodexHooks = `{
  "hooks": {
    "SessionStart": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "sh -c 'if [ -x ./bin/mya ]; then exec ./bin/mya context --runtime codex; fi'"
          }
        ]
      }
    ],
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "sh -c 'if [ -x ./bin/mya ]; then exec ./bin/mya guard --runtime codex; fi'"
          },
          {
            "type": "command",
            "command": "sh -c 'if [ -x ./bin/mya ]; then exec ./bin/mya guard --golden-rule --runtime codex; fi'"
          }
        ]
      }
    ]
  }
}
`

func fixtureBinary(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mya")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func createFixtureSource(t *testing.T) string {
	t.Helper()
	src := t.TempDir()

	writeFixtureFile(t, filepath.Join(src, "hooks.json"), sampleAGYHooks)
	writeFixtureFile(t, filepath.Join(src, "adapters", "codex", "hooks.json"), sampleCodexHooks)
	writeFixtureFile(t, filepath.Join(src, "plugin.json"), `{"name":"my-agents","version":"1.0.0"}`+"\n")
	writeFixtureFile(t, filepath.Join(src, "rules", "AGENTS.md"), "# Harness Rules\n")
	writeFixtureFile(t, filepath.Join(src, "skills", "alpha", "SKILL.md"), "# Alpha Skill\n")
	writeFixtureFile(t, filepath.Join(src, "skills", "beta", "SKILL.md"), "# Beta Skill\n")
	// Non-directory entry inside skills/ to ensure only skill directories are copied.
	writeFixtureFile(t, filepath.Join(src, "skills", "README.md"), "# Skills\n")
	return src
}

func writeFixtureFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestInstall_AGY_FromScratch_AndIdempotent(t *testing.T) {
	src := createFixtureSource(t)
	dst := filepath.Join(t.TempDir(), "agy-plugin")
	binary := fixtureBinary(t)

	report1, err := Install(InstallOptions{
		Runtime:    "AGY",
		SourceDir:  src,
		TargetDir:  dst,
		BinaryPath: binary,
	})
	if err != nil {
		t.Fatalf("Install(agy) failed: %v", err)
	}

	if report1.Runtime != "agy" {
		t.Errorf("Runtime = %q, want %q", report1.Runtime, "agy")
	}
	if len(report1.PreservedFields) != 0 {
		t.Errorf("PreservedFields = %v, want empty", report1.PreservedFields)
	}
	wantUpdated := []string{
		"hooks.json",
		"plugin.json",
		"rules/AGENTS.md",
		"skills/alpha/SKILL.md",
		"skills/beta/SKILL.md",
	}
	if !reflect.DeepEqual(report1.UpdatedFiles, wantUpdated) {
		t.Errorf("UpdatedFiles = %v, want %v", report1.UpdatedFiles, wantUpdated)
	}

	hooks1 := readFileString(t, filepath.Join(dst, "hooks.json"))
	if strings.Contains(hooks1, "./bin/mya") {
		t.Errorf("expected ./bin/mya to be replaced with custom binary path, got:\n%s", hooks1)
	}
	if !strings.Contains(hooks1, binary) {
		t.Errorf("expected custom binary path in guard command, got:\n%s", hooks1)
	}
	if got := readFileString(t, filepath.Join(dst, "plugin.json")); !strings.Contains(got, `"my-agents"`) {
		t.Errorf("unexpected plugin.json: %s", got)
	}
	if got := readFileString(t, filepath.Join(dst, "rules", "AGENTS.md")); got != "# Harness Rules\n" {
		t.Errorf("unexpected AGENTS.md: %q", got)
	}
	if got := readFileString(t, filepath.Join(dst, "skills", "alpha", "SKILL.md")); got != "# Alpha Skill\n" {
		t.Errorf("unexpected alpha SKILL.md: %q", got)
	}

	// Re-running must be 100% idempotent.
	report2, err := Install(InstallOptions{
		Runtime:    "agy",
		SourceDir:  src,
		TargetDir:  dst,
		BinaryPath: binary,
	})
	if err != nil {
		t.Fatalf("second Install(agy) failed: %v", err)
	}
	if len(report2.PreservedFields) != 0 {
		t.Errorf("second run PreservedFields = %v, want empty", report2.PreservedFields)
	}
	hooks2 := readFileString(t, filepath.Join(dst, "hooks.json"))
	if hooks1 != hooks2 {
		t.Errorf("AGY install not idempotent:\nfirst:\n%s\nsecond:\n%s", hooks1, hooks2)
	}
}

func TestInstall_AGY_PreservesUnmanagedHooks(t *testing.T) {
	src := createFixtureSource(t)
	dst := t.TempDir()

	existingHooks := `{
  "zeta-custom": {"enabled": true},
  "alpha-custom": {"enabled": false},
  "safety-guard": {"enabled": false}
}
`
	writeFixtureFile(t, filepath.Join(dst, "hooks.json"), existingHooks)

	report, err := Install(InstallOptions{
		Runtime:   "agy",
		SourceDir: src,
		TargetDir: dst,
	})
	if err != nil {
		t.Fatalf("Install(agy) with existing hooks failed: %v", err)
	}

	wantPreserved := []string{"alpha-custom", "zeta-custom"}
	if !reflect.DeepEqual(report.PreservedFields, wantPreserved) {
		t.Errorf("PreservedFields = %v, want %v", report.PreservedFields, wantPreserved)
	}

	var merged map[string]any
	if err := json.Unmarshal([]byte(readFileString(t, filepath.Join(dst, "hooks.json"))), &merged); err != nil {
		t.Fatalf("unmarshal merged hooks.json: %v", err)
	}
	for _, key := range []string{"alpha-custom", "zeta-custom", "safety-guard", "context-loader"} {
		if _, ok := merged[key]; !ok {
			t.Errorf("merged hooks.json missing expected key %q", key)
		}
	}
	sg := merged["safety-guard"].(map[string]any)
	if enabled, _ := sg["enabled"].(bool); !enabled {
		t.Errorf("expected managed safety-guard to be upserted with enabled=true, got %v", sg)
	}
}

func TestInstall_Codex_FromScratch_AndIdempotent(t *testing.T) {
	src := createFixtureSource(t)
	dst := filepath.Join(t.TempDir(), ".codex")
	binary := fixtureBinary(t)

	report1, err := Install(InstallOptions{
		Runtime:    "Codex",
		SourceDir:  src,
		TargetDir:  dst,
		BinaryPath: binary,
	})
	if err != nil {
		t.Fatalf("Install(codex) failed: %v", err)
	}

	if report1.Runtime != "codex" {
		t.Errorf("Runtime = %q, want %q", report1.Runtime, "codex")
	}
	wantUpdated := []string{
		"AGENTS.md",
		"hooks.json",
		"rules/AGENTS.md",
		"skills/alpha/SKILL.md",
		"skills/beta/SKILL.md",
	}
	if !reflect.DeepEqual(report1.UpdatedFiles, wantUpdated) {
		t.Errorf("UpdatedFiles = %v, want %v", report1.UpdatedFiles, wantUpdated)
	}
	if _, err := os.Stat(filepath.Join(dst, "plugin.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("codex install should not copy plugin.json")
	}

	hooks1 := readFileString(t, filepath.Join(dst, "hooks.json"))
	if strings.Contains(hooks1, "./bin/mya") {
		t.Errorf("expected ./bin/mya to be replaced, got:\n%s", hooks1)
	}
	if !strings.Contains(hooks1, binary) {
		t.Errorf("expected custom binary in codex hooks, got:\n%s", hooks1)
	}

	// Re-run must be 100% idempotent with zero duplicate mya entries.
	report2, err := Install(InstallOptions{
		Runtime:    "codex",
		SourceDir:  src,
		TargetDir:  dst,
		BinaryPath: binary,
	})
	if err != nil {
		t.Fatalf("second Install(codex) failed: %v", err)
	}
	if len(report2.PreservedFields) != 0 {
		t.Errorf("second run PreservedFields = %v, want empty", report2.PreservedFields)
	}
	hooks2 := readFileString(t, filepath.Join(dst, "hooks.json"))
	if hooks1 != hooks2 {
		t.Errorf("codex install not idempotent:\nfirst:\n%s\nsecond:\n%s", hooks1, hooks2)
	}
	if count := strings.Count(hooks2, "--runtime codex"); count != 3 {
		t.Errorf("expected exactly 3 mya --runtime codex handlers, got %d:\n%s", count, hooks2)
	}
}

func TestInstall_Codex_PreservesThirdPartyHooksAndIdempotent(t *testing.T) {
	src := createFixtureSource(t)
	dst := t.TempDir()

	// Unrelated file in target dir must stay untouched.
	writeFixtureFile(t, filepath.Join(dst, "config.toml"), "model = \"o3\"\n")

	existingCodexHooks := `{
  "version": 1,
  "hooks": {
    "UserPromptSubmit": [
      {
        "hooks": [
          {"type": "command", "command": "notify-user-prompt"}
        ]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "Write",
        "hooks": [
          {"type": "command", "command": "format-on-write"}
        ]
      }
    ],
    "SessionStart": [
      {
        "hooks": [
          {"type": "command", "command": "third-party-session-init"}
        ]
      },
      {
        "type": "command",
        "command": "direct-custom-session-hook"
      },
      {
        "hooks": [
          {"type": "command", "command": "mya context --runtime codex --stale"}
        ]
      }
    ],
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {"type": "command", "command": "custom-bash-audit"},
          {"type": "command", "command": "mya guard --runtime codex --stale"}
        ]
      }
    ]
  }
}
`
	writeFixtureFile(t, filepath.Join(dst, "hooks.json"), existingCodexHooks)

	report1, err := Install(InstallOptions{
		Runtime:   "codex",
		SourceDir: src,
		TargetDir: dst,
	})
	if err != nil {
		t.Fatalf("Install(codex) merge failed: %v", err)
	}

	wantPreserved := []string{"PostToolUse", "PreToolUse:Bash", "SessionStart", "UserPromptSubmit", "version"}
	if !reflect.DeepEqual(report1.PreservedFields, wantPreserved) {
		t.Errorf("PreservedFields = %v, want %v", report1.PreservedFields, wantPreserved)
	}

	hooks1 := readFileString(t, filepath.Join(dst, "hooks.json"))
	for _, mustContain := range []string{
		"notify-user-prompt",
		"format-on-write",
		"third-party-session-init",
		"direct-custom-session-hook",
		"custom-bash-audit",
		"mya context --runtime codex",
		"mya guard --runtime codex",
		"mya guard --golden-rule --runtime codex",
	} {
		if !strings.Contains(hooks1, mustContain) {
			t.Errorf("merged codex hooks missing %q:\n%s", mustContain, hooks1)
		}
	}
	if strings.Contains(hooks1, "--stale") {
		t.Errorf("expected stale mya handlers to be removed:\n%s", hooks1)
	}

	// Second install must produce byte-for-byte identical hooks.json and same preserved fields.
	report2, err := Install(InstallOptions{
		Runtime:   "codex",
		SourceDir: src,
		TargetDir: dst,
	})
	if err != nil {
		t.Fatalf("second Install(codex) merge failed: %v", err)
	}
	if !reflect.DeepEqual(report2.PreservedFields, wantPreserved) {
		t.Errorf("second run PreservedFields = %v, want %v", report2.PreservedFields, wantPreserved)
	}
	hooks2 := readFileString(t, filepath.Join(dst, "hooks.json"))
	if hooks1 != hooks2 {
		t.Errorf("codex merge install not idempotent:\nfirst:\n%s\nsecond:\n%s", hooks1, hooks2)
	}
	if count := strings.Count(hooks2, "--runtime codex"); count != 3 {
		t.Errorf("expected exactly 3 mya --runtime codex handlers, got %d:\n%s", count, hooks2)
	}
	if got := readFileString(t, filepath.Join(dst, "config.toml")); got != "model = \"o3\"\n" {
		t.Errorf("unrelated target file modified: %q", got)
	}
}

func TestInstall_DryRun_WritesNothing(t *testing.T) {
	src := createFixtureSource(t)

	for _, rt := range []string{"agy", "codex"} {
		t.Run(rt, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "nonexistent-target")
			report, err := Install(InstallOptions{
				Runtime:   rt,
				SourceDir: src,
				TargetDir: dst,
				DryRun:    true,
			})
			if err != nil {
				t.Fatalf("Install(%s, dry-run) failed: %v", rt, err)
			}
			if len(report.UpdatedFiles) == 0 {
				t.Errorf("expected dry-run to report planned UpdatedFiles")
			}
			if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("dry-run must not create target dir %s, stat err=%v", dst, err)
			}
		})
	}
}

func TestInstall_ValidationAndErrors(t *testing.T) {
	src := createFixtureSource(t)
	fileAsDir := filepath.Join(t.TempDir(), "not-a-dir")
	writeFixtureFile(t, fileAsDir, "hello")

	cases := []struct {
		name    string
		opts    InstallOptions
		wantErr error
	}{
		{
			name:    "invalid_runtime",
			opts:    InstallOptions{Runtime: "claude", SourceDir: src, TargetDir: t.TempDir()},
			wantErr: ErrInvalidInstallOptions,
		},
		{
			name:    "empty_target",
			opts:    InstallOptions{Runtime: "agy", SourceDir: src, TargetDir: ""},
			wantErr: ErrInvalidInstallOptions,
		},
		{
			name:    "empty_source",
			opts:    InstallOptions{Runtime: "codex", SourceDir: "", TargetDir: t.TempDir()},
			wantErr: ErrInvalidInstallOptions,
		},
		{
			name:    "missing_source_dir",
			opts:    InstallOptions{Runtime: "agy", SourceDir: filepath.Join(t.TempDir(), "missing"), TargetDir: t.TempDir()},
			wantErr: ErrInvalidInstallOptions,
		},
		{
			name:    "source_is_file",
			opts:    InstallOptions{Runtime: "codex", SourceDir: fileAsDir, TargetDir: t.TempDir()},
			wantErr: ErrInvalidInstallOptions,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Install(tc.opts)
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("err = %v, want errors.Is(_, %v)", err, tc.wantErr)
			}
		})
	}

	t.Run("missing_source_agy_hooks", func(t *testing.T) {
		emptySrc := t.TempDir()
		if _, err := Install(InstallOptions{Runtime: "agy", SourceDir: emptySrc, TargetDir: t.TempDir()}); err == nil {
			t.Fatal("expected error for missing source hooks.json")
		}
	})

	t.Run("malformed_existing_agy_hooks", func(t *testing.T) {
		dst := t.TempDir()
		writeFixtureFile(t, filepath.Join(dst, "hooks.json"), "{invalid json")
		if _, err := Install(InstallOptions{Runtime: "agy", SourceDir: src, TargetDir: dst}); err == nil {
			t.Fatal("expected error for malformed existing AGY hooks.json")
		}
	})

	t.Run("null_existing_agy_hooks", func(t *testing.T) {
		dst := t.TempDir()
		writeFixtureFile(t, filepath.Join(dst, "hooks.json"), "null\n")
		if _, err := Install(InstallOptions{Runtime: "agy", SourceDir: src, TargetDir: dst}); err == nil {
			t.Fatal("expected error for null existing AGY hooks.json")
		}
	})

	t.Run("missing_source_codex_hooks", func(t *testing.T) {
		emptySrc := t.TempDir()
		if _, err := Install(InstallOptions{Runtime: "codex", SourceDir: emptySrc, TargetDir: t.TempDir()}); err == nil {
			t.Fatal("expected error for missing adapters/codex/hooks.json")
		}
	})

	t.Run("codex_source_missing_hooks_key", func(t *testing.T) {
		badSrc := t.TempDir()
		writeFixtureFile(t, filepath.Join(badSrc, "adapters", "codex", "hooks.json"), `{"other":{}}`)
		if _, err := Install(InstallOptions{Runtime: "codex", SourceDir: badSrc, TargetDir: t.TempDir()}); err == nil {
			t.Fatal("expected error for codex source missing hooks key")
		}
	})

	t.Run("codex_source_non_object_hooks", func(t *testing.T) {
		badSrc := t.TempDir()
		writeFixtureFile(t, filepath.Join(badSrc, "adapters", "codex", "hooks.json"), `{"hooks":[]}`)
		if _, err := Install(InstallOptions{Runtime: "codex", SourceDir: badSrc, TargetDir: t.TempDir()}); err == nil {
			t.Fatal("expected error for codex source non-object hooks")
		}
	})

	t.Run("codex_existing_malformed_json", func(t *testing.T) {
		dst := t.TempDir()
		writeFixtureFile(t, filepath.Join(dst, "hooks.json"), "{bad")
		if _, err := Install(InstallOptions{Runtime: "codex", SourceDir: src, TargetDir: dst}); err == nil {
			t.Fatal("expected error for malformed existing codex hooks.json")
		}
	})

	t.Run("codex_existing_non_object_hooks", func(t *testing.T) {
		dst := t.TempDir()
		writeFixtureFile(t, filepath.Join(dst, "hooks.json"), `{"hooks":"not-an-object"}`)
		if _, err := Install(InstallOptions{Runtime: "codex", SourceDir: src, TargetDir: dst}); err == nil {
			t.Fatal("expected error for existing codex hooks.json with non-object hooks")
		}
	})

	t.Run("source_without_skills_dir", func(t *testing.T) {
		minimalSrc := t.TempDir()
		writeFixtureFile(t, filepath.Join(minimalSrc, "hooks.json"), sampleAGYHooks)
		report, err := Install(InstallOptions{Runtime: "agy", SourceDir: minimalSrc, TargetDir: t.TempDir()})
		if err != nil {
			t.Fatalf("expected install without skills dir to succeed, got %v", err)
		}
		if !reflect.DeepEqual(report.UpdatedFiles, []string{"hooks.json"}) {
			t.Errorf("UpdatedFiles = %v, want [hooks.json]", report.UpdatedFiles)
		}
	})

	t.Run("malformed_and_null_source_hooks", func(t *testing.T) {
		badJSONSrc := t.TempDir()
		writeFixtureFile(t, filepath.Join(badJSONSrc, "hooks.json"), "{invalid")
		if _, err := Install(InstallOptions{Runtime: "agy", SourceDir: badJSONSrc, TargetDir: t.TempDir()}); err == nil {
			t.Fatal("expected error for invalid source hooks.json")
		}

		nullSrc := t.TempDir()
		writeFixtureFile(t, filepath.Join(nullSrc, "hooks.json"), "null\n")
		if _, err := Install(InstallOptions{Runtime: "agy", SourceDir: nullSrc, TargetDir: t.TempDir()}); err == nil {
			t.Fatal("expected error for null source hooks.json")
		}
	})

	t.Run("target_blocked_by_regular_file", func(t *testing.T) {
		blockingFile := filepath.Join(t.TempDir(), "file-blocker")
		writeFixtureFile(t, blockingFile, "x")
		if _, err := Install(InstallOptions{Runtime: "agy", SourceDir: src, TargetDir: blockingFile}); err == nil {
			t.Fatal("expected error when target dir is an existing file")
		}
		if _, err := Install(InstallOptions{Runtime: "codex", SourceDir: src, TargetDir: blockingFile}); err == nil {
			t.Fatal("expected error when codex target dir is an existing file")
		}
	})

	t.Run("codex_unusual_existing_entries_preserved", func(t *testing.T) {
		dst := t.TempDir()
		existing := `{
  "hooks": {
    "SessionStart": [
      "raw-string-entry",
      {"matcher": "custom", "hooks": "not-a-slice"},
      {"hooks": [{"type": "noop"}]}
    ]
  }
}`
		writeFixtureFile(t, filepath.Join(dst, "hooks.json"), existing)
		report, err := Install(InstallOptions{Runtime: "codex", SourceDir: src, TargetDir: dst})
		if err != nil {
			t.Fatalf("Install(codex) with unusual entries failed: %v", err)
		}
		if len(report.PreservedFields) == 0 {
			t.Errorf("expected preserved fields for unusual entries, got none")
		}
	})
}

func TestRunCLI(t *testing.T) {
	ctx := context.Background()
	src := createFixtureSource(t)

	t.Run("happy_text_and_dry_run", func(t *testing.T) {
		dst := filepath.Join(t.TempDir(), "out")
		var stdout, stderr bytes.Buffer
		rc := RunCLI(ctx, []string{"--runtime", "agy", "--source", src, "--target", dst, "--dry-run"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("expected exit 0, got %d; stderr: %s", rc, stderr.String())
		}
		if !strings.Contains(stdout.String(), "PASS [install/agy] (dry-run)") {
			t.Errorf("unexpected stdout: %q", stdout.String())
		}
	})

	t.Run("happy_json", func(t *testing.T) {
		dst := filepath.Join(t.TempDir(), "codex-out")
		var stdout, stderr bytes.Buffer
		rc := RunCLI(ctx, []string{"--runtime", "codex", "--source", src, "--target", dst, "--binary", fixtureBinary(t), "--json"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("expected exit 0, got %d; stderr: %s", rc, stderr.String())
		}
		var rep InstallReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("decode JSON output: %v (raw=%s)", err, stdout.String())
		}
		if rep.Runtime != "codex" || rep.TargetDir != dst {
			t.Errorf("unexpected report: %+v", rep)
		}
	})

	t.Run("invalid_flag", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(ctx, []string{"--unknown-flag"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 1 {
			t.Fatalf("expected exit 1 for unknown flag, got %d", rc)
		}
	})

	t.Run("invalid_runtime", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(ctx, []string{"--runtime", "invalid", "--source", src, "--target", t.TempDir()}, strings.NewReader(""), &stdout, &stderr)
		if rc != 1 {
			t.Fatalf("expected exit 1, got %d", rc)
		}
		if !strings.Contains(stderr.String(), "FAIL [install]") {
			t.Errorf("expected FAIL [install] on stderr, got %q", stderr.String())
		}
	})

	t.Run("missing_target", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(ctx, []string{"--runtime", "agy", "--source", src}, strings.NewReader(""), &stdout, &stderr)
		if rc != 1 {
			t.Fatalf("expected exit 1, got %d", rc)
		}
	})

	t.Run("missing_source", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(ctx, []string{"--runtime", "codex", "--source", filepath.Join(t.TempDir(), "nope"), "--target", t.TempDir()}, strings.NewReader(""), &stdout, &stderr)
		if rc != 1 {
			t.Fatalf("expected exit 1, got %d", rc)
		}
	})

	t.Run("malformed_existing_hooks", func(t *testing.T) {
		dst := t.TempDir()
		writeFixtureFile(t, filepath.Join(dst, "hooks.json"), "not-json")
		var stdout, stderr bytes.Buffer
		rc := RunCLI(ctx, []string{"--runtime", "codex", "--source", src, "--target", dst}, strings.NewReader(""), &stdout, &stderr)
		if rc != 1 {
			t.Fatalf("expected exit 1, got %d", rc)
		}
		if !strings.Contains(stderr.String(), "FAIL [install]") {
			t.Errorf("expected FAIL [install] on stderr, got %q", stderr.String())
		}
	})

	t.Run("install_error_json_output", func(t *testing.T) {
		dst := t.TempDir()
		writeFixtureFile(t, filepath.Join(dst, "AGENTS.override.md"), "conflicting override\n")
		var stdout, stderr bytes.Buffer
		rc := RunCLI(ctx, []string{"--runtime", "codex", "--source", src, "--target", dst, "--binary", fixtureBinary(t), "--json"}, strings.NewReader(""), &stdout, &stderr)
		if rc == 0 {
			t.Fatalf("expected non-zero exit code, got 0; stdout=%s stderr=%s", stdout.String(), stderr.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
			t.Fatalf("expected valid JSON error output on stdout, got error %v (stdout=%q stderr=%q)", err, stdout.String(), stderr.String())
		}
		if _, ok := payload["error"]; !ok {
			t.Errorf("expected JSON payload to contain 'error' key, got %v", payload)
		}
	})
}
