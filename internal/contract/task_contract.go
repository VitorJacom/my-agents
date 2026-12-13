package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
)

// ErrInvalidTaskContract indicates a structural or policy error in a JSON task contract.
var ErrInvalidTaskContract = errors.New("contract: invalid task contract")

// TaskContract represents the structured JSON manifest for a task/wave consumed by the gate.
// All fields are optional to preserve backward compatibility with legacy contracts.
type TaskContract struct {
	TaskID                  string   `json:"task_id,omitempty"`
	TargetFiles             []string `json:"target_files,omitempty"`
	Replaces                []string `json:"replaces,omitempty"`
	AllowedNamingExceptions []string `json:"allowed_naming_exceptions,omitempty"`
	Entrypoints             []string `json:"entrypoints,omitempty"`
	PublicOutputs           []string `json:"public_outputs,omitempty"`
	DocExempt               bool     `json:"doc_exempt,omitempty"`
	TrackedDocs             []string `json:"tracked_docs,omitempty"`
}

// ParseTaskContract parses and validates a JSON task contract from raw bytes.
func ParseTaskContract(data []byte) (TaskContract, error) {
	var tc TaskContract
	if err := json.Unmarshal(data, &tc); err != nil {
		return TaskContract{}, fmt.Errorf("%w: %v", ErrInvalidTaskContract, err)
	}

	tc.TaskID = strings.TrimSpace(tc.TaskID)
	tc.TargetFiles = normalizePaths(tc.TargetFiles)
	tc.Entrypoints = normalizePaths(tc.Entrypoints)

	cleanedReplaces := make([]string, 0, len(tc.Replaces))
	for _, item := range tc.Replaces {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if IsFileReference(trimmed) {
			trimmed = normalizeRelPath(trimmed)
		}
		cleanedReplaces = append(cleanedReplaces, trimmed)
	}
	tc.Replaces = cleanedReplaces

	cleanedExceptions := make([]string, 0, len(tc.AllowedNamingExceptions))
	for _, exc := range tc.AllowedNamingExceptions {
		trimmed := strings.TrimSpace(exc)
		if trimmed == "" {
			continue
		}
		if strings.ContainsAny(trimmed, "*?[") {
			return TaskContract{}, fmt.Errorf("%w: allowed_naming_exceptions entry %q must be an exact relative path without wildcards", ErrInvalidTaskContract, exc)
		}
		cleanedExceptions = append(cleanedExceptions, normalizeRelPath(trimmed))
	}
	tc.AllowedNamingExceptions = cleanedExceptions

	cleanedOutputs := make([]string, 0, len(tc.PublicOutputs))
	for _, sym := range tc.PublicOutputs {
		if trimmed := strings.TrimSpace(sym); trimmed != "" {
			cleanedOutputs = append(cleanedOutputs, trimmed)
		}
	}
	tc.PublicOutputs = cleanedOutputs

	cleanedTrackedDocs := make([]string, 0, len(tc.TrackedDocs))
	for _, raw := range tc.TrackedDocs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if !isSafeRelativeDocPath(trimmed) {
			return TaskContract{}, fmt.Errorf("%w: tracked_docs entry %q must be a safe relative path", ErrInvalidTaskContract, raw)
		}
		norm := normalizeRelPath(trimmed)
		if norm == "" || strings.HasPrefix(norm, "/") || norm == ".." || strings.HasPrefix(norm, "../") {
			return TaskContract{}, fmt.Errorf("%w: tracked_docs entry %q must be a safe relative path", ErrInvalidTaskContract, raw)
		}
		cleanedTrackedDocs = append(cleanedTrackedDocs, norm)
	}
	tc.TrackedDocs = cleanedTrackedDocs

	return tc, nil
}

// LoadTaskContract reads, parses, and validates a JSON task contract file from disk.
func LoadTaskContract(filePath string) (TaskContract, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return TaskContract{}, fmt.Errorf("contract: failed reading %q: %w", filePath, err)
	}
	return ParseTaskContract(data)
}

// IsFileReference reports whether a replaces entry refers to a file path rather than a public symbol.
func IsFileReference(entry string) bool {
	return strings.Contains(entry, "/") || strings.Contains(entry, `\`) || strings.Contains(entry, ".")
}

func normalizePaths(items []string) []string {
	out := make([]string, 0, len(items))
	for _, raw := range items {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		out = append(out, normalizeRelPath(trimmed))
	}
	return out
}

func normalizeRelPath(p string) string {
	slash := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	slash = strings.TrimPrefix(slash, "./")
	cleaned := path.Clean(slash)
	if cleaned == "." {
		return ""
	}
	return cleaned
}

func isSafeRelativeDocPath(raw string) bool {
	if strings.Contains(raw, "..") {
		return false
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) {
		return false
	}
	if len(raw) >= 2 && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z')) && raw[1] == ':' {
		return false
	}
	if strings.ContainsAny(raw, "*?[") {
		return false
	}
	return true
}
