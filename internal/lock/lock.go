package lock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// ExitCodeBusy is returned when a lock is held or waiting times out.
	ExitCodeBusy = 4

	// DefaultRunTimeout is the default wait timeout for `mya lock run --wait`.
	DefaultRunTimeout = 60 * time.Second

	// DefaultWaitTimeout is the default timeout for `mya lock wait`.
	DefaultWaitTimeout = 5 * time.Minute

	lockPollInterval = 25 * time.Millisecond
)

var (
	// ErrLockBusy indicates the lock is currently held by another process.
	ErrLockBusy = errors.New("lock: busy")

	// ErrLockTimeout indicates waiting for the lock timed out before acquisition.
	ErrLockTimeout = errors.New("lock: timeout")

	// ErrInvalidLockName indicates an empty or unsafe lock name.
	ErrInvalidLockName = errors.New("lock: invalid lock name")
)

// HolderInfo describes the process currently holding a user lock.
type HolderInfo struct {
	Name      string `json:"name"`
	PID       int    `json:"pid"`
	Cmd       string `json:"cmd"`
	StartedAt string `json:"started_at"`
	Owner     string `json:"owner,omitempty"`
}

// LockEntry describes a discovered user or internal lock.
type LockEntry struct {
	Name   string      `json:"name"`
	Scope  string      `json:"scope"`
	Path   string      `json:"path"`
	Status string      `json:"status"`
	Holder *HolderInfo `json:"holder,omitempty"`
}

// RunOptions configures Manager.Run.
type RunOptions struct {
	Wait       bool
	Timeout    time.Duration
	CmdTimeout time.Duration
	Owner      string
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
}

// WaitOptions configures Manager.Wait.
type WaitOptions struct {
	Timeout time.Duration
}

// CleanResult reports the outcome of Manager.Clean.
type CleanResult struct {
	Removed []string `json:"removed"`
	Skipped []string `json:"skipped"`
}

// Manager coordinates OS-level advisory locks rooted at a repository's git common-dir.
type Manager struct {
	RepoDir    string
	CommonRoot string
	LocksDir   string
}

// SanitizeName validates a lock name, rejecting empty values, ".", "..",
// path separators, and any character outside [a-zA-Z0-9._-].
func SanitizeName(raw string) (string, error) {
	if raw == "" || raw == "." || raw == ".." {
		return "", fmt.Errorf("%w: %q", ErrInvalidLockName, raw)
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		valid := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-'
		if !valid {
			return "", fmt.Errorf("%w: %q", ErrInvalidLockName, raw)
		}
	}
	return raw, nil
}

// NewManager creates a Manager resolving the shared git common-dir so sibling
// worktrees share <common-root>/.mya/locks/.
func NewManager(repoDir string) (*Manager, error) {
	if repoDir == "" {
		repoDir = "."
	}
	absDir, err := filepath.Abs(repoDir)
	if err != nil {
		return nil, fmt.Errorf("lock: resolve repo dir: %w", err)
	}
	commonRoot := resolveCommonRoot(absDir)
	return &Manager{
		RepoDir:    absDir,
		CommonRoot: commonRoot,
		LocksDir:   filepath.Join(commonRoot, ".mya", "locks"),
	}, nil
}

func resolveCommonRoot(repoDir string) string {
	cmd := exec.Command("git", "-C", repoDir, "rev-parse", "--git-common-dir")
	out, err := cmd.Output()
	if err != nil {
		return repoDir
	}
	commonDir := strings.TrimSpace(string(out))
	if commonDir == "" {
		return repoDir
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(repoDir, commonDir)
	}
	commonDir = filepath.Clean(commonDir)
	if filepath.Base(commonDir) == ".git" {
		return filepath.Dir(commonDir)
	}
	return commonDir
}

func (m *Manager) lockPath(safeName string) string {
	return filepath.Join(m.LocksDir, safeName+".lock")
}

