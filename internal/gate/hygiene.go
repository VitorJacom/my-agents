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
	RepoDir         string
	BaseRef         string
	TrustedSyncRefs []string
	Contract        contract.TaskContract
	StrictOrphans   bool
	Timeout         time.Duration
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

	entries, err := collectDiffEntries(ctx, req.RepoDir, req.BaseRef, req.Timeout, req.TrustedSyncRefs...)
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

func collectDiffEntries(ctx context.Context, repoDir, baseRef string, timeout time.Duration, trustedSyncRefs ...string) ([]diffEntry, error) {
	merged := make(map[string]diffEntry)
	localDirty := make(map[string]struct{})

	parseNameStatus := func(raw string, recordDirty bool) {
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
				if recordDirty {
					localDirty[newP] = struct{}{}
					localDirty[oldP] = struct{}{}
				}
			default:
				p := normalizeSlashPath(fields[1])
				st := statusRaw[:1]
				merged[p] = diffEntry{Status: st, Path: p}
				if recordDirty {
					localDirty[p] = struct{}{}
				}
			}
		}
	}

	if strings.TrimSpace(baseRef) != "" {
		out, err := runHygieneGit(ctx, repoDir, timeout, "diff", "--name-status", "-M", baseRef+"...HEAD")
		if err != nil {
			return nil, fmt.Errorf("hygiene: git diff against %s failed: %w", baseRef, err)
		}
		parseNameStatus(out, false)
	}

	// Include local staged and unstaged changes relative to HEAD.
	if out, err := runHygieneGit(ctx, repoDir, timeout, "diff", "--name-status", "-M", "HEAD"); err == nil {
		parseNameStatus(out, true)
	}

	// Include untracked non-ignored files as Added ("A") so pre-commit checks catch them too.
	if out, err := runHygieneGit(ctx, repoDir, timeout, "ls-files", "--others", "--exclude-standard"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			p := normalizeSlashPath(line)
			if p == "" {
				continue
			}
			localDirty[p] = struct{}{}
			if _, exists := merged[p]; !exists {
				merged[p] = diffEntry{Status: "A", Path: p}
			}
		}
	}

	if strings.TrimSpace(baseRef) != "" && len(merged) > 0 {
		filterTrustedSyncEntries(ctx, repoDir, baseRef, timeout, trustedSyncRefs, localDirty, merged)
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

type mergeCommitParents struct {
	commit  string
	parents []string
}

// filterTrustedSyncEntries removes diff entries that were introduced solely by
// trusted upstream sync merges (e.g. `mya sandbox sync --base main <bolt>`)
// along the first-parent history from baseRef..HEAD, while keeping all files
// touched by the Bolt's own commits, uncommitted changes, untrusted merges, or
// unrelated edits introduced during a merge commit.
func filterTrustedSyncEntries(
	ctx context.Context,
	repoDir, baseRef string,
	timeout time.Duration,
	trustedSyncRefs []string,
	localDirty map[string]struct{},
	merged map[string]diffEntry,
) {
	rawMerges, err := runHygieneGit(ctx, repoDir, timeout, "rev-list", "--merges", "--first-parent", "--parents", baseRef+"..HEAD")
	if err != nil || strings.TrimSpace(rawMerges) == "" {
		return
	}

	var merges []mergeCommitParents
	for _, line := range strings.Split(rawMerges, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		merges = append(merges, mergeCommitParents{
			commit:  fields[0],
			parents: fields[1:],
		})
	}
	if len(merges) == 0 {
		return
	}

	trustedTargets := resolveTrustedSyncTargets(ctx, repoDir, timeout, trustedSyncRefs)
	if len(trustedTargets) == 0 {
		return
	}

	isTrustedMerge := make([]bool, len(merges))
	anyTrusted := false
	for i, m := range merges {
		trusted := true
		for _, parent := range m.parents[1:] {
			if !isAncestorOfAny(ctx, repoDir, timeout, parent, trustedTargets) {
				trusted = false
				break
			}
		}
		isTrustedMerge[i] = trusted
		if trusted {
			anyTrusted = true
		}
	}
	if !anyTrusted {
		return
	}

	boltTouched := make(map[string]struct{}, len(localDirty))
	for p := range localDirty {
		boltTouched[p] = struct{}{}
	}

	if rawLog, logErr := runHygieneGit(ctx, repoDir, timeout, "log", "--first-parent", "--no-merges", "--name-status", "-M", "--format=", baseRef+"..HEAD"); logErr == nil {
		addNameStatusPaths(rawLog, boltTouched)
	} else {
		// Fail-closed: if we cannot inspect commit history, keep all entries.
		return
	}

	for i, m := range merges {
		p1 := m.parents[0]
		mergeDiffRaw, diffErr := runHygieneGit(ctx, repoDir, timeout, "diff", "--name-status", "-M", p1, m.commit)
		if diffErr != nil {
			return
		}
		if !isTrustedMerge[i] {
			addNameStatusPaths(mergeDiffRaw, boltTouched)
			continue
		}

		mergeChanged := make(map[string]struct{})
		addNameStatusPaths(mergeDiffRaw, mergeChanged)

		upstreamChanged := make(map[string]struct{})
		upstreamOK := true
		for _, pk := range m.parents[1:] {
			upRaw, upErr := runHygieneGit(ctx, repoDir, timeout, "diff", "--name-status", "-M", p1+"..."+pk)
			if upErr != nil {
				upstreamOK = false
				break
			}
			addNameStatusPaths(upRaw, upstreamChanged)
		}
		if !upstreamOK {
			for p := range mergeChanged {
				boltTouched[p] = struct{}{}
			}
			continue
		}
		for p := range mergeChanged {
			if _, fromUpstream := upstreamChanged[p]; !fromUpstream {
				boltTouched[p] = struct{}{}
			}
		}
	}

	for key, entry := range merged {
		_, pathTouched := boltTouched[entry.Path]
		oldTouched := false
		if entry.OldPath != "" {
			_, oldTouched = boltTouched[entry.OldPath]
		}
		if !pathTouched && !oldTouched {
			delete(merged, key)
		}
	}
}

func resolveTrustedSyncTargets(ctx context.Context, repoDir string, timeout time.Duration, extraRefs []string) []string {
	candidates := make([]string, 0, 2+len(extraRefs))
	candidates = append(candidates, "main", "master")
	candidates = append(candidates, extraRefs...)
	seen := make(map[string]struct{}, len(candidates))
	targets := make([]string, 0, len(candidates))
	for _, ref := range candidates {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		out, err := runHygieneGit(ctx, repoDir, timeout, "rev-parse", "--verify", "-q", ref+"^{commit}")
		if err != nil {
			continue
		}
		sha := strings.TrimSpace(out)
		if sha == "" {
			continue
		}
		if _, dup := seen[sha]; dup {
			continue
		}
		seen[sha] = struct{}{}
		targets = append(targets, sha)
	}
	return targets
}

func isAncestorOfAny(ctx context.Context, repoDir string, timeout time.Duration, commit string, targets []string) bool {
	for _, target := range targets {
		if _, err := runHygieneGit(ctx, repoDir, timeout, "merge-base", "--is-ancestor", commit, target); err == nil {
			return true
		}
	}
	return false
}

func addNameStatusPaths(raw string, dest map[string]struct{}) {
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
		if strings.HasPrefix(statusRaw, "R") && len(fields) >= 3 {
			if oldP := normalizeSlashPath(fields[1]); oldP != "" {
				dest[oldP] = struct{}{}
			}
			if newP := normalizeSlashPath(fields[2]); newP != "" {
				dest[newP] = struct{}{}
			}
			continue
		}
		if p := normalizeSlashPath(fields[1]); p != "" {
			dest[p] = struct{}{}
		}
	}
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
