package adapter

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// CodexAdapter translates OpenAI Codex CLI snake_case JSON hook payloads and responses.
type CodexAdapter struct{}

// Name returns the canonical runtime identifier for Codex.
func (c *CodexAdapter) Name() string {
	return "codex"
}

type codexPreToolUsePayload struct {
	ToolName  string         `json:"tool_name"`
	ToolInput codexToolInput `json:"tool_input"`
	CWD       string         `json:"cwd"`
	Model     string         `json:"model"`
	SessionID string         `json:"session_id"`
	TurnID    string         `json:"turn_id"`
}

type codexToolInput struct {
	Command     string   `json:"command"`
	Path        string   `json:"path"`
	FilePath    string   `json:"file_path"`
	TargetFile  string   `json:"target_file"`
	TargetFiles []string `json:"target_files"`
}

var applyPatchFilePattern = regexp.MustCompile(`(?m)^\*\*\* (?:(?:Update|Add|Delete) File|Move to): (.+?)\s*$`)

type codexPreToolUseResponse struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

type codexSessionStartPayload struct {
	Source        string `json:"source"`
	Model         string `json:"model"`
	CWD           string `json:"cwd"`
	SessionID     string `json:"session_id"`
	HookEventName string `json:"hook_event_name"`
}

type codexSessionStartResponse struct {
	HookSpecificOutput codexHookSpecificOutput `json:"hookSpecificOutput"`
}

type codexHookSpecificOutput struct {
	HookEventName     string `json:"hookEventName"`
	AdditionalContext string `json:"additionalContext"`
}

// DecodePreToolUse decodes a Codex PreToolUse JSON payload into PreToolUseInput.
func (c *CodexAdapter) DecodePreToolUse(r io.Reader) (PreToolUseInput, error) {
	data, err := readPayload(r)
	if err != nil {
		return PreToolUseInput{}, err
	}

	var payload codexPreToolUsePayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return PreToolUseInput{}, fmt.Errorf("%w: %v", ErrInvalidPayload, err)
	}

	cmd := strings.TrimSpace(payload.ToolInput.Command)

	var targetPaths []string
	for _, candidate := range []string{
		payload.ToolInput.Path,
		payload.ToolInput.FilePath,
		payload.ToolInput.TargetFile,
	} {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			targetPaths = append(targetPaths, trimmed)
		}
	}
	for _, candidate := range payload.ToolInput.TargetFiles {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			targetPaths = append(targetPaths, trimmed)
		}
	}
	if strings.EqualFold(strings.TrimSpace(payload.ToolName), "apply_patch") {
		for _, match := range applyPatchFilePattern.FindAllStringSubmatch(cmd, -1) {
			if len(match) == 2 {
				if trimmed := strings.TrimSpace(match[1]); trimmed != "" {
					targetPaths = append(targetPaths, trimmed)
				}
			}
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

	toolName := strings.TrimSpace(payload.ToolName)
	if cmd == "" && targetPath == "" && (toolName == "" || isShellOrWriteTool(toolName)) {
		return PreToolUseInput{}, fmt.Errorf("%w: missing command or target path in tool_input", ErrInvalidPayload)
	}

	return PreToolUseInput{
		ToolName:    toolName,
		Command:     cmd,
		TargetPath:  targetPath,
		TargetPaths: targetPathList,
		CWD:         strings.TrimSpace(payload.CWD),
		SessionID:   strings.TrimSpace(payload.SessionID),
	}, nil
}

func isShellOrWriteTool(toolName string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "bash", "run_command",
		"write_file", "edit_file", "replace_file_content", "write_to_file", "multi_replace_file_content",
		"apply_patch", "edit", "write", "notebookedit", "multiedit":
		return true
	default:
		return false
	}
}

// EncodePreToolUse encodes a HookDecision for Codex.
// When allowed, writes nothing and returns exit code 0.
// When denied, writes a block decision JSON and returns exit code 2.
func (c *CodexAdapter) EncodePreToolUse(w io.Writer, decision HookDecision) (int, error) {
	if decision.Allowed {
		return 0, nil
	}

	resp := codexPreToolUseResponse{
		Decision: "block",
		Reason:   formatDenyReason(decision),
	}
	if err := writeJSONLine(w, resp); err != nil {
		return 2, err
	}
	return 2, nil
}

// DecodeSessionStart decodes a Codex SessionStart JSON payload into SessionStartInput.
func (c *CodexAdapter) DecodeSessionStart(r io.Reader) (SessionStartInput, error) {
	data, err := readPayload(r)
	if err != nil {
		return SessionStartInput{}, err
	}

	var payload codexSessionStartPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return SessionStartInput{}, fmt.Errorf("%w: %v", ErrInvalidPayload, err)
	}

	return SessionStartInput{
		CWD:    strings.TrimSpace(payload.CWD),
		Source: strings.TrimSpace(payload.Source),
	}, nil
}

// EncodeSessionStart encodes ContextInjection as a Codex hookSpecificOutput JSON response.
func (c *CodexAdapter) EncodeSessionStart(w io.Writer, injection ContextInjection) (int, error) {
	if strings.TrimSpace(injection.Content) == "" {
		if err := writeJSONLine(w, struct{}{}); err != nil {
			return 0, err
		}
		return 0, nil
	}

	resp := codexSessionStartResponse{
		HookSpecificOutput: codexHookSpecificOutput{
			HookEventName:     "SessionStart",
			AdditionalContext: injection.Content,
		},
	}
	if err := writeJSONLine(w, resp); err != nil {
		return 0, err
	}
	return 0, nil
}
