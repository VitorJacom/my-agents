package gate

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/VitorJacom/my-agents/internal/contract"
)

// checkReplacements enforces Stage 1:
// - Every file path in `replaces` must appear as deleted ("D") in the diff and must not exist on disk.
// - No active non-doc file in the repository may still reference any replaced file or symbol.
func checkReplacements(repoDir string, entries []diffEntry, activeFiles []string, replaces []string) []HygieneViolation {
	if len(replaces) == 0 {
		return nil
	}

	deleted := make(map[string]bool)
	for _, e := range entries {
		if e.Status == "D" {
			deleted[e.Path] = true
		}
	}

	var violations []HygieneViolation
	for _, item := range replaces {
		isFile := contract.IsFileReference(item)
		if isFile {
			fullPath := filepath.Join(repoDir, filepath.FromSlash(item))
			_, statErr := os.Stat(fullPath)
			stillExists := statErr == nil
			if !deleted[item] || stillExists {
				violations = append(violations, HygieneViolation{
					Code:   ViolationUnremovedReplace,
					Target: item,
					Action: fmt.Sprintf("Delete deprecated file %q listed in contract.replaces before running the gate again.", item),
				})
			}
		}

		// Scan active source files for dangling references to the replaced file or symbol.
		pattern := buildReferenceRegex(item, isFile)
		if pattern == nil {
			continue
		}

		for _, rel := range activeFiles {
			if rel == item || isDocOrConfigFile(rel) {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(repoDir, filepath.FromSlash(rel)))
			if err != nil {
				continue
			}
			lines := strings.Split(string(raw), "\n")
			for idx, line := range lines {
				if pattern.MatchString(line) {
					violations = append(violations, HygieneViolation{
						Code:   ViolationDanglingReference,
						Target: fmt.Sprintf("%s:%d (%s)", rel, idx+1, item),
						Action: fmt.Sprintf("Migrate or remove the remaining reference to %q; it is deprecated in contract.replaces.", item),
					})
					break // Report once per file to keep diagnostics concise.
				}
			}
		}
	}

	return violations
}

// checkScopeBoundaries enforces Stage 4:
// If target_files is non-empty, every file touched in the diff must match at least one declared path or glob.
func checkScopeBoundaries(entries []diffEntry, targetFiles []string) []HygieneViolation {
	if len(targetFiles) == 0 {
		return nil
	}

	var violations []HygieneViolation
	for _, e := range entries {
		if matchesAnyTarget(e.Path, targetFiles) {
			continue
		}
		violations = append(violations, HygieneViolation{
			Code:   ViolationOutOfScopeFile,
			Target: e.Path,
			Action: fmt.Sprintf("Revert changes to %q or add it explicitly to contract.target_files.", e.Path),
		})
	}
	return violations
}

func matchesAnyTarget(filePath string, patterns []string) bool {
	cleanFile, ok := normalizeSafeTargetPath(filePath)
	if !ok {
		return false
	}
	for _, pat := range patterns {
		rawPat := strings.ReplaceAll(strings.TrimSpace(pat), "\\", "/")
		if rawPat == "" {
			continue
		}
		if base, isDirPrefix := stripDirPrefixPattern(rawPat); isDirPrefix {
			dir, valid := normalizeSafeTargetPath(base)
			if !valid {
				continue
			}
			if strings.HasPrefix(cleanFile, dir+"/") {
				return true
			}
			continue
		}
		cleanPat, valid := normalizeSafeTargetPath(rawPat)
		if !valid {
			continue
		}
		if cleanPat == cleanFile {
			return true
		}
		if strings.Contains(cleanPat, "**") {
			parts := strings.SplitN(cleanPat, "**", 2)
			prefix := parts[0]
			suffix := strings.TrimPrefix(parts[1], "/")
			if (prefix == "" || strings.HasPrefix(cleanFile, prefix)) &&
				(suffix == "" || strings.HasSuffix(cleanFile, strings.TrimPrefix(suffix, "*"))) {
				return true
			}
			continue
		}
		if ok, err := path.Match(cleanPat, cleanFile); err == nil && ok {
			return true
		}
	}
	return false
}

func stripDirPrefixPattern(rawPat string) (string, bool) {
	switch {
	case strings.HasSuffix(rawPat, "/**/*"):
		return strings.TrimSuffix(rawPat, "/**/*"), true
	case strings.HasSuffix(rawPat, "/**"):
		return strings.TrimSuffix(rawPat, "/**"), true
	case strings.HasSuffix(rawPat, "/"):
		return strings.TrimSuffix(rawPat, "/"), true
	default:
		return "", false
	}
}

func normalizeSafeTargetPath(raw string) (string, bool) {
	p := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if p == "" {
		return "", false
	}
	if strings.HasPrefix(p, "/") || hasWindowsDrivePrefix(p) {
		return "", false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", false
		}
	}
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	cleaned := path.Clean(p)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "../") || hasWindowsDrivePrefix(cleaned) {
		return "", false
	}
	if isReservedTargetPath(cleaned) {
		return "", false
	}
	return cleaned, true
}

func hasWindowsDrivePrefix(p string) bool {
	return len(p) >= 2 && p[1] == ':' && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z'))
}

func isReservedTargetPath(cleanPath string) bool {
	first := cleanPath
	if idx := strings.IndexByte(cleanPath, '/'); idx >= 0 {
		first = cleanPath[:idx]
	}
	switch first {
	case ".git", ".mya", ".worktrees", ".mya.json":
		return true
	default:
		return false
	}
}

func buildReferenceRegex(item string, isFile bool) *regexp.Regexp {
	if !isFile {
		return regexp.MustCompile(`\b` + regexp.QuoteMeta(item) + `\b`)
	}
	noExt := strings.TrimSuffix(item, path.Ext(item))
	baseNoExt := path.Base(noExt)
	candidates := []string{regexp.QuoteMeta(item)}
	if noExt != "" && noExt != item {
		candidates = append(candidates, regexp.QuoteMeta(noExt))
	}
	if baseNoExt != "" && len(baseNoExt) >= 4 {
		candidates = append(candidates, `["'/]`+regexp.QuoteMeta(baseNoExt)+`["'/]`)
	}
	return regexp.MustCompile(strings.Join(candidates, "|"))
}

func isDocOrConfigFile(rel string) bool {
	ext := strings.ToLower(path.Ext(rel))
	switch ext {
	case ".md", ".txt", ".json", ".yaml", ".yml", ".toml", ".lock", ".sum", ".mod":
		return true
	}
	base := path.Base(rel)
	return base == "Makefile" || base == "Dockerfile" || base == "LICENSE" || base == "NOTICE" || base == "COPYING" || base == "CODEOWNERS" || strings.HasPrefix(base, ".")
}
