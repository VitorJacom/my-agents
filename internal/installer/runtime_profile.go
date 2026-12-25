package installer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DelegationProfile controls which canonical agents are projected for a runtime.
type DelegationProfile string

const (
	DelegationProfileStandard DelegationProfile = "standard"
	DelegationProfileLean     DelegationProfile = "lean"
)

// BudgetTier controls the default model_reasoning_effort preset per role.
type BudgetTier string

const (
	BudgetTierEconomy  BudgetTier = "economy"
	BudgetTierBalanced BudgetTier = "balanced"
	BudgetTierMax      BudgetTier = "max"
)

// RuntimeProfileConfig holds the resolved runtime projection settings.
type RuntimeProfileConfig struct {
	Profile        DelegationProfile
	Budget         BudgetTier
	DefaultModel   string
	AgentModels    map[string]string
	AgentReasoning map[string]string
}

type userConfigFile struct {
	RuntimeDefaults map[string]runtimeDefaultsConfig `json:"runtime_defaults"`
}

type runtimeDefaultsConfig struct {
	DelegationProfile string            `json:"delegation_profile"`
	Budget            string            `json:"budget"`
	DefaultModel      string            `json:"default_model"`
	AgentModels       map[string]string `json:"agent_models"`
	AgentReasoning    map[string]string `json:"agent_reasoning"`
}

// RuntimeConfigPath returns the path to the user config file (<configDir>/mya/config.json).
func RuntimeConfigPath() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "mya", "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("installer: resolve user home directory: %w", err)
	}
	return filepath.Join(home, ".config", "mya", "config.json"), nil
}

// ResolveRuntimeProfile loads user defaults from ~/.config/mya/config.json (if present and valid)
// and applies explicit CLI/option overrides. Missing or malformed config fails safe to defaults;
// invalid non-empty explicit overrides fail closed with ErrInvalidInstallOptions.
func ResolveRuntimeProfile(runtime, explicitProfile, explicitBudget string) (RuntimeProfileConfig, error) {
	cfg := RuntimeProfileConfig{
		Profile: DelegationProfileStandard,
		Budget:  BudgetTierBalanced,
	}

	if path, err := RuntimeConfigPath(); err == nil {
		if loaded, ok := loadRuntimeDefaults(path, runtime); ok {
			if p, valid := parseDelegationProfile(loaded.DelegationProfile); valid {
				cfg.Profile = p
			}
			if b, valid := parseBudgetTier(loaded.Budget); valid {
				cfg.Budget = b
			}
			if model := strings.TrimSpace(loaded.DefaultModel); model != "" {
				cfg.DefaultModel = model
			}
			if len(loaded.AgentModels) > 0 {
				cfg.AgentModels = make(map[string]string, len(loaded.AgentModels))
				for role, model := range loaded.AgentModels {
					r := strings.ToLower(strings.TrimSpace(role))
					m := strings.TrimSpace(model)
					if r != "" && m != "" {
						cfg.AgentModels[r] = m
					}
				}
			}
			if len(loaded.AgentReasoning) > 0 {
				cfg.AgentReasoning = make(map[string]string, len(loaded.AgentReasoning))
				for role, effort := range loaded.AgentReasoning {
					r := strings.ToLower(strings.TrimSpace(role))
					e := strings.ToLower(strings.TrimSpace(effort))
					if r != "" && isValidReasoningEffort(e) {
						cfg.AgentReasoning[r] = e
					}
				}
			}
		}
	}

	if raw := strings.TrimSpace(explicitProfile); raw != "" {
		p, ok := parseDelegationProfile(raw)
		if !ok {
			return RuntimeProfileConfig{}, fmt.Errorf("%w: unsupported profile %q (expected standard or lean)", ErrInvalidInstallOptions, raw)
		}
		cfg.Profile = p
	}
	if raw := strings.TrimSpace(explicitBudget); raw != "" {
		b, ok := parseBudgetTier(raw)
		if !ok {
			return RuntimeProfileConfig{}, fmt.Errorf("%w: unsupported budget %q (expected economy, balanced, or max)", ErrInvalidInstallOptions, raw)
		}
		cfg.Budget = b
	}

	return cfg, nil
}

func loadRuntimeDefaults(path, runtime string) (runtimeDefaultsConfig, bool) {
	if strings.TrimSpace(path) == "" {
		return runtimeDefaultsConfig{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return runtimeDefaultsConfig{}, false
	}
	var doc userConfigFile
	if err := json.Unmarshal(data, &doc); err != nil {
		return runtimeDefaultsConfig{}, false
	}
	if len(doc.RuntimeDefaults) == 0 {
		return runtimeDefaultsConfig{}, false
	}
	rt := strings.ToLower(strings.TrimSpace(runtime))
	if defaults, ok := doc.RuntimeDefaults[rt]; ok {
		return defaults, true
	}
	return runtimeDefaultsConfig{}, false
}

func parseDelegationProfile(v string) (DelegationProfile, bool) {
	switch DelegationProfile(strings.ToLower(strings.TrimSpace(v))) {
	case DelegationProfileStandard:
		return DelegationProfileStandard, true
	case DelegationProfileLean:
		return DelegationProfileLean, true
	default:
		return "", false
	}
}

func parseBudgetTier(v string) (BudgetTier, bool) {
	switch BudgetTier(strings.ToLower(strings.TrimSpace(v))) {
	case BudgetTierEconomy:
		return BudgetTierEconomy, true
	case BudgetTierBalanced:
		return BudgetTierBalanced, true
	case BudgetTierMax:
		return BudgetTierMax, true
	default:
		return "", false
	}
}

func isValidReasoningEffort(v string) bool {
	switch v {
	case "low", "medium", "high", "xhigh":
		return true
	default:
		return false
	}
}

// ShouldProjectAgent reports whether role should be projected under this profile.
func (c RuntimeProfileConfig) ShouldProjectAgent(role string) bool {
	if c.Profile == DelegationProfileLean {
		switch role {
		case "implementer", "reviewer":
			return true
		default:
			return false
		}
	}
	return true
}

// SandboxModeFor returns the Codex sandbox_mode for role.
func (c RuntimeProfileConfig) SandboxModeFor(role string) string {
	switch role {
	case "implementer", "quality-engineer":
		return "workspace-write"
	default:
		return "read-only"
	}
}

// ReasoningEffortFor returns the resolved model_reasoning_effort for role.
func (c RuntimeProfileConfig) ReasoningEffortFor(role string) string {
	if override, ok := c.AgentReasoning[role]; ok && isValidReasoningEffort(override) {
		return override
	}
	budget := c.Budget
	if budget == "" {
		budget = BudgetTierBalanced
	}
	switch budget {
	case BudgetTierEconomy:
		switch role {
		case "implementer", "quality-engineer":
			return "medium"
		default:
			return "low"
		}
	case BudgetTierMax:
		switch role {
		case "reviewer", "implementer", "quality-engineer":
			return "high"
		default:
			return "medium"
		}
	default: // balanced
		switch role {
		case "reviewer", "implementer", "quality-engineer":
			return "medium"
		default:
			return "low"
		}
	}
}

// ModelFor returns the optional model override for role, or empty string if unset.
func (c RuntimeProfileConfig) ModelFor(role string) string {
	if m := strings.TrimSpace(c.AgentModels[role]); m != "" {
		return m
	}
	return strings.TrimSpace(c.DefaultModel)
}
