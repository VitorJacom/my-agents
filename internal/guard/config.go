package guard

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// ProjectConfigFilename is the optional per-repository configuration file for guard policies.
const ProjectConfigFilename = ".mya.json"

// ProjectConfig defines repository-level overrides for guard enforcement.
type ProjectConfig struct {
	ProtectedTests    []string `json:"protected_tests,omitempty"`
	DisableGoldenRule bool     `json:"disable_golden_rule,omitempty"`
	// ApprovalMode controls whether human workflow approvals must come from an
	// external terminal ("terminal", default) or may be recorded by the agent
	// after explicit user confirmation in chat ("chat").
	ApprovalMode string `json:"approval_mode,omitempty"`
	// AllowedCommands lists project-specific executables permitted in an active
	// Bolt sandbox during Construction/Verification, by base name (for example,
	// "pytest", "npm", or "cargo").
	AllowedCommands []string `json:"allowed_commands,omitempty"`
	// AutoDetectCommands controls whether root manifest files at the repo
	// root automatically add their ecosystem toolchain binaries to the sandbox
	// allowlist. Defaults to true when omitted.
	AutoDetectCommands *bool `json:"auto_detect_commands,omitempty"`
	// AuditLog optionally overrides global audit logging for this repository.
	AuditLog *bool `json:"audit_log,omitempty"`
}

// LoadProjectConfig reads and parses .mya.json from repoDir if present.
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

// IsGoldenRuleBypassed reports whether MYA_ALLOW_TEST_EDIT enables an explicit
// Golden Rule bypass ("1" or "true", case-insensitive).
func IsGoldenRuleBypassed(envLookup func(string) string) bool {
	if envLookup == nil {
		envLookup = os.Getenv
	}
	val := strings.ToLower(strings.TrimSpace(envLookup("MYA_ALLOW_TEST_EDIT")))
	return val == "1" || val == "true"
}

