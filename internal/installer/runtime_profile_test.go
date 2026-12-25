package installer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveRuntimeProfileDefaultsAndMalformedConfig(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	// Missing config falls back safely to defaults.
	cfg, err := ResolveRuntimeProfile("codex", "", "")
	if err != nil {
		t.Fatalf("ResolveRuntimeProfile missing config: %v", err)
	}
	if cfg.Profile != DelegationProfileStandard || cfg.Budget != BudgetTierBalanced || cfg.DefaultModel != "" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	// Malformed JSON falls back safely to defaults.
	cfgPath := filepath.Join(xdg, "mya", "config.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("{not valid json"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = ResolveRuntimeProfile("codex", "", "")
	if err != nil {
		t.Fatalf("ResolveRuntimeProfile malformed config: %v", err)
	}
	if cfg.Profile != DelegationProfileStandard || cfg.Budget != BudgetTierBalanced || cfg.DefaultModel != "" {
		t.Fatalf("unexpected malformed fallback: %+v", cfg)
	}
}

func TestResolveRuntimeProfileConfigAndOverrides(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	cfgPath := filepath.Join(xdg, "mya", "config.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	raw := `{
  "runtime_defaults": {
    "codex": {
      "delegation_profile": "lean",
      "budget": "economy",
      "default_model": "my-default",
      "agent_models": {
        "implementer": "my-impl"
      },
      "agent_reasoning": {
        "reviewer": "xhigh",
        "planner": "invalid-ignored"
      }
    }
  }
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := ResolveRuntimeProfile("codex", "", "")
	if err != nil {
		t.Fatalf("ResolveRuntimeProfile from config: %v", err)
	}
	if cfg.Profile != DelegationProfileLean || cfg.Budget != BudgetTierEconomy {
		t.Fatalf("got profile=%q budget=%q, want lean/economy", cfg.Profile, cfg.Budget)
	}
	if got := cfg.ModelFor("implementer"); got != "my-impl" {
		t.Fatalf("ModelFor(implementer) = %q, want my-impl", got)
	}
	if got := cfg.ModelFor("reviewer"); got != "my-default" {
		t.Fatalf("ModelFor(reviewer) = %q, want my-default", got)
	}
	if got := cfg.ReasoningEffortFor("reviewer"); got != "xhigh" {
		t.Fatalf("ReasoningEffortFor(reviewer) = %q, want xhigh", got)
	}
	if got := cfg.ReasoningEffortFor("planner"); got != "low" {
		t.Fatalf("ReasoningEffortFor(planner) = %q, want low (economy preset after invalid override ignored)", got)
	}

	// Explicit overrides take precedence over config.
	overridden, err := ResolveRuntimeProfile("codex", "standard", "max")
	if err != nil {
		t.Fatalf("ResolveRuntimeProfile explicit override: %v", err)
	}
	if overridden.Profile != DelegationProfileStandard || overridden.Budget != BudgetTierMax {
		t.Fatalf("got profile=%q budget=%q, want standard/max", overridden.Profile, overridden.Budget)
	}
}

func TestResolveRuntimeProfileInvalidFlagsFailClosed(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	if _, err := ResolveRuntimeProfile("codex", "turbo", ""); !errors.Is(err, ErrInvalidInstallOptions) {
		t.Fatalf("expected ErrInvalidInstallOptions for invalid profile, got %v", err)
	}
	if _, err := ResolveRuntimeProfile("codex", "", "ultra"); !errors.Is(err, ErrInvalidInstallOptions) {
		t.Fatalf("expected ErrInvalidInstallOptions for invalid budget, got %v", err)
	}

	// CLI fails closed with nonzero exit code.
	target := t.TempDir()
	var stderr bytes.Buffer
	if code := RunCLI(context.Background(), []string{"--runtime", "codex", "--target", target, "--profile", "bogus"}, nil, io.Discard, &stderr); code == 0 {
		t.Fatalf("expected nonzero exit for --profile bogus")
	}
	if code := RunCLI(context.Background(), []string{"--runtime", "codex", "--target", target, "--budget", "bogus"}, nil, io.Discard, &stderr); code == 0 {
		t.Fatalf("expected nonzero exit for --budget bogus")
	}
}

func TestBudgetReasoningMatrix(t *testing.T) {
	cases := []struct {
		budget BudgetTier
		want   map[string]string
	}{
		{
			budget: BudgetTierEconomy,
			want: map[string]string{
				"researcher":         "low",
				"planner":            "low",
				"software-architect": "low",
				"reviewer":           "low",
				"implementer":        "medium",
				"quality-engineer":   "medium",
			},
		},
		{
			budget: BudgetTierBalanced,
			want: map[string]string{
				"researcher":         "low",
				"planner":            "low",
				"software-architect": "low",
				"reviewer":           "medium",
				"implementer":        "medium",
				"quality-engineer":   "medium",
			},
		},
		{
			budget: BudgetTierMax,
			want: map[string]string{
				"researcher":         "medium",
				"planner":            "medium",
				"software-architect": "medium",
				"reviewer":           "high",
				"implementer":        "high",
				"quality-engineer":   "high",
			},
		},
	}

	for _, tc := range cases {
		cfg := RuntimeProfileConfig{Budget: tc.budget}
		for role, want := range tc.want {
			if got := cfg.ReasoningEffortFor(role); got != want {
				t.Errorf("budget=%s role=%s: got %q, want %q", tc.budget, role, got, want)
			}
		}
	}
}

func TestInstallRuntimeTailoredRulesIdempotent(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	// Codex: anti-fan-out guidance inside managed block, canonical rules/AGENTS.md untouched.
	codexTarget := t.TempDir()
	codexOpts := InstallOptions{Runtime: "codex", SourceFS: createFixtureMapFS(), TargetDir: codexTarget}
	for i := 0; i < 2; i++ {
		if _, err := Install(codexOpts); err != nil {
			t.Fatalf("codex install %d failed: %v", i+1, err)
		}
	}
	codexAgents := readFileString(t, filepath.Join(codexTarget, "AGENTS.md"))
	if strings.Count(codexAgents, "## Runtime Guidance (Codex)") != 1 {
		t.Fatalf("expected exactly one Codex runtime guidance block, got:\n%s", codexAgents)
	}
	if canonical := readFileString(t, filepath.Join(codexTarget, "rules", "AGENTS.md")); strings.Contains(canonical, "Runtime Guidance") {
		t.Fatalf("canonical rules/AGENTS.md should remain untouched, got:\n%s", canonical)
	}

	// AGY workspace: model-tiering guidance inside managed block.
	agyWorkspace := filepath.Join(t.TempDir(), ".agents")
	agyOpts := InstallOptions{Runtime: "agy", SourceFS: createFixtureMapFS(), TargetDir: agyWorkspace}
	for i := 0; i < 2; i++ {
		if _, err := Install(agyOpts); err != nil {
			t.Fatalf("agy install %d failed: %v", i+1, err)
		}
	}
	agyRules := readFileString(t, filepath.Join(agyWorkspace, "rules", "my-agents.md"))
	if strings.Count(agyRules, "## Runtime Guidance (AGY)") != 1 {
		t.Fatalf("expected exactly one AGY runtime guidance block, got:\n%s", agyRules)
	}
}
