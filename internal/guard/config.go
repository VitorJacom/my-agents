package guard

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ProjectConfigFilename is the optional per-repository configuration file for guard policies.
const ProjectConfigFilename = ".aidd.json"

// ProjectConfig defines repository-level overrides for guard enforcement.
type ProjectConfig struct {
	ProtectedTests    []string `json:"protected_tests,omitempty"`
	DisableGoldenRule bool     `json:"disable_golden_rule,omitempty"`
	// ApprovalMode controls whether human workflow approvals must come from an
	// external terminal ("terminal", default) or may be recorded by the agent
	// after explicit user confirmation in chat ("chat").
	ApprovalMode string `json:"approval_mode,omitempty"`
}

// LoadProjectConfig reads and parses .aidd.json from repoDir if present.
// When the file does not exist, it returns (ProjectConfig{}, false, nil).
func LoadProjectConfig(repoDir string) (ProjectConfig, bool, error) {
	cfgPath := filepath.Join(repoDir, ProjectConfigFilename)
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ProjectConfig{}, false, nil
		}
		return ProjectConfig{}, false, fmt.Errorf("guard: failed reading %s: %w", ProjectConfigFilename, err)
	}

	var cfg ProjectConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return ProjectConfig{}, true, fmt.Errorf("guard: invalid %s: %w", ProjectConfigFilename, err)
	}

	cfg.ProtectedTests = parseProtectedPatterns(cfg.ProtectedTests)
	return cfg, true, nil
}

// IsGoldenRuleBypassed reports whether AIDD_ALLOW_TEST_EDIT enables an explicit
// Golden Rule bypass ("1" or "true", case-insensitive).
func IsGoldenRuleBypassed(envLookup func(string) string) bool {
	if envLookup == nil {
		envLookup = os.Getenv
	}
	val := strings.ToLower(strings.TrimSpace(envLookup("AIDD_ALLOW_TEST_EDIT")))
	return val == "1" || val == "true"
}

func resolveGoldenRulePolicy(repoDir string, explicitPrefixes []string) (prefixes []string, bypassReason string, err error) {
	if IsGoldenRuleBypassed(os.Getenv) {
		return nil, "golden-rule bypassed via AIDD_ALLOW_TEST_EDIT", nil
	}

	cfg, found, err := LoadProjectConfig(repoDir)
	if err != nil {
		return nil, "", err
	}
	if found && cfg.DisableGoldenRule {
		return nil, "golden-rule disabled by .aidd.json", nil
	}

	prefixes = parseProtectedPatterns(explicitPrefixes)
	defaultPatterns := parseProtectedPatterns([]string{DefaultProtectedPrefix})
	isDefaultOrEmpty := len(prefixes) == 0 || slices.Equal(prefixes, defaultPatterns)

	if found && len(cfg.ProtectedTests) > 0 && isDefaultOrEmpty {
		return cfg.ProtectedTests, "", nil
	}
	if len(prefixes) == 0 {
		return defaultPatterns, "", nil
	}
	return prefixes, "", nil
}