func resolveGoldenRulePolicy(repoDir string, explicitPrefixes []string) (prefixes []string, bypassReason string, err error) {
	if IsGoldenRuleBypassed(os.Getenv) {
		return nil, "golden-rule bypassed via MYA_ALLOW_TEST_EDIT", nil
	}

	cfg, found, err := LoadProjectConfig(repoDir)
	if err != nil {
		return nil, "", err
	}
	if found && cfg.DisableGoldenRule {
		return nil, "golden-rule disabled by .mya.json", nil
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

// InitOptions controls how InitProjectConfig initializes a consumer repository.
type InitOptions struct {
	RepoDir       string
	ChatApproval  bool
	Force         bool
	SkipGitignore bool
}

// InitResult reports what InitProjectConfig created or updated.
type InitResult struct {
	ConfigPath       string
	ApprovalMode     string
	GitignoreUpdated bool
	LegacyWarnings   []string
}

// InitProjectConfig creates .mya.json in opts.RepoDir (defaulting to
// approval_mode "terminal", or "chat" when opts.ChatApproval is true) and
// ensures .mya/ is listed in .gitignore unless opts.SkipGitignore is set.
func InitProjectConfig(opts InitOptions) (InitResult, error) {
	repoDir := strings.TrimSpace(opts.RepoDir)
	if repoDir == "" {
		repoDir = "."
	}

	cfgPath := filepath.Join(repoDir, ProjectConfigFilename)
	if !opts.Force {
		if _, err := os.Stat(cfgPath); err == nil {
			return InitResult{}, fmt.Errorf("guard: %s already exists (use --force to overwrite)", ProjectConfigFilename)
		} else if !errors.Is(err, os.ErrNotExist) {
			return InitResult{}, fmt.Errorf("guard: failed checking %s: %w", ProjectConfigFilename, err)
		}
	}

	mode := "terminal"
	if opts.ChatApproval {
		mode = "chat"
	}

	cfg := ProjectConfig{
		ApprovalMode: mode,
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return InitResult{}, fmt.Errorf("guard: failed encoding %s: %w", ProjectConfigFilename, err)
	}
	raw = append(raw, '\n')

	if err := os.WriteFile(cfgPath, raw, 0o644); err != nil {
		return InitResult{}, fmt.Errorf("guard: failed writing %s: %w", ProjectConfigFilename, err)
	}

	res := InitResult{
		ConfigPath:   cfgPath,
		ApprovalMode: mode,
	}

	if !opts.SkipGitignore {
		updated, err := ensureGitignoreEntry(filepath.Join(repoDir, ".gitignore"), ".mya/")
		if err != nil {
			return res, err
		}
		res.GitignoreUpdated = updated
	}
	for _, name := range []string{".aidd", ".aidd.json"} {
		if _, err := os.Stat(filepath.Join(repoDir, name)); err == nil {
			res.LegacyWarnings = append(res.LegacyWarnings, fmt.Sprintf("legacy %s files are no longer used by mya and can be safely removed", name))
		}
	}

	return res, nil
}

func ensureGitignoreEntry(gitignorePath, entry string) (bool, error) {
	raw, err := os.ReadFile(gitignorePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("guard: failed reading .gitignore: %w", err)
	}

	content := string(raw)
	trimmedEntry := strings.TrimSuffix(entry, "/")
	for _, line := range strings.Split(content, "\n") {
		clean := strings.TrimSpace(line)
		if clean == entry || clean == trimmedEntry {
			return false, nil
		}
	}

	var b strings.Builder
	b.WriteString(content)
	if len(content) > 0 && !strings.HasSuffix(content, "\n") {
		b.WriteByte('\n')
	}
	b.WriteString(entry)
	b.WriteByte('\n')

	if err := os.WriteFile(gitignorePath, []byte(b.String()), 0o644); err != nil {
		return false, fmt.Errorf("guard: failed updating .gitignore: %w", err)
	}
	return true, nil
}

// detectManifestCommands inspects root manifest files at repoRoot via os.Stat
// and returns a sorted, deduplicated slice of ecosystem toolchain binary names.
func detectManifestCommands(repoRoot string) []string {
	root := strings.TrimSpace(repoRoot)
	if root == "" {
		return nil
	}
	seen := make(map[string]struct{})
	add := func(cmds ...string) {
		for _, c := range cmds {
			seen[c] = struct{}{}
		}
	}
	fileExists := func(name string) bool {
		info, err := os.Stat(filepath.Join(root, name))
		return err == nil && !info.IsDir()
	}

	if fileExists("project.godot") {
		add("godot", "godot4", "gdformat", "gdlint")
	}
	if fileExists("package.json") {
		add("node", "npm", "npx", "pnpm", "yarn", "bun", "tsc", "vite", "vitest", "jest", "eslint", "prettier", "playwright")
	}
	if fileExists("pom.xml") || fileExists("build.gradle") || fileExists("build.gradle.kts") {
		add("mvn", "mvnw", "gradle", "gradlew", "java", "javac")
	}
	if fileExists("pyproject.toml") || fileExists("requirements.txt") || fileExists("setup.py") {
		add("python", "python3", "pytest", "uv", "poetry", "ruff", "mypy")
	}
	if fileExists("Cargo.toml") {
		add("cargo", "rustc", "rustfmt")
	}
	if matches, err := filepath.Glob(filepath.Join(root, "*.csproj")); err == nil && len(matches) > 0 {
		add("dotnet")
	} else if matches, err := filepath.Glob(filepath.Join(root, "*.sln")); err == nil && len(matches) > 0 {
		add("dotnet")
	}
	if fileExists("go.mod") {
		add("go", "gofmt")
	}
	if fileExists("Makefile") || fileExists("GNUmakefile") {
		add("make")
	}

	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for cmd := range seen {
		out = append(out, cmd)
	}
	sort.Strings(out)
	return out
}

// effectiveAllowedCommands returns the combined, deduplicated, sorted allowlist
// of project commands from .mya.json allowed_commands and manifest auto-detection
// (unless auto_detect_commands is explicitly false), strictly excluding
// forbidden binaries and names containing path separators.
func effectiveAllowedCommands(repoRoot string) []string {
	cfg, found, err := LoadProjectConfig(repoRoot)
	if err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	add := func(cmds []string) {
		for _, raw := range cmds {
			name := strings.TrimSpace(raw)
			if name == "" || strings.ContainsAny(name, `/\`) {
				continue
			}
			if _, forbidden := forbiddenAllowedCommands[strings.ToLower(name)]; forbidden {
				continue
			}
			seen[name] = struct{}{}
		}
	}
	if found {
		add(cfg.AllowedCommands)
	}
	autoDetect := true
	if found && cfg.AutoDetectCommands != nil {
		autoDetect = *cfg.AutoDetectCommands
	}
	if autoDetect {
		add(detectManifestCommands(repoRoot))
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for cmd := range seen {
		out = append(out, cmd)
	}
	sort.Strings(out)
	return out
}
