package lock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestRun_CmdTimeoutReturns124AndDeadlineError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sleep command")
	}
	repo := t.TempDir()
	mgr, err := NewManager(repo)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	code, _, err := mgr.Run(context.Background(), "cmd-timeout-test", []string{"sleep", "5"}, RunOptions{
		CmdTimeout: 80 * time.Millisecond,
	})
	if code != 124 {
		t.Fatalf("expected exit code 124 on cmd timeout, got %d (err=%v)", code, err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
}

func TestRunCLI_HelpReturnsZero(t *testing.T) {
	cases := [][]string{
		{"--help"},
		{"run", "--help"},
		{"wait", "--help"},
		{"list", "--help"},
		{"clean", "--help"},
	}
	for _, args := range cases {
		var out, errBuf bytes.Buffer
		code := RunCLI(context.Background(), args, bytes.NewReader(nil), &out, &errBuf)
		if code != 0 {
			t.Errorf("RunCLI(%v) = %d, want 0", args, code)
		}
	}
}

func TestWaitSubcommand_InvalidNameEmitsErrorStatusAndExit1(t *testing.T) {
	repo := t.TempDir()
	var out, errBuf bytes.Buffer
	code := RunCLI(context.Background(), []string{"wait", "--repo", repo, "--json", "../bad"}, bytes.NewReader(nil), &out, &errBuf)
	if code != 1 {
		t.Fatalf("expected exit code 1 for invalid name, got %d", code)
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal json: %v (raw=%q)", err, out.String())
	}
	if payload["status"] != "error" {
		t.Fatalf("expected status=error, got %v", payload["status"])
	}
}

func TestList_IncludesInternalAuditAndConfigLocks(t *testing.T) {
	repo := t.TempDir()
	auditLock := filepath.Join(repo, ".mya", "audit.jsonl.lock")
	configLock := filepath.Join(repo, ".mya", ".config.lock")
	if err := os.MkdirAll(filepath.Dir(auditLock), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(auditLock, nil, 0o600); err != nil {
		t.Fatalf("write audit lock: %v", err)
	}
	if err := os.WriteFile(configLock, nil, 0o600); err != nil {
		t.Fatalf("write config lock: %v", err)
	}

	mgr, err := NewManager(repo)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	entries, err := mgr.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	found := map[string]bool{}
	for _, e := range entries {
		if e.Scope == "internal" {
			found[e.Name] = true
		}
	}
	if !found["audit"] || !found["config"] {
		t.Fatalf("expected internal audit and config locks, got %+v", entries)
	}
}
