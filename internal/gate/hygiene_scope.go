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
	for _, pat := range patterns {
		if pat == filePath {
			return true
		}
		if strings.Contains(pat, "**") {
			parts := strings.SplitN(pat, "**", 2)
			prefix := parts[0]
			suffix := strings.TrimPrefix(parts[1], "/")
			if (prefix == "" || strings.HasPrefix(filePath, prefix)) &&
				(suffix == "" || strings.HasSuffix(filePath, strings.TrimPrefix(suffix, "*"))) {
				return true
			}
			continue
		}
		if ok, err := path.Match(pat, filePath); err == nil && ok {
			return true
		}
	}
	return false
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
