package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDevModeParity(t *testing.T) {
	ResetRegistryForTest()
	t.Cleanup(ResetRegistryForTest)

	MustRegister(Command{
		Name: "ok-cmd",
		Run: func(_ context.Context, args []string, stdin io.Reader, stdout, _ io.Writer) int {
			var in []byte
			if stdin != nil {
				in, _ = io.ReadAll(stdin)
			}
			fmt.Fprintf(stdout, "args=%s|in=%s", strings.Join(args, ","), string(in))
			return 0
		},
	})
	MustRegister(Command{
		Name: "blocked-cmd",
		Run: func(_ context.Context, _ []string, stdin io.Reader, stdout, stderr io.Writer) int {
			if stdin != nil {
				_, _ = io.ReadAll(stdin)
			}
			fmt.Fprint(stdout, `{"decision":"deny","reason":"blocked"}`)
			fmt.Fprint(stderr, "guard: command blocked by policy\n")
			return 1
		},
	})
	MustRegister(Command{
		Name: "golden-rule-cmd",
		Run: func(_ context.Context, _ []string, _ io.Reader, _, stderr io.Writer) int {
			fmt.Fprint(stderr, "golden rule violation: protected test modified\n")
			return 3
		},
	})
	MustRegister(Command{
		Name: "json-cmd",
		Run: func(_ context.Context, _ []string, stdin io.Reader, stdout, stderr io.Writer) int {
			raw, err := io.ReadAll(stdin)
			if err != nil {
				fmt.Fprintf(stderr, "read error: %v\n", err)
				return 1
			}
			var payload map[string]any
			if err := json.Unmarshal(raw, &payload); err != nil {
				fmt.Fprintf(stderr, "invalid json: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "keys=%d\n", len(payload))
			return 0
		},
	})

	type runResult struct {
		exitCode int
		stdout   []byte
		stderr   []byte
	}

	scenarios := []struct {
		name         string
		args         []string
		newStdin     func() io.Reader
		unwritable   bool
		wantExitCode int
	}{
		{
			name:         "valid command exit 0 with stdout and stdin",
			args:         []string{"ok-cmd", "--flag", "val"},
			newStdin:     func() io.Reader { return strings.NewReader("payload-bytes\n") },
			wantExitCode: 0,
		},
		{
			name:         "blocked command exit 1 with stderr",
			args:         []string{"blocked-cmd"},
			newStdin:     func() io.Reader { return strings.NewReader(`{"tool":"bash"}`) },
			wantExitCode: 1,
		},
		{
			name:         "golden rule violation exit 3",
			args:         []string{"golden-rule-cmd"},
			newStdin:     func() io.Reader { return strings.NewReader("") },
			wantExitCode: 3,
		},
		{
			name:         "malformed json on stdin",
			args:         []string{"json-cmd"},
			newStdin:     func() io.Reader { return strings.NewReader("{bad-json") },
			wantExitCode: 1,
		},
		{
			name:         "empty stdin",
			args:         []string{"ok-cmd"},
			newStdin:     func() io.Reader { return strings.NewReader("") },
			wantExitCode: 0,
		},
		{
			name: "closed pipe on stdin",
			args: []string{"ok-cmd"},
			newStdin: func() io.Reader {
				pr, pw := io.Pipe()
				_ = pw.Close()
				return pr
			},
			wantExitCode: 0,
		},
		{
			name:         "unwritable trace log path",
			args:         []string{"ok-cmd", "safe"},
			newStdin:     func() io.Reader { return strings.NewReader("still-works") },
			unwritable:   true,
			wantExitCode: 0,
		},
	}

	for _, tc := range scenarios {
		t.Run(tc.name, func(t *testing.T) {
			offDir := t.TempDir()
			offLog := filepath.Join(offDir, ".aidd", "dev-trace.jsonl")

			runOnce := func(devMode, logPath string) runResult {
				t.Setenv("AIDD_DEV_MODE", devMode)
				t.Setenv("AIDD_DEV_LOG", logPath)
				var stdout, stderr bytes.Buffer
				code := Dispatch(context.Background(), tc.args, tc.newStdin(), &stdout, &stderr)
				return runResult{
					exitCode: code,
					stdout:   append([]byte(nil), stdout.Bytes()...),
					stderr:   append([]byte(nil), stderr.Bytes()...),
				}
			}

			offRes := runOnce("0", offLog)
			if offRes.exitCode != tc.wantExitCode {
				t.Fatalf("devMode=0 exitCode = %d, want %d", offRes.exitCode, tc.wantExitCode)
			}
			if _, err := os.Stat(offLog); !os.IsNotExist(err) {
				t.Fatalf("expected no trace file when AIDD_DEV_MODE=0, stat err=%v", err)
			}
			if _, err := os.Stat(filepath.Dir(offLog)); !os.IsNotExist(err) {
				t.Fatalf("expected no .aidd dir when AIDD_DEV_MODE=0, stat err=%v", err)
			}

			onLog := filepath.Join(t.TempDir(), ".aidd", "dev-trace.jsonl")
			if tc.unwritable {
				onLog = "/dev/null/sub/trace.jsonl"
			}
			onRes := runOnce("1", onLog)

			if offRes.exitCode != onRes.exitCode {
				t.Fatalf("exitCode mismatch: off=%d on=%d", offRes.exitCode, onRes.exitCode)
			}
			if !bytes.Equal(offRes.stdout, onRes.stdout) {
				t.Fatalf("stdout mismatch:\noff=%q\non =%q", offRes.stdout, onRes.stdout)
			}
			if !bytes.Equal(offRes.stderr, onRes.stderr) {
				t.Fatalf("stderr mismatch:\noff=%q\non =%q", offRes.stderr, onRes.stderr)
			}

			if !tc.unwritable {
				data, err := os.ReadFile(onLog)
				if err != nil {
					t.Fatalf("expected trace log at %s: %v", onLog, err)
				}
				var entry TraceEntry
				if err := json.Unmarshal(bytes.TrimSpace(data), &entry); err != nil {
					t.Fatalf("invalid trace JSONL: %v (raw=%q)", err, string(data))
				}
				if entry.ExitCode != onRes.exitCode {
					t.Fatalf("entry.ExitCode = %d, want %d", entry.ExitCode, onRes.exitCode)
				}
			}
		})
	}
}

func TestResolveDevTraceConfig(t *testing.T) {
	t.Run("strips --dev-mode at beginning middle and end", func(t *testing.T) {
		cases := []struct {
			name      string
			args      []string
			wantArgs  []string
			wantOn    bool
		}{
			{
				name:     "beginning",
				args:     []string{"--dev-mode", "guard", "--check"},
				wantArgs: []string{"guard", "--check"},
				wantOn:   true,
			},
			{
				name:     "middle",
				args:     []string{"guard", "--dev-mode", "--check"},
				wantArgs: []string{"guard", "--check"},
				wantOn:   true,
			},
			{
				name:     "end",
				args:     []string{"guard", "--check", "--dev-mode"},
				wantArgs: []string{"guard", "--check"},
				wantOn:   true,
			},
			{
				name:     "absent",
				args:     []string{"guard", "--check"},
				wantArgs: []string{"guard", "--check"},
				wantOn:   false,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				enabled, _, clean := ResolveDevTraceConfig(tc.args, func(string) string { return "" })
				if enabled != tc.wantOn {
					t.Fatalf("enabled = %v, want %v", enabled, tc.wantOn)
				}
				if strings.Join(clean, "|") != strings.Join(tc.wantArgs, "|") {
					t.Fatalf("cleanArgs = %v, want %v", clean, tc.wantArgs)
				}
			})
		}
	})

	t.Run("AIDD_DEV_MODE env values", func(t *testing.T) {
		cases := []struct {
			val  string
			want bool
		}{
			{"1", true},
			{"true", true},
			{"TRUE", true},
			{" 1 ", true},
			{"0", false},
			{"false", false},
			{"", false},
		}
		for _, tc := range cases {
			enabled, _, _ := ResolveDevTraceConfig([]string{"version"}, func(k string) string {
				if k == "AIDD_DEV_MODE" {
					return tc.val
				}
				return ""
			})
			if enabled != tc.want {
				t.Fatalf("AIDD_DEV_MODE=%q -> enabled=%v, want %v", tc.val, enabled, tc.want)
			}
		}
	})

	t.Run("AIDD_DEV_LOG override vs git root vs tempdir outside git", func(t *testing.T) {
		// Override via AIDD_DEV_LOG
		_, logPath, _ := ResolveDevTraceConfig(nil, func(k string) string {
			if k == "AIDD_DEV_LOG" {
				return "/custom/path/trace.jsonl"
			}
			return ""
		})
		if logPath != "/custom/path/trace.jsonl" {
			t.Fatalf("logPath = %q, want /custom/path/trace.jsonl", logPath)
		}

		origWD, err := os.Getwd()
		if err != nil {
			t.Fatalf("Getwd: %v", err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWD) })

		// Inside a git repo (nested subdirectory)
		repoDir := t.TempDir()
		if err := os.Mkdir(filepath.Join(repoDir, ".git"), 0o755); err != nil {
			t.Fatalf("Mkdir .git: %v", err)
		}
		subDir := filepath.Join(repoDir, "a", "b")
		if err := os.MkdirAll(subDir, 0o755); err != nil {
			t.Fatalf("MkdirAll subdir: %v", err)
		}
		if err := os.Chdir(subDir); err != nil {
			t.Fatalf("Chdir subdir: %v", err)
		}
		resolvedRepoDir, err := filepath.EvalSymlinks(repoDir)
		if err != nil {
			resolvedRepoDir = repoDir
		}
		_, gitLogPath, _ := ResolveDevTraceConfig(nil, func(string) string { return "" })
		wantGitLog := filepath.Join(resolvedRepoDir, ".aidd", "dev-trace.jsonl")
		if gitLogPath != wantGitLog {
			t.Fatalf("git repo logPath = %q, want %q", gitLogPath, wantGitLog)
		}

		// Outside any git repo
		nonGitDir := t.TempDir()
		if err := os.Chdir(nonGitDir); err != nil {
			t.Fatalf("Chdir nonGitDir: %v", err)
		}
		t.Setenv("AIDD_DEV_MODE", "")
		t.Setenv("AIDD_DEV_LOG", "")
		// Also test nil envLookup fallback to os.Getenv
		_, tmpLogPath, _ := ResolveDevTraceConfig(nil, nil)
		wantTmpLog := filepath.Join(os.TempDir(), "aidd-dev-trace.jsonl")
		if tmpLogPath != wantTmpLog {
			t.Fatalf("outside git logPath = %q, want %q", tmpLogPath, wantTmpLog)
		}
	})
}

