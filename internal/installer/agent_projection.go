package installer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// managedNonEssentialCodexAgents lists the mya-managed Codex agent TOMLs
// removed when projecting under the "lean" delegation profile.
var managedNonEssentialCodexAgents = []string{
	"planner.toml",
	"quality-engineer.toml",
	"researcher.toml",
	"software-architect.toml",
}

// copyCodexAgentFiles projects canonical Markdown agent definitions into the
// TOML format consumed by Codex. Markdown remains the source of truth.
func copyCodexAgentFiles(srcFS fs.FS, targetDir string, dryRun bool, profiles ...RuntimeProfileConfig) ([]string, error) {
	profile := RuntimeProfileConfig{
		Profile: DelegationProfileStandard,
		Budget:  BudgetTierBalanced,
	}
	if len(profiles) > 0 {
		profile = profiles[0]
	}
	entries, err := fs.ReadDir(srcFS, "agents")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("installer: read agents directory for Codex projection: %w", err)
	}

	var updated []string
	seen := make(map[string]string)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		source := path.Join("agents", name, "agent.md")
		data, err := fs.ReadFile(srcFS, source)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("installer: read %q for Codex projection: %w", source, err)
		}
		if !strings.HasPrefix(strings.TrimSpace(string(data)), "---\n") {
			continue // Legacy Markdown definitions are retained but not projected.
		}
		metadata, body, err := parseAgentMarkdown(data)
		if err != nil {
			return nil, fmt.Errorf("installer: parse %q for Codex projection: %w", source, err)
		}
		if metadata["subagent"] != "true" {
			continue
		}
		id := strings.TrimSpace(metadata["name"])
		description := strings.TrimSpace(metadata["description"])
		if !validProjectedAgentID(id) || description == "" {
			return nil, fmt.Errorf("installer: %q requires name and description for Codex projection", source)
		}
		if previous, ok := seen[id]; ok {
			return nil, fmt.Errorf("installer: agent %q is defined by both %q and %q", id, previous, source)
		}
		seen[id] = source
		if !profile.ShouldProjectAgent(id) {
			continue
		}
		var sb strings.Builder
		sb.WriteString("name = " + strconv.Quote(id) + "\n")
		sb.WriteString("description = " + strconv.Quote(description) + "\n")
		sb.WriteString("sandbox_mode = " + strconv.Quote(profile.SandboxModeFor(id)) + "\n")
		sb.WriteString("model_reasoning_effort = " + strconv.Quote(profile.ReasoningEffortFor(id)) + "\n")
		if model := profile.ModelFor(id); model != "" {
			sb.WriteString("model = " + strconv.Quote(model) + "\n")
		}
		sb.WriteString("developer_instructions = " + strconv.Quote(strings.TrimSpace(body)) + "\n")
		switch id {
		case "planner", "researcher", "reviewer", "software-architect":
			sb.WriteString("\n[features]\n" +
				"shell_tool = false\n" +
				"apps = false\n" +
				"plugins = false\n" +
				"request_permissions_tool = false\n")
		}
		destination := filepath.Join(targetDir, "agents", id+".toml")
		if !dryRun {
			if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
				return nil, fmt.Errorf("installer: create directory for %q: %w", destination, err)
			}
			if err := os.WriteFile(destination, []byte(sb.String()), 0o644); err != nil {
				return nil, fmt.Errorf("installer: write %q: %w", destination, err)
			}
		}
		updated = append(updated, filepath.ToSlash(filepath.Join("agents", id+".toml")))
	}
	if profile.Profile == DelegationProfileLean && !dryRun {
		for _, stale := range managedNonEssentialCodexAgents {
			stalePath := filepath.Join(targetDir, "agents", stale)
			if err := os.Remove(stalePath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("installer: remove stale lean agent %q: %w", stalePath, err)
			}
		}
	}
	return updated, nil
}

func validProjectedAgentID(id string) bool {
	if id == "" || id[0] == '-' || id[len(id)-1] == '-' {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

func parseAgentMarkdown(data []byte) (map[string]string, string, error) {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return nil, "", errors.New("missing YAML frontmatter")
	}
	metadata := make(map[string]string)
	end := -1
	skipList := false
	for i := 1; i < len(lines); i++ {
		rawLine := lines[i]
		line := strings.TrimSpace(rawLine)
		if line == "---" {
			end = i
			break
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if rawLine != line {
			continue // Ignore nested YAML such as block tools lists.
		}
		if skipList && strings.HasPrefix(line, "- ") {
			continue // Ignore unindented list items under a skipped AGY key.
		}
		skipList = false
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			return nil, "", fmt.Errorf("invalid frontmatter field %q", line)
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if key == "mainAgent" || key == "tools" {
			// AGY-only frontmatter; omit from Codex TOML projection.
			skipList = key == "tools" && value == ""
			continue
		}
		metadata[key] = strings.Trim(value, "\"'")
	}
	if end < 0 {
		return nil, "", errors.New("unterminated YAML frontmatter")
	}
	body := strings.TrimSpace(strings.Join(lines[end+1:], "\n"))
	if body == "" {
		return nil, "", errors.New("agent instructions are empty")
	}
	return metadata, body, nil
}