// Run acquires the named lock and executes cmdArgs while holding it.
// Fail-fast by default; when opts.Wait is true, waits up to opts.Timeout (default 60s).
// Returns the subprocess exit code, optional holder info (when busy/timed out), and any error.
func (m *Manager) Run(ctx context.Context, name string, cmdArgs []string, opts RunOptions) (int, *HolderInfo, error) {
	safeName, err := SanitizeName(name)
	if err != nil {
		return 1, nil, err
	}
	if len(cmdArgs) == 0 {
		return 1, nil, errors.New("lock: command is required")
	}
	if err := os.MkdirAll(m.LocksDir, 0o755); err != nil {
		return 1, nil, fmt.Errorf("lock: create locks dir: %w", err)
	}

	path := m.lockPath(safeName)
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultRunTimeout
	}

	f, acquired, err := m.acquireVerified(ctx, path, opts.Wait, timeout)
	if err != nil {
		holder := readHolder(path)
		return ExitCodeBusy, holder, fmt.Errorf("%w: %s", err, safeName)
	}
	if !acquired {
		holder := readHolder(path)
		return ExitCodeBusy, holder, fmt.Errorf("%w: %s", ErrLockBusy, safeName)
	}

	defer func() {
		unlockFile(f)
		_ = f.Close()
	}()

	holder := HolderInfo{
		Name:      safeName,
		PID:       os.Getpid(),
		Cmd:       strings.Join(cmdArgs, " "),
		StartedAt: time.Now().UTC().Format(time.RFC3339Nano),
		Owner:     opts.Owner,
	}
	if err := writeHolder(f, holder); err != nil {
		return 1, nil, fmt.Errorf("lock: write holder metadata: %w", err)
	}

	cmdCtx := ctx
	var cancel context.CancelFunc
	if opts.CmdTimeout > 0 {
		cmdCtx, cancel = context.WithTimeout(ctx, opts.CmdTimeout)
		defer cancel()
	}

	cmd := exec.CommandContext(cmdCtx, cmdArgs[0], cmdArgs[1:]...)
	if opts.Stdin != nil {
		cmd.Stdin = opts.Stdin
	} else {
		cmd.Stdin = os.Stdin
	}
	if opts.Stdout != nil {
		cmd.Stdout = opts.Stdout
	} else {
		cmd.Stdout = os.Stdout
	}
	if opts.Stderr != nil {
		cmd.Stderr = opts.Stderr
	} else {
		cmd.Stderr = os.Stderr
	}

	if err := cmd.Run(); err != nil {
		if cmdErr := cmdCtx.Err(); cmdErr != nil {
			if errors.Is(cmdErr, context.DeadlineExceeded) {
				return 124, nil, fmt.Errorf("lock: command timed out: %w", cmdErr)
			}
			return 1, nil, fmt.Errorf("lock: command canceled: %w", cmdErr)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), nil, nil
		}
		return 1, nil, fmt.Errorf("lock: execute command: %w", err)
	}
	return 0, nil, nil
}

// Wait blocks until the named lock is free (acquires and immediately releases) or times out.
func (m *Manager) Wait(ctx context.Context, name string, opts WaitOptions) error {
	safeName, err := SanitizeName(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(m.LocksDir, 0o755); err != nil {
		return fmt.Errorf("lock: create locks dir: %w", err)
	}

	path := m.lockPath(safeName)
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultWaitTimeout
	}

	f, acquired, err := m.acquireVerified(ctx, path, true, timeout)
	if err != nil {
		return fmt.Errorf("%w: %s", err, safeName)
	}
	if !acquired {
		return fmt.Errorf("%w: %s", ErrLockTimeout, safeName)
	}
	unlockFile(f)
	_ = f.Close()
	return nil
}

// AcquireFile waits for an exclusive OS lock on path. The caller must invoke
// the returned release function once. The lock file stays in place for reuse.
func AcquireFile(ctx context.Context, path string, timeout time.Duration) (func(), error) {
	f, acquired, err := (&Manager{}).acquireVerified(ctx, path, true, timeout)
	if err != nil {
		return nil, err
	}
	if !acquired {
		return nil, ErrLockTimeout
	}
	return func() {
		unlockFile(f)
		_ = f.Close()
	}, nil
}

// acquireVerified opens path, acquires an exclusive OS lock, and verifies that the
// locked file descriptor still refers to the same directory entry (inode) at path.
// If another process unlinked the file concurrently (e.g., via Clean), it closes
// the stale fd and retries against the live path.
func (m *Manager) acquireVerified(ctx context.Context, path string, wait bool, timeout time.Duration) (*os.File, bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, false, fmt.Errorf("lock: open lock file: %w", err)
		}
		remaining := timeout
		if wait {
			remaining = time.Until(deadline)
			if remaining < 0 {
				remaining = 0
			}
		}
		acquired, err := m.acquire(ctx, f, wait, remaining)
		if err != nil || !acquired {
			_ = f.Close()
			return nil, acquired, err
		}

		fiFD, errFD := f.Stat()
		fiPath, errPath := os.Stat(path)
		if errFD == nil && errPath == nil && os.SameFile(fiFD, fiPath) {
			return f, true, nil
		}

		// File was unlinked/replaced between OpenFile and flock; release and retry.
		unlockFile(f)
		_ = f.Close()
		if wait && time.Now().After(deadline) {
			return nil, false, ErrLockTimeout
		}
	}
}

