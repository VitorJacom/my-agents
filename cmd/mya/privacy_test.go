package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/VitorJacom/my-agents/internal/audit"
	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/verify"
)

func TestGuardPrivacyByRuntime(t *testing.T) {
	for _, runtime := range []string{"agy", "codex"} {
		t.Run(runtime, func(t *testing.T) {
			home, repo := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
			t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
			t.Setenv("MYA_CONFIG_DIR", home)
			t.Setenv("MYA_AUDIT", "")
			t.Setenv("MYA_DEV_MODE", "")
			trace := filepath.Join(home, "trace.jsonl")
			t.Setenv("MYA_DEV_LOG", trace)
			logs := []string{filepath.Join(repo, ".mya", audit.DefaultLogFilename), filepath.Join(home, audit.DefaultLogFilename)}
			checkGuard := func() {
				t.Helper()
				for _, command := range []string{"go test ./...", "rm -rf /"} {
					payload := fmt.Sprintf(`{"tool_name":"Bash","cwd":%q,"tool_input":{"command":%q}}`, repo, command)
					if runtime == "agy" {
						payload = fmt.Sprintf(`{"hookEventName":"PreToolUse","cwd":%q,"toolCall":{"id":"tc1","name":"run_command","args":{"CommandLine":%q}}}`, repo, command)
					}
					var out, stderr bytes.Buffer
					code := cli.Dispatch(context.Background(), []string{"guard", "--runtime", runtime, "--repo", repo}, strings.NewReader(payload), &out, &stderr)
					wantCode, decision := 0, "allow"
					if command == "rm -rf /" {
						decision = "deny"
						if runtime == "codex" {
							wantCode = 2
						}
					}
					if code != wantCode || (runtime == "agy" && !strings.Contains(out.String(), decision)) {
						t.Fatalf("%s: code=%d stdout=%q stderr=%q", command, code, out.String(), stderr.String())
					}
				}
			}
			checkGuard()
			for _, path := range append(logs, trace) {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("unexpected default log %s: %v", path, err)
				}
			}
			t.Setenv("MYA_AUDIT", "1")
			checkGuard()
			if _, err := os.Stat(trace); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("audit enabled trace: %v", err)
			}
			t.Setenv("MYA_AUDIT", "0")
			t.Setenv("MYA_DEV_MODE", "1")
			checkGuard()
			if info, err := os.Stat(trace); err != nil || info.Size() == 0 {
				t.Fatalf("missing opt-in trace: %v", err)
			}
			for _, path := range logs {
				entries, err := audit.ReadEntries(path)
				if err != nil || len(entries) != 2 || entries[0].Decision != "allow" || entries[1].Decision != "block" {
					t.Fatalf("unexpected audit log %s: %+v, %v", path, entries, err)
				}
			}
		})
	}
}

