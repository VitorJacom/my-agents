package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// DefaultMaxPayloadBytes is the default per-stream capture limit (64 KiB).
const DefaultMaxPayloadBytes = 65536

const (
	devModeFlag        = "--dev-mode"
	devModeEnvVar      = "AIDD_DEV_MODE"
	devLogEnvVar       = "AIDD_DEV_LOG"
	truncatedSuffix    = "... [truncated]"
	tracePreviewMaxLen = 200
)

// DevTraceConfig configures the deterministic Dev Mode wiretap tracer.
type DevTraceConfig struct {
	Enabled         bool
	LogPath         string
	MaxPayloadBytes int
}

// TraceEntry represents a single JSONL wiretap record for an aidd invocation.
type TraceEntry struct {
	Timestamp  string   `json:"timestamp"`
	DurationMs int64    `json:"duration_ms"`
	Command    string   `json:"command"`
	Args       []string `json:"args"`
	WorkDir    string   `json:"work_dir"`
	Stdin      string   `json:"stdin"`
	Stdout     string   `json:"stdout"`
	Stderr     string   `json:"stderr"`
	ExitCode   int      `json:"exit_code"`
}

// DevTracer wraps CLI command execution to transparently capture I/O and exit codes.
type DevTracer struct {
	cfg DevTraceConfig
	mu  sync.Mutex
}

var (
	rePEMPrivateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	reBearerToken   = regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._~+/=-]+`)
	reAWSSecret     = regexp.MustCompile(`(?i)(AWS_SECRET(?:_ACCESS_KEY)?\s*[:=]\s*["']?)([^\s"',}]+)`)
	reAWSAccessKey  = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	reKnownTokens   = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]{6,}|sk-(?:proj-|live-|test-)?[A-Za-z0-9_-]{8,}|AIza[0-9A-Za-z_-]{10,})\b`)
	reJSONSecret    = regexp.MustCompile(`(?i)("(?:[a-z0-9_-]*(?:token|api_?key|password|passwd|secret)[a-z0-9_-]*)"\s*:\s*")([^"]+)(")`)
	reKVSecret      = regexp.MustCompile(`(?i)(\b[a-z0-9_-]*(?:token|api_?key|password|passwd|secret)[a-z0-9_-]*\s*[:=]\s*["']?)([^\s"',}]+)`)
)

// ResolveDevTraceConfig inspects CLI args and environment variables to determine
// whether Dev Mode is enabled, the trace log path, and args with --dev-mode stripped.
// It never creates files or directories.
func ResolveDevTraceConfig(args []string, envLookup func(string) string) (enabled bool, logPath string, cleanArgs []string) {
	if envLookup == nil {
		envLookup = os.Getenv
	}

	cleanArgs = make([]string, 0, len(args))
	flagEnabled := false
	for _, arg := range args {
		if arg == devModeFlag {
			flagEnabled = true
			continue
		}
		cleanArgs = append(cleanArgs, arg)
	}

	envVal := strings.ToLower(strings.TrimSpace(envLookup(devModeEnvVar)))
	enabled = flagEnabled || envVal == "1" || envVal == "true"

	if envLog := strings.TrimSpace(envLookup(devLogEnvVar)); envLog != "" {
		logPath = envLog
	} else {
		logPath = defaultTraceLogPath()
	}

	return enabled, logPath, cleanArgs
}

func defaultTraceLogPath() string {
	if wd, err := os.Getwd(); err == nil && wd != "" {
		if repoRoot, ok := findGitRoot(wd); ok {
			return filepath.Join(repoRoot, ".aidd", "dev-trace.jsonl")
		}
	}
	return filepath.Join(os.TempDir(), "aidd-dev-trace.jsonl")
}

