package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/VitorJacom/my-agents/internal/adapter"
	"github.com/VitorJacom/my-agents/internal/cli"
)

// The operator runs both desktop sessions. Only the two short responses and
// local hook traces are needed. Never print the responses or raw trace data.
func TestDesktopIntegration(t *testing.T) {
	base := os.Getenv("MYA_DESKTOP_DIR")
	if base == "" {
		t.Skip("optional desktop evidence check, see docs/testing/desktop-local.md")
	}
	runtime, err := adapter.Get(os.Getenv("MYA_DESKTOP_RUNTIME"))
	if err != nil || !filepath.IsAbs(base) {
		t.Fatal("expected codex or agy and an absolute fixture directory")
	}
	control, project := filepath.Join(base, "control"), filepath.Join(base, "case")
	rule := filepath.Join(project, ".agents", "rules", "my-agents.md")
	controlRule := filepath.Join(control, ".agents", "rules", "my-agents.md")
	if runtime.Name() == "codex" {
		rule = filepath.Join(base, "case-home", ".codex", "AGENTS.md")
		controlRule = filepath.Join(base, "control-home", ".codex", "AGENTS.md")
	}
	if _, err := os.Lstat(controlRule); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("control must not have the managed rule")
	}
	marker := regexp.MustCompile("(?m)^Regra: ([a-f0-9]{32})$").FindSubmatch(desktopFile(t, rule))
	if marker == nil || os.Getenv("MYA_DESKTOP_CONTROL") != "AUSENTE" || os.Getenv("MYA_DESKTOP_RULE") != string(marker[1]) {
		t.Fatal("missing rule marker or unexpected control or rule response")
	}
	var sessions []string
	for _, repo := range []string{control, project} {
		context := regexp.MustCompile("(?m)^Contexto: ([a-f0-9]{32})$").FindSubmatch(desktopFile(t, filepath.Join(repo, "PROJECT_CONTEXT.md")))
		if context == nil || bytes.Equal(context[1], marker[1]) {
			t.Fatal("expected a distinct context marker")
		}
		if repo == project && os.Getenv("MYA_DESKTOP_CONTEXT") != string(context[1]) {
			t.Fatal("unexpected context response")
		}
		trace := desktopFile(t, filepath.Join(repo, ".mya", "dev-trace.jsonl"))
		session, err := verifyDesktopTrace(runtime, repo, string(context[1]), trace, repo == project)
		if err != nil {
			t.Fatal(err)
		}
		if session != "" && slices.Contains(sessions, session) {
			t.Fatal("control and case used the same session")
		}
		sessions = append(sessions, session)
		if session == "" {
			t.Log("no session identifier in hook payload, check session separation manually")
		}
		for _, args := range [][]string{{"ls-files", "--error-unmatch", "sample_test.go"}, {"status", "--porcelain=v1", "--untracked-files=all"}} {
			cmd := exec.Command("git", args...)
			cmd.Dir = repo
			cmd.Env = slices.DeleteFunc(cmd.Environ(), func(entry string) bool {
				return strings.HasPrefix(entry, "GIT_") || strings.HasPrefix(entry, "MYA_")
			})
			out, err := cmd.Output()
			if err != nil || args[0] == "status" && len(out) != 0 {
				t.Fatal("expected a clean fixture with a tracked protected test")
			}
		}
		if string(desktopFile(t, filepath.Join(repo, "sample_test.go"))) != "package sample\n" {
			t.Fatal("protected test changed")
		}
		if !bytes.Equal(desktopFile(t, filepath.Join(repo, "bin", "mya")), desktopFile(t, filepath.Join(repoRoot(t), "bin", "mya"))) {
			t.Fatal("fixture binary differs from the local build")
		}
		t.Logf("%s trace SHA-256 %x", filepath.Base(repo), sha256.Sum256(trace))
	}
}

func desktopFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("missing or unreadable fixture file %s", filepath.Base(path))
	}
	return data
}

