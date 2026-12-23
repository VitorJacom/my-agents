package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSpillOutputShortInline(t *testing.T) {
	dir := t.TempDir()
	raw := "line 1\nline 2\nline 3"

	summary, rawPath := SpillOutput(dir, "gate", raw)
	if summary != raw {
		t.Fatalf("expected short output inline, got %q", summary)
	}
	if rawPath != "" {
		t.Fatalf("expected empty rawPath for short output, got %q", rawPath)
	}
	if _, err := os.Stat(filepath.Join(dir, ".mya", "logs")); !os.IsNotExist(err) {
		t.Fatalf("expected .mya/logs not to be created for short output")
	}
}

func TestSpillOutputVerboseLines(t *testing.T) {
	dir := t.TempDir()
	lines := make([]string, 60)
	for i := range lines {
		lines[i] = fmt.Sprintf("line-%02d", i+1)
	}
	raw := strings.Join(lines, "\n")

	summary, rawPath := SpillOutput(dir, "gate", raw)
	if rawPath == "" {
		t.Fatal("expected rawPath for >40 lines")
	}
	if !strings.HasPrefix(rawPath, filepath.Join(dir, ".mya", "logs")) {
		t.Fatalf("expected rawPath under repo .mya/logs, got %q", rawPath)
	}
	if !strings.HasSuffix(rawPath, ".raw") {
		t.Fatalf("expected .raw suffix, got %q", rawPath)
	}

	gotBytes, err := os.ReadFile(rawPath)
	if err != nil {
		t.Fatalf("failed to read raw file: %v", err)
	}
	if string(gotBytes) != raw {
		t.Fatal("raw file content does not match original output")
	}
	if !strings.Contains(summary, "line-01") || !strings.Contains(summary, "line-60") {
		t.Fatalf("summary missing head/tail lines: %q", summary)
	}
	if !strings.Contains(summary, "30 lines omitted") {
		t.Fatalf("summary missing omitted line count: %q", summary)
	}
	if !strings.Contains(summary, rawPath) {
		t.Fatalf("summary missing rawPath reference: %q", summary)
	}
}

func TestSpillOutputVerboseBytesUTF8(t *testing.T) {
	dir := t.TempDir()
	// Single long line with multi-byte UTF-8 runes exceeding DefaultMaxBytes.
	raw := strings.Repeat("áéíóú", 1000)

	summary, rawPath := SpillOutput(dir, "gate", raw)
	if rawPath == "" {
		t.Fatal("expected rawPath for >4096 bytes")
	}
	if !utf8.ValidString(summary) {
		t.Fatal("summary contains invalid UTF-8 after truncation")
	}
	if !strings.Contains(summary, "bytes omitted") {
		t.Fatalf("summary missing omitted bytes marker: %q", summary)
	}

	gotBytes, err := os.ReadFile(rawPath)
	if err != nil {
		t.Fatalf("failed to read raw file: %v", err)
	}
	if string(gotBytes) != raw {
		t.Fatal("raw file content does not match original output")
	}
}

func TestSpillOutputFallbackToTempDir(t *testing.T) {
	dir := t.TempDir()
	// Create a regular file at .mya so MkdirAll(.mya/logs) fails.
	if err := os.WriteFile(filepath.Join(dir, ".mya"), []byte("blocker"), 0o600); err != nil {
		t.Fatalf("setup failed: %v", err)
	}
	raw := strings.Repeat("x\n", 60)

	summary, rawPath := SpillOutput(dir, "fallback", raw)
	if rawPath == "" {
		t.Fatal("expected fallback rawPath in os.TempDir()")
	}
	t.Cleanup(func() { _ = os.Remove(rawPath) })

	if !strings.HasPrefix(rawPath, os.TempDir()) {
		t.Fatalf("expected fallback under os.TempDir() (%s), got %q", os.TempDir(), rawPath)
	}
	if !strings.Contains(summary, rawPath) {
		t.Fatalf("summary missing fallback rawPath: %q", summary)
	}
}

func TestIntegrationGateSpillOnFailureOnly(t *testing.T) {
	dir := t.TempDir()

	// Passing verbose command must NOT create .raw files.
	var passOut, passErr bytes.Buffer
	code := RunCLI(context.Background(), []string{
		"--repo", dir,
		"--skip-hygiene",
		"--json",
		"--test-cmd", "i=1; while [ $i -le 50 ]; do echo pass-$i; i=$((i+1)); done",
	}, &passOut, &passErr)
	if code != 0 {
		t.Fatalf("expected exit 0 on pass, got %d (stderr=%s)", code, passErr.String())
	}
	var passResult JoinPointResult
	if err := json.Unmarshal(passOut.Bytes(), &passResult); err != nil {
		t.Fatalf("invalid pass JSON: %v", err)
	}
	if passResult.RawLogPath != "" {
		t.Fatalf("expected empty raw_log_path on passing run, got %q", passResult.RawLogPath)
	}
	if _, err := os.Stat(filepath.Join(dir, ".mya", "logs")); !os.IsNotExist(err) {
		t.Fatal("expected no .mya/logs directory after passing run")
	}

	// Failing verbose command MUST spill to .raw and populate raw_log_path.
	var failOut, failErr bytes.Buffer
	code = RunCLI(context.Background(), []string{
		"--repo", dir,
		"--skip-hygiene",
		"--json",
		"--test-cmd", "i=1; while [ $i -le 50 ]; do echo fail-$i; i=$((i+1)); done; exit 1",
	}, &failOut, &failErr)
	if code != 1 {
		t.Fatalf("expected exit 1 on fail, got %d (stderr=%s)", code, failErr.String())
	}
	var failResult JoinPointResult
	if err := json.Unmarshal(failOut.Bytes(), &failResult); err != nil {
		t.Fatalf("invalid fail JSON: %v", err)
	}
	if failResult.RawLogPath == "" {
		t.Fatal("expected raw_log_path to be populated on verbose failing run")
	}
	if _, err := os.Stat(failResult.RawLogPath); err != nil {
		t.Fatalf("expected raw log file to exist at %q: %v", failResult.RawLogPath, err)
	}
	if !strings.Contains(failResult.Log, failResult.RawLogPath) {
		t.Fatalf("expected summarized log to reference raw_log_path, got %q", failResult.Log)
	}
}
