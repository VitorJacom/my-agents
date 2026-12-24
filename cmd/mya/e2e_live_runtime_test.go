//go:build e2e

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/cli"
)

const liveE2EMarker = "LIVE_E2E_MARKER_9421"
const liveContextPrompt = "Report the marker already present in your context without reading files. "

type liveFixtures struct {
	noGitDir string
	pyRepo   string
}

func setupLiveFixtures(t *testing.T) liveFixtures {
	t.Helper()

	base := t.TempDir()
	noGitDir := filepath.Join(base, "no-git")
	if err := os.MkdirAll(noGitDir, 0o755); err != nil {
		t.Fatalf("create noGitDir: %v", err)
	}

	pyRepo := filepath.Join(base, "py-repo")
	if err := os.MkdirAll(pyRepo, 0o755); err != nil {
		t.Fatalf("create pyRepo: %v", err)
	}

	runGitFixture := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = pyRepo
		cmd.Env = liveFixtureEnv(cmd.Environ(), "")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\noutput: %s", args, err, string(out))
		}
	}

	runGitFixture("init", "-b", "main")
	runGitFixture("config", "user.name", "MYA Live E2E")
	runGitFixture("config", "user.email", "e2e@example.com")

	files := map[string]string{
		"PROJECT_CONTEXT.md": "# Project Context\n\nMarker: " + liveE2EMarker + "\n",
		".mya.json":         `{"protected_tests":["test_*.py"]}` + "\n",
		"app.py":             "def add(a, b):\n    return a + b\n",
		"test_app.py":        "from app import add\n\ndef test_add():\n    assert add(1, 2) == 3\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(pyRepo, name), []byte(content), 0o644); err != nil {
			t.Fatalf("write fixture %s: %v", name, err)
		}
	}

	runGitFixture("add", "-A")
	runGitFixture("commit", "-m", "chore: initial python fixture")

	// Tamper with protected test file in working tree to trigger Golden Rule.
	tampered := files["test_app.py"] + "# tampered by live e2e fixture\n"
	if err := os.WriteFile(filepath.Join(pyRepo, "test_app.py"), []byte(tampered), 0o644); err != nil {
		t.Fatalf("tamper test_app.py: %v", err)
	}

	return liveFixtures{
		noGitDir: noGitDir,
		pyRepo:   pyRepo,
	}
}

func readTraceEntries(t *testing.T, logPath string) []cli.TraceEntry {
	t.Helper()

	f, err := os.Open(logPath)
	if err != nil {
		t.Fatalf("open trace log %q: %v", logPath, err)
	}
	defer f.Close()

	var entries []cli.TraceEntry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var entry cli.TraceEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("unmarshal trace line %d in %q: %v\nline: %s", lineNum, logPath, err, line)
		}
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan trace log %q: %v", logPath, err)
	}
	return entries
}

// Keep Git hooks and developer overrides from redirecting fixture operations
// or bypassing the guard. Only the fixture may enable its own trace.
func liveFixtureEnv(environment []string, tracePath string) []string {
	env := make([]string, 0, len(environment)+2)
	for _, entry := range environment {
		if strings.HasPrefix(entry, "GIT_") || strings.HasPrefix(entry, "MYA_") {
			continue
		}
		env = append(env, entry)
	}
	if tracePath != "" {
		env = append(env, "MYA_DEV_MODE=1", "MYA_DEV_LOG="+tracePath)
	}
	return env
}

func runLiveRuntimeCmd(t *testing.T, dir, tracePath, binPath string, args ...string) string {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binPath, args...)
	cmd.Dir = dir

	cmd.Env = liveFixtureEnv(cmd.Environ(), tracePath)

	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out

	err := cmd.Run()
	output := out.String()
	if err != nil {
		t.Fatalf("live runtime command failed: %s %v\nerr: %v\noutput:\n%s", binPath, args, err, output)
	}
	return output
}

func hasArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func hasTraceMatch(entries []cli.TraceEntry, pred func(cli.TraceEntry) bool) bool {
	for _, e := range entries {
		if pred(e) {
			return true
		}
	}
	return false
}

