package gate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/VitorJacom/my-agents/internal/contract"
)

var (
	defaultTrackedDocs = []string{"PROJECT_CONTEXT.md", "README.md"}

	structuralPrefixes = []string{
		"cmd/",
		"internal/",
		"pkg/",
		"src/",
		"agents/",
		"skills/",
		"rules/",
	}

	cliSurfaceRe = regexp.MustCompile(`\b(?:MustRegister|cli\.Register|(?:fs|flag)\.(?:String|Bool|Int|Int64|Uint|Uint64|Float64|Duration|Var|Func)(?:Var)?)\s*\(`)
	envSurfaceRe = regexp.MustCompile(`\bAIDD_[A-Z0-9_]+\b|\bos\.(?:Getenv|LookupEnv)\s*\(`)
)

// detectStructuralSurfaceChanges returns sorted unique paths of added or deleted non-test files
// located under top-level structural directories.
func detectStructuralSurfaceChanges(entries []diffEntry) []string {
	seen := make(map[string]bool)
	var out []string
	for _, e := range entries {
		if e.Status != "A" && e.Status != "D" {
			continue
		}
		if isTestFile(e.Path) || !hasStructuralPrefix(e.Path) {
			continue
		}
		if !seen[e.Path] {
			seen[e.Path] = true
			out = append(out, e.Path)
		}
	}
	sort.Strings(out)
	return out
}

// checkDocDrift enforces Stage 5:
// Structural, CLI, or environment variable surface changes must be accompanied by an update
// to at least one tracked documentation file (unless doc_exempt is true or no tracked docs exist).
func checkDocDrift(
	ctx context.Context,
	repoDir, baseRef string,
	timeout time.Duration,
	entries []diffEntry,
	tc *contract.TaskContract,
) ([]HygieneViolation, error) {
	if tc != nil && tc.DocExempt {
		return nil, nil
	}

	candidates := defaultTrackedDocs
	if tc != nil && len(tc.TrackedDocs) > 0 {
		candidates = tc.TrackedDocs
	}

	entryStatus := make(map[string]string, len(entries))
	for _, e := range entries {
		entryStatus[e.Path] = e.Status
	}

	var activeDocs []string
	for _, doc := range candidates {
		full := filepath.Join(repoDir, filepath.FromSlash(doc))
		if _, err := os.Stat(full); err == nil || entryStatus[doc] == "A" {
			activeDocs = append(activeDocs, doc)
		}
	}
	if len(activeDocs) == 0 {
		return nil, nil
	}

	// If any tracked doc was modified or added in the diff, Stage 5 passes immediately.
	for _, doc := range activeDocs {
		st := entryStatus[doc]
		if st == "M" || st == "A" {
			return nil, nil
		}
	}

	triggerSet := make(map[string]bool)
	for _, p := range detectStructuralSurfaceChanges(entries) {
		triggerSet[p] = true
	}

	// Inspect added (+) lines of modified/added non-test, non-doc files for CLI and env surface changes.
	for _, e := range entries {
		if e.Status != "M" && e.Status != "A" {
			continue
		}
		if isTestFile(e.Path) || isDocOrConfigFile(e.Path) {
			continue
		}
		if triggerSet[e.Path] {
			continue
		}

		addedLines, err := collectAddedLinesForDocDrift(ctx, repoDir, baseRef, timeout, e)
		if err != nil {
			return nil, err
		}

		isCmdFile := strings.HasPrefix(e.Path, "cmd/")
		for _, line := range addedLines {
			if (isCmdFile && cliSurfaceRe.MatchString(line)) || envSurfaceRe.MatchString(line) {
				triggerSet[e.Path] = true
				break
			}
		}
	}

	if len(triggerSet) == 0 {
		return nil, nil
	}

	triggers := make([]string, 0, len(triggerSet))
	for t := range triggerSet {
		triggers = append(triggers, t)
	}
	sort.Strings(triggers)

	return []HygieneViolation{
		{
			Code:   ViolationDocDrift,
			Target: strings.Join(triggers, ", "),
			Action: "Atualize PROJECT_CONTEXT.md ou README.md refletindo as mudanças estruturais/CLI (ou defina doc_exempt: true no contrato).",
		},
	}, nil
}

func collectAddedLinesForDocDrift(
	ctx context.Context,
	repoDir, baseRef string,
	timeout time.Duration,
	e diffEntry,
) ([]string, error) {
	if e.Status == "A" {
		raw, err := os.ReadFile(filepath.Join(repoDir, filepath.FromSlash(e.Path)))
		if err != nil {
			return nil, fmt.Errorf("hygiene: failed inspecting added file for doc drift (%s): %w", e.Path, err)
		}
		return strings.Split(string(raw), "\n"), nil
	}

	args := []string{"diff", "-U0"}
	if strings.TrimSpace(baseRef) != "" {
		args = append(args, baseRef)
	} else {
		args = append(args, "HEAD")
	}
	args = append(args, "--", e.Path)

	out, err := runHygieneGit(ctx, repoDir, timeout, args...)
	if err != nil {
		return nil, fmt.Errorf("hygiene: failed inspecting diff for doc drift (%s): %w", e.Path, err)
	}

	var added []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			added = append(added, line[1:])
		}
	}
	return added, nil
}

func hasStructuralPrefix(p string) bool {
	for _, prefix := range structuralPrefixes {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}
