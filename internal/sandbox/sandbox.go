package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/VitorJacom/my-agents/internal/lock"
	"github.com/VitorJacom/my-agents/internal/workflow"
)

const (
	// DefaultTimeout is the strict upper bound for git worktree subprocesses.
	DefaultTimeout = 30 * time.Second

	// DefaultLockTimeout is the default wait timeout for acquiring .mya/.sandbox.lock.
	DefaultLockTimeout = 30 * time.Second

	// DefaultWorktreesSubdir is the directory under repo root storing isolated worktrees.
	DefaultWorktreesSubdir = ".worktrees"

	// BranchPrefix is prepended to sandbox names when creating isolated branches.
	BranchPrefix = "sandbox/"
)

// ErrInvalidName is returned when a sandbox name violates path-safety constraints.
var ErrInvalidName = errors.New("sandbox: invalid name")

// ErrActiveWorkflow is returned when a worktree is still referenced by an active workflow.
var ErrActiveWorkflow = errors.New("sandbox: worktree is referenced by an active workflow")

// ErrDirtyWorktree is returned when a worktree has uncommitted local changes and Force is false.
var ErrDirtyWorktree = errors.New("sandbox: worktree has uncommitted local changes")

// ErrSandboxLocked is returned when .mya/.sandbox.lock cannot be acquired before timeout.
var ErrSandboxLocked = errors.New("sandbox: lock busy")

// CleanOptions configures safety and branch-removal behavior for CleanWithOptions.
type CleanOptions struct {
	DeleteBranch bool
	Force        bool
}

var validNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// WorktreeInfo describes a managed isolated git worktree.
type WorktreeInfo struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Branch  string `json:"branch"`
	BaseRef string `json:"base_ref,omitempty"`
}

// Manager controls the lifecycle of isolated git worktrees for a repository.
type Manager struct {
	RepoDir      string
	WorktreesDir string
	Timeout      time.Duration
	LockTimeout  time.Duration
}

// NewManager initializes a Manager rooted at repoDir.
func NewManager(repoDir string) *Manager {
	cleanRepo := filepath.Clean(repoDir)
	return &Manager{
		RepoDir:      cleanRepo,
		WorktreesDir: filepath.Join(cleanRepo, DefaultWorktreesSubdir),
		Timeout:      DefaultTimeout,
		LockTimeout:  DefaultLockTimeout,
	}
}

// SanitizeName validates a sandbox identifier, rejecting path traversal or shell-unsafe characters.
func SanitizeName(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "#")
	if trimmed == "" || strings.Contains(trimmed, "..") || !validNameRe.MatchString(trimmed) {
		return "", fmt.Errorf("%w: %q (allowed: alphanumeric start, up to 64 chars of [a-zA-Z0-9._-], no '..')", ErrInvalidName, raw)
	}
	return trimmed, nil
}

// Create provisions an isolated git worktree under .worktrees/<name> on branch sandbox/<name>.
// If the worktree directory already exists, it returns its current metadata idempotently.
func (m *Manager) Create(ctx context.Context, rawName, baseRef string) (WorktreeInfo, error) {
	release, err := m.acquireSandboxLock(ctx)
	if err != nil {
		return WorktreeInfo{}, err
	}
	defer release()
	return m.createUnlocked(ctx, rawName, baseRef)
}

func (m *Manager) createUnlocked(ctx context.Context, rawName, baseRef string) (WorktreeInfo, error) {
	name, err := SanitizeName(rawName)
	if err != nil {
		return WorktreeInfo{}, err
	}

	resolvedBase, err := m.resolveBaseRef(ctx, baseRef)
	if err != nil {
		return WorktreeInfo{}, err
	}

	wtDir := m.worktreesDir()
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		return WorktreeInfo{}, fmt.Errorf("sandbox: failed creating worktrees directory: %w", err)
	}

	wtPath := filepath.Join(wtDir, name)
	branch := BranchPrefix + name

	if stat, statErr := os.Stat(wtPath); statErr == nil && stat.IsDir() {
		currentBranch, _ := m.runGit(ctx, wtPath, "branch", "--show-current")
		currentBranch = strings.TrimSpace(currentBranch)
		if currentBranch == "" {
			currentBranch = branch
		}
		return WorktreeInfo{
			Name:    name,
			Path:    wtPath,
			Branch:  currentBranch,
			BaseRef: resolvedBase,
		}, nil
	}

	if _, revErr := m.runGit(ctx, m.RepoDir, "rev-parse", "--verify", branch); revErr == nil {
		if _, err := m.runGit(ctx, m.RepoDir, "worktree", "add", wtPath, branch); err != nil {
			return WorktreeInfo{}, fmt.Errorf("sandbox: git worktree add failed: %w", err)
		}
	} else {
		if _, err := m.runGit(ctx, m.RepoDir, "worktree", "add", "-b", branch, wtPath, resolvedBase); err != nil {
			return WorktreeInfo{}, fmt.Errorf("sandbox: git worktree add -b failed: %w", err)
		}
	}

	return WorktreeInfo{
		Name:    name,
		Path:    wtPath,
		Branch:  branch,
		BaseRef: resolvedBase,
	}, nil
}