func (m *Manager) acquire(ctx context.Context, f *os.File, wait bool, timeout time.Duration) (bool, error) {
	ok, err := tryLockFile(f)
	if err != nil {
		return false, err
	}
	if ok || !wait {
		return ok, nil
	}

	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(lockPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-ticker.C:
			ok, err := tryLockFile(f)
			if err != nil {
				return false, err
			}
			if ok {
				return true, nil
			}
			if !time.Now().Before(deadline) {
				return false, ErrLockTimeout
			}
		}
	}
}

// List returns all user locks in .mya/locks/*.lock and known internal locks when present.
func (m *Manager) List(_ context.Context) ([]LockEntry, error) {
	entries := make([]LockEntry, 0)

	// User locks
	dirEntries, err := os.ReadDir(m.LocksDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("lock: read locks dir: %w", err)
	}
	var userNames []string
	for _, de := range dirEntries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".lock") {
			continue
		}
		userNames = append(userNames, de.Name())
	}
	sort.Strings(userNames)
	for _, fname := range userNames {
		fullPath := filepath.Join(m.LocksDir, fname)
		name := strings.TrimSuffix(fname, ".lock")
		status, holder := probeLock(fullPath, true)
		entries = append(entries, LockEntry{
			Name:   name,
			Scope:  "user",
			Path:   fullPath,
			Status: status,
			Holder: holder,
		})
	}

	// Known internal locks
	internalDefs := []struct {
		name string
		rel  string
	}{
		{name: "workflow", rel: filepath.Join(".mya", "workflows", ".workflow.lock")},
		{name: "audit", rel: filepath.Join(".mya", "audit.jsonl.lock")},
		{name: "config", rel: filepath.Join(".mya", ".config.lock")},
		{name: "sandbox", rel: filepath.Join(".mya", ".sandbox.lock")},
	}
	for _, def := range internalDefs {
		fullPath := filepath.Join(m.CommonRoot, def.rel)
		if _, err := os.Stat(fullPath); err != nil {
			continue
		}
		status, _ := probeLock(fullPath, false)
		entries = append(entries, LockEntry{
			Name:   def.name,
			Scope:  "internal",
			Path:   fullPath,
			Status: status,
		})
	}

	return entries, nil
}

// Clean removes only idle user lock files under .mya/locks/.
// Held user locks and internal locks are never removed.
func (m *Manager) Clean(_ context.Context) (*CleanResult, error) {
	result := &CleanResult{
		Removed: []string{},
		Skipped: []string{},
	}

	dirEntries, err := os.ReadDir(m.LocksDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return result, nil
		}
		return nil, fmt.Errorf("lock: read locks dir: %w", err)
	}

	var userNames []string
	for _, de := range dirEntries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".lock") {
			continue
		}
		userNames = append(userNames, de.Name())
	}
	sort.Strings(userNames)

	for _, fname := range userNames {
		fullPath := filepath.Join(m.LocksDir, fname)
		name := strings.TrimSuffix(fname, ".lock")
		f, err := os.OpenFile(fullPath, os.O_RDWR, 0o600)
		if err != nil {
			result.Skipped = append(result.Skipped, name)
			continue
		}
		ok, err := tryLockFile(f)
		if err != nil || !ok {
			_ = f.Close()
			result.Skipped = append(result.Skipped, name)
			continue
		}
		if err := os.Remove(fullPath); err != nil {
			unlockFile(f)
			_ = f.Close()
			result.Skipped = append(result.Skipped, name)
			continue
		}
		unlockFile(f)
		_ = f.Close()
		result.Removed = append(result.Removed, name)
	}
	return result, nil
}

func probeLock(path string, readMeta bool) (string, *HolderInfo) {
	f, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		return "idle", nil
	}
	defer func() { _ = f.Close() }()

	ok, err := tryLockFile(f)
	if err != nil {
		return "idle", nil
	}
	if ok {
		unlockFile(f)
		return "idle", nil
	}
	var holder *HolderInfo
	if readMeta {
		holder = readHolder(path)
	}
	return "held", holder
}

func writeHolder(f *os.File, holder HolderInfo) error {
	data, err := json.Marshal(holder)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := f.Truncate(0); err != nil {
		return err
	}
	if _, err := f.Seek(0, 0); err != nil {
		return err
	}
	_, err = f.Write(data)
	return err
}

func readHolder(path string) *HolderInfo {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return nil
	}
	var holder HolderInfo
	if err := json.Unmarshal(data, &holder); err != nil {
		return nil
	}
	return &holder
}
