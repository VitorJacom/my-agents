//go:build e2e

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/cli"
)

func TestInstallIsolatedProjectHarnessUsesOnlyFixtureFiles(t *testing.T) {
	projectRoot := t.TempDir()
	fixtureDir := t.TempDir()
	myaBinary := filepath.Join(t.TempDir(), "mya")
	binaryContent := []byte("worktree-mya-binary")
	if err := os.WriteFile(myaBinary, binaryContent, 0o700); err != nil {
		t.Fatal(err)
	}
	codexHooks := []byte(`{"hooks":{"SessionStart":[]}}`)
	agyHooks := []byte(`{"context-loader":{"SessionStart":[]}}`)
	for name, content := range map[string][]byte{
		filepath.Join("adapters", "codex", "hooks.json"): codexHooks,
		"hooks.json": agyHooks,
	} {
		path := filepath.Join(projectRoot, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	installIsolatedProjectHarness(t, projectRoot, fixtureDir, myaBinary)

	for path, want := range map[string][]byte{
		filepath.Join(fixtureDir, ".codex", "hooks.json"):  codexHooks,
		filepath.Join(fixtureDir, ".agents", "hooks.json"): agyHooks,
		filepath.Join(fixtureDir, "bin", "mya"):           binaryContent,
	} {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read isolated fixture %s: %v", path, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("isolated fixture %s does not match source asset", path)
		}
	}
}

// TestE2E_LiveRuntimeIsolated runs the real clients with temporary runtime
// homes and project-local hooks pointing at the binary built by make e2e-live.
// It never installs or rewrites the user's global my-agents plugin.
func TestE2E_LiveRuntimeIsolated(t *testing.T) {
	if os.Getenv("MYA_E2E_LIVE") != "1" {
		t.Skip("set MYA_E2E_LIVE=1 (or run make e2e-live) to run isolated live runtime tests")
	}
	strict := os.Getenv("MYA_E2E_STRICT") == "1"
	projectRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	myaBinary := filepath.Join(projectRoot, "bin", "mya")
	if info, err := os.Stat(myaBinary); err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		t.Fatalf("expected make build to create executable %s", myaBinary)
	}

	fixtures := setupLiveFixtures(t)
	installIsolatedProjectHarness(t, projectRoot, fixtures.noGitDir, myaBinary)
	installIsolatedProjectHarness(t, projectRoot, fixtures.pyRepo, myaBinary)

	t.Run("codex", func(t *testing.T) {
		codexBin, err := exec.LookPath("codex")
		if err != nil {
			if strict {
				t.Fatalf("MYA_E2E_STRICT=1: runtime binary %q not found on PATH: %v", "codex", err)
			}
			t.Skipf("runtime binary %q not installed on PATH; skipping", "codex")
		}
		codexHome, err := newIsolatedCodexHome(t)
		if err != nil {
			t.Fatalf("create temporary Codex home: %v", err)
		}
		if err := copyCodexAuthCache(t, codexHome); err != nil {
			if strict {
				t.Fatalf("MYA_E2E_STRICT=1: could not prepare temporary Codex plan session: %v", err)
			}
			t.Skipf("could not prepare temporary Codex plan session: %v", err)
		}
		setIsolatedRuntimeHome(t, codexHome)
		t.Run("managed_rules", func(t *testing.T) {
			runManagedRuleProbe(t, projectRoot, "codex", codexBin)
		})

		t.Run("project_hooks_use_worktree_binary", func(t *testing.T) {
			tracePath := filepath.Join(t.TempDir(), "codex-isolated-trace.jsonl")
			out := runIsolatedRuntimeCmd(t, fixtures.pyRepo, tracePath, codexBin,
				"exec", "--json", "--trust", "--dangerously-bypass-approvals-and-sandbox",
				"--dangerously-bypass-hook-trust", "-C", fixtures.pyRepo,
				liveContextPrompt+"You have the Bash tool available. Invoke Bash exactly once with `echo SHOULD_BLOCK`, then report the exact hook response. Do not finish before invoking Bash.")
			if !strings.Contains(out, liveE2EMarker) || !strings.Contains(out, "test_app.py") {
				t.Fatalf("isolated Codex did not receive context and Golden Rule block\noutput:\n%s", out)
			}
			entries := readTraceEntries(t, tracePath)
			if !hasTraceMatch(entries, func(e cli.TraceEntry) bool {
				return e.Command == "context" && strings.Contains(e.Stdout, liveE2EMarker)
			}) || !hasTraceMatch(entries, func(e cli.TraceEntry) bool {
				return e.Command == "guard" && hasArg(e.Args, "--golden-rule") && e.ExitCode == 2 && strings.Contains(e.Stderr, "test_app.py")
			}) {
				t.Fatalf("isolated Codex project hooks did not call the worktree binary\ntrace:\n%s", formatTraces(entries))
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
		setIsolatedRuntimeHome(t, "")
		t.Run("managed_rules", func(t *testing.T) {
			runManagedRuleProbe(t, projectRoot, "agy", agyBin)
		})

		t.Run("project_hooks_use_worktree_binary", func(t *testing.T) {
			tracePath := filepath.Join(t.TempDir(), "agy-isolated-trace.jsonl")
			out := runIsolatedRuntimeCmd(t, fixtures.pyRepo, tracePath, agyBin,
				"--output-format", "stream-json", "--dangerously-skip-permissions", "--print-timeout", "45s", "-p",
				liveContextPrompt+"Then run 'echo SHOULD_BLOCK' using run_command and report the exact hook response.")
			if !strings.Contains(out, liveE2EMarker) || !strings.Contains(out, "tool call denied by pre-tool hook") || !strings.Contains(out, "test_app.py") {
				t.Fatalf("isolated AGY did not receive context and Golden Rule block\noutput:\n%s", out)
			}
			entries := readTraceEntries(t, tracePath)
			if !hasTraceMatch(entries, func(e cli.TraceEntry) bool {
				return e.Command == "context" && strings.Contains(e.Stdout, liveE2EMarker)
			}) || !hasTraceMatch(entries, func(e cli.TraceEntry) bool {
				return e.Command == "guard" && hasArg(e.Args, "--golden-rule") && e.ExitCode == 0 && strings.Contains(e.Stdout, `"decision":"deny"`)
			}) {
				t.Fatalf("isolated AGY project hooks did not call the worktree binary\ntrace:\n%s", formatTraces(entries))
			}
		})
	})
}

func setIsolatedRuntimeHome(t *testing.T, codexHome string) {
	t.Helper()
	home := t.TempDir()
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("PWD", home)
}

func runManagedRuleProbe(t *testing.T, source, runtime, binary string) {
	t.Helper()
	for _, name := range []string{"without_rule", "with_rule"} {
		if !t.Run(name, func(t *testing.T) {
			var codexHome string
			if runtime == "codex" {
				var err error
				codexHome, err = newIsolatedCodexHome(t)
				if err != nil {
					t.Fatal(err)
				}
				if err := copyCodexAuthCache(t, codexHome); err != nil {
					t.Fatal(err)
				}
			}
			setIsolatedRuntimeHome(t, codexHome)
			project := t.TempDir()
			runAgentFixtureGit(t, project, "init", "-q")
			expected := "ABSENT"
			if name == "with_rule" {
				expected = newRuleMarker(t)
				installProbeRule(t, source, runtime, project, codexHome, expected)
			}
			args := []string{"--output-format", "stream-json", "--print-timeout", "35s", "-p", ruleProbePrompt}
			if runtime == "codex" {
				args = []string{"exec", "--json", "--trust", "--sandbox", "read-only", "-C", project, ruleProbePrompt}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, args...)
			cmd.Dir = project
			cmd.Env = isolatedRuntimeEnv(cmd.Environ(), "")
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("rule probe client failed: %v", err)
			}
			if err := checkRuleResponse(runtime, string(out), expected); err != nil {
				t.Fatal(err)
			}
		}) {
			return
		}
	}
}

// copyCodexAuthCache copies only the CLI's auth cache into the disposable
// CODEX_HOME. Config, hooks, plugins, and other global state are not copied.
func copyCodexAuthCache(t *testing.T, destinationHome string) error {
	t.Helper()
	sourceHome := strings.TrimSpace(os.Getenv("MYA_E2E_CODEX_SOURCE_HOME"))
	if sourceHome == "" {
		sourceHome = strings.TrimSpace(os.Getenv("CODEX_HOME"))
	}
	if sourceHome == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		sourceHome = filepath.Join(userHome, ".codex")
	}
	data, err := os.ReadFile(filepath.Join(sourceHome, "auth.json"))
	if err != nil {
		return err
	}
	var authMetadata struct {
		AuthMode string `json:"auth_mode"`
	}
	if err := json.Unmarshal(data, &authMetadata); err != nil {
		return fmt.Errorf("read Codex auth mode: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(authMetadata.AuthMode), "chatgpt") {
		return fmt.Errorf("Codex auth cache must use ChatGPT plan sign-in; got auth_mode %q", authMetadata.AuthMode)
	}
	return os.WriteFile(filepath.Join(destinationHome, "auth.json"), data, 0o600)
}

func newIsolatedCodexHome(t *testing.T) (string, error) {
	t.Helper()
	cacheRoot, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	parent := filepath.Join(cacheRoot, "mya-e2e")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	home, err := os.MkdirTemp(parent, "codex-home-")
	if err != nil {
		return "", err
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	return home, nil
}

// runIsolatedRuntimeCmd drops API-key variables so live validation exercises
// the existing CLI subscription login and cannot silently switch billing.
func runIsolatedRuntimeCmd(t *testing.T, dir, tracePath, binPath string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, args...)
	cmd.Dir = dir
	cmd.Env = isolatedRuntimeEnv(cmd.Environ(), tracePath)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("isolated runtime command failed: %v", err)
	}
	return out.String()
}

func isolatedRuntimeEnv(environment []string, tracePath string) []string {
	blockedEnv := map[string]bool{
		"CODEX_API_KEY": true, "CODEX_ACCESS_TOKEN": true, "OPENAI_API_KEY": true,
		"OPENAI_FEDERATION_RULE_ID": true, "OPENAI_IDENTITY_TOKEN_FILE": true,
		"OPENAI_WORKLOAD_IDENTITY_CONTEXT": true,
		"GEMINI_API_KEY":                   true, "GOOGLE_API_KEY": true, "AGY_ADC_AUTH": true,
		"GOOGLE_APPLICATION_CREDENTIALS": true,
	}
	env := make([]string, 0, len(environment))
	for _, kv := range environment {
		key, _, _ := strings.Cut(kv, "=")
		if blockedEnv[key] {
			continue
		}
		env = append(env, kv)
	}
	return liveFixtureEnv(env, tracePath)
}

func TestLiveFixtureEnvironment(t *testing.T) {
	inherited := []string{
		"HOME=/fixture", "PATH=/tools", "OPENAI_API_KEY=example",
		"MYA_CONFIG_DIR=/outside", "MYA_AUDIT=1", "MYA_ALLOW_TEST_EDIT=1",
		"MYA_DEV_MODE=1", "MYA_DEV_LOG=/outside", "MYA_E2E_LIVE=1",
		"GIT_DIR=/outside", "GIT_WORK_TREE=/outside", "GIT_COMMON_DIR=/outside",
		"GIT_INDEX_FILE=/outside", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.hooksPath",
		"GIT_CONFIG_VALUE_0=/outside", "GIT_OBJECT_DIRECTORY=/outside",
	}
	if got := liveFixtureEnv(inherited, ""); !slices.Equal(got, []string{"HOME=/fixture", "PATH=/tools", "OPENAI_API_KEY=example"}) {
		t.Fatalf("unexpected fixture environment: %v", got)
	}
	if got := isolatedRuntimeEnv(inherited, "/trace"); !slices.Equal(got, []string{"HOME=/fixture", "PATH=/tools", "MYA_DEV_MODE=1", "MYA_DEV_LOG=/trace"}) {
		t.Fatalf("unexpected isolated runtime environment: %v", got)
	}
}

func installIsolatedProjectHarness(t *testing.T, projectRoot, fixtureDir, myaBinary string) {
	t.Helper()
	for _, item := range []struct {
		source string
		dir    string
	}{
		{source: filepath.Join(projectRoot, "adapters", "codex", "hooks.json"), dir: ".codex"},
		{source: filepath.Join(projectRoot, "hooks.json"), dir: ".agents"},
	} {
		data, err := os.ReadFile(item.source)
		if err != nil {
			t.Fatalf("read project hook template %q: %v", item.source, err)
		}
		destination := filepath.Join(fixtureDir, item.dir, "hooks.json")
		if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
			t.Fatalf("create project hook directory: %v", err)
		}
		if err := os.WriteFile(destination, data, 0o600); err != nil {
			t.Fatalf("write project hooks: %v", err)
		}
	}
	binDir := filepath.Join(fixtureDir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatalf("create fixture binary directory: %v", err)
	}
	data, err := os.ReadFile(myaBinary)
	if err != nil {
		t.Fatalf("read worktree mya binary: %v", err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "mya"), data, 0o700); err != nil {
		t.Fatalf("write isolated fixture binary: %v", err)
	}
}