// List returns all isolated worktrees currently present in WorktreesDir sorted by name.
func (m *Manager) List(ctx context.Context) ([]WorktreeInfo, error) {
	wtDir := m.worktreesDir()
	entries, err := os.ReadDir(wtDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []WorktreeInfo{}, nil
		}
		return nil, fmt.Errorf("sandbox: failed reading worktrees directory: %w", err)
	}

	var result []WorktreeInfo
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		wtPath := filepath.Join(wtDir, entry.Name())
		branch, err := m.runGit(ctx, wtPath, "branch", "--show-current")
		if err != nil {
			branch = "detached"
		} else {
			branch = strings.TrimSpace(branch)
			if branch == "" {
				branch = "detached"
			}
		}
		result = append(result, WorktreeInfo{
			Name:   entry.Name(),
			Path:   wtPath,
			Branch: branch,
		})
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})
	return result, nil
}

// Clean removes the isolated worktree safely, refusing removal when the
// worktree is referenced by an active workflow or contains uncommitted changes.
func (m *Manager) Clean(ctx context.Context, rawName string, deleteBranch bool) error {
	return m.CleanWithOptions(ctx, rawName, CleanOptions{DeleteBranch: deleteBranch})
}

// CleanWithOptions removes an isolated worktree while preserving worktrees
// referenced by active workflows. Uncommitted changes are refused unless
// opts.Force is true.
func (m *Manager) CleanWithOptions(ctx context.Context, rawName string, opts CleanOptions) error {
	release, err := m.acquireSandboxLock(ctx)
	if err != nil {
		return err
	}
	defer release()

	name, err := SanitizeName(rawName)
	if err != nil {
		return err
	}

	wtPath := filepath.Join(m.worktreesDir(), name)
	if err := m.ensureNotActiveWorkflow(wtPath); err != nil {
		return err
	}

	if _, statErr := os.Stat(wtPath); statErr == nil {
		if !opts.Force {
			dirty, err := m.isWorktreeDirty(ctx, wtPath)
			if err != nil {
				return err
			}
			if dirty {
				return fmt.Errorf("%w: %s (commit/stash changes or pass --force)", ErrDirtyWorktree, wtPath)
			}
		}

		removeArgs := []string{"worktree", "remove"}
		if opts.Force {
			removeArgs = append(removeArgs, "--force")
		}
		removeArgs = append(removeArgs, wtPath)
		if _, rmErr := m.runGit(ctx, m.RepoDir, removeArgs...); rmErr != nil {
			// Fallback to os.RemoveAll only when directory is not a registered git worktree
			// (e.g. stray directory left behind) or when Force is explicitly requested.
			if !opts.Force {
				if _, gitErr := m.runGit(ctx, wtPath, "rev-parse", "--is-inside-work-tree"); gitErr == nil {
					return fmt.Errorf("sandbox: git worktree remove failed for %s: %w", wtPath, rmErr)
				}
			}
			if osErr := os.RemoveAll(wtPath); osErr != nil {
				return fmt.Errorf("sandbox: failed removing worktree directory %s: %w", wtPath, osErr)
			}
		}
	}

	_, _ = m.runGit(ctx, m.RepoDir, "worktree", "prune")

	if opts.DeleteBranch {
		branch := BranchPrefix + name
		if _, revErr := m.runGit(ctx, m.RepoDir, "rev-parse", "--verify", branch); revErr == nil {
			deleteFlag := "-d"
			if opts.Force {
				deleteFlag = "-D"
			}
			if _, brErr := m.runGit(ctx, m.RepoDir, "branch", deleteFlag, branch); brErr != nil {
				return fmt.Errorf("sandbox: failed deleting branch %s: %w", branch, brErr)
			}
		}
	}

	return nil
}