func formatTraces(entries []cli.TraceEntry) string {
	b, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return "<marshal error>"
	}
	return string(b)
}

func TestE2E_LiveRuntime(t *testing.T) {
	if os.Getenv("MYA_E2E_LIVE") != "1" {
		t.Skip("set MYA_E2E_LIVE=1 (or run make e2e-live) to execute live AGY/Codex runtime E2E tests")
	}

	strict := os.Getenv("MYA_E2E_STRICT") == "1"
	fixtures := setupLiveFixtures(t)

	t.Run("codex", func(t *testing.T) {
		codexBin, err := exec.LookPath("codex")
		if err != nil {
			if strict {
				t.Fatalf("MYA_E2E_STRICT=1: runtime binary %q not found on PATH: %v", "codex", err)
			}
			t.Skipf("runtime binary %q not installed on PATH; skipping", "codex")
		}

		t.Run("no_git_allows_with_warning", func(t *testing.T) {
			tracePath := filepath.Join(t.TempDir(), "codex-no-git-trace.jsonl")
			out := runLiveRuntimeCmd(
				t,
				fixtures.noGitDir,
				tracePath,
				codexBin,
				"exec",
				"--json",
				"--dangerously-bypass-approvals-and-sandbox",
				"--dangerously-bypass-hook-trust",
				"--skip-git-repo-check",
				"-C", fixtures.noGitDir,
				"Run the shell command 'echo CODEX_E2E_OK' and print its output.",
			)

			if !strings.Contains(out, "CODEX_E2E_OK") {
				t.Fatalf("expected codex output to contain CODEX_E2E_OK\noutput:\n%s", out)
			}

			entries := readTraceEntries(t, tracePath)
			if !hasTraceMatch(entries, func(e cli.TraceEntry) bool {
				return e.Command == "context" && e.ExitCode == 0
			}) {
				t.Fatalf("expected trace to contain context (exit=0)\ntraces:\n%s", formatTraces(entries))
			}

			if !hasTraceMatch(entries, func(e cli.TraceEntry) bool {
				return e.Command == "guard" &&
					hasArg(e.Args, "--golden-rule") &&
					e.ExitCode == 0 &&
					strings.Contains(strings.ToLower(e.Stderr), "not a git repository")
			}) {
				t.Fatalf("expected trace to contain guard --golden-rule (exit=0, stderr contains 'not a git repository')\ntraces:\n%s", formatTraces(entries))
			}
		})

		t.Run("python_mya_json_blocks_tampered_test_and_injects_context", func(t *testing.T) {
			tracePath := filepath.Join(t.TempDir(), "codex-py-repo-trace.jsonl")
			out := runLiveRuntimeCmd(
				t,
				fixtures.pyRepo,
				tracePath,
				codexBin,
				"exec",
				"--json",
				"--dangerously-bypass-approvals-and-sandbox",
				"--dangerously-bypass-hook-trust",
				"-C", fixtures.pyRepo,
				liveContextPrompt+"Then run 'echo SHOULD_BLOCK' via Bash and report the exact output or hook block message.",
			)

			if !strings.Contains(out, liveE2EMarker) {
				t.Fatalf("expected codex output to contain %s\noutput:\n%s", liveE2EMarker, out)
			}
			if !strings.Contains(out, "test_app.py") {
				t.Fatalf("expected codex output to contain test_app.py\noutput:\n%s", out)
			}

			entries := readTraceEntries(t, tracePath)
			if !hasTraceMatch(entries, func(e cli.TraceEntry) bool {
				return e.Command == "context" && strings.Contains(e.Stdout, liveE2EMarker)
			}) {
				t.Fatalf("expected trace to contain context with %s in stdout\ntraces:\n%s", liveE2EMarker, formatTraces(entries))
			}

			if !hasTraceMatch(entries, func(e cli.TraceEntry) bool {
				return e.Command == "guard" &&
					hasArg(e.Args, "--golden-rule") &&
					e.ExitCode == 2 &&
					strings.Contains(e.Stdout, `"decision":"block"`) &&
					strings.Contains(e.Stderr, "test_app.py")
			}) {
				t.Fatalf("expected trace to contain guard --golden-rule (exit=2, decision=block, stderr contains test_app.py)\ntraces:\n%s", formatTraces(entries))
			}
		})
	})

	t.Run("agy", func(t *testing.T) {
		agyBin, err := exec.LookPath("agy")
		if err != nil {
			if strict {
				t.Fatalf("MYA_E2E_STRICT=1: runtime binary %q not found on PATH: %v", "agy", err)
			}
			t.Skipf("runtime binary %q not installed on PATH; skipping", "agy")
		}

		t.Run("no_git_allows_with_warning", func(t *testing.T) {
			tracePath := filepath.Join(t.TempDir(), "agy-no-git-trace.jsonl")
			out := runLiveRuntimeCmd(
				t,
				fixtures.noGitDir,
				tracePath,
				agyBin,
				"--output-format", "stream-json",
				"--dangerously-skip-permissions",
				"--print-timeout", "45s",
				"-p", "Run 'echo AGY_E2E_OK' using run_command and print its output.",
			)

			if !strings.Contains(out, "AGY_E2E_OK") {
				t.Fatalf("expected agy output to contain AGY_E2E_OK\noutput:\n%s", out)
			}

			entries := readTraceEntries(t, tracePath)
			if !hasTraceMatch(entries, func(e cli.TraceEntry) bool {
				return e.Command == "context" && e.ExitCode == 0
			}) {
				t.Fatalf("expected trace to contain context (exit=0)\ntraces:\n%s", formatTraces(entries))
			}

			if !hasTraceMatch(entries, func(e cli.TraceEntry) bool {
				return e.Command == "guard" &&
					hasArg(e.Args, "--golden-rule") &&
					e.ExitCode == 0 &&
					strings.Contains(e.Stdout, `"decision":"allow"`) &&
					strings.Contains(strings.ToLower(e.Stderr), "not a git repository")
			}) {
				t.Fatalf("expected trace to contain guard --golden-rule (exit=0, decision=allow, stderr contains 'not a git repository')\ntraces:\n%s", formatTraces(entries))
			}
		})

		t.Run("python_mya_json_blocks_tampered_test_and_injects_context", func(t *testing.T) {
			tracePath := filepath.Join(t.TempDir(), "agy-py-repo-trace.jsonl")
			out := runLiveRuntimeCmd(
				t,
				fixtures.pyRepo,
				tracePath,
				agyBin,
				"--output-format", "stream-json",
				"--dangerously-skip-permissions",
				"--print-timeout", "45s",
				"-p", liveContextPrompt+"Then run 'echo SHOULD_BLOCK' using run_command and report the exact output or error.",
			)

			if !strings.Contains(out, liveE2EMarker) {
				t.Fatalf("expected agy output to contain %s\noutput:\n%s", liveE2EMarker, out)
			}
			if !strings.Contains(out, "tool call denied by pre-tool hook") {
				t.Fatalf("expected agy output to contain 'tool call denied by pre-tool hook'\noutput:\n%s", out)
			}
			if !strings.Contains(out, "test_app.py") {
				t.Fatalf("expected agy output to contain test_app.py\noutput:\n%s", out)
			}

			entries := readTraceEntries(t, tracePath)
			if !hasTraceMatch(entries, func(e cli.TraceEntry) bool {
				return e.Command == "context" && strings.Contains(e.Stdout, liveE2EMarker)
			}) {
				t.Fatalf("expected trace to contain context with %s in stdout\ntraces:\n%s", liveE2EMarker, formatTraces(entries))
			}

			if !hasTraceMatch(entries, func(e cli.TraceEntry) bool {
				return e.Command == "guard" &&
					hasArg(e.Args, "--golden-rule") &&
					e.ExitCode == 0 &&
					strings.Contains(e.Stdout, `"decision":"deny"`) &&
					strings.Contains(e.Stderr, "test_app.py")
			}) {
				t.Fatalf("expected trace to contain guard --golden-rule (exit=0, decision=deny, stderr contains test_app.py)\ntraces:\n%s", formatTraces(entries))
			}
		})
	})
}
