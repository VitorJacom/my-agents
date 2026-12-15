package gate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/VitorJacom/my-agents/internal/contract"
)

// ViolationCode identifies a deterministic hygiene rule violation.
type ViolationCode string

const (
	ViolationOutOfScopeFile    ViolationCode = "OUT_OF_SCOPE_FILE"
	ViolationUnremovedReplace  ViolationCode = "UNREMOVED_REPLACEMENT"
	ViolationDanglingReference ViolationCode = "DANGLING_REFERENCE"
	ViolationForbiddenSuffix   ViolationCode = "FORBIDDEN_SUFFIX"
	ViolationOrphanFile        ViolationCode = "ORPHAN_FILE"
	ViolationOrphanSymbol      ViolationCode = "ORPHAN_SYMBOL"
	ViolationDocDrift          ViolationCode = "DOC_DRIFT"
	defaultHygieneGitTimeout                 = 30 * time.Second
)

// HygieneViolation describes a single actionable hygiene failure for agent self-correction.
type HygieneViolation struct {
	Code   ViolationCode `json:"code"`
	Target string        `json:"target"`
	Action string        `json:"action"`
}

// HygieneReport aggregates the deterministic outcome of all 5 hygiene stages.
type HygieneReport struct {
	Passed      bool               `json:"passed"`
	Violations  []HygieneViolation `json:"violations"`
	WorkflowID  string             `json:"workflow_id,omitempty"`
	BoltID      string             `json:"bolt_id,omitempty"`
	Commit      string             `json:"commit,omitempty"`
	Fingerprint string             `json:"implementation_fingerprint,omitempty"`
}

// HygieneRequest configures a hygiene audit over a git repository/worktree.
type HygieneRequest struct {
	RepoDir       string
	BaseRef       string
	Contract      contract.TaskContract
	StrictOrphans bool
	Timeout       time.Duration
}

type diffEntry struct {
	Status  string // "A", "M", "D", "R"
	Path    string
	OldPath string // populated for renames
}

// CheckHygiene executes all 5 sequential hygiene checks over the repository diff:
// 1. Contract replacements & dangling references
// 2. Forbidden lazy-duplication naming suffixes
// 3. Orphan files & orphan public symbols (when StrictOrphans is true)
// 4. Diff scope boundaries against target_files
// 5. Doc drift guard against tracked documentation files
func CheckHygiene(ctx context.Context, req HygieneRequest) (HygieneReport, error) {
	if strings.TrimSpace(req.RepoDir) == "" {
		return HygieneReport{}, errors.New("hygiene: repo directory cannot be empty")
	}
	if req.Timeout <= 0 {
		req.Timeout = defaultHygieneGitTimeout
	}

	entries, err := collectDiffEntries(ctx, req.RepoDir, req.BaseRef, req.Timeout)
	if err != nil {
		return HygieneReport{}, err
	}

	activeFiles, err := listActiveRepoFiles(req.RepoDir)
	if err != nil {
		return HygieneReport{}, err
	}

	var violations []HygieneViolation

	// Stage 1: Explicit replacement deletion + dangling reference check
	violations = append(violations, checkReplacements(req.RepoDir, entries, activeFiles, req.Contract.Replaces)...)

	// Stage 2: Forbidden naming suffixes on added/renamed files
	violations = append(violations, checkForbiddenNaming(entries, req.Contract.AllowedNamingExceptions)...)

	// Stage 3: Orphan files & diff-scoped orphan public symbols
	if req.StrictOrphans {
		violations = append(violations, checkOrphans(ctx, req.RepoDir, req.BaseRef, req.Timeout, entries, activeFiles, req.Contract)...)
	}

	// Stage 4: Scope hygiene against declared target_files
	violations = append(violations, checkScopeBoundaries(entries, req.Contract.TargetFiles)...)

	// Stage 5: Doc drift guard
	docViolations, err := checkDocDrift(ctx, req.RepoDir, req.BaseRef, req.Timeout, entries, &req.Contract)
	if err != nil {
		return HygieneReport{}, err
	}
	violations = append(violations, docViolations...)

	if violations == nil {
		violations = []HygieneViolation{}
	}

	return HygieneReport{
		Passed:     len(violations) == 0,
		Violations: violations,
	}, nil
}

// FormatHygieneReport renders a concise human- and LLM-readable diagnostic summary.
func FormatHygieneReport(report HygieneReport) string {
	if report.Passed {
		return "[PASS] HYGIENE_GATE (0 violations)\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[FAIL] HYGIENE_GATE (%d violations)\n", len(report.Violations))
	for _, v := range report.Violations {
		fmt.Fprintf(&b, "- [%s] %s -> %s\n", v.Code, v.Target, v.Action)
	}
	return b.String()
}

func collectDiffEntries(ctx context.Context, repoDir, baseRef string, timeout time.Duration) ([]diffEntry, error) {
	merged := make(map[string]diffEntry)

	parseNameStatus := func(raw string) {
		for _, line := range strings.Split(raw, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			fields := strings.Split(line, "\t")
			if len(fields) < 2 {
				continue
			}
			statusRaw := fields[0]
			switch {
			case strings.HasPrefix(statusRaw, "R") && len(fields) >= 3:
				oldP := normalizeSlashPath(fields[1])
				newP := normalizeSlashPath(fields[2])
				merged[newP] = diffEntry{Status: "R", Path: newP, OldPath: oldP}
			default:
				p := normalizeSlashPath(fields[1])
				st := statusRaw[:1]
				merged[p] = diffEntry{Status: st, Path: p}
			}
		}
	}

	if strings.TrimSpace(baseRef) != "" {
		out, err := runHygieneGit(ctx, repoDir, timeout, "diff", "--name-status", "-M", baseRef+"...HEAD")
		if err != nil {
			return nil, fmt.Errorf("hygiene: git diff against %s failed: %w", baseRef, err)
		}
		parseNameStatus(out)
	}

	// Include local staged and unstaged changes relative to HEAD.
	if out, err := runHygieneGit(ctx, repoDir, timeout, "diff", "--name-status", "-M", "HEAD"); err == nil {
		parseNameStatus(out)
	}

	// Include untracked non-ignored files as Added ("A") so pre-commit checks catch them too.
	if out, err := runHygieneGit(ctx, repoDir, timeout, "ls-files", "--others", "--exclude-standard"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			p := normalizeSlashPath(line)
			if p == "" {
				continue
			}
			if _, exists := merged[p]; !exists {
				merged[p] = diffEntry{Status: "A", Path: p}
			}
		}
	}

	out := make([]diffEntry, 0, len(merged))
	for _, e := range merged {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path
	})
	return out, nil
}

func listActiveRepoFiles(repoDir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(repoDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || name == ".worktrees" || name == "node_modules" || name == "vendor" || name == "dist" || name == "bin" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(repoDir, p)
		if err != nil {
			return err
		}
		files = append(files, normalizeSlashPath(rel))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("hygiene: failed walking repository: %w", err)
	}
	sort.Strings(files)
	return files, nil
}

func runHygieneGit(ctx context.Context, dir string, timeout time.Duration, args ...string) (string, error) {
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(tctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(tctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("git %s timed out after %s", strings.Join(args, " "), timeout)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return stdout.String(), nil
}

func normalizeSlashPath(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	s = strings.TrimPrefix(s, "./")
	if s == "" {
		return ""
	}
	c := path.Clean(s)
	if c == "." {
		return ""
	}
	return c
}
