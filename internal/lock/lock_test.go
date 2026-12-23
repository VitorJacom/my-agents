package lock

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSanitizeName(t *testing.T) {
	valid := []string{"db", "build-1", "gpu_0", "cache.v2", "A-Za-z0-9._-"}
	for _, name := range valid {
		got, err := SanitizeName(name)
		if err != nil {
			t.Errorf("SanitizeName(%q) unexpected error: %v", name, err)
		}
		if got != name {
			t.Errorf("SanitizeName(%q) = %q, want %q", name, got, name)
		}
	}

	invalid := []string{"", ".", "..", "a/b", `a\b`, "has space", "bad!name", "../escape", "a:b"}
	for _, name := range invalid {
		if _, err := SanitizeName(name); !errors.Is(err, ErrInvalidLockName) {
			t.Errorf("SanitizeName(%q) error = %v, want ErrInvalidLockName", name, err)
		}
	}
}

func TestRunHappyPathAndExitCode(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	var stdout bytes.Buffer
	code, holder, err := mgr.Run(context.Background(), "build", []string{"sh", "-c", "echo hello"}, RunOptions{
		Stdout: &stdout,
		Owner:  "agent-1",
	})
	if err != nil {
		t.Fatalf("Run unexpected error: %v", err)
	}
	if code != 0 || holder != nil {
		t.Fatalf("Run = (%d, %v), want (0, nil)", code, holder)
	}
	if strings.TrimSpace(stdout.String()) != "hello" {
		t.Fatalf("stdout = %q, want %q", stdout.String(), "hello")
	}

	// Non-zero exit code propagation
	code, _, err = mgr.Run(context.Background(), "build", []string{"sh", "-c", "exit 7"}, RunOptions{})
	if err != nil {
		t.Fatalf("Run exit 7 unexpected error: %v", err)
	}
	if code != 7 {
		t.Fatalf("Run exit code = %d, want 7", code)
	}
}

func TestRunFailFastAndWaitTimeout(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// Hold the lock from a separate process using the test binary helper.
	cmd := exec.Command(os.Args[0], "-test.run=TestHelperLockHolder")
	cmd.Env = append(os.Environ(), "MYA_TEST_LOCK_HOLDER=1", "MYA_TEST_LOCK_DIR="+dir, "MYA_TEST_LOCK_NAME=res")
	readyPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start helper: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	buf := make([]byte, 16)
	if _, err := readyPipe.Read(buf); err != nil {
		t.Fatalf("helper failed to signal ready: %v", err)
	}

	// Fail-fast
	code, holder, err := mgr.Run(context.Background(), "res", []string{"true"}, RunOptions{})
	if !errors.Is(err, ErrLockBusy) {
		t.Fatalf("Run err = %v, want ErrLockBusy", err)
	}
	if code != ExitCodeBusy {
		t.Fatalf("Run code = %d, want %d", code, ExitCodeBusy)
	}
	if holder == nil || holder.PID == 0 {
		t.Fatalf("expected holder metadata, got %+v", holder)
	}

	// Wait timeout
	code, _, err = mgr.Run(context.Background(), "res", []string{"true"}, RunOptions{
		Wait:    true,
		Timeout: 100 * time.Millisecond,
	})
	if !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("Run --wait err = %v, want ErrLockTimeout", err)
	}
	if code != ExitCodeBusy {
		t.Fatalf("Run --wait code = %d, want %d", code, ExitCodeBusy)
	}

	// Wait subcommand timeout
	if err := mgr.Wait(context.Background(), "res", WaitOptions{Timeout: 80 * time.Millisecond}); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("Wait err = %v, want ErrLockTimeout", err)
	}

	// SIGKILL crash recovery: kernel must immediately release lock
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL helper: %v", err)
	}
	_ = cmd.Wait()

	code, _, err = mgr.Run(context.Background(), "res", []string{"true"}, RunOptions{})
	if err != nil || code != 0 {
		t.Fatalf("Run after SIGKILL = (%d, %v), want (0, nil)", code, err)
	}

	if err := mgr.Wait(context.Background(), "res", WaitOptions{Timeout: 500 * time.Millisecond}); err != nil {
		t.Fatalf("Wait after SIGKILL error: %v", err)
	}
}