func (m *Manager) ensureNotActiveWorkflow(wtPath string) error {
	engine, err := workflow.Open(m.RepoDir)
	if err != nil {
		return fmt.Errorf("sandbox: inspect active workflows: %w", err)
	}
	states, err := engine.List()
	if err != nil {
		return fmt.Errorf("sandbox: list active workflows: %w", err)
	}
	candidate := canonicalSandboxPath(wtPath)
	for _, state := range states {
		if state.Status == workflow.StatusComplete || state.Status == workflow.StatusRejected || state.Status == workflow.StatusCanceled {
			continue
		}
		for _, bolt := range state.Bolts {
			if strings.TrimSpace(bolt.SandboxPath) == "" {
				continue
			}
			assigned := bolt.SandboxPath
			if !filepath.IsAbs(assigned) {
				assigned = filepath.Join(m.RepoDir, filepath.FromSlash(assigned))
			}
			if canonicalSandboxPath(assigned) == candidate {
				return fmt.Errorf("%w: workflow %s (bolt %s) owns %s", ErrActiveWorkflow, state.ID, bolt.ID, wtPath)
			}
		}
	}
	return nil
}

func (m *Manager) isWorktreeDirty(ctx context.Context, wtPath string) (bool, error) {
	if _, err := m.runGit(ctx, wtPath, "rev-parse", "--is-inside-work-tree"); err != nil {
		// Not a git worktree (e.g., stray leftover directory); allow cleanup.
		return false, nil
	}
	out, err := m.runGit(ctx, wtPath, "status", "--porcelain")
	if err != nil {
		return false, fmt.Errorf("sandbox: check worktree status for %s: %w", wtPath, err)
	}
	return strings.TrimSpace(out) != "", nil
}

func canonicalSandboxPath(raw string) string {
	abs, err := filepath.Abs(filepath.Clean(raw))
	if err != nil {
		return filepath.Clean(raw)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return abs
}

func (m *Manager) worktreesDir() string {
	if strings.TrimSpace(m.WorktreesDir) != "" {
		return m.WorktreesDir
	}
	return filepath.Join(m.RepoDir, DefaultWorktreesSubdir)
}

func (m *Manager) timeout() time.Duration {
	if m.Timeout > 0 {
		return m.Timeout
	}
	return DefaultTimeout
}

func (m *Manager) acquireSandboxLock(ctx context.Context) (func(), error) {
	lm, err := lock.NewManager(m.RepoDir)
	if err != nil {
		return nil, fmt.Errorf("sandbox: resolve lock path: %w", err)
	}
	myaDir := filepath.Join(lm.CommonRoot, ".mya")
	if err := os.MkdirAll(myaDir, 0o755); err != nil {
		return nil, fmt.Errorf("sandbox: create .mya directory: %w", err)
	}
	lockPath := filepath.Join(myaDir, ".sandbox.lock")
	timeout := m.LockTimeout
	if timeout <= 0 {
		timeout = DefaultLockTimeout
	}
	release, err := lock.AcquireFile(ctx, lockPath, timeout)
	if err != nil {
		if errors.Is(err, lock.ErrLockTimeout) || errors.Is(err, lock.ErrLockBusy) {
			return nil, fmt.Errorf("%w: %w", ErrSandboxLocked, err)
		}
		return nil, fmt.Errorf("sandbox: acquire lock: %w", err)
	}
	return release, nil
}

func (m *Manager) resolveBaseRef(ctx context.Context, customBase string) (string, error) {
	trimmed := strings.TrimSpace(customBase)
	if trimmed != "" {
		if _, err := m.runGit(ctx, m.RepoDir, "rev-parse", "--verify", trimmed); err != nil {
			return "", fmt.Errorf("sandbox: base ref %q does not exist: %w", trimmed, err)
		}
		return trimmed, nil
	}

	for _, candidate := range []string{"main", "HEAD"} {
		if _, err := m.runGit(ctx, m.RepoDir, "rev-parse", "--verify", candidate); err == nil {
			return candidate, nil
		}
	}
	return "", errors.New("sandbox: repository has no valid HEAD or main commit")
}

func (m *Manager) runGit(ctx context.Context, dir string, args ...string) (string, error) {
	tctx, cancel := context.WithTimeout(ctx, m.timeout())
	defer cancel()

	cmd := exec.CommandContext(tctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if errors.Is(tctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("git %s timed out after %s", strings.Join(args, " "), m.timeout())
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return stdout.String(), nil
}

// RunCLI executes the `mya sandbox` subcommand (`create`, `list`, `clean`, `integrate`, `sync`).
func RunCLI(ctx context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "Usage: mya sandbox <create|list|clean|integrate|sync> [flags] [name]")
		return 1
	}

	action := args[0]
	rest := args[1:]

	switch action {
	case "create":
		return runCreateCLI(ctx, rest, stdout, stderr)
	case "list":
		return runListCLI(ctx, rest, stdout, stderr)
	case "clean":
		return runCleanCLI(ctx, rest, stdout, stderr)
	case "integrate":
		return runIntegrateCLI(ctx, rest, stdout, stderr)
	case "sync":
		return runSyncCLI(ctx, rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "FAIL [sandbox]: unknown action %q (expected: create, list, clean, integrate, sync)\n", action)
		return 1
	}
}

func runCreateCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sandbox create", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("repo", ".", "Repository root directory")
	baseRef := fs.String("base", "", "Base git ref (default: main or HEAD)")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "FAIL [sandbox/create]: missing sandbox name")
		return 1
	}

	mgr := NewManager(*repoDir)
	info, err := mgr.Create(ctx, fs.Arg(0), *baseRef)
	if err != nil {
		fmt.Fprintf(stderr, "FAIL [sandbox/create]: %v\n", err)
		return 1
	}

	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(info)
		return 0
	}
	fmt.Fprintf(stdout, "PASS [sandbox/create]: %s -> %s (branch %s)\n", info.Name, info.Path, info.Branch)
	return 0
}

func runListCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sandbox list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("repo", ".", "Repository root directory")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	mgr := NewManager(*repoDir)
	items, err := mgr.List(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "FAIL [sandbox/list]: %v\n", err)
		return 1
	}

	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(items)
		return 0
	}
	if len(items) == 0 {
		fmt.Fprintln(stdout, "No active sandboxes.")
		return 0
	}
	for _, it := range items {
		fmt.Fprintf(stdout, "%s\t%s\t%s\n", it.Name, it.Branch, it.Path)
	}
	return 0
}

func runCleanCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sandbox clean", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("repo", ".", "Repository root directory")
	deleteBranch := fs.Bool("delete-branch", false, "Also delete the sandbox/<name> branch")
	force := fs.Bool("force", false, "Force removal of uncommitted local changes (never bypasses active workflow protection)")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "FAIL [sandbox/clean]: missing sandbox name")
		return 1
	}

	name := fs.Arg(0)
	mgr := NewManager(*repoDir)
	if err := mgr.CleanWithOptions(ctx, name, CleanOptions{DeleteBranch: *deleteBranch, Force: *force}); err != nil {
		fmt.Fprintf(stderr, "FAIL [sandbox/clean]: %v\n", err)
		return 1
	}

	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"cleaned": name, "delete_branch": *deleteBranch, "force": *force})
		return 0
	}
	fmt.Fprintf(stdout, "PASS [sandbox/clean]: %s removed\n", name)
	return 0
}

func runIntegrateCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sandbox integrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("repo", ".", "Repository root directory")
	target := fs.String("target", "", "Integration sandbox name")
	baseRef := fs.String("base", "", "Base git ref (default: main or HEAD)")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if strings.TrimSpace(*target) == "" || fs.NArg() == 0 {
		fmt.Fprintln(stderr, "FAIL [sandbox/integrate]: --target and at least one source sandbox are required")
		return 1
	}

	mgr := NewManager(*repoDir)
	report, err := mgr.IntegrateSerial(ctx, *target, *baseRef, fs.Args())
	if *asJSON && (err == nil || errors.Is(err, ErrIntegrationConflict)) {
		_ = json.NewEncoder(stdout).Encode(report)
	}
	if err != nil {
		fmt.Fprintf(stderr, "FAIL [sandbox/integrate]: %v\n", err)
		return 1
	}
	if !*asJSON {
		fmt.Fprintf(stdout, "PASS [sandbox/integrate]: merged %d sandboxes into %s (%s)\n", len(report.Steps), report.IntegrationSandbox, report.FinalCommit)
	}
	return 0
}
