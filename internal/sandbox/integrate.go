package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ErrIntegrationConflict is returned when a serial merge encounters a git conflict.
// The conflicting merge is aborted cleanly without destroying prior merged results
// or any source worker worktree.
var ErrIntegrationConflict = errors.New("sandbox: merge conflict during serial integration")

// ErrIntegrationDirty is returned when a source or target worktree has uncommitted changes.
var ErrIntegrationDirty = errors.New("sandbox: worktree has uncommitted changes; commit before integrating")

// ErrIntegrationStaleBase is returned when reusing an existing integration branch
// that does not contain the current base ref.
var ErrIntegrationStaleBase = errors.New("sandbox: integration branch is behind base ref; clean or use a fresh --target")

// ErrReservedTargetName is returned when an integration target uses a reserved branch name.
var ErrReservedTargetName = errors.New("sandbox: reserved integration target name")

// IntegrateStep records the deterministic result of integrating one source sandbox.
type IntegrateStep struct {
	Sandbox       string   `json:"sandbox"`
	Branch        string   `json:"branch"`
	CommitBefore  string   `json:"commit_before"`
	CommitAfter   string   `json:"commit_after,omitempty"`
	Merged        bool     `json:"merged"`
	ConflictFiles []string `json:"conflict_files,omitempty"`
}

// IntegrateReport summarizes a serial integration pass across one or more sandboxes.
type IntegrateReport struct {
	IntegrationSandbox string          `json:"integration_sandbox"`
	IntegrationPath    string          `json:"integration_path"`
	BaseRef            string          `json:"base_ref"`
	InitialCommit      string          `json:"initial_commit"`
	FinalCommit        string          `json:"final_commit"`
	Steps              []IntegrateStep `json:"steps"`
}

// IntegrateSerial creates or reuses a dedicated integration worktree and merges
// each source sandbox branch one at a time. On the first merge conflict, the
// failing merge is aborted cleanly, prior merged commits and all source sandboxes
// remain intact, and ErrIntegrationConflict is returned alongside the report.
func (m *Manager) IntegrateSerial(ctx context.Context, integrationName, baseRef string, sourceSandboxes []string) (IntegrateReport, error) {
	release, err := m.acquireSandboxLock(ctx)
	if err != nil {
		return IntegrateReport{}, err
	}
	defer release()

	targetName, err := SanitizeName(integrationName)
	if err != nil {
		return IntegrateReport{}, err
	}
	switch strings.ToLower(targetName) {
	case "main", "master":
		return IntegrateReport{}, fmt.Errorf("%w: %q cannot be used as integration target", ErrReservedTargetName, targetName)
	}
	if len(sourceSandboxes) == 0 {
		return IntegrateReport{}, fmt.Errorf("%w: at least one source sandbox is required", ErrInvalidName)
	}

	seen := make(map[string]struct{}, len(sourceSandboxes))
	sources := make([]string, 0, len(sourceSandboxes))
	for _, raw := range sourceSandboxes {
		name, err := SanitizeName(raw)
		if err != nil {
			return IntegrateReport{}, err
		}
		if name == targetName {
			return IntegrateReport{}, fmt.Errorf("%w: source sandbox %q cannot equal integration target", ErrInvalidName, name)
		}
		if _, dup := seen[name]; dup {
			return IntegrateReport{}, fmt.Errorf("%w: duplicate source sandbox %q", ErrInvalidName, name)
		}
		seen[name] = struct{}{}

		branch := BranchPrefix + name
		if _, revErr := m.runGit(ctx, m.RepoDir, "rev-parse", "--verify", branch); revErr != nil {
			return IntegrateReport{}, fmt.Errorf("sandbox: source branch %q does not exist: %w", branch, revErr)
		}
		wtPath := filepath.Join(m.worktreesDir(), name)
		if _, statErr := os.Stat(wtPath); statErr == nil {
			dirty, dirtyErr := m.isWorktreeDirty(ctx, wtPath)
			if dirtyErr != nil {
				return IntegrateReport{}, dirtyErr
			}
			if dirty {
				return IntegrateReport{}, m.dirtyWorktreeError(ctx, ErrIntegrationDirty, "source", wtPath)
			}
		}
		sources = append(sources, name)
	}

	targetInfo, err := m.createUnlocked(ctx, targetName, baseRef)
	if err != nil {
		return IntegrateReport{}, err
	}
	targetDirty, err := m.isWorktreeDirty(ctx, targetInfo.Path)
	if err != nil {
		return IntegrateReport{}, err
	}
	if targetDirty {
		return IntegrateReport{}, m.dirtyWorktreeError(ctx, ErrIntegrationDirty, "integration target", targetInfo.Path)
	}
	baseCommitOut, baseErr := m.runGit(ctx, m.RepoDir, "rev-parse", "--verify", targetInfo.BaseRef+"^{commit}")
	if baseErr != nil {
		return IntegrateReport{}, fmt.Errorf("sandbox: resolve base commit %q: %w", targetInfo.BaseRef, baseErr)
	}
	baseCommit := strings.TrimSpace(baseCommitOut)
	if _, ancErr := m.runGit(ctx, targetInfo.Path, "merge-base", "--is-ancestor", baseCommit, "HEAD"); ancErr != nil {
		return IntegrateReport{}, fmt.Errorf("%w: %s does not contain %s (%s)", ErrIntegrationStaleBase, targetInfo.Branch, targetInfo.BaseRef, baseCommit)
	}

	initialCommit, err := m.headCommit(ctx, targetInfo.Path)
	if err != nil {
		return IntegrateReport{}, err
	}

	report := IntegrateReport{
		IntegrationSandbox: targetInfo.Name,
		IntegrationPath:    targetInfo.Path,
		BaseRef:            targetInfo.BaseRef,
		InitialCommit:      initialCommit,
		FinalCommit:        initialCommit,
		Steps:              make([]IntegrateStep, 0, len(sources)),
	}

	for _, src := range sources {
		branch := BranchPrefix + src
		before, err := m.headCommit(ctx, targetInfo.Path)
		if err != nil {
			return report, err
		}
		step := IntegrateStep{
			Sandbox:      src,
			Branch:       branch,
			CommitBefore: before,
		}

		if _, mergeErr := m.runGit(ctx, targetInfo.Path, "merge", "--no-ff", "--no-edit", branch); mergeErr != nil {
			conflicts := m.conflictFiles(ctx, targetInfo.Path)
			_, _ = m.runGit(ctx, targetInfo.Path, "merge", "--abort")
			step.Merged = false
			step.ConflictFiles = conflicts
			report.Steps = append(report.Steps, step)
			report.FinalCommit = before
			return report, fmt.Errorf("%w: merging %s into %s (%s)", ErrIntegrationConflict, branch, targetInfo.Branch, strings.Join(conflicts, ", "))
		}

		after, err := m.headCommit(ctx, targetInfo.Path)
		if err != nil {
			return report, err
		}
		step.Merged = true
		step.CommitAfter = after
		report.Steps = append(report.Steps, step)
		report.FinalCommit = after
	}

	return report, nil
}

