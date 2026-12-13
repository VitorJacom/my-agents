package gate

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

var forbiddenSuffixRe = regexp.MustCompile(`(?i)_(?:v[2-9]\d*|new|old|legacy|backup|copy|tmp)$`)

// checkForbiddenNaming enforces Stage 2:
// Rejects added (A) or renamed (R) files whose stem ends with a lazy-duplication suffix
// unless the exact relative path is whitelisted in allowed_naming_exceptions.
func checkForbiddenNaming(entries []diffEntry, allowedExceptions []string) []HygieneViolation {
	allowed := make(map[string]bool, len(allowedExceptions))
	for _, p := range allowedExceptions {
		allowed[normalizeSlashPath(p)] = true
	}

	var violations []HygieneViolation
	for _, e := range entries {
		if e.Status != "A" && e.Status != "R" {
			continue
		}
		if allowed[e.Path] {
			continue
		}
		if hasForbiddenSuffix(e.Path) {
			violations = append(violations, HygieneViolation{
				Code:   ViolationForbiddenSuffix,
				Target: e.Path,
				Action: fmt.Sprintf("Rename %q to replace the original module cleanly, or whitelist its exact path in contract.allowed_naming_exceptions.", e.Path),
			})
		}
	}
	return violations
}

func hasForbiddenSuffix(relPath string) bool {
	base := path.Base(relPath)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	// Handle compound test suffixes like handler_v2_test.go
	stemNoTest := strings.TrimSuffix(stem, "_test")
	return forbiddenSuffixRe.MatchString(stem) || forbiddenSuffixRe.MatchString(stemNoTest)
}
