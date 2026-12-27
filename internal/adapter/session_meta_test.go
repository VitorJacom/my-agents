package adapter

import (
	"errors"
	"strings"
	"testing"
)

func TestDecodePreToolUseWithMeta(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		adp         RuntimeAdapter
		payload     string
		wantSession string
		wantTurn    string
		wantCmd     string
		wantErr     bool
	}{
		{
			name:        "agy snake_case session_id and turn_id",
			adp:         &AGYAdapter{},
			payload:     `{"cwd":"/repo","session_id":"agy-sess-1","turn_id":"turn-1","toolCall":{"name":"run_command","args":{"CommandLine":"go test ./..."}}}`,
			wantSession: "agy-sess-1",
			wantTurn:    "turn-1",
			wantCmd:     "go test ./...",
		},
		{
			name:        "agy camelCase conversationId and turnId",
			adp:         &AGYAdapter{},
			payload:     `{"cwd":"/repo","conversationId":"agy-conv-2","turnId":"turn-2","toolCall":{"name":"run_command","args":{"CommandLine":"git status"}}}`,
			wantSession: "agy-conv-2",
			wantTurn:    "turn-2",
			wantCmd:     "git status",
		},
		{
			name:        "codex snake_case session_id and turn_id",
			adp:         &CodexAdapter{},
			payload:     `{"cwd":"/repo","session_id":"codex-sess-1","turn_id":"turn-3","tool_name":"Bash","tool_input":{"command":"go vet ./..."}}`,
			wantSession: "codex-sess-1",
			wantTurn:    "turn-3",
			wantCmd:     "go vet ./...",
		},
		{
			name:        "codex camelCase sessionId and turnId",
			adp:         &CodexAdapter{},
			payload:     `{"cwd":"/repo","sessionId":"codex-sess-2","turnId":"turn-4","tool_name":"Bash","tool_input":{"command":"go test ./..."}}`,
			wantSession: "codex-sess-2",
			wantTurn:    "turn-4",
			wantCmd:     "go test ./...",
		},
		{
			name:    "nil adapter fails closed",
			adp:     nil,
			payload: `{"cwd":"/repo"}`,
			wantErr: true,
		},
		{
			name:    "empty payload fails closed",
			adp:     &AGYAdapter{},
			payload: "   ",
			wantErr: true,
		},
		{
			name:    "invalid json fails closed",
			adp:     &CodexAdapter{},
			payload: `{invalid`,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, meta, err := DecodePreToolUseWithMeta(tc.adp, strings.NewReader(tc.payload))
			if tc.wantErr {
				if !errors.Is(err, ErrInvalidPayload) {
					t.Fatalf("expected ErrInvalidPayload, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("DecodePreToolUseWithMeta error: %v", err)
			}
			if got.Command != tc.wantCmd {
				t.Fatalf("Command = %q, want %q", got.Command, tc.wantCmd)
			}
			if got.SessionID != tc.wantSession || meta.SessionID != tc.wantSession {
				t.Fatalf("SessionID mismatch: input=%q meta=%q want=%q", got.SessionID, meta.SessionID, tc.wantSession)
			}
			if got.TurnID != tc.wantTurn || meta.TurnID != tc.wantTurn {
				t.Fatalf("TurnID mismatch: input=%q meta=%q want=%q", got.TurnID, meta.TurnID, tc.wantTurn)
			}
		})
	}
}

func TestDecodeSessionStartWithMeta(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		adp         RuntimeAdapter
		payload     string
		wantSession string
		wantTurn    string
		wantCWD     string
		wantErr     bool
	}{
		{
			name:        "agy snake_case session_id and turn_id",
			adp:         &AGYAdapter{},
			payload:     `{"cwd":"/repo","source":"startup","session_id":"agy-start-1","turn_id":"t-1"}`,
			wantSession: "agy-start-1",
			wantTurn:    "t-1",
			wantCWD:     "/repo",
		},
		{
			name:        "agy camelCase sessionId and turnId",
			adp:         &AGYAdapter{},
			payload:     `{"cwd":"/repo","source":"resume","sessionId":"agy-start-2","turnId":"t-2"}`,
			wantSession: "agy-start-2",
			wantTurn:    "t-2",
			wantCWD:     "/repo",
		},
		{
			name:        "codex snake_case session_id and turn_id",
			adp:         &CodexAdapter{},
			payload:     `{"cwd":"/repo","source":"startup","session_id":"codex-start-1","turn_id":"t-3"}`,
			wantSession: "codex-start-1",
			wantTurn:    "t-3",
			wantCWD:     "/repo",
		},
		{
			name:        "codex camelCase conversationId and turnId",
			adp:         &CodexAdapter{},
			payload:     `{"cwd":"/repo","source":"compact","conversationId":"codex-conv-2","turnId":"t-4"}`,
			wantSession: "codex-conv-2",
			wantTurn:    "t-4",
			wantCWD:     "/repo",
		},
		{
			name:    "nil adapter fails closed",
			adp:     nil,
			payload: `{"cwd":"/repo"}`,
			wantErr: true,
		},
		{
			name:    "empty payload fails closed",
			adp:     &CodexAdapter{},
			payload: "",
			wantErr: true,
		},
		{
			name:    "invalid json fails closed",
			adp:     &AGYAdapter{},
			payload: "{",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, meta, err := DecodeSessionStartWithMeta(tc.adp, strings.NewReader(tc.payload))
			if tc.wantErr {
				if !errors.Is(err, ErrInvalidPayload) {
					t.Fatalf("expected ErrInvalidPayload, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("DecodeSessionStartWithMeta error: %v", err)
			}
			if got.CWD != tc.wantCWD {
				t.Fatalf("CWD = %q, want %q", got.CWD, tc.wantCWD)
			}
			if got.SessionID != tc.wantSession || meta.SessionID != tc.wantSession {
				t.Fatalf("SessionID mismatch: input=%q meta=%q want=%q", got.SessionID, meta.SessionID, tc.wantSession)
			}
			if got.TurnID != tc.wantTurn || meta.TurnID != tc.wantTurn {
				t.Fatalf("TurnID mismatch: input=%q meta=%q want=%q", got.TurnID, meta.TurnID, tc.wantTurn)
			}
		})
	}
}