func TestListAndClean(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// Create an idle user lock with corrupted metadata
	if err := os.MkdirAll(mgr.LocksDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	idlePath := filepath.Join(mgr.LocksDir, "stale.lock")
	if err := os.WriteFile(idlePath, []byte("{corrupt json"), 0o600); err != nil {
		t.Fatalf("WriteFile stale: %v", err)
	}

	// Create an internal lock
	wfDir := filepath.Join(mgr.CommonRoot, ".mya", "workflows")
	if err := os.MkdirAll(wfDir, 0o755); err != nil {
		t.Fatalf("MkdirAll wfDir: %v", err)
	}
	wfLock := filepath.Join(wfDir, ".workflow.lock")
	if err := os.WriteFile(wfLock, []byte("123\n"), 0o600); err != nil {
		t.Fatalf("WriteFile wfLock: %v", err)
	}

	// Hold a second user lock via helper process
	cmd := exec.Command(os.Args[0], "-test.run=TestHelperLockHolder")
	cmd.Env = append(os.Environ(), "MYA_TEST_LOCK_HOLDER=1", "MYA_TEST_LOCK_DIR="+dir, "MYA_TEST_LOCK_NAME=active")
	readyPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start helper: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	buf := make([]byte, 16)
	if _, err := readyPipe.Read(buf); err != nil {
		t.Fatalf("helper ready: %v", err)
	}

	entries, err := mgr.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	byName := map[string]LockEntry{}
	for _, e := range entries {
		byName[e.Name] = e
	}
	if got := byName["active"]; got.Scope != "user" || got.Status != "held" {
		t.Fatalf("active entry = %+v, want user/held", got)
	}
	if got := byName["stale"]; got.Scope != "user" || got.Status != "idle" {
		t.Fatalf("stale entry = %+v, want user/idle", got)
	}
	if got := byName["workflow"]; got.Scope != "internal" || got.Status != "idle" {
		t.Fatalf("workflow entry = %+v, want internal/idle", got)
	}

	res, err := mgr.Clean(context.Background())
	if err != nil {
		t.Fatalf("Clean: %v", err)
	}
	if len(res.Removed) != 1 || res.Removed[0] != "stale" {
		t.Fatalf("Clean removed = %v, want [stale]", res.Removed)
	}
	if len(res.Skipped) != 1 || res.Skipped[0] != "active" {
		t.Fatalf("Clean skipped = %v, want [active]", res.Skipped)
	}
	if _, err := os.Stat(wfLock); err != nil {
		t.Fatalf("internal workflow lock must not be removed: %v", err)
	}
}

func TestRunCLISmoke(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	var stdout, stderr bytes.Buffer
	if code := RunCLI(ctx, []string{"--help"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("RunCLI --help = %d, want 0", code)
	}
	if code := RunCLI(ctx, []string{"unknown"}, nil, &stdout, &stderr); code != 1 {
		t.Fatalf("RunCLI unknown = %d, want 1", code)
	}
	if code := RunCLI(ctx, []string{"run", "--repo", dir, "smoke", "--", "true"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("RunCLI run = %d, want 0", code)
	}
	if code := RunCLI(ctx, []string{"wait", "--repo", dir, "--timeout", "1s", "smoke"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("RunCLI wait = %d, want 0", code)
	}
	if code := RunCLI(ctx, []string{"list", "--repo", dir, "--json"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("RunCLI list = %d, want 0", code)
	}
	if code := RunCLI(ctx, []string{"clean", "--repo", dir, "--json"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("RunCLI clean = %d, want 0", code)
	}
}

func TestHelperLockHolder(t *testing.T) {
	if os.Getenv("MYA_TEST_LOCK_HOLDER") != "1" {
		return
	}
	dir := os.Getenv("MYA_TEST_LOCK_DIR")
	name := os.Getenv("MYA_TEST_LOCK_NAME")
	mgr, err := NewManager(dir)
	if err != nil {
		os.Exit(2)
	}
	_, _, err = mgr.Run(context.Background(), name, []string{"sh", "-c", "echo READY; sleep 30"}, RunOptions{})
	if err != nil {
		os.Exit(3)
	}
}
