package installer

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	rulesStart = "<!-- mya:begin -->"
	rulesEnd   = "<!-- mya:end -->"
)

func runtimeRulesNote(runtime string) string {
	switch strings.ToLower(strings.TrimSpace(runtime)) {
	case "codex":
		return "## Runtime Guidance (Codex)\n" +
			"- Keep simple reads, searches, and planning in the main context to avoid unnecessary subagent fan-out.\n" +
			"- Reserve subagents for independent review or disjoint parallel worktrees."
	case "agy":
		return "## Runtime Guidance (AGY)\n" +
			"- Use `flash_lite`/`flash` for bounded reads and reviews, and `pro` for complex architecture or implementation work.\n" +
			"- Use `workspace=\"branch\"` only for disjoint parallel Bolts."
	default:
		return ""
	}
}

func projectedRulesBody(runtime, canonical string) string {
	note := runtimeRulesNote(runtime)
	if note == "" {
		return canonical
	}
	trimmed := strings.TrimRight(strings.ReplaceAll(canonical, "\r\n", "\n"), "\n")
	if trimmed == "" {
		return note + "\n"
	}
	return trimmed + "\n\n" + note + "\n"
}

func installRules(src fs.FS, target string, dryRun bool, report *InstallReport) error {
	const canonical = "rules/AGENTS.md"
	data, err := fs.ReadFile(src, canonical)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("installer: read %q: %w", canonical, err)
	}
	if info, err := os.Lstat(target); err == nil && !info.IsDir() {
		return fmt.Errorf("installer: unsafe rules target %q", target)
	}
	dir := filepath.Join(target, "rules")
	if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
		return fmt.Errorf("installer: unsafe rules directory %q", dir)
	}
	legacy := filepath.Join(target, canonical)
	if report.Runtime == "agy" && filepath.Base(target) == ".agents" {
		old, _, err := readRules(legacy)
		if err != nil {
			return err
		}
		// AGY workspace rules require frontmatter. Keep unmarked legacy files
		// intact unless they are an exact copy of the current canonical rules.
		removeLegacy := old != nil && bytes.Equal(old, data)
		if old != nil {
			content := strings.TrimSpace(string(old))
			content = strings.TrimSpace(strings.TrimPrefix(content, "\ufeff"))
			if strings.HasPrefix(content, "---") || strings.Contains(content, rulesStart) || strings.Contains(content, rulesEnd) {
				return fmt.Errorf("installer: conflicting workspace rules %q: review and relocate the legacy file before reinstalling", legacy)
			}
		}
		const workspace = "rules/my-agents.md"
		dst := filepath.Join(target, workspace)
		existing, _, err := readRules(dst)
		if err != nil {
			return err
		}
		const header = "---\ntrigger: always_on\n---\n"
		if existing != nil {
			normalized := bytes.ReplaceAll(existing, []byte("\r\n"), []byte("\n"))
			if !bytes.HasPrefix(normalized, []byte(header+rulesStart+"\n")) || !bytes.HasSuffix(normalized, []byte("\n"+rulesEnd+"\n")) {
				return fmt.Errorf("installer: conflicting workspace rules %q", dst)
			}
		}
		body, err := mergeRules(string(existing), projectedRulesBody(report.Runtime, string(data)))
		if err != nil {
			return err
		}
		if existing == nil {
			body = header + body
		}
		if err := writeRules(dst, []byte(body), dryRun); err != nil {
			return err
		}
		if removeLegacy && !dryRun {
			current, _, err := readRules(legacy)
			if err != nil {
				return err
			}
			if !bytes.Equal(current, old) {
				return fmt.Errorf("installer: workspace rules %q changed during installation", legacy)
			}
			if err := os.Remove(legacy); err != nil {
				return err
			}
		}
		report.UpdatedFiles = append(report.UpdatedFiles, workspace)
		return nil
	}
	if report.Runtime == "codex" {
		override := filepath.Join(target, "AGENTS.override.md")
		if _, err := os.Lstat(override); err == nil {
			return fmt.Errorf("installer: conflicting override %q", override)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("installer: check conflicting override %q: %w", override, err)
		}
		dst := filepath.Join(target, "AGENTS.md")
		old, _, err := readRules(dst)
		if err != nil {
			return err
		}
		merged, err := mergeRules(string(old), projectedRulesBody(report.Runtime, string(data)))
		if err != nil {
			return err
		}
		if _, _, err := readRules(legacy); err != nil {
			return err
		}
		if err := writeRules(dst, []byte(merged), dryRun); err != nil {
			return err
		}
		report.UpdatedFiles = append(report.UpdatedFiles, "AGENTS.md")
	}
	if err := writeRules(legacy, data, dryRun); err != nil {
		return err
	}
	report.UpdatedFiles = append(report.UpdatedFiles, canonical)
	return nil
}

func mergeRules(old, body string) (string, error) {
	eol := "\n"
	if strings.Contains(old, "\r\n") {
		eol = "\r\n"
	}
	body = strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", eol)
	block := rulesStart + eol + strings.TrimRight(body, "\r\n") + eol + rulesEnd
	if strings.Contains(body, rulesStart) || strings.Contains(body, rulesEnd) {
		return "", errors.New("installer: unexpected managed markers in canonical rules")
	}
	start, end := strings.Index(old, rulesStart), strings.Index(old, rulesEnd)
	if start == -1 && end == -1 {
		if old != "" && !strings.HasSuffix(old, "\n") {
			old += eol
		}
		return old + block + eol, nil
	}
	if start < 0 || end <= start || strings.Count(old, rulesStart) != 1 || strings.Count(old, rulesEnd) != 1 {
		return "", errors.New("installer: invalid managed AGENTS.md markers")
	}
	for _, marker := range []string{rulesStart, rulesEnd} {
		pos := strings.Index(old, marker)
		tail := old[pos+len(marker):]
		if (pos > 0 && old[pos-1] != '\n') || (tail != "" && !strings.HasPrefix(tail, "\n") && !strings.HasPrefix(tail, "\r\n")) {
			return "", errors.New("installer: invalid managed AGENTS.md marker line")
		}
	}
	return old[:start] + block + old[end+len(rulesEnd):], nil
}

func readRules(path string) ([]byte, fs.FileMode, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0o644, nil
	}
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o222 == 0 {
		return nil, 0, fmt.Errorf("installer: unsafe or read-only rules file %q", path)
	}
	data, err := os.ReadFile(path)
	return data, info.Mode().Perm(), err
}

func writeRules(path string, data []byte, dryRun bool) error {
	old, mode, err := readRules(path)
	if err != nil || dryRun || bytes.Equal(old, data) {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".mya-rules-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Chmod(mode)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
