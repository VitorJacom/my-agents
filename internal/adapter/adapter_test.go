package adapter

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type errReader struct{}

func (errReader) Read([]byte) (int, error) {
	return 0, errors.New("read failed")
}

type errWriter struct{}

func (errWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

func openFixture(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("open fixture %s: %v", name, err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestGetAndSupportedRuntimes(t *testing.T) {
	want := []string{"agy", "codex"}
	if got := SupportedRuntimes(); !reflect.DeepEqual(got, want) {
		t.Fatalf("SupportedRuntimes() = %v, want %v", got, want)
	}

	cases := []struct {
		input    string
		wantName string
		wantErr  error
	}{
		{input: "agy", wantName: "agy"},
		{input: "  AGY \n", wantName: "agy"},
		{input: "codex", wantName: "codex"},
		{input: "\tCoDeX ", wantName: "codex"},
		{input: "", wantErr: ErrUnsupportedRuntime},
		{input: "claude", wantErr: ErrUnsupportedRuntime},
	}

	for _, tc := range cases {
		a, err := Get(tc.input)
		if tc.wantErr != nil {
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Get(%q) error = %v, want %v", tc.input, err, tc.wantErr)
			}
			continue
		}
		if err != nil {
			t.Fatalf("Get(%q) unexpected error: %v", tc.input, err)
		}
		if a.Name() != tc.wantName {
			t.Fatalf("Get(%q).Name() = %q, want %q", tc.input, a.Name(), tc.wantName)
		}
	}
}

func TestResolveWorkspaceDir(t *testing.T) {
	cases := []struct {
		name     string
		input    SessionStartInput
		fallback string
		want     string
	}{
		{
			name:     "prefers CWD",
			input:    SessionStartInput{CWD: " /repo/cwd ", WorkspacePaths: []string{"/repo/ws"}},
			fallback: "/fallback",
			want:     "/repo/cwd",
		},
		{
			name:     "falls back to first non-empty workspace path",
			input:    SessionStartInput{CWD: "  ", WorkspacePaths: []string{"", "  ", " /repo/ws "}},
			fallback: "/fallback",
			want:     "/repo/ws",
		},
		{
			name:     "falls back to fallback arg",
			input:    SessionStartInput{CWD: "", WorkspacePaths: []string{" "}},
			fallback: "/fallback",
			want:     "/fallback",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveWorkspaceDir(tc.input, tc.fallback); got != tc.want {
				t.Fatalf("ResolveWorkspaceDir() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAGYDecodePreToolUse(t *testing.T) {
	a := &AGYAdapter{}

	t.Run("safe fixture", func(t *testing.T) {
		got, err := a.DecodePreToolUse(openFixture(t, "agy_pre_tool_use_safe.json"))
		if err != nil {
			t.Fatalf("DecodePreToolUse error: %v", err)
		}
		want := PreToolUseInput{
			ToolName: "run_command",
			Command:  "go test -race ./internal/adapter",
			CWD:      "/workspace/my-agents",
		}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("danger fixture", func(t *testing.T) {
		got, err := a.DecodePreToolUse(openFixture(t, "agy_pre_tool_use_danger.json"))
		if err != nil {
			t.Fatalf("DecodePreToolUse error: %v", err)
		}
		if got.Command != "git push --force origin main" {
			t.Fatalf("got command %q, want %q", got.Command, "git push --force origin main")
		}
	})

	t.Run("fallback to args.command and workspacePaths", func(t *testing.T) {
		raw := `{"hookEventName":"PreToolUse","workspacePaths":["","/ws/fallback"],"toolCall":{"name":"run_command","args":{"command":"ls -la"}}}`
		got, err := a.DecodePreToolUse(strings.NewReader(raw))
		if err != nil {
			t.Fatalf("DecodePreToolUse error: %v", err)
		}
		if got.Command != "ls -la" || got.CWD != "/ws/fallback" {
			t.Fatalf("got %+v, want command 'ls -la' and cwd '/ws/fallback'", got)
		}
	})

	t.Run("invalid payloads", func(t *testing.T) {
		badInputs := []struct {
			name string
			r    any
		}{
			{"nil reader", nil},
			{"read error", errReader{}},
			{"empty", strings.NewReader("")},
			{"whitespace", strings.NewReader("   \n\t ")},
			{"invalid json", strings.NewReader("{not-json")},
			{"missing command", strings.NewReader(`{"hookEventName":"PreToolUse","toolCall":{"name":"run_command","args":{}}}`)},
		}
		for _, tc := range badInputs {
			t.Run(tc.name, func(t *testing.T) {
				var err error
				if tc.r == nil {
					_, err = a.DecodePreToolUse(nil)
				} else {
					_, err = a.DecodePreToolUse(tc.r.(interface{ Read([]byte) (int, error) }))
				}
				if !errors.Is(err, ErrInvalidPayload) {
					t.Fatalf("got err %v, want %v", err, ErrInvalidPayload)
				}
			})
		}
	})
}

func TestAGYEncodePreToolUse(t *testing.T) {
	a := &AGYAdapter{}

	t.Run("allow", func(t *testing.T) {
		var buf bytes.Buffer
		code, err := a.EncodePreToolUse(&buf, HookDecision{Allowed: true})
		if err != nil {
			t.Fatalf("EncodePreToolUse error: %v", err)
		}
		if code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if buf.String() != "{\"decision\":\"allow\"}\n" {
			t.Fatalf("output = %q, want %q", buf.String(), "{\"decision\":\"allow\"}\n")
		}
	})

	t.Run("deny combinations", func(t *testing.T) {
		cases := []struct {
			name       string
			decision   HookDecision
			wantReason string
		}{
			{
				name:       "reason and hint",
				decision:   HookDecision{Allowed: false, Rule: "no-force-push", Reason: "force push blocked", Hint: "use a feature branch"},
				wantReason: "force push blocked — use a feature branch",
			},
			{
				name:       "reason only",
				decision:   HookDecision{Allowed: false, Reason: "dangerous rm"},
				wantReason: "dangerous rm",
			},
			{
				name:       "hint only",
				decision:   HookDecision{Allowed: false, Hint: "check path"},
				wantReason: "blocked by aidd guard — check path",
			},
			{
				name:       "default reason",
				decision:   HookDecision{Allowed: false},
				wantReason: "blocked by aidd guard",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var buf bytes.Buffer
				code, err := a.EncodePreToolUse(&buf, tc.decision)
				if err != nil {
					t.Fatalf("EncodePreToolUse error: %v", err)
				}
				if code != 0 {
					t.Fatalf("AGY deny exit code = %d, want 0", code)
				}
				var decoded map[string]string
				if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
					t.Fatalf("invalid JSON %q: %v", buf.String(), err)
				}
				if decoded["decision"] != "deny" || decoded["reason"] != tc.wantReason {
					t.Fatalf("got %v, want decision=deny reason=%q", decoded, tc.wantReason)
				}
			})
		}
	})

	t.Run("writer errors", func(t *testing.T) {
		if _, err := a.EncodePreToolUse(nil, HookDecision{Allowed: true}); err == nil {
			t.Fatal("expected error for nil writer")
		}
		if _, err := a.EncodePreToolUse(errWriter{}, HookDecision{Allowed: false}); err == nil {
			t.Fatal("expected error for failing writer")
		}
	})
}

func TestAGYSessionStart(t *testing.T) {
	a := &AGYAdapter{}

	t.Run("decode fixture", func(t *testing.T) {
		got, err := a.DecodeSessionStart(openFixture(t, "agy_session_start.json"))
		if err != nil {
			t.Fatalf("DecodeSessionStart error: %v", err)
		}
		want := SessionStartInput{
			CWD:            "/workspace/my-agents",
			WorkspacePaths: []string{"/workspace/my-agents", "/workspace/other"},
			Source:         "SessionStart",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("decode explicit source", func(t *testing.T) {
		got, err := a.DecodeSessionStart(strings.NewReader(`{"cwd":"/ws","source":"resume","hookEventName":"SessionStart"}`))
		if err != nil {
			t.Fatalf("DecodeSessionStart error: %v", err)
		}
		if got.Source != "resume" {
			t.Fatalf("got source %q, want %q", got.Source, "resume")
		}
	})

	t.Run("decode errors", func(t *testing.T) {
		if _, err := a.DecodeSessionStart(nil); !errors.Is(err, ErrInvalidPayload) {
			t.Fatalf("nil reader: got %v, want %v", err, ErrInvalidPayload)
		}
		if _, err := a.DecodeSessionStart(strings.NewReader("")); !errors.Is(err, ErrInvalidPayload) {
			t.Fatalf("empty reader: got %v, want %v", err, ErrInvalidPayload)
		}
		if _, err := a.DecodeSessionStart(strings.NewReader("{bad")); !errors.Is(err, ErrInvalidPayload) {
			t.Fatalf("bad json: got %v, want %v", err, ErrInvalidPayload)
		}
	})

	t.Run("encode with content", func(t *testing.T) {
		var buf bytes.Buffer
		code, err := a.EncodeSessionStart(&buf, ContextInjection{Content: "Project rules & context"})
		if err != nil {
			t.Fatalf("EncodeSessionStart error: %v", err)
		}
		if code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		want := "{\"injectSteps\":[{\"systemMessage\":{\"systemMessage\":\"Project rules & context\"}}]}\n"
		if buf.String() != want {
			t.Fatalf("output = %q, want %q", buf.String(), want)
		}
	})

	t.Run("encode empty content", func(t *testing.T) {
		var buf bytes.Buffer
		code, err := a.EncodeSessionStart(&buf, ContextInjection{Content: "   "})
		if err != nil {
			t.Fatalf("EncodeSessionStart error: %v", err)
		}
		if code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if buf.String() != "{}\n" {
			t.Fatalf("output = %q, want %q", buf.String(), "{}\n")
		}
	})

	t.Run("encode writer errors", func(t *testing.T) {
		if _, err := a.EncodeSessionStart(errWriter{}, ContextInjection{Content: ""}); err == nil {
			t.Fatal("expected error for failing writer with empty content")
		}
		if _, err := a.EncodeSessionStart(errWriter{}, ContextInjection{Content: "ctx"}); err == nil {
			t.Fatal("expected error for failing writer with content")
		}
	})
}

func TestCodexDecodePreToolUse(t *testing.T) {
	c := &CodexAdapter{}

	t.Run("safe fixture", func(t *testing.T) {
		got, err := c.DecodePreToolUse(openFixture(t, "codex_pre_tool_use_safe.json"))
		if err != nil {
			t.Fatalf("DecodePreToolUse error: %v", err)
		}
		want := PreToolUseInput{
			ToolName: "Bash",
			Command:  "go test -race ./internal/adapter",
			CWD:      "/workspace/my-agents",
		}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("danger fixture", func(t *testing.T) {
		got, err := c.DecodePreToolUse(openFixture(t, "codex_pre_tool_use_danger.json"))
		if err != nil {
			t.Fatalf("DecodePreToolUse error: %v", err)
		}
		if got.Command != "rm -rf /" {
			t.Fatalf("got command %q, want %q", got.Command, "rm -rf /")
		}
	})

	t.Run("invalid payloads", func(t *testing.T) {
		if _, err := c.DecodePreToolUse(nil); !errors.Is(err, ErrInvalidPayload) {
			t.Fatalf("nil reader: got %v, want %v", err, ErrInvalidPayload)
		}
		if _, err := c.DecodePreToolUse(strings.NewReader("")); !errors.Is(err, ErrInvalidPayload) {
			t.Fatalf("empty: got %v, want %v", err, ErrInvalidPayload)
		}
		if _, err := c.DecodePreToolUse(strings.NewReader("{bad")); !errors.Is(err, ErrInvalidPayload) {
			t.Fatalf("bad json: got %v, want %v", err, ErrInvalidPayload)
		}
		if _, err := c.DecodePreToolUse(strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"  "}}`)); !errors.Is(err, ErrInvalidPayload) {
			t.Fatalf("empty command: got %v, want %v", err, ErrInvalidPayload)
		}
	})
}

func TestCodexEncodePreToolUse(t *testing.T) {
	c := &CodexAdapter{}

	t.Run("allow writes nothing and exits 0", func(t *testing.T) {
		var buf bytes.Buffer
		code, err := c.EncodePreToolUse(&buf, HookDecision{Allowed: true})
		if err != nil {
			t.Fatalf("EncodePreToolUse error: %v", err)
		}
		if code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if buf.Len() != 0 {
			t.Fatalf("expected empty stdout, got %q", buf.String())
		}
	})

	t.Run("deny writes block json and exits 2", func(t *testing.T) {
		var buf bytes.Buffer
		code, err := c.EncodePreToolUse(&buf, HookDecision{
			Allowed: false,
			Reason:  "destructive command blocked",
			Hint:    "avoid rm -rf /",
		})
		if err != nil {
			t.Fatalf("EncodePreToolUse error: %v", err)
		}
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		var decoded map[string]string
		if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
			t.Fatalf("invalid JSON %q: %v", buf.String(), err)
		}
		if decoded["decision"] != "block" || decoded["reason"] != "destructive command blocked — avoid rm -rf /" {
			t.Fatalf("got %v, want decision=block with combined reason", decoded)
		}
	})

	t.Run("deny writer error returns exit 2 and error", func(t *testing.T) {
		code, err := c.EncodePreToolUse(errWriter{}, HookDecision{Allowed: false})
		if err == nil {
			t.Fatal("expected error for failing writer")
		}
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
	})
}

func TestCodexSessionStart(t *testing.T) {
	c := &CodexAdapter{}

	t.Run("decode fixture", func(t *testing.T) {
		got, err := c.DecodeSessionStart(openFixture(t, "codex_session_start.json"))
		if err != nil {
			t.Fatalf("DecodeSessionStart error: %v", err)
		}
		want := SessionStartInput{
			CWD:    "/workspace/my-agents",
			Source: "startup",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("decode errors", func(t *testing.T) {
		if _, err := c.DecodeSessionStart(nil); !errors.Is(err, ErrInvalidPayload) {
			t.Fatalf("nil reader: got %v, want %v", err, ErrInvalidPayload)
		}
		if _, err := c.DecodeSessionStart(strings.NewReader("")); !errors.Is(err, ErrInvalidPayload) {
			t.Fatalf("empty: got %v, want %v", err, ErrInvalidPayload)
		}
		if _, err := c.DecodeSessionStart(strings.NewReader("{bad")); !errors.Is(err, ErrInvalidPayload) {
			t.Fatalf("bad json: got %v, want %v", err, ErrInvalidPayload)
		}
	})

	t.Run("encode with content", func(t *testing.T) {
		var buf bytes.Buffer
		code, err := c.EncodeSessionStart(&buf, ContextInjection{Content: "Harness context"})
		if err != nil {
			t.Fatalf("EncodeSessionStart error: %v", err)
		}
		if code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		want := "{\"hookSpecificOutput\":{\"hookEventName\":\"SessionStart\",\"additionalContext\":\"Harness context\"}}\n"
		if buf.String() != want {
			t.Fatalf("output = %q, want %q", buf.String(), want)
		}
	})

	t.Run("encode empty content", func(t *testing.T) {
		var buf bytes.Buffer
		code, err := c.EncodeSessionStart(&buf, ContextInjection{Content: ""})
		if err != nil {
			t.Fatalf("EncodeSessionStart error: %v", err)
		}
		if code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if buf.String() != "{}\n" {
			t.Fatalf("output = %q, want %q", buf.String(), "{}\n")
		}
	})

	t.Run("encode writer errors", func(t *testing.T) {
		if _, err := c.EncodeSessionStart(errWriter{}, ContextInjection{Content: ""}); err == nil {
			t.Fatal("expected error for failing writer with empty content")
		}
		if _, err := c.EncodeSessionStart(errWriter{}, ContextInjection{Content: "ctx"}); err == nil {
			t.Fatal("expected error for failing writer with content")
		}
	})
}
