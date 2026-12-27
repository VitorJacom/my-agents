package workflow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// RuntimeDefaults stores per-runtime workflow defaults from global config.json.
type RuntimeDefaults struct {
	TwoDecisions      *bool  `json:"two_decisions,omitempty"`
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

// validRuntime reports whether runtime is a supported runtime identifier.
func validRuntime(runtime string) bool {
	switch strings.ToLower(strings.TrimSpace(runtime)) {
	case "agy", "codex":
		return true
	default:
		return false
	}
}

// detectSessionID resolves the active session identifier from environment variables.
// Precedence: MYA_SESSION_ID > CODEX_THREAD_ID > ANTIGRAVITY_SESSION_ID > AGY_SESSION_ID > "".
func detectSessionID() string {
	for _, key := range []string{
		"MYA_SESSION_ID",
		"CODEX_THREAD_ID",
		"ANTIGRAVITY_SESSION_ID",
		"AGY_SESSION_ID",
	} {
		if id := strings.TrimSpace(os.Getenv(key)); id != "" {
			return id
		}
	}
	return ""
}

// detectRuntime resolves the active runtime name for global defaults lookup.
// Precedence: explicit flag > MYA_RUNTIME > Codex env heuristic > AGY env heuristic > "".
func detectRuntime(explicit string) string {
	if rt := strings.ToLower(strings.TrimSpace(explicit)); rt != "" {
		return rt
	}
	if rt := strings.ToLower(strings.TrimSpace(os.Getenv("MYA_RUNTIME"))); rt != "" {
		return rt
	}
	for _, key := range []string{
		"CODEX_THREAD_ID", "CODEX_CI", "CODEX_SANDBOX",
		"ANTIGRAVITY_AGENT", "ANTIGRAVITY_CLI_ALIAS", "ANTIGRAVITY_SESSION_ID", "AGY_SESSION_ID", "AGY_RUNTIME",
	} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			if strings.HasPrefix(key, "CODEX_") {
				return "codex"
			}
			return "agy"
		}
	}
	return ""
}

// loadRuntimeTwoDecisionsDefault reads runtime_defaults.<runtime>.two_decisions
// from the global config.json. Missing, unreadable, corrupt, or unspecified
// entries default to true; an explicit false in config opts out.
func loadRuntimeTwoDecisionsDefault(runtime string) bool {
	rt := strings.ToLower(strings.TrimSpace(runtime))
	if rt == "" {
		return true
	}
	path, err := resolveGlobalConfigPath()
	if err != nil {
		return true
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return true
	}
	var cfg globalConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return true
	}
	if cfg.RuntimeDefaults == nil {
		return true
	}
	entry, ok := cfg.RuntimeDefaults[rt]
	if !ok || entry.TwoDecisions == nil {
		return true
	}
	return *entry.TwoDecisions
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
