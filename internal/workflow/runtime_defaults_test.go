package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
	for _, key := range []string{
		"MYA_RUNTIME",
		"CODEX_THREAD_ID",
		"CODEX_CI",
		"CODEX_SANDBOX",
		"ANTIGRAVITY_AGENT",
		"ANTIGRAVITY_CLI_ALIAS",
		"ANTIGRAVITY_SESSION_ID",
		"AGY_SESSION_ID",
		"AGY_RUNTIME",
	} {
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
    },
    "omitted": {
      "delegation_profile": "lean"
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
		t.Fatalf("expected agy two_decisions default to be false when explicitly set")
	}
	if !loadRuntimeTwoDecisionsDefault("omitted") {
		t.Fatalf("expected runtime entry with nil two_decisions to default to true")
	}
	if !loadRuntimeTwoDecisionsDefault("unknown") {
		t.Fatalf("expected unknown runtime two_decisions default to be true")
	}
	if !loadRuntimeTwoDecisionsDefault("") {
		t.Fatalf("expected empty runtime two_decisions default to be true")
	}
}

func TestRuntimeDefaultsDetectRuntime(t *testing.T) {
	clearRuntimeEnv(t)

	if got := detectRuntime(""); got != "" {
		t.Fatalf("expected empty runtime when env is unset, got %q", got)
	}

	for _, key := range []string{
		"ANTIGRAVITY_AGENT",
		"ANTIGRAVITY_CLI_ALIAS",
		"ANTIGRAVITY_SESSION_ID",
		"AGY_SESSION_ID",
		"AGY_RUNTIME",
	} {
		t.Run("agy_"+key, func(t *testing.T) {
			clearRuntimeEnv(t)
			t.Setenv(key, "1")
			if got := detectRuntime(""); got != "agy" {
				t.Fatalf("expected agy from %s, got %q", key, got)
			}
		})
	}

	// Codex env takes precedence over AGY env.
	t.Setenv("ANTIGRAVITY_AGENT", "1")
	t.Setenv("CODEX_THREAD_ID", "thread-123")
	if got := detectRuntime(""); got != "codex" {
		t.Fatalf("expected codex from CODEX_THREAD_ID over AGY env, got %q", got)
	}
	// MYA_RUNTIME overrides Codex env.
	t.Setenv("MYA_RUNTIME", "agy")
	if got := detectRuntime(""); got != "agy" {
		t.Fatalf("expected MYA_RUNTIME to override CODEX_THREAD_ID, got %q", got)
	}
	// Explicit flag overrides MYA_RUNTIME.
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
    },
    "agy": {
      "two_decisions": false
    }
  }
}`)

	repo := t.TempDir()

	// Unset env: quick and feature default to two_decisions=true.
	for _, sc := range []string{"quick", "feature"} {
		rc, out, stderr := runStartCLI(t, repo, "--scope", sc)
		if rc != 0 {
			t.Fatalf("scope=%s expected rc=0, got %d stderr=%s", sc, rc, stderr)
		}
		if !out.State.TwoDecisions {
			t.Fatalf("scope=%s expected two_decisions=true when runtime is unset", sc)
		}
	}

	// AGY env heuristic picks up explicit agy.two_decisions=false.
	t.Setenv("ANTIGRAVITY_AGENT", "1")
	rc, out, stderr := runStartCLI(t, repo, "--scope", "quick")
	if rc != 0 {
		t.Fatalf("expected rc=0, got %d stderr=%s", rc, stderr)
	}
	if out.State.Runtime != "agy" || out.State.TwoDecisions {
		t.Fatalf("expected runtime=agy and two_decisions=false from config, got runtime=%q two_decisions=%v", out.State.Runtime, out.State.TwoDecisions)
	}

	// Explicit --two-decisions=true overrides agy.two_decisions=false.
	rc, out, stderr = runStartCLI(t, repo, "--scope", "quick", "--two-decisions=true")
	if rc != 0 {
		t.Fatalf("expected rc=0, got %d stderr=%s", rc, stderr)
	}
	if !out.State.TwoDecisions {
		t.Fatalf("expected explicit --two-decisions=true to override config false")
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

	// Explicit --two-decisions=true on deep or --ideation must still fail closed.
	rc, _, stderr = runStartCLI(t, repo, "--scope", "deep", "--two-decisions=true")
	if rc == 0 {
		t.Fatalf("expected explicit --two-decisions=true with --scope deep to fail closed")
	}
	if stderr == "" {
		t.Fatalf("expected error message for --scope deep --two-decisions=true")
	}

	rc, _, stderr = runStartCLI(t, repo, "--scope", "quick", "--ideation", "--two-decisions=true")
	if rc == 0 {
		t.Fatalf("expected explicit --two-decisions=true with --ideation to fail closed")
	}
	if stderr == "" {
		t.Fatalf("expected error message for --ideation --two-decisions=true")
	}
}

func TestRuntimeDefaultsMissingOrCorruptConfigFailsSafe(t *testing.T) {
	clearRuntimeEnv(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	if !loadRuntimeTwoDecisionsDefault("codex") {
		t.Fatalf("expected missing config.json to default two_decisions to true")
	}

	writeGlobalConfig(t, xdg, `{not valid json`)
	if !loadRuntimeTwoDecisionsDefault("codex") {
		t.Fatalf("expected corrupt config.json to default two_decisions to true")
	}
	if got := loadRuntimeDelegationDefault("codex"); got != DelegationStandard {
		t.Fatalf("expected corrupt config.json delegation default to fail safe to standard, got %q", got)
	}
}

func TestRuntimeDefaultsDelegationProfileLoadingAndPrecedence(t *testing.T) {
	clearRuntimeEnv(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	writeGlobalConfig(t, xdg, `{
  "runtime_defaults": {
    "codex": {
      "two_decisions": true,
      "delegation_profile": "lean"
    },
    "agy": {
      "two_decisions": false,
      "delegation_profile": "standard"
    },
    "broken": {
      "delegation_profile": "ultra-fast"
    }
  }
}`)

	if got := loadRuntimeDelegationDefault("codex"); got != DelegationLean {
		t.Fatalf("expected codex delegation default lean, got %q", got)
	}
	if got := loadRuntimeDelegationDefault("agy"); got != DelegationStandard {
		t.Fatalf("expected agy delegation default standard, got %q", got)
	}
	if got := loadRuntimeDelegationDefault("broken"); got != DelegationStandard {
		t.Fatalf("expected unknown delegation default to fail safe to standard, got %q", got)
	}
	if got := loadRuntimeDelegationDefault(""); got != DelegationStandard {
		t.Fatalf("expected empty runtime delegation default to be standard, got %q", got)
	}

	repo := t.TempDir()

	// Codex env heuristic picks up runtime=codex and delegation_profile=lean.
	t.Setenv("CODEX_THREAD_ID", "thread-lean")
	rc, out, stderr := runStartCLI(t, repo, "--scope", "quick")
	if rc != 0 {
		t.Fatalf("expected rc=0, got %d stderr=%s", rc, stderr)
	}
	if out.State.Runtime != "codex" {
		t.Fatalf("expected runtime=codex, got %q", out.State.Runtime)
	}
	if out.State.DelegationProfile != DelegationLean {
		t.Fatalf("expected delegation_profile=lean from codex default, got %q", out.State.DelegationProfile)
	}

	// Explicit --delegation=standard overrides global codex default.
	rc, out, stderr = runStartCLI(t, repo, "--scope", "quick", "--delegation", "standard")
	if rc != 0 {
		t.Fatalf("expected rc=0, got %d stderr=%s", rc, stderr)
	}
	if out.State.DelegationProfile != DelegationStandard {
		t.Fatalf("expected explicit --delegation=standard to override global default, got %q", out.State.DelegationProfile)
	}

	// Explicit --runtime=agy overrides CODEX_THREAD_ID.
	rc, out, stderr = runStartCLI(t, repo, "--scope", "quick", "--runtime", "agy")
	if rc != 0 {
		t.Fatalf("expected rc=0, got %d stderr=%s", rc, stderr)
	}
	if out.State.Runtime != "agy" || out.State.DelegationProfile != DelegationStandard {
		t.Fatalf("expected runtime=agy and delegation_profile=standard, got runtime=%q delegation=%q", out.State.Runtime, out.State.DelegationProfile)
	}
}

func TestTwoDecisionsFlagRejectedOnNonStartAction(t *testing.T) {
	repo := t.TempDir()
	var stdout, stderr bytes.Buffer
	rc := RunCLI(context.Background(), []string{"list", "--repo", repo, "--two-decisions=false"}, nil, &stdout, &stderr)
	if rc == 0 {
		t.Fatalf("expected --two-decisions=false on non-start action to fail closed")
	}
	if !strings.Contains(stderr.String(), "--two-decisions requires workflow start") {
		t.Fatalf("expected --two-decisions requires workflow start error, got %q", stderr.String())
	}
}