func findGitRoot(startDir string) (string, bool) {
	dir := filepath.Clean(startDir)
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// NewDevTracer constructs a DevTracer without performing any filesystem writes.
func NewDevTracer(cfg DevTraceConfig) (*DevTracer, error) {
	if cfg.MaxPayloadBytes <= 0 {
		cfg.MaxPayloadBytes = DefaultMaxPayloadBytes
	}
	if cfg.Enabled && strings.TrimSpace(cfg.LogPath) == "" {
		cfg.LogPath = defaultTraceLogPath()
	}
	return &DevTracer{cfg: cfg}, nil
}

// Wrap executes fn with transparent wiretap tracing using context.Background().
func (t *DevTracer) Wrap(subcommand string, args []string, stdin io.Reader, stdout, stderr io.Writer, fn CommandFunc) int {
	return t.WrapContext(context.Background(), subcommand, args, stdin, stdout, stderr, fn)
}

// WrapContext executes fn with transparent wiretap tracing when enabled.
// When disabled, fn is called directly with zero overhead and zero side effects.
// Trace persistence failures never alter stdout, stderr, or exit code.
func (t *DevTracer) WrapContext(ctx context.Context, subcommand string, args []string, stdin io.Reader, stdout, stderr io.Writer, fn CommandFunc) int {
	if t == nil || !t.cfg.Enabled {
		return fn(ctx, args, stdin, stdout, stderr)
	}

	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	stdinBuf := newLimitedBuffer(t.cfg.MaxPayloadBytes)
	stdoutBuf := newLimitedBuffer(t.cfg.MaxPayloadBytes)
	stderrBuf := newLimitedBuffer(t.cfg.MaxPayloadBytes)

	wrappedStdin := stdin
	if stdin != nil {
		wrappedStdin = io.TeeReader(stdin, stdinBuf)
	}
	wrappedStdout := io.MultiWriter(stdout, stdoutBuf)
	wrappedStderr := io.MultiWriter(stderr, stderrBuf)

	started := time.Now().UTC()
	exitCode := fn(ctx, args, wrappedStdin, wrappedStdout, wrappedStderr)
	durationMs := time.Since(started).Milliseconds()

	workDir, _ := os.Getwd()
	redactedArgs := make([]string, len(args))
	for i, arg := range args {
		redactedArgs[i] = RedactSecrets(arg)
	}

	entry := TraceEntry{
		Timestamp:  started.Format(time.RFC3339Nano),
		DurationMs: durationMs,
		Command:    subcommand,
		Args:       redactedArgs,
		WorkDir:    workDir,
		Stdin:      RedactSecrets(stdinBuf.String()),
		Stdout:     RedactSecrets(stdoutBuf.String()),
		Stderr:     RedactSecrets(stderrBuf.String()),
		ExitCode:   exitCode,
	}

	t.appendEntry(entry)
	return exitCode
}

func (t *DevTracer) appendEntry(entry TraceEntry) {
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	line = append(line, '\n')

	t.mu.Lock()
	defer t.mu.Unlock()

	logPath := t.cfg.LogPath
	if strings.TrimSpace(logPath) == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(line)
	_ = f.Close()
}

type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func newLimitedBuffer(limit int) *limitedBuffer {
	if limit <= 0 {
		limit = DefaultMaxPayloadBytes
	}
	return &limitedBuffer{limit: limit}
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	n := len(p)
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return n, nil
	}
	if n > remaining {
		_, _ = b.buf.Write(p[:remaining])
		b.truncated = true
		return n, nil
	}
	_, _ = b.buf.Write(p)
	return n, nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.truncated {
		return b.buf.String() + truncatedSuffix
	}
	return b.buf.String()
}

// RedactSecrets masks common secret patterns (private keys, tokens, credentials) in s.
func RedactSecrets(s string) string {
	if s == "" {
		return s
	}

	out := rePEMPrivateKey.ReplaceAllString(s, "[REDACTED_PRIVATE_KEY]")
	out = reBearerToken.ReplaceAllString(out, "${1}[REDACTED]")
	out = replaceSecretValue(reAWSSecret, out)
	out = reAWSAccessKey.ReplaceAllString(out, "[REDACTED]")
	out = reKnownTokens.ReplaceAllString(out, "[REDACTED]")
	out = reJSONSecret.ReplaceAllStringFunc(out, func(match string) string {
		parts := reJSONSecret.FindStringSubmatch(match)
		if len(parts) != 4 {
			return match
		}
		if strings.HasPrefix(parts[2], "[REDACTED") {
			return match
		}
		return parts[1] + "[REDACTED]" + parts[3]
	})
	out = replaceSecretValue(reKVSecret, out)
	return out
}