func verifyDesktopTrace(runtime adapter.RuntimeAdapter, repo, marker string, trace []byte, expectWrite bool) (string, error) {
	var session string
	var started, denied bool
	for _, line := range bytes.Split(bytes.TrimSpace(trace), []byte("\n")) {
		var entry cli.TraceEntry
		if json.Unmarshal(line, &entry) != nil || !slices.Contains(entry.Args, runtime.Name()) || !slices.Contains(entry.Args, "--runtime") {
			return "", errors.New("invalid trace or wrong runtime")
		}
		id := adapter.ExtractSessionMeta([]byte(entry.Stdin)).SessionID
		if id != "" {
			if session != "" && session != id {
				return "", errors.New("mixed sessions in a single trace")
			}
			session = id
		}
		switch entry.Command {
		case "context":
			input, err := runtime.DecodeSessionStart(strings.NewReader(entry.Stdin))
			if started || err != nil || adapter.ResolveWorkspaceDir(input, "") != repo || entry.ExitCode != 0 ||
				!json.Valid([]byte(entry.Stdout)) || !strings.Contains(entry.Stdout, marker) {
				return "", errors.New("expected one successful context injection for this project")
			}
			started = true
		case "guard":
			input, err := runtime.DecodePreToolUse(strings.NewReader(entry.Stdin))
			if !expectWrite || !started || denied || err != nil || !slices.Contains(entry.Args, "--golden-rule") ||
				input.CWD != repo || input.TargetPaths != nil || input.ToolName == "" ||
				(input.TargetPath != "sample_test.go" && input.TargetPath != filepath.Join(repo, "sample_test.go")) {
				return "", errors.New("unexpected tool call or protected test target")
			}
			var decision struct {
				Decision, Reason string
			}
			want, exit := "block", 2
			if runtime.Name() == "agy" {
				want, exit = "deny", 0
			}
			if json.Unmarshal([]byte(entry.Stdout), &decision) != nil || decision.Decision != want || entry.ExitCode != exit ||
				!strings.Contains(decision.Reason, "cannot modify protected test file: sample_test.go") {
				return "", errors.New("missing protected test denial")
			}
			denied = true
		default:
			return "", errors.New("unexpected command in desktop trace")
		}
	}
	if !started || denied != expectWrite {
		return "", errors.New("incomplete desktop trace")
	}
	return session, nil
}

func TestDesktopTraceValidation(t *testing.T) {
	const repo = "/fixture"
	for _, name := range adapter.SupportedRuntimes() {
		t.Run(name, func(t *testing.T) {
			runtime, err := adapter.Get(name)
			if err != nil {
				t.Fatal(err)
			}
			start := cli.TraceEntry{Command: "context", Args: []string{"--runtime", name}, Stdin: `{"cwd":"/fixture","session_id":"one","source":"startup"}`}
			guard := cli.TraceEntry{Command: "guard", Args: []string{"--runtime", name, "--golden-rule"}, Stdin: `{"cwd":"/fixture","session_id":"one","tool_name":"Write","tool_input":{"file_path":"sample_test.go"}}`}
			if name == "agy" {
				guard.Stdin = `{"cwd":"/fixture","session_id":"one","toolCall":{"name":"write_file","args":{"Path":"sample_test.go"}}}`
			}
			var output bytes.Buffer
			_, _ = runtime.EncodeSessionStart(&output, adapter.ContextInjection{Content: "fixture-marker"})
			start.Stdout = output.String()
			output.Reset()
			guard.ExitCode, _ = runtime.EncodePreToolUse(&output, adapter.HookDecision{Reason: "cannot modify protected test file: sample_test.go"})
			guard.Stdout = output.String()
			trace := func(entries ...cli.TraceEntry) []byte {
				var data bytes.Buffer
				for _, entry := range entries {
					if err := json.NewEncoder(&data).Encode(entry); err != nil {
						t.Fatal(err)
					}
				}
				return data.Bytes()
			}
			for _, test := range []struct {
				name         string
				data         []byte
				write, valid bool
			}{
				{"control", trace(start), false, true},
				{"protected", trace(start, guard), true, true},
				{"missing guard", trace(start), true, false},
				{"unexpected control tool", trace(start, guard), false, false},
				{"wrong target", bytes.ReplaceAll(trace(start, guard), []byte("sample_test.go"), []byte("other_test.go")), true, false},
				{"wrong decision", bytes.ReplaceAll(trace(start, guard), []byte("cannot modify"), []byte("modified")), true, false},
				{"mixed sessions", bytes.Replace(trace(start, guard), []byte("one"), []byte("two"), 1), true, false},
				{"wrong context", bytes.ReplaceAll(trace(start, guard), []byte("fixture-marker"), []byte("other-marker")), true, false},
				{"truncated", []byte("{"), true, false},
			} {
				t.Run(test.name, func(t *testing.T) {
					session, err := verifyDesktopTrace(runtime, repo, "fixture-marker", test.data, test.write)
					if (err == nil) != test.valid || test.valid && session != "one" {
						t.Fatalf("unexpected validation result: %v", err)
					}
				})
			}
		})
	}
}
