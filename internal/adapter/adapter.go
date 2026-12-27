package adapter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

var (
	// ErrUnsupportedRuntime is returned when an unknown runtime adapter is requested.
	ErrUnsupportedRuntime = errors.New("adapter: unsupported runtime")
	// ErrInvalidPayload is returned when a hook payload is nil, empty, malformed, or missing required fields.
	ErrInvalidPayload = errors.New("adapter: invalid hook payload")
)

// PreToolUseInput is the normalized representation of a PreToolUse hook payload.
type PreToolUseInput struct {
	ToolName    string
	Command     string
	TargetPath  string
	TargetPaths *TargetPathList
	CWD         string
	SessionID   string
	TurnID      string
}

// SessionMeta holds optional session and turn identifiers extracted from raw hook payloads.
type SessionMeta struct {
	SessionID string
	TurnID    string
}

// ExtractSessionMeta extracts optional session_id, conversation_id, and turn_id
// identifiers from a raw runtime hook JSON payload.
func ExtractSessionMeta(data []byte) SessionMeta {
	if len(bytes.TrimSpace(data)) == 0 {
		return SessionMeta{}
	}
	var payload struct {
		SessionID      string `json:"session_id"`
		SessionIDCamel string `json:"sessionId"`
		ConversationID string `json:"conversation_id"`
		ConvIDCamel    string `json:"conversationId"`
		TurnID         string `json:"turn_id"`
		TurnIDCamel    string `json:"turnId"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return SessionMeta{}
	}
	sessionID := firstNonEmpty(payload.SessionID, payload.SessionIDCamel, payload.ConversationID, payload.ConvIDCamel)
	turnID := firstNonEmpty(payload.TurnID, payload.TurnIDCamel)
	return SessionMeta{SessionID: sessionID, TurnID: turnID}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// TargetPathList preserves PreToolUseInput's comparability for adapter tests
// while carrying every file touched by a multi-file edit operation.
type TargetPathList []string

// HookDecision is the runtime-agnostic guard decision returned by the harness.
type HookDecision struct {
	Allowed bool
	Rule    string
	Reason  string
	Hint    string
}

// SessionStartInput is the normalized representation of a SessionStart hook payload.
type SessionStartInput struct {
	CWD            string
	WorkspacePaths []string
	Source         string
	SessionID      string
	TurnID         string
}

// ContextInjection carries project context to inject at SessionStart.
type ContextInjection struct {
	Content string
}

// RuntimeAdapter translates between a specific AI runtime's hook protocol
// and the harness's normalized types.
type RuntimeAdapter interface {
	Name() string
	DecodePreToolUse(r io.Reader) (PreToolUseInput, error)
	EncodePreToolUse(w io.Writer, decision HookDecision) (int, error)
	DecodeSessionStart(r io.Reader) (SessionStartInput, error)
	EncodeSessionStart(w io.Writer, injection ContextInjection) (int, error)
}

// Get returns the RuntimeAdapter for the given runtime name (case-insensitive, trimmed).
func Get(runtimeName string) (RuntimeAdapter, error) {
	switch strings.ToLower(strings.TrimSpace(runtimeName)) {
	case "agy":
		return &AGYAdapter{}, nil
	case "codex":
		return &CodexAdapter{}, nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedRuntime, runtimeName)
	}
}

// SupportedRuntimes returns the sorted list of supported runtime adapter names.
func SupportedRuntimes() []string {
	return []string{"agy", "codex"}
}

// DecodePreToolUseWithMeta buffers the hook payload once, decodes it through adp,
// and merges extracted session/turn metadata into both the input and SessionMeta.
func DecodePreToolUseWithMeta(adp RuntimeAdapter, r io.Reader) (PreToolUseInput, SessionMeta, error) {
	if adp == nil {
		return PreToolUseInput{}, SessionMeta{}, fmt.Errorf("%w: nil runtime adapter", ErrInvalidPayload)
	}
	data, err := readPayload(r)
	if err != nil {
		return PreToolUseInput{}, SessionMeta{}, err
	}
	input, err := adp.DecodePreToolUse(bytes.NewReader(data))
	if err != nil {
		return PreToolUseInput{}, SessionMeta{}, err
	}
	meta := ExtractSessionMeta(data)
	sessionID := firstNonEmpty(input.SessionID, meta.SessionID)
	turnID := firstNonEmpty(input.TurnID, meta.TurnID)
	input.SessionID = sessionID
	input.TurnID = turnID
	meta.SessionID = sessionID
	meta.TurnID = turnID
	return input, meta, nil
}

// DecodeSessionStartWithMeta buffers the hook payload once, decodes it through adp,
// and merges extracted session/turn metadata into both the input and SessionMeta.
func DecodeSessionStartWithMeta(adp RuntimeAdapter, r io.Reader) (SessionStartInput, SessionMeta, error) {
	if adp == nil {
		return SessionStartInput{}, SessionMeta{}, fmt.Errorf("%w: nil runtime adapter", ErrInvalidPayload)
	}
	data, err := readPayload(r)
	if err != nil {
		return SessionStartInput{}, SessionMeta{}, err
	}
	input, err := adp.DecodeSessionStart(bytes.NewReader(data))
	if err != nil {
		return SessionStartInput{}, SessionMeta{}, err
	}
	meta := ExtractSessionMeta(data)
	sessionID := firstNonEmpty(input.SessionID, meta.SessionID)
	turnID := firstNonEmpty(input.TurnID, meta.TurnID)
	input.SessionID = sessionID
	input.TurnID = turnID
	meta.SessionID = sessionID
	meta.TurnID = turnID
	return input, meta, nil
}

// ResolveWorkspaceDir returns the trimmed input.CWD if non-empty, otherwise
// the first non-empty entry from input.WorkspacePaths, otherwise fallback.
func ResolveWorkspaceDir(input SessionStartInput, fallback string) string {
	if cwd := strings.TrimSpace(input.CWD); cwd != "" {
		return cwd
	}
	for _, p := range input.WorkspacePaths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			return trimmed
		}
	}
	return fallback
}

func readPayload(r io.Reader) ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil reader", ErrInvalidPayload)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPayload, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("%w: empty payload", ErrInvalidPayload)
	}
	return data, nil
}

func formatDenyReason(decision HookDecision) string {
	reason := strings.TrimSpace(decision.Reason)
	hint := strings.TrimSpace(decision.Hint)
	switch {
	case reason != "" && hint != "":
		return reason + " — " + hint
	case reason != "":
		return reason
	case hint != "":
		return "blocked by mya guard — " + hint
	default:
		return "blocked by mya guard"
	}
}

func writeJSONLine(w io.Writer, v any) error {
	if w == nil {
		return errors.New("adapter: nil writer")
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