func TestInstalledHooksAndWorkflowPrivacy(t *testing.T) {
	root, binary := repoRoot(t), buildMyaBinary(t)
	for _, runtime := range []string{"agy", "codex"} {
		t.Run(runtime, func(t *testing.T) {
			home, target := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
			t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
			t.Setenv("MYA_CONFIG_DIR", home)
			t.Setenv("MYA_AUDIT", "")
			t.Setenv("MYA_DEV_MODE", "")
			t.Setenv("MYA_BRAIN_DIR", "")
			trace := filepath.Join(home, "trace.jsonl")
			t.Setenv("MYA_DEV_LOG", trace)
			repo := createTempGitRepo(t)
			for _, phase := range []string{"install", "reinstall"} {
				code, out, stderr := runCmd(t, repo, "", binary, "install", "--runtime", runtime,
					"--source", root, "--target", target, "--binary", binary)
				if code != 0 {
					t.Fatalf("%s: exit %d, stdout=%q stderr=%q", phase, code, out, stderr)
				}
				raw, err := os.ReadFile(filepath.Join(target, "hooks.json"))
				if err != nil {
					t.Fatal(err)
				}
				var session, write string
				start := fmt.Sprintf(`{"hook_event_name":"SessionStart","source":"startup","cwd":%q}`, repo)
				edit := fmt.Sprintf(`{"hook_event_name":"PreToolUse","cwd":%q,"tool_name":"Write","tool_input":{"file_path":"internal/sample/sample_test.go"}}`, repo)
				wantCode, decision := 2, "block"
				if runtime == "agy" {
					var cfg agyHooksConfig
					if err := json.Unmarshal(raw, &cfg); err != nil {
						t.Fatal(err)
					}
					session = cfg.ContextLoader.SessionStart[0].Command
					write = cfg.SafetyGuard.PreToolUse[1].Hooks[0].Command
					start = fmt.Sprintf(`{"hookEventName":"SessionStart","source":"startup","cwd":%q}`, repo)
					edit = fmt.Sprintf(`{"hookEventName":"PreToolUse","cwd":%q,"toolCall":{"id":"w1","name":"write_file","args":{"Path":"internal/sample/sample_test.go"}}}`, repo)
					wantCode, decision = 0, "deny"
				} else {
					var cfg codexHooksDocument
					if err := json.Unmarshal(raw, &cfg); err != nil {
						t.Fatal(err)
					}
					session = cfg.Hooks["SessionStart"][0].Hooks[0].Command
					write = cfg.Hooks["PreToolUse"][1].Hooks[0].Command
				}
				code, out, stderr = runHookCommand(t, target, session, start)
				if code != 0 || !strings.Contains(out, testProjectContextMarker) {
					t.Fatalf("%s session: exit %d, stdout=%q stderr=%q", phase, code, out, stderr)
				}
				code, out, stderr = runHookCommand(t, target, write, edit)
				if code != wantCode || !strings.Contains(out, decision) {
					t.Fatalf("%s write: exit %d, stdout=%q stderr=%q", phase, code, out, stderr)
				}
			}
			out, _ := dispatchCoverageCLI(t, 0, "workflow", "start", "--repo", repo, "--scope", "quick", "--intent", "Update docs", "--json")
			var started struct {
				State struct{ ID string }
			}
			if err := json.Unmarshal([]byte(out), &started); err != nil || started.State.ID == "" {
				t.Fatalf("workflow start: %v, %s", err, out)
			}
			dir := filepath.Join(repo, ".mya", "workflows", started.State.ID)
			for _, name := range []string{"state.json", "events.jsonl"} {
				if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.Size() == 0 {
					t.Fatalf("missing workflow evidence %s: %v", name, err)
				}
			}
			for _, path := range []string{trace, filepath.Join(repo, ".mya", audit.DefaultLogFilename), filepath.Join(home, audit.DefaultLogFilename)} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("unexpected diagnostic %s: %v", path, err)
				}
			}
		})
	}
}

func TestMetricsRequireExplicitSource(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MYA_BRAIN_DIR", "")
	t.Setenv("MYA_DEV_MODE", "")
	for _, name := range []string{"metrics", "metrics-collector"} {
		var out, stderr bytes.Buffer
		code := cli.Dispatch(context.Background(), []string{name, "--agents", `{"Planner":"conversation"}`}, nil, &out, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), "--brain-dir") || out.Len() != 0 {
			t.Fatalf("%s: code=%d stdout=%q stderr=%q", name, code, out.String(), stderr.String())
		}
	}
	var out, stderr bytes.Buffer
	code := cli.Dispatch(context.Background(), []string{"metrics", "--agents", `{"Planner":"../outside"}`, "--brain-dir", home}, nil, &out, &stderr)
	if code != 1 || out.Len() != 0 {
		t.Fatalf("accepted conversation outside the supplied directory: %q", out.String())
	}
}

func TestVerifyMetricsOptIn(t *testing.T) {
	t.Setenv("MYA_DEV_MODE", "")
	t.Setenv("MYA_AUDIT", "")
	for _, enabled := range []bool{false, true} {
		args := []string{"verify", "--json"}
		if enabled {
			args = append(args, "--metrics")
		}
		var out, stderr bytes.Buffer
		code := cli.Dispatch(context.Background(), args, nil, &out, &stderr)
		var report verify.Report
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || code != 0 || !report.Passed || len(report.Scenarios) != 4 {
			t.Fatalf("verify failed: %v code=%d stdout=%q stderr=%q", err, code, out.String(), stderr.String())
		}
		if (report.Metrics != nil) != enabled || strings.Contains(out.String(), "telemetry=") != enabled {
			t.Fatalf("unexpected metrics for %v: %q", args, out.String())
		}
		if enabled && report.Metrics.Totals.TotalTokens == 0 {
			t.Fatal("missing synthetic token counts")
		}
	}
}
