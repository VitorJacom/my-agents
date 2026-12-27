package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ErrSyncConflict is returned when syncing the base ref into a sandbox produces a merge conflict.
var ErrSyncConflict = errors.New("sandbox: merge conflict during sync")

// ErrSyncDirty is returned when a sandbox worktree has uncommitted changes before syncing.
var ErrSyncDirty = errors.New("sandbox: worktree has uncommitted changes; commit before syncing")

// SyncOptions configures how Sync reconciles a sandbox with the base ref.
type SyncOptions struct {
	BaseRef      string
	KeepConflict bool
}

// SyncReport summarizes the result of syncing a base ref into a sandbox worktree.
type SyncReport struct {
	Sandbox             string   `json:"sandbox"`
	Branch              string   `json:"branch"`
	Path                string   `json:"path"`
	BaseRef             string   `json:"base_ref"`
	BaseCommit          string   `json:"base_commit"`
	SandboxCommitBefore string   `json:"sandbox_commit_before"`
	SandboxCommitAfter  string   `json:"sandbox_commit_after,omitempty"`
	AlreadyUpToDate     bool     `json:"already_up_to_date,omitempty"`
	Merged              bool     `json:"merged"`
	ConflictKept        bool     `json:"conflict_kept,omitempty"`
	ConflictFiles       []string `json:"conflict_files,omitempty"`
}

// Sync merges the latest baseRef into sandbox/<name> without touching main.
// On merge conflict, the merge is aborted cleanly unless opts.KeepConflict is true.
func (m *Manager) Sync(ctx context.Context, rawName string, opts SyncOptions) (SyncReport, error) {
	release, err := m.acquireSandboxLock(ctx)
	if err != nil {
		return SyncReport{}, err
	}
	defer release()

	name, err := SanitizeName(rawName)
	if err != nil {
		return SyncReport{}, err
	}

	wtPath := filepath.Join(m.worktreesDir(), name)
	if _, statErr := os.Stat(wtPath); statErr != nil {
		return SyncReport{}, fmt.Errorf("sandbox: worktree %s does not exist: %w", wtPath, statErr)
	}

	dirty, err := m.isWorktreeDirty(ctx, wtPath)
	if err != nil {
		return SyncReport{}, err
	}
	if dirty {
		return SyncReport{}, m.dirtyWorktreeError(ctx, ErrSyncDirty, "sandbox", wtPath)
	}

	resolvedBase, err := m.resolveBaseRef(ctx, opts.BaseRef)
	if err != nil {
		return SyncReport{}, err
	}
	baseCommitOut, err := m.runGit(ctx, m.RepoDir, "rev-parse", "--verify", resolvedBase+"^{commit}")
	if err != nil {
		return SyncReport{}, fmt.Errorf("sandbox: resolve base commit %q: %w", resolvedBase, err)
	}
	baseCommit := strings.TrimSpace(baseCommitOut)

	before, err := m.headCommit(ctx, wtPath)
	if err != nil {
		return SyncReport{}, err
	}

	branchOut, _ := m.runGit(ctx, wtPath, "branch", "--show-current")
	branch := strings.TrimSpace(branchOut)
	if branch == "" {
		branch = BranchPrefix + name
	}

	report := SyncReport{
		Sandbox:             name,
		Branch:              branch,
		Path:                wtPath,
		BaseRef:             resolvedBase,
		BaseCommit:          baseCommit,
		SandboxCommitBefore: before,
	}

	if _, ancErr := m.runGit(ctx, wtPath, "merge-base", "--is-ancestor", baseCommit, "HEAD"); ancErr == nil {
		report.AlreadyUpToDate = true
		report.Merged = true
		report.SandboxCommitAfter = before
		return report, nil
	}

	if _, mergeErr := m.runGit(ctx, wtPath, "merge", "--no-ff", "--no-edit", baseCommit); mergeErr != nil {
		conflicts := m.conflictFiles(ctx, wtPath)
		if !opts.KeepConflict {
			_, _ = m.runGit(ctx, wtPath, "merge", "--abort")
		}
		report.Merged = false
		report.ConflictKept = opts.KeepConflict
		report.ConflictFiles = conflicts
		return report, fmt.Errorf("%w: merging %s into %s (%s)", ErrSyncConflict, resolvedBase, branch, strings.Join(conflicts, ", "))
	}

	after, err := m.headCommit(ctx, wtPath)
	if err != nil {
		return report, err
	}
	report.Merged = true
	report.SandboxCommitAfter = after
	return report, nil
}

// RollbackSync restores a sandbox worktree back to a known commit (such as
// SyncReport.SandboxCommitBefore), aborting any in-progress merge first.
func (m *Manager) RollbackSync(ctx context.Context, rawName, targetCommit string) error {
	release, err := m.acquireSandboxLock(ctx)
	if err != nil {
		return err
	}
	defer release()

	name, err := SanitizeName(rawName)
	if err != nil {
		return err
	}
	commit := strings.TrimSpace(targetCommit)
	if commit == "" {
		return fmt.Errorf("%w: rollback commit is required", ErrInvalidName)
	}
	wtPath := filepath.Join(m.worktreesDir(), name)
	if _, statErr := os.Stat(wtPath); statErr != nil {
		return fmt.Errorf("sandbox: worktree %s does not exist: %w", wtPath, statErr)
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
			return m.dirtyWorktreeError(ctx, ErrSyncDirty, "sandbox", wtPath)
		}
	}
	if _, err := m.runGit(ctx, wtPath, "reset", "--hard", commit); err != nil {
		return fmt.Errorf("sandbox: rollback sync %s to %s failed: %w", name, commit, err)
	}
	return nil
}

func runSyncCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sandbox sync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("repo", ".", "Repository root directory")
	baseRef := fs.String("base", "", "Base git ref (default: main or HEAD)")
	keepConflict := fs.Bool("keep-conflict", false, "Leave conflict markers in the sandbox for manual resolution")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "FAIL [sandbox/sync]: missing sandbox name")
		return 1
	}

	mgr := NewManager(*repoDir)
	report, err := mgr.Sync(ctx, fs.Arg(0), SyncOptions{
		BaseRef:      *baseRef,
		KeepConflict: *keepConflict,
	})
	if *asJSON && (err == nil || errors.Is(err, ErrSyncConflict)) {
		_ = json.NewEncoder(stdout).Encode(report)
	}
	if err != nil {
		fmt.Fprintf(stderr, "FAIL [sandbox/sync]: %v\n", err)
		return 1
	}
	if !*asJSON {
		if report.AlreadyUpToDate {
			fmt.Fprintf(stdout, "PASS [sandbox/sync]: %s already up to date with %s (%s)\n", report.Sandbox, report.BaseRef, report.SandboxCommitAfter)
		} else {
			fmt.Fprintf(stdout, "PASS [sandbox/sync]: synced %s into %s (%s)\n", report.BaseRef, report.Sandbox, report.SandboxCommitAfter)
		}
	}
	return 0
}