func TestDevTracer_WrapAndTruncation(t *testing.T) {
	t.Run("happy path Wrap and WrapContext", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "trace.jsonl")
		tracer, err := NewDevTracer(DevTraceConfig{
			Enabled: true,
			LogPath: logPath,
		})
		if err != nil {
			t.Fatalf("NewDevTracer: %v", err)
		}

		var stdout, stderr bytes.Buffer
		code := tracer.Wrap("guard", []string{"--token", "ghp_secret123456"}, strings.NewReader("in-data"), &stdout, &stderr,
			func(_ context.Context, _ []string, stdin io.Reader, out, errW io.Writer) int {
				b, _ := io.ReadAll(stdin)
				fmt.Fprintf(out, "echo:%s", string(b))
				fmt.Fprint(errW, "warn-msg")
				return 0
			})
		if code != 0 {
			t.Fatalf("Wrap exit = %d, want 0", code)
		}

		var stdout2, stderr2 bytes.Buffer
		code2 := tracer.WrapContext(context.Background(), "verify", []string{"--strict"}, strings.NewReader("v-in"), &stdout2, &stderr2,
			func(_ context.Context, _ []string, stdin io.Reader, out, _ io.Writer) int {
				_, _ = io.ReadAll(stdin)
				fmt.Fprint(out, "verified")
				return 2
			})
		if code2 != 2 {
			t.Fatalf("WrapContext exit = %d, want 2", code2)
		}

		raw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if len(lines) != 2 {
			t.Fatalf("got %d trace lines, want 2", len(lines))
		}

		var e1 TraceEntry
		if err := json.Unmarshal([]byte(lines[0]), &e1); err != nil {
			t.Fatalf("unmarshal line 0: %v", err)
		}
		if _, err := time.Parse(time.RFC3339Nano, e1.Timestamp); err != nil {
			t.Fatalf("invalid RFC3339Nano timestamp %q: %v", e1.Timestamp, err)
		}
		if e1.DurationMs < 0 {
			t.Fatalf("duration_ms = %d, want >= 0", e1.DurationMs)
		}
		if e1.Command != "guard" || len(e1.Args) != 2 || e1.Args[1] != "[REDACTED]" {
			t.Fatalf("unexpected command/args: cmd=%q args=%v", e1.Command, e1.Args)
		}
		if e1.WorkDir == "" {
			t.Fatalf("expected non-empty work_dir")
		}
		if e1.Stdin != "in-data" || e1.Stdout != "echo:in-data" || e1.Stderr != "warn-msg" || e1.ExitCode != 0 {
			t.Fatalf("unexpected entry 1: %+v", e1)
		}

		var e2 TraceEntry
		if err := json.Unmarshal([]byte(lines[1]), &e2); err != nil {
			t.Fatalf("unmarshal line 1: %v", err)
		}
		if e2.Command != "verify" || e2.ExitCode != 2 || e2.Stdout != "verified" {
			t.Fatalf("unexpected entry 2: %+v", e2)
		}
	})

	t.Run("payload truncation preserves full handler I/O", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "trunc.jsonl")
		tracer, err := NewDevTracer(DevTraceConfig{
			Enabled:         true,
			LogPath:         logPath,
			MaxPayloadBytes: 32,
		})
		if err != nil {
			t.Fatalf("NewDevTracer: %v", err)
		}

		fullInput := strings.Repeat("A", 100)
		fullOutput := strings.Repeat("B", 100)
		fullErr := strings.Repeat("C", 100)

		var gotHandlerStdin string
		var stdout, stderr bytes.Buffer
		code := tracer.Wrap("big", nil, strings.NewReader(fullInput), &stdout, &stderr,
			func(_ context.Context, _ []string, stdin io.Reader, out, errW io.Writer) int {
				b, _ := io.ReadAll(stdin)
				gotHandlerStdin = string(b)
				// Write in multiple chunks to exercise both partial-fit and already-full buffer paths.
				_, _ = out.Write([]byte(fullOutput[:20]))
				_, _ = out.Write([]byte(fullOutput[20:50]))
				_, _ = out.Write([]byte(fullOutput[50:]))
				_, _ = errW.Write([]byte(fullErr))
				return 0
			})
		if code != 0 {
			t.Fatalf("exit = %d, want 0", code)
		}
		if gotHandlerStdin != fullInput {
			t.Fatalf("handler received truncated stdin: len=%d want=%d", len(gotHandlerStdin), len(fullInput))
		}
		if stdout.String() != fullOutput {
			t.Fatalf("caller received truncated stdout: len=%d want=%d", stdout.Len(), len(fullOutput))
		}
		if stderr.String() != fullErr {
			t.Fatalf("caller received truncated stderr: len=%d want=%d", stderr.Len(), len(fullErr))
		}

		raw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		var entry TraceEntry
		if err := json.Unmarshal(bytes.TrimSpace(raw), &entry); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		wantStdin := strings.Repeat("A", 32) + truncatedSuffix
		wantStdout := strings.Repeat("B", 32) + truncatedSuffix
		wantStderr := strings.Repeat("C", 32) + truncatedSuffix
		if entry.Stdin != wantStdin {
			t.Fatalf("entry.Stdin = %q, want %q", entry.Stdin, wantStdin)
		}
		if entry.Stdout != wantStdout {
			t.Fatalf("entry.Stdout = %q, want %q", entry.Stdout, wantStdout)
		}
		if entry.Stderr != wantStderr {
			t.Fatalf("entry.Stderr = %q, want %q", entry.Stderr, wantStderr)
		}

		// Also verify newLimitedBuffer default limit fallback.
		lb := newLimitedBuffer(0)
		if lb.limit != DefaultMaxPayloadBytes {
			t.Fatalf("newLimitedBuffer(0).limit = %d, want %d", lb.limit, DefaultMaxPayloadBytes)
		}
	})

	t.Run("concurrent Wrap calls under race detector", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "concurrent.jsonl")
		tracer, err := NewDevTracer(DevTraceConfig{
			Enabled: true,
			LogPath: logPath,
		})
		if err != nil {
			t.Fatalf("NewDevTracer: %v", err)
		}

		const workers = 10
		var wg sync.WaitGroup
		wg.Add(workers)
		for i := 0; i < workers; i++ {
			idx := i
			go func() {
				defer wg.Done()
				var out, errW bytes.Buffer
				code := tracer.Wrap("concurrent", []string{fmt.Sprintf("worker-%d", idx)},
					strings.NewReader(fmt.Sprintf("in-%d", idx)), &out, &errW,
					func(_ context.Context, _ []string, stdin io.Reader, stdout, _ io.Writer) int {
						b, _ := io.ReadAll(stdin)
						fmt.Fprintf(stdout, "out-%s", string(b))
						return 0
					})
				if code != 0 {
					t.Errorf("worker %d exit = %d, want 0", idx, code)
				}
			}()
		}
		wg.Wait()

		raw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if len(lines) != workers {
			t.Fatalf("got %d lines, want %d", len(lines), workers)
		}
		for i, line := range lines {
			var e TraceEntry
			if err := json.Unmarshal([]byte(line), &e); err != nil {
				t.Fatalf("line %d invalid JSON: %v (%q)", i, err, line)
			}
			if e.Command != "concurrent" {
				t.Fatalf("line %d command = %q, want concurrent", i, e.Command)
			}
		}
	})

	t.Run("disabled tracer and nil tracer have zero side effects", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "should-not-exist.jsonl")
		tracer, err := NewDevTracer(DevTraceConfig{
			Enabled: false,
			LogPath: logPath,
		})
		if err != nil {
			t.Fatalf("NewDevTracer: %v", err)
		}
		var out bytes.Buffer
		code := tracer.Wrap("noop", nil, nil, &out, nil, func(_ context.Context, _ []string, _ io.Reader, stdout, _ io.Writer) int {
			fmt.Fprint(stdout, "direct")
			return 7
		})
		if code != 7 || out.String() != "direct" {
			t.Fatalf("disabled Wrap got code=%d out=%q, want 7/direct", code, out.String())
		}
		if _, err := os.Stat(logPath); !os.IsNotExist(err) {
			t.Fatalf("disabled tracer created log file: err=%v", err)
		}

		var nilTracer *DevTracer
		if got := nilTracer.Wrap("noop", nil, nil, nil, nil, func(_ context.Context, _ []string, _ io.Reader, _, _ io.Writer) int {
			return 5
		}); got != 5 {
			t.Fatalf("nil tracer Wrap = %d, want 5", got)
		}
	})

	t.Run("nil stdin stdout stderr and default log path / open error handled safely", func(t *testing.T) {
		// Default log path when Enabled=true and LogPath=""
		defTracer, err := NewDevTracer(DevTraceConfig{Enabled: true})
		if err != nil {
			t.Fatalf("NewDevTracer default: %v", err)
		}
		if defTracer.cfg.LogPath == "" || defTracer.cfg.MaxPayloadBytes != DefaultMaxPayloadBytes {
			t.Fatalf("unexpected default tracer config: %+v", defTracer.cfg)
		}

		// Nil I/O streams with valid log path
		logPath := filepath.Join(t.TempDir(), "nil-io.jsonl")
		tracer, _ := NewDevTracer(DevTraceConfig{Enabled: true, LogPath: logPath})
		code := tracer.Wrap("nil-io", nil, nil, nil, nil, func(_ context.Context, _ []string, stdin io.Reader, stdout, stderr io.Writer) int {
			if stdin != nil {
				t.Errorf("expected nil stdin to stay nil")
			}
			_, _ = fmt.Fprint(stdout, "discarded-out")
			_, _ = fmt.Fprint(stderr, "discarded-err")
			return 0
		})
		if code != 0 {
			t.Fatalf("nil-io Wrap = %d, want 0", code)
		}

		// Empty LogPath on appendEntry is a safe no-op
		emptyPathTracer := &DevTracer{cfg: DevTraceConfig{Enabled: true, LogPath: "   "}}
		if got := emptyPathTracer.Wrap("noop", nil, nil, nil, nil, func(_ context.Context, _ []string, _ io.Reader, _, _ io.Writer) int {
			return 0
		}); got != 0 {
			t.Fatalf("emptyPathTracer Wrap = %d, want 0", got)
		}

		// OpenFile failure when LogPath points to an existing directory
		dirPath := t.TempDir()
		dirTracer, _ := NewDevTracer(DevTraceConfig{Enabled: true, LogPath: dirPath})
		if got := dirTracer.Wrap("dir-log", nil, nil, nil, nil, func(_ context.Context, _ []string, _ io.Reader, _, _ io.Writer) int {
			return 0
		}); got != 0 {
			t.Fatalf("dirTracer Wrap = %d, want 0", got)
		}
	})
}

