package installer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/VitorJacom/my-agents/internal/adapter"
)

// InstallConfig persists the set of globally configured runtimes for runtime-less `mya install`.
type InstallConfig struct {
	Runtimes []string `json:"runtimes"`
}

// InstallConfigPath returns the path to the global install configuration file (<configDir>/install.json).
func InstallConfigPath() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "mya", "install.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("installer: resolve user home directory: %w", err)
	}
	return filepath.Join(home, ".config", "mya", "install.json"), nil
}

// LoadInstallConfig reads and normalizes an InstallConfig from path.
// It returns (InstallConfig{}, false) if the file is missing, corrupt, or has no supported runtimes.
func LoadInstallConfig(path string) (InstallConfig, bool) {
	if strings.TrimSpace(path) == "" {
		return InstallConfig{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return InstallConfig{}, false
	}
	var raw InstallConfig
	if err := json.Unmarshal(data, &raw); err != nil {
		return InstallConfig{}, false
	}
	normalized := normalizeSupportedRuntimes(raw.Runtimes)
	if len(normalized) == 0 {
		return InstallConfig{}, false
	}
	return InstallConfig{Runtimes: normalized}, true
}

// SaveInstallConfig merges runtimes with any existing valid config at path and writes it atomically.
func SaveInstallConfig(path string, runtimes []string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("installer: install config path is required")
	}

	var combined []string
	if existing, ok := LoadInstallConfig(path); ok {
		combined = append(combined, existing.Runtimes...)
	}
	combined = append(combined, runtimes...)
	normalized := normalizeSupportedRuntimes(combined)

	encoded, err := marshalPrettyJSON(InstallConfig{Runtimes: normalized})
	if err != nil {
		return fmt.Errorf("installer: encode install config: %w", err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("installer: create install config directory %q: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".install.json.tmp-*")
	if err != nil {
		return fmt.Errorf("installer: create temp install config: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("installer: chmod temp install config: %w", err)
	}
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("installer: write temp install config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("installer: close temp install config: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("installer: rename temp install config: %w", err)
	}
	cleanup = false
	return nil
}

// DetectInstalledRuntimes inspects homeDir for known runtime directories and returns a sorted slice.
func DetectInstalledRuntimes(homeDir string) []string {
	if strings.TrimSpace(homeDir) == "" {
		return nil
	}
	var detected []string
	if info, err := os.Stat(filepath.Join(homeDir, ".gemini")); err == nil && info.IsDir() {
		detected = append(detected, "agy")
	}
	if info, err := os.Stat(codexHome(homeDir)); err == nil && info.IsDir() {
		detected = append(detected, "codex")
	}
	sort.Strings(detected)
	return detected
}

func codexHome(home string) string {
	if dir := strings.TrimSpace(os.Getenv("CODEX_HOME")); dir != "" {
		return filepath.Clean(dir)
	}
	return filepath.Join(home, ".codex")
}

func normalizeSupportedRuntimes(runtimes []string) []string {
	supported := make(map[string]struct{})
	for _, r := range adapter.SupportedRuntimes() {
		supported[strings.ToLower(strings.TrimSpace(r))] = struct{}{}
	}
	seen := make(map[string]struct{})
	var out []string
	for _, r := range runtimes {
		norm := strings.ToLower(strings.TrimSpace(r))
		if _, ok := supported[norm]; !ok {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	sort.Strings(out)
	return out
}
