package installer

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// CanonicalBinaryPath returns the single canonical installation path for mya (~/.local/bin/mya).
func CanonicalBinaryPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("installer: resolve user home directory: %w", err)
	}
	return filepath.Join(home, ".local", "bin", "mya"), nil
}

// IsEphemeralGoRunBinary reports whether exePath looks like a temporary `go run` build.
func IsEphemeralGoRunBinary(exePath string) bool {
	clean := filepath.ToSlash(filepath.Clean(exePath))
	return strings.Contains(clean, "/go-build")
}

func validateBinary(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("%w: --binary requires an executable path", ErrInvalidInstallOptions)
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("installer: resolve --binary: %w", err)
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return "", fmt.Errorf("installer: --binary %q: %w", absolute, err)
	}
	if !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return "", fmt.Errorf("%w: --binary %q must be an executable regular file", ErrInvalidInstallOptions, absolute)
	}
	return absolute, nil
}

func validateCanonicalDestination(path string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("installer: canonical binary path is required")
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("installer: inspect canonical binary destination %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("installer: unsafe canonical binary destination %q", path)
	}
	return nil
}

// InstallCanonicalBinary copies srcBinary atomically into canonicalPath (mode 0755).
// If srcBinary already resolves to canonicalPath, it is a no-op.
func InstallCanonicalBinary(srcBinary, canonicalPath string, dryRun bool) (bool, error) {
	canonicalPath = strings.TrimSpace(canonicalPath)
	if err := validateCanonicalDestination(canonicalPath); err != nil {
		return false, err
	}
	srcBinary, err := validateBinary(srcBinary)
	if err != nil {
		return false, err
	}
	if IsEphemeralGoRunBinary(srcBinary) {
		return false, nil
	}

	srcInfo, err := os.Stat(srcBinary)
	if err != nil {
		return false, fmt.Errorf("installer: stat source binary %q: %w", srcBinary, err)
	}
	if dstInfo, err := os.Lstat(canonicalPath); err == nil && os.SameFile(srcInfo, dstInfo) {
		return false, nil
	} else if err != nil && !os.IsNotExist(err) {
		return false, fmt.Errorf("installer: stat canonical binary %q: %w", canonicalPath, err)
	}

	if dryRun {
		return true, nil
	}

	if err := os.MkdirAll(filepath.Dir(canonicalPath), 0o755); err != nil {
		return false, fmt.Errorf("installer: create canonical bin dir: %w", err)
	}

	in, err := os.Open(srcBinary)
	if err != nil {
		return false, fmt.Errorf("installer: open source binary %q: %w", srcBinary, err)
	}
	defer in.Close()

	tmpFile, err := os.CreateTemp(filepath.Dir(canonicalPath), ".mya-install-*")
	if err != nil {
		return false, fmt.Errorf("installer: create temp binary: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmpFile, in); err != nil {
		_ = tmpFile.Close()
		return false, fmt.Errorf("installer: copy binary: %w", err)
	}
	if err := tmpFile.Chmod(0o755); err != nil {
		_ = tmpFile.Close()
		return false, fmt.Errorf("installer: chmod binary: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return false, fmt.Errorf("installer: close temp binary: %w", err)
	}
	if err := os.Rename(tmpPath, canonicalPath); err != nil {
		return false, fmt.Errorf("installer: install canonical binary %q: %w", canonicalPath, err)
	}
	cleanup = false
	return true, nil
}

func validateRuntimeBinaryDestination(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("installer: inspect runtime binary destination %q: %w", path, err)
	}
	if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("installer: unsafe runtime binary destination %q", path)
	}
	return nil
}

// EnsureRuntimeBinarySymlink ensures linkPath is a symlink pointing to canonicalPath.
func EnsureRuntimeBinarySymlink(linkPath, canonicalPath string, dryRun bool) (bool, error) {
	if strings.TrimSpace(linkPath) == "" || strings.TrimSpace(canonicalPath) == "" {
		return false, nil
	}
	if err := validateRuntimeBinaryDestination(linkPath); err != nil {
		return false, err
	}
	if target, err := os.Readlink(linkPath); err == nil && filepath.Clean(target) == filepath.Clean(canonicalPath) {
		return false, nil
	}
	if dryRun {
		return true, nil
	}
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		return false, fmt.Errorf("installer: create runtime bin dir: %w", err)
	}
	if err := os.Remove(linkPath); err != nil && !os.IsNotExist(err) {
		return false, fmt.Errorf("installer: remove existing runtime binary %q: %w", linkPath, err)
	}
	if err := os.Symlink(canonicalPath, linkPath); err != nil {
		return false, fmt.Errorf("installer: symlink %q -> %q: %w", linkPath, canonicalPath, err)
	}
	return true, nil
}

// FindDuplicateBinaries scans PATH and extraDirs for any `mya` or legacy `aidd`
// executables that do not resolve to canonicalPath.
func FindDuplicateBinaries(canonicalPath, pathEnv string, extraDirs []string) []string {
	var canonicalInfo os.FileInfo
	if canonicalPath != "" {
		canonicalInfo, _ = os.Stat(canonicalPath)
	}

	dirs := filepath.SplitList(pathEnv)
	dirs = append(dirs, extraDirs...)

	seen := map[string]struct{}{}
	var duplicates []string
	names := []string{"mya", "aidd"}

	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		for _, name := range names {
			candidate := filepath.Join(dir, name)
			absCandidate, err := filepath.Abs(candidate)
			if err != nil {
				absCandidate = filepath.Clean(candidate)
			}
			if _, ok := seen[absCandidate]; ok {
				continue
			}
			seen[absCandidate] = struct{}{}

			info, err := os.Stat(absCandidate)
			if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
				continue
			}
			if canonicalInfo != nil && os.SameFile(canonicalInfo, info) {
				continue
			}
			duplicates = append(duplicates, absCandidate)
		}
	}
	return duplicates
}

// DuplicateRemovalFailure reports a duplicate binary that could not be removed.
type DuplicateRemovalFailure struct {
	Path string `json:"path"`
	Err  string `json:"error"`
}

// CleanDuplicateBinaries removes each duplicate binary path if writable and returns
// the list of removed paths.
func CleanDuplicateBinaries(duplicates []string, dryRun bool) []string {
	removed, _ := CleanDuplicateBinariesWithErrors(duplicates, dryRun)
	return removed
}

// CleanDuplicateBinariesWithErrors removes duplicate binary paths and reports
// any paths that could not be removed.
func CleanDuplicateBinariesWithErrors(duplicates []string, dryRun bool) ([]string, []DuplicateRemovalFailure) {
	var removed []string
	var failures []DuplicateRemovalFailure
	for _, dup := range duplicates {
		if dryRun {
			removed = append(removed, dup)
			continue
		}
		if err := os.Remove(dup); err == nil {
			removed = append(removed, dup)
		} else {
			failures = append(failures, DuplicateRemovalFailure{Path: dup, Err: err.Error()})
		}
	}
	return removed, failures
}
