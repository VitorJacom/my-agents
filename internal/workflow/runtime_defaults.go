package workflow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// RuntimeDefaults stores per-runtime workflow defaults from global config.json.
type RuntimeDefaults struct {
	TwoDecisions      bool   `json:"two_decisions"`
	DelegationProfile string `json:"delegation_profile,omitempty"`
}

type globalConfig struct {
	RuntimeDefaults map[string]RuntimeDefaults `json:"runtime_defaults"`
}

// resolveGlobalConfigPath returns $XDG_CONFIG_HOME/mya/config.json when set,
// otherwise ~/.config/mya/config.json.
func resolveGlobalConfigPath() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "mya", "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "mya", "config.json"), nil
}

// detectRuntime resolves the active runtime name for global defaults lookup.
// Precedence: explicit flag > MYA_RUNTIME > Codex env heuristic > "".
func detectRuntime(explicit string) string {
	if rt := strings.ToLower(strings.TrimSpace(explicit)); rt != "" {
		return rt
	}
	if rt := strings.ToLower(strings.TrimSpace(os.Getenv("MYA_RUNTIME"))); rt != "" {
		return rt
	}
	for _, key := range []string{"CODEX_THREAD_ID", "CODEX_CI", "CODEX_SANDBOX"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return "codex"
		}
	}
	return ""
}

// loadRuntimeTwoDecisionsDefault reads runtime_defaults.<runtime>.two_decisions
// from the global config.json. Missing, empty, or corrupt config fails safe to false.
func loadRuntimeTwoDecisionsDefault(runtime string) bool {
	rt := strings.ToLower(strings.TrimSpace(runtime))
	if rt == "" {
		return false
	}
	path, err := resolveGlobalConfigPath()
	if err != nil {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var cfg globalConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return false
	}
	if cfg.RuntimeDefaults == nil {
		return false
	}
	return cfg.RuntimeDefaults[rt].TwoDecisions
}

// loadRuntimeDelegationDefault reads runtime_defaults.<runtime>.delegation_profile
// from the global config.json. Missing, empty, malformed, or unknown values fail
// safe to DelegationStandard.
func loadRuntimeDelegationDefault(runtime string) DelegationProfile {
	rt := strings.ToLower(strings.TrimSpace(runtime))
	if rt == "" {
		return DelegationStandard
	}
	path, err := resolveGlobalConfigPath()
	if err != nil {
		return DelegationStandard
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return DelegationStandard
	}
	var cfg globalConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return DelegationStandard
	}
	if cfg.RuntimeDefaults == nil {
		return DelegationStandard
	}
	profile := DelegationProfile(strings.ToLower(strings.TrimSpace(cfg.RuntimeDefaults[rt].DelegationProfile)))
	if validDelegationProfile(profile) {
		return profile
	}
	return DelegationStandard
}