func TestRedactSecrets(t *testing.T) {
	if got := RedactSecrets(""); got != "" {
		t.Fatalf("RedactSecrets(\"\") = %q, want empty", got)
	}

	pemKey := "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEAsecretline\n-----END RSA PRIVATE KEY-----"
	secrets := []struct {
		name      string
		input     string
		forbidden string
		wantSub   string
	}{
		{
			name:      "PEM private key",
			input:     "key=" + pemKey,
			forbidden: "MIIEowIBAAKCAQEAsecretline",
			wantSub:   "[REDACTED_PRIVATE_KEY]",
		},
		{
			name:      "Bearer token",
			input:     "Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig",
			forbidden: "eyJhbGciOiJIUzI1NiJ9",
			wantSub:   "Bearer [REDACTED]",
		},
		{
			name:      "AWS_SECRET_ACCESS_KEY",
			input:     "AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
			forbidden: "wJalrXUtnFEMI",
			wantSub:   "[REDACTED]",
		},
		{
			name:      "AWS access key ID",
			input:     "key is AKIAIOSFODNN7EXAMPLE in log",
			forbidden: "AKIAIOSFODNN7EXAMPLE",
			wantSub:   "[REDACTED]",
		},
		{
			name:      "GitHub ghp token",
			input:     "ghp_1234567890abcdef",
			forbidden: "ghp_1234567890abcdef",
			wantSub:   "[REDACTED]",
		},
		{
			name:      "OpenAI sk token",
			input:     "sk-proj-abcdef1234567890",
			forbidden: "sk-proj-abcdef1234567890",
			wantSub:   "[REDACTED]",
		},
		{
			name:      "Google AIza key",
			input:     "AIzaSyD-1234567890abcdef",
			forbidden: "AIzaSyD-1234567890abcdef",
			wantSub:   "[REDACTED]",
		},
		{
			name:      "JSON token field",
			input:     `{"token":"secret123","other":"ok"}`,
			forbidden: "secret123",
			wantSub:   `"token":"[REDACTED]"`,
		},
		{
			name:      "KV api_key",
			input:     "api_key=mysecretvalue123 env=prod",
			forbidden: "mysecretvalue123",
			wantSub:   "api_key=[REDACTED]",
		},
	}

	for _, tc := range secrets {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactSecrets(tc.input)
			if strings.Contains(got, tc.forbidden) {
				t.Fatalf("secret leaked in output: %q", got)
			}
			if !strings.Contains(got, tc.wantSub) {
				t.Fatalf("output %q does not contain %q", got, tc.wantSub)
			}
			// Idempotency check (also covers already-[REDACTED] branches).
			again := RedactSecrets(got)
			if again != got {
				t.Fatalf("RedactSecrets not idempotent:\nfirst =%q\nsecond=%q", got, again)
			}
		})
	}
}

