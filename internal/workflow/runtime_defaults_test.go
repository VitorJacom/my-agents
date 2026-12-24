package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeGlobalConfig(t *testing.T, xdgDir string, content string) {
	t.Helper()
	dir := filepath.Join(xdgDir, "mya")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(content), 0o644); err != nil {
		t.Fatalf("write config.json: %v", err)
	}
}

func clearRuntimeEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"MYA_RUNTIME", "CODEX_THREAD_ID", "CODEX_CI", "CODEX_SANDBOX"} {
		t.Setenv(key, "")
	}
}

func runStartCLI(t *testing.T, repoDir string, extraArgs ...string) (int, cliOutput, string) {
	t.Helper()
	args := append([]string{"start", "--repo", repoDir, "--json", "--intent", "test runtime defaults"}, extraArgs...)
	var stdout, stderr bytes.Buffer
	rc := RunCLI(context.Background(), args, nil, &stdout, &stderr)
	var out cliOutput
	if rc == 0 {
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("decode start output: %v (stdout=%s)", err, stdout.String())
		}
	}
	return rc, out, stderr.String()
}

func TestRuntimeDefaultsConfigLoading(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	writeGlobalConfig(t, xdg, `{
  "audit_enabled": true,
  "runtime_defaults": {
    "codex": {
      "two_decisions": true
    },
    "agy": {
      "two_decisions": false
    }
  }
}`)

	if !loadRuntimeTwoDecisionsDefault("codex") {
		t.Fatalf("expected codex two_decisions default to be true")
	}
	if !loadRuntimeTwoDecisionsDefault("CODEX") {
		t.Fatalf("expected case-insensitive codex two_decisions default to be true")
	}
	if loadRuntimeTwoDecisionsDefault("agy") {
		t.Fatalf("expected agy two_decisions default to be false")
	}
	if loadRuntimeTwoDecisionsDefault("unknown") {
		t.Fatalf("expected unknown runtime two_decisions default to be false")
	}
	if loadRuntimeTwoDecisionsDefault("") {
		t.Fatalf("expected empty runtime two_decisions default to be false")
	}
}

func TestRuntimeDefaultsDetectRuntime(t *testing.T) {
	clearRuntimeEnv(t)

	if got := detectRuntime(""); got != "" {
		t.Fatalf("expected empty runtime when env is unset, got %q", got)
	}
	t.Setenv("CODEX_THREAD_ID", "thread-123")
	if got := detectRuntime(""); got != "codex" {
		t.Fatalf("expected codex from CODEX_THREAD_ID, got %q", got)
	}
	t.Setenv("MYA_RUNTIME", "agy")
	if got := detectRuntime(""); got != "agy" {
		t.Fatalf("expected MYA_RUNTIME to override CODEX_THREAD_ID, got %q", got)
	}
	if got := detectRuntime("Codex"); got != "codex" {
		t.Fatalf("expected explicit flag to override MYA_RUNTIME, got %q", got)
	}
}

func TestRuntimeDefaultsCLIStartCodexAndAGY(t *testing.T) {
	clearRuntimeEnv(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	writeGlobalConfig(t, xdg, `{
  "audit_enabled": true,
  "runtime_defaults": {
    "codex": {
      "two_decisions": true
    }
  }
}`)

	repo := t.TempDir()

	// Unset env (AGY default): stays false.
	rc, out, stderr := runStartCLI(t, repo, "--scope", "quick")
	if rc != 0 {
		t.Fatalf("expected rc=0, got %d stderr=%s", rc, stderr)
	}
	if out.State.TwoDecisions {
		t.Fatalf("expected two_decisions=false when runtime is unset")
	}

	// Codex env heuristic: enables two_decisions.
	t.Setenv("CODEX_THREAD_ID", "thread-abc")
	rc, out, stderr = runStartCLI(t, repo, "--scope", "quick")
	if rc != 0 {
		t.Fatalf("expected rc=0, got %d stderr=%s", rc, stderr)
	}
	if !out.State.TwoDecisions {
		t.Fatalf("expected two_decisions=true for codex env heuristic")
	}

	// Explicit --two-decisions=false overrides global codex default.
	rc, out, stderr = runStartCLI(t, repo, "--scope", "quick", "--two-decisions=false")
	if rc != 0 {
		t.Fatalf("expected rc=0, got %d stderr=%s", rc, stderr)
	}
	if out.State.TwoDecisions {
		t.Fatalf("expected explicit --two-decisions=false to override global default")
	}
}

func TestRuntimeDefaultsIgnoredForDeepAndIdeation(t *testing.T) {
	clearRuntimeEnv(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	writeGlobalConfig(t, xdg, `{
  "runtime_defaults": {
    "codex": {
      "two_decisions": true
    }
  }
}`)
	t.Setenv("CODEX_THREAD_ID", "thread-deep")

	repo := t.TempDir()

	rc, out, stderr := runStartCLI(t, repo, "--scope", "deep")
	if rc != 0 {
		t.Fatalf("expected deep scope to ignore global default without error, got rc=%d stderr=%s", rc, stderr)
	}
	if out.State.TwoDecisions {
		t.Fatalf("expected two_decisions=false for deep scope")
	}

	rc, out, stderr = runStartCLI(t, repo, "--scope", "quick", "--ideation")
	if rc != 0 {
		t.Fatalf("expected --ideation to ignore global default without error, got rc=%d stderr=%s", rc, stderr)
	}
	if out.State.TwoDecisions {
		t.Fatalf("expected two_decisions=false when --ideation is set")
	}
}

func TestRuntimeDefaultsMissingOrCorruptConfigFailsSafe(t *testing.T) {
	clearRuntimeEnv(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	if loadRuntimeTwoDecisionsDefault("codex") {
		t.Fatalf("expected missing config.json to fail safe to false")
	}

	writeGlobalConfig(t, xdg, `{not valid json`)
	if loadRuntimeTwoDecisionsDefault("codex") {
		t.Fatalf("expected corrupt config.json to fail safe to false")
	}
}