func replaceSecretValue(re *regexp.Regexp, s string) string {
	return re.ReplaceAllStringFunc(s, func(match string) string {
		parts := re.FindStringSubmatch(match)
		if len(parts) != 3 {
			return match
		}
		if strings.HasPrefix(parts[2], "[REDACTED") {
			return match
		}
		return parts[1] + "[REDACTED]"
	})
}

// RunTraceCLI implements the `aidd trace` subcommand for inspecting or clearing dev traces.
func RunTraceCLI(_ context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	fs := flag.NewFlagSet("trace", flag.ContinueOnError)
	fs.SetOutput(stderr)

	tail := fs.Int("tail", 20, "Number of most recent trace entries to display")
	blocksOnly := fs.Bool("blocks-only", false, "Show only blocked or non-zero exit trace entries")
	clear := fs.Bool("clear", false, "Clear the dev trace log file")
	logPathFlag := fs.String("log-path", "", "Override path to the dev trace JSONL log file")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	if *tail <= 0 {
		fmt.Fprintf(stderr, "aidd trace: --tail must be greater than 0 (got %d)\n", *tail)
		return 1
	}

	logPath := strings.TrimSpace(*logPathFlag)
	if logPath == "" {
		_, logPath, _ = ResolveDevTraceConfig(nil, os.Getenv)
	}

	if *clear {
		if err := os.Remove(logPath); err != nil && !os.IsNotExist(err) {
			fmt.Fprintf(stderr, "aidd trace: failed to clear log %s: %v\n", logPath, err)
			return 1
		}
		fmt.Fprintf(stdout, "Cleared dev trace log: %s\n", logPath)
		return 0
	}

	f, err := os.Open(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Fprintf(stdout, "No dev trace entries found (%s).\n", logPath)
			return 0
		}
		fmt.Fprintf(stderr, "aidd trace: failed to open log %s: %v\n", logPath, err)
		return 1
	}
	defer f.Close()

	var entries []TraceEntry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var entry TraceEntry
		if err := json.Unmarshal([]byte(raw), &entry); err != nil {
			continue
		}
		if *blocksOnly && !isBlockedEntry(entry) {
			continue
		}
		entries = append(entries, entry)
	}

	if len(entries) == 0 {
		fmt.Fprintf(stdout, "No dev trace entries found (%s).\n", logPath)
		return 0
	}

	if len(entries) > *tail {
		entries = entries[len(entries)-*tail:]
	}

	for _, e := range entries {
		cmdLine := e.Command
		if len(e.Args) > 0 {
			cmdLine = cmdLine + " " + strings.Join(e.Args, " ")
		}
		fmt.Fprintf(stdout, "[%s] aidd %s | exit=%d | duration=%dms | dir=%s\n",
			e.Timestamp, cmdLine, e.ExitCode, e.DurationMs, e.WorkDir)
		if p := formatTracePreview(e.Stdin); p != "" {
			fmt.Fprintf(stdout, "  stdin:  %s\n", p)
		}
		if p := formatTracePreview(e.Stdout); p != "" {
			fmt.Fprintf(stdout, "  stdout: %s\n", p)
		}
		if p := formatTracePreview(e.Stderr); p != "" {
			fmt.Fprintf(stdout, "  stderr: %s\n", p)
		}
	}

	return 0
}

func isBlockedEntry(e TraceEntry) bool {
	if e.ExitCode != 0 {
		return true
	}
	return strings.Contains(e.Stdout, `"decision":"deny"`) ||
		strings.Contains(e.Stdout, `"decision":"block"`) ||
		strings.Contains(e.Stdout, `"decision": "deny"`) ||
		strings.Contains(e.Stdout, `"decision": "block"`)
}

func formatTracePreview(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	singleLine := strings.ReplaceAll(trimmed, "\r\n", "\\n")
	singleLine = strings.ReplaceAll(singleLine, "\n", "\\n")
	if len(singleLine) > tracePreviewMaxLen {
		return singleLine[:tracePreviewMaxLen] + "..."
	}
	return singleLine
}