func TestRunTraceCLI(t *testing.T) {
	writeEntries := func(t *testing.T, path string, lines []string) {
		t.Helper()
		content := strings.Join(lines, "\n") + "\n"
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
	}

	marshalEntry := func(t *testing.T, e TraceEntry) string {
		t.Helper()
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		return string(b)
	}

	t.Run("missing and empty log file return exit 0", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "does-not-exist.jsonl")
		var stdout, stderr bytes.Buffer
		code := RunTraceCLI(context.Background(), []string{"--log-path", missing}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("missing file exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "No dev trace entries found") {
			t.Fatalf("unexpected stdout: %q", stdout.String())
		}

		empty := filepath.Join(t.TempDir(), "empty.jsonl")
		if err := os.WriteFile(empty, []byte("\n   \n"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		stdout.Reset()
		stderr.Reset()
		code = RunTraceCLI(context.Background(), []string{"--log-path", empty}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("empty file exit = %d, want 0", code)
		}
		if !strings.Contains(stdout.String(), "No dev trace entries found") {
			t.Fatalf("unexpected empty stdout: %q", stdout.String())
		}
	})

	t.Run("tail 2 on 5 entries with corrupt lines and long multiline preview", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "tail.jsonl")
		longOut := strings.Repeat("x", 250)
		lines := []string{
			marshalEntry(t, TraceEntry{Timestamp: "2026-01-01T00:00:01Z", Command: "cmd1", ExitCode: 0}),
			"{corrupt json line",
			"",
			marshalEntry(t, TraceEntry{Timestamp: "2026-01-01T00:00:02Z", Command: "cmd2", ExitCode: 0}),
			marshalEntry(t, TraceEntry{Timestamp: "2026-01-01T00:00:03Z", Command: "cmd3", ExitCode: 0}),
			marshalEntry(t, TraceEntry{
				Timestamp: "2026-01-01T00:00:04Z",
				Command:   "cmd4",
				Args:      []string{"--verbose"},
				WorkDir:   "/repo",
				Stdin:     "line1\r\nline2",
				Stdout:    longOut,
				Stderr:    "err1\nerr2",
				ExitCode:  0,
			}),
			marshalEntry(t, TraceEntry{Timestamp: "2026-01-01T00:00:05Z", Command: "cmd5", ExitCode: 1}),
		}
		writeEntries(t, logPath, lines)

		var stdout, stderr bytes.Buffer
		code := RunTraceCLI(context.Background(), []string{"--tail", "2", "--log-path", logPath}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		out := stdout.String()
		if strings.Contains(out, "cmd1") || strings.Contains(out, "cmd2") || strings.Contains(out, "cmd3") {
			t.Fatalf("expected only last 2 entries, got:\n%s", out)
		}
		if !strings.Contains(out, "aidd cmd4 --verbose") || !strings.Contains(out, "aidd cmd5") {
			t.Fatalf("missing expected tail entries in:\n%s", out)
		}
		if !strings.Contains(out, `line1\nline2`) || !strings.Contains(out, `err1\nerr2`) || !strings.Contains(out, "...") {
			t.Fatalf("expected formatted previews in:\n%s", out)
		}
	})

	t.Run("blocks-only filters non-zero and deny/block decisions", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "blocks.jsonl")
		lines := []string{
			marshalEntry(t, TraceEntry{Timestamp: "t1", Command: "clean-ok", Stdout: `{"decision":"allow"}`, ExitCode: 0}),
			marshalEntry(t, TraceEntry{Timestamp: "t2", Command: "exit-nonzero", ExitCode: 2}),
			marshalEntry(t, TraceEntry{Timestamp: "t3", Command: "agy-deny", Stdout: `{"decision":"deny"}`, ExitCode: 0}),
			marshalEntry(t, TraceEntry{Timestamp: "t4", Command: "codex-block", Stdout: `{"decision":"block"}`, ExitCode: 0}),
			marshalEntry(t, TraceEntry{Timestamp: "t5", Command: "spaced-deny", Stdout: `{"decision": "deny"}`, ExitCode: 0}),
		}
		writeEntries(t, logPath, lines)

		var stdout, stderr bytes.Buffer
		code := RunTraceCLI(context.Background(), []string{"--blocks-only", "--log-path", logPath}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("exit = %d, want 0", code)
		}
		out := stdout.String()
		if strings.Contains(out, "clean-ok") {
			t.Fatalf("clean-ok should be excluded by --blocks-only:\n%s", out)
		}
		for _, want := range []string{"exit-nonzero", "agy-deny", "codex-block", "spaced-deny"} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in --blocks-only output:\n%s", want, out)
			}
		}
	})

	t.Run("clear removes existing log and succeeds when missing", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "clear.jsonl")
		writeEntries(t, logPath, []string{marshalEntry(t, TraceEntry{Command: "x"})})

		var stdout, stderr bytes.Buffer
		if code := RunTraceCLI(context.Background(), []string{"--clear", "--log-path", logPath}, nil, &stdout, &stderr); code != 0 {
			t.Fatalf("--clear existing exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if _, err := os.Stat(logPath); !os.IsNotExist(err) {
			t.Fatalf("expected log file to be removed, stat err=%v", err)
		}

		stdout.Reset()
		stderr.Reset()
		if code := RunTraceCLI(context.Background(), []string{"--clear", "--log-path", logPath}, nil, &stdout, &stderr); code != 0 {
			t.Fatalf("--clear missing exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}

		// Clearing a non-empty directory returns exit 1
		nonEmptyDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(nonEmptyDir, "child"), []byte("x"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		stdout.Reset()
		stderr.Reset()
		if code := RunTraceCLI(context.Background(), []string{"--clear", "--log-path", nonEmptyDir}, nil, &stdout, &stderr); code != 1 {
			t.Fatalf("--clear non-empty dir exit = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "failed to clear log") {
			t.Fatalf("expected clear error on stderr, got %q", stderr.String())
		}
	})

	t.Run("invalid flags help env fallback and open error", func(t *testing.T) {
		// --tail 0
		var stdout, stderr bytes.Buffer
		if code := RunTraceCLI(context.Background(), []string{"--tail", "0"}, nil, &stdout, &stderr); code != 1 {
			t.Fatalf("--tail 0 exit = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "--tail must be greater than 0") {
			t.Fatalf("unexpected stderr for --tail 0: %q", stderr.String())
		}

		// --tail -5
		stderr.Reset()
		if code := RunTraceCLI(context.Background(), []string{"--tail", "-5"}, nil, &stdout, &stderr); code != 1 {
			t.Fatalf("--tail -5 exit = %d, want 1", code)
		}

		// Unknown flag
		stderr.Reset()
		if code := RunTraceCLI(context.Background(), []string{"--unknown-flag"}, nil, &stdout, &stderr); code != 1 {
			t.Fatalf("unknown flag exit = %d, want 1", code)
		}
		if stderr.Len() == 0 {
			t.Fatalf("expected error on stderr for unknown flag")
		}

		// --help returns 0 and handles nil writers safely
		if code := RunTraceCLI(context.Background(), []string{"--help"}, nil, nil, nil); code != 0 {
			t.Fatalf("--help exit = %d, want 0", code)
		}

		// Open error (not IsNotExist): file used as directory
		stderr.Reset()
		if code := RunTraceCLI(context.Background(), []string{"--log-path", "/dev/null/trace.jsonl"}, nil, &stdout, &stderr); code != 1 {
			t.Fatalf("open error exit = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "failed to open log") {
			t.Fatalf("expected open error on stderr, got %q", stderr.String())
		}

		// Env fallback when --log-path is omitted
		envLog := filepath.Join(t.TempDir(), "env-trace.jsonl")
		t.Setenv("AIDD_DEV_LOG", envLog)
		stdout.Reset()
		stderr.Reset()
		if code := RunTraceCLI(context.Background(), nil, nil, &stdout, &stderr); code != 0 {
			t.Fatalf("env fallback exit = %d, want 0", code)
		}
		if !strings.Contains(stdout.String(), envLog) {
			t.Fatalf("expected stdout to reference %q, got %q", envLog, stdout.String())
		}
	})

	t.Run("dispatch trace with AIDD_DEV_MODE=1 does not self-trace", func(t *testing.T) {
		ResetRegistryForTest()
		t.Cleanup(ResetRegistryForTest)

		MustRegister(Command{Name: "trace", Run: RunTraceCLI})
		MustRegister(Command{
			Name: "ping",
			Run: func(_ context.Context, _ []string, _ io.Reader, stdout, _ io.Writer) int {
				fmt.Fprint(stdout, "pong")
				return 0
			},
		})

		logPath := filepath.Join(t.TempDir(), "no-self-trace.jsonl")
		t.Setenv("AIDD_DEV_MODE", "1")
		t.Setenv("AIDD_DEV_LOG", logPath)

		var stdout, stderr bytes.Buffer
		if code := Dispatch(context.Background(), []string{"ping"}, nil, &stdout, &stderr); code != 0 {
			t.Fatalf("Dispatch(ping) = %d, want 0", code)
		}

		before, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("ReadFile before: %v", err)
		}

		stdout.Reset()
		stderr.Reset()
		if code := Dispatch(context.Background(), []string{"trace"}, nil, &stdout, &stderr); code != 0 {
			t.Fatalf("Dispatch(trace) = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "aidd ping") {
			t.Fatalf("expected trace output to show ping, got %q", stdout.String())
		}

		after, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("ReadFile after: %v", err)
		}
		if !bytes.Equal(before, after) {
			t.Fatalf("Dispatch(trace) appended recursive self-trace entries:\nbefore=%q\nafter =%q", before, after)
		}
	})
}