// RollbackIntegration resets the dedicated integration worktree back to a known
// commit (such as IntegrateReport.InitialCommit) after a post-merge gate failure.
// Source worker sandboxes and the main checkout are never touched.
func (m *Manager) RollbackIntegration(ctx context.Context, integrationName, targetCommit string) error {
	release, err := m.acquireSandboxLock(ctx)
	if err != nil {
		return err
	}
	defer release()

	name, err := SanitizeName(integrationName)
	if err != nil {
		return err
	}
	commit := strings.TrimSpace(targetCommit)
	if commit == "" {
		return fmt.Errorf("%w: rollback commit is required", ErrInvalidName)
	}
	wtPath := filepath.Join(m.worktreesDir(), name)
	if _, statErr := os.Stat(wtPath); statErr != nil {
		return fmt.Errorf("sandbox: integration worktree %s does not exist: %w", wtPath, statErr)
	}
	if _, err := m.runGit(ctx, wtPath, "rev-parse", "--verify", commit+"^{commit}"); err != nil {
		return fmt.Errorf("sandbox: invalid rollback commit %q: %w", commit, err)
	}
	if _, mergeHeadErr := m.runGit(ctx, wtPath, "rev-parse", "--verify", "-q", "MERGE_HEAD"); mergeHeadErr == nil {
		_, _ = m.runGit(ctx, wtPath, "merge", "--abort")
	} else {
		dirty, err := m.isWorktreeDirty(ctx, wtPath)
		if err != nil {
			return err
		}
		if dirty {
			return m.dirtyWorktreeError(ctx, ErrIntegrationDirty, "integration target", wtPath)
		}
	}
	if _, err := m.runGit(ctx, wtPath, "reset", "--hard", commit); err != nil {
		return fmt.Errorf("sandbox: rollback integration %s to %s failed: %w", name, commit, err)
	}
	return nil
}

func (m *Manager) headCommit(ctx context.Context, dir string) (string, error) {
	out, err := m.runGit(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("sandbox: resolve HEAD in %s: %w", dir, err)
	}
	return strings.TrimSpace(out), nil
}

func (m *Manager) dirtyWorktreeError(ctx context.Context, sentinel error, label, wtPath string) error {
	stray := m.strayMyaFiles(ctx, wtPath)
	if len(stray) > 0 {
		return fmt.Errorf("%w: %s %s (stray .mya files: %s)", sentinel, label, wtPath, strings.Join(stray, ", "))
	}
	return fmt.Errorf("%w: %s %s", sentinel, label, wtPath)
}

func (m *Manager) strayMyaFiles(ctx context.Context, wtPath string) []string {
	out, err := m.runGit(ctx, wtPath, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return nil
	}
	var files []string
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 4 {
			continue
		}
		path := strings.TrimSpace(line[3:])
		if idx := strings.Index(path, " -> "); idx >= 0 {
			path = strings.TrimSpace(path[idx+4:])
		}
		if path == ".mya" || strings.HasPrefix(path, ".mya/") || path == ".mya.json" {
			files = append(files, path)
		}
	}
	sort.Strings(files)
	return files
}

func (m *Manager) conflictFiles(ctx context.Context, dir string) []string {
	out, err := m.runGit(ctx, dir, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil
	}
	var files []string
	for _, line := range strings.Split(out, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			files = append(files, trimmed)
		}
	}
	sort.Strings(files)
	return files
}
