package adapter

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// AGYAdapter translates Antigravity (AGY) protojson hook payloads and responses.
type AGYAdapter struct{}

// Name returns the canonical runtime identifier for AGY.
func (a *AGYAdapter) Name() string {
	return "agy"
}

type agyPreToolUsePayload struct {
	HookEventName  string      `json:"hookEventName"`
	CWD            string      `json:"cwd"`
	WorkspacePaths []string    `json:"workspacePaths"`
	SessionID      string      `json:"session_id"`
	SessionIDCamel string      `json:"sessionId"`
	ConversationID string      `json:"conversation_id"`
	ConvIDCamel    string      `json:"conversationId"`
	TurnID         string      `json:"turn_id"`
	TurnIDCamel    string      `json:"turnId"`
	ToolCall       agyToolCall `json:"toolCall"`
}

type agyToolCall struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args agyToolCallArgs `json:"args"`
}

type agyToolCallArgs struct {
	CommandLine string   `json:"CommandLine"`
	Command     string   `json:"command"`
	Path        string   `json:"Path"`
	TargetFile  string   `json:"TargetFile"`
	FilePath    string   `json:"file_path"`
	LowerPath   string   `json:"path"`
	TargetFiles []string `json:"target_files"`
}

type agyPreToolUseResponse struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
}

type agySessionStartPayload struct {
	HookEventName  string   `json:"hookEventName"`
	CWD            string   `json:"cwd"`
	WorkspacePaths []string `json:"workspacePaths"`
	Source         string   `json:"source"`
	SessionID      string   `json:"session_id"`
	SessionIDCamel string   `json:"sessionId"`
	ConversationID string   `json:"conversation_id"`
	ConvIDCamel    string   `json:"conversationId"`
	TurnID         string   `json:"turn_id"`
	TurnIDCamel    string   `json:"turnId"`
}

type agySessionStartResponse struct {
	InjectSteps []agyInjectStep `json:"injectSteps,omitempty"`
}

type agyInjectStep struct {
	SystemMessage *agySystemMessage `json:"systemMessage,omitempty"`
}

type agySystemMessage struct {
	SystemMessage string `json:"systemMessage"`
}

// DecodePreToolUse decodes an AGY PreToolUse protojson payload into PreToolUseInput.
func (a *AGYAdapter) DecodePreToolUse(r io.Reader) (PreToolUseInput, error) {
	data, err := readPayload(r)
	if err != nil {
		return PreToolUseInput{}, err
	}

	var payload agyPreToolUsePayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return PreToolUseInput{}, fmt.Errorf("%w: %v", ErrInvalidPayload, err)
	}

	cmd := strings.TrimSpace(payload.ToolCall.Args.CommandLine)
	if cmd == "" {
		cmd = strings.TrimSpace(payload.ToolCall.Args.Command)
	}

	var targetPaths []string
	for _, candidate := range []string{
		payload.ToolCall.Args.Path,
		payload.ToolCall.Args.TargetFile,
		payload.ToolCall.Args.FilePath,
		payload.ToolCall.Args.LowerPath,
	} {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			targetPaths = append(targetPaths, trimmed)
		}
	}
	for _, candidate := range payload.ToolCall.Args.TargetFiles {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			targetPaths = append(targetPaths, trimmed)
		}
	}
	targetPath := ""
	if len(targetPaths) > 0 {
		targetPath = targetPaths[0]
	}
	var targetPathList *TargetPathList
	if len(targetPaths) > 1 {
		paths := TargetPathList(targetPaths)
		targetPathList = &paths
	}

	toolName := strings.TrimSpace(payload.ToolCall.Name)
	if cmd == "" && targetPath == "" && (toolName == "" || isShellOrWriteTool(toolName)) {
		return PreToolUseInput{}, fmt.Errorf("%w: missing command or target path in toolCall.args", ErrInvalidPayload)
	}

	cwd := strings.TrimSpace(payload.CWD)
	if cwd == "" {
		for _, p := range payload.WorkspacePaths {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				cwd = trimmed
				break
			}
		}
	}

	return PreToolUseInput{
		ToolName:    toolName,
		Command:     cmd,
		TargetPath:  targetPath,
		TargetPaths: targetPathList,
		CWD:         cwd,
		SessionID:   firstNonEmpty(payload.SessionID, payload.SessionIDCamel, payload.ConversationID, payload.ConvIDCamel),
	}, nil
}

// EncodePreToolUse encodes a HookDecision as AGY protojson and returns exit code 0.
// AGY requires exit code 0 with a valid JSON decision to avoid fail-open behavior.
func (a *AGYAdapter) EncodePreToolUse(w io.Writer, decision HookDecision) (int, error) {
	resp := agyPreToolUseResponse{Decision: "allow"}
	if !decision.Allowed {
		resp.Decision = "deny"
		resp.Reason = formatDenyReason(decision)
	}
	if err := writeJSONLine(w, resp); err != nil {
		return 0, err
	}
	return 0, nil
}

// DecodeSessionStart decodes an AGY SessionStart protojson payload into SessionStartInput.
func (a *AGYAdapter) DecodeSessionStart(r io.Reader) (SessionStartInput, error) {
	data, err := readPayload(r)
	if err != nil {
		return SessionStartInput{}, err
	}

	var payload agySessionStartPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return SessionStartInput{}, fmt.Errorf("%w: %v", ErrInvalidPayload, err)
	}

	source := strings.TrimSpace(payload.Source)
	if source == "" {
		source = strings.TrimSpace(payload.HookEventName)
	}

	return SessionStartInput{
		CWD:            strings.TrimSpace(payload.CWD),
		WorkspacePaths: payload.WorkspacePaths,
		Source:         source,
		SessionID:      firstNonEmpty(payload.SessionID, payload.SessionIDCamel, payload.ConversationID, payload.ConvIDCamel),
	}, nil
}

// EncodeSessionStart encodes ContextInjection as an AGY injectSteps protojson response.
func (a *AGYAdapter) EncodeSessionStart(w io.Writer, injection ContextInjection) (int, error) {
	if strings.TrimSpace(injection.Content) == "" {
		if err := writeJSONLine(w, struct{}{}); err != nil {
			return 0, err
		}
		return 0, nil
	}

	resp := agySessionStartResponse{
		InjectSteps: []agyInjectStep{
			{
				SystemMessage: &agySystemMessage{
					SystemMessage: injection.Content,
				},
			},
		},
	}
	if err := writeJSONLine(w, resp); err != nil {
		return 0, err
	}
	return 0, nil
}
