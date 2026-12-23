package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DefaultMaxLines is the maximum number of lines kept inline before spilling to a .raw file.
	DefaultMaxLines = 40
	// DefaultMaxBytes is the maximum byte length kept inline before spilling to a .raw file.
	DefaultMaxBytes = 4096

	spillHeadLines = 15
	spillTailLines = 15
)

// SpillOutput keeps short output inline and writes verbose output (> DefaultMaxLines
// or > DefaultMaxBytes) untouched to <repoDir>/.mya/logs/<prefix>-<timestamp>.raw,
// falling back to os.TempDir() if the repo log directory is unwritable.
func SpillOutput(repoDir, prefix, raw string) (summary string, rawPath string) {
	lines := strings.Split(raw, "\n")
	if len(lines) <= DefaultMaxLines && len(raw) <= DefaultMaxBytes {
		return raw, ""
	}

	safePrefix := strings.TrimSpace(prefix)
	if safePrefix == "" {
		safePrefix = "gate"
	}
	filename := fmt.Sprintf("%s-%s.raw", safePrefix, time.Now().UTC().Format("20060102T150405.000000000Z"))

	rawPath = writeSpillFile(repoDir, filename, raw)
	if rawPath == "" {
		return raw, ""
	}
	summary = buildSpillSummary(raw, lines, rawPath)
	return summary, rawPath
}

func writeSpillFile(repoDir, filename, content string) string {
	candidates := make([]string, 0, 2)
	if strings.TrimSpace(repoDir) != "" {
		candidates = append(candidates, filepath.Join(repoDir, ".mya", "logs"))
	}
	candidates = append(candidates, os.TempDir())

	for _, dir := range candidates {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			continue
		}
		path := filepath.Join(dir, filename)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			continue
		}
		return path
	}
	return ""
}

func buildSpillSummary(raw string, lines []string, rawPath string) string {
	if len(lines) > spillHeadLines+spillTailLines {
		omitted := len(lines) - spillHeadLines - spillTailLines
		head := strings.Join(lines[:spillHeadLines], "\n")
		tail := strings.Join(lines[len(lines)-spillTailLines:], "\n")
		marker := fmt.Sprintf("... (%d lines omitted; full output: %s) ...", omitted, rawPath)
		return head + "\n" + marker + "\n" + tail
	}

	// Single or few very long lines triggered by byte limit: truncate cleanly on UTF-8 rune boundaries.
	half := (DefaultMaxBytes - 256) / 2
	if half < 1 {
		half = 1
	}
	headEnd := half
	if headEnd > len(raw) {
		headEnd = len(raw)
	}
	for headEnd > 0 && !utf8.RuneStart(raw[headEnd]) && headEnd < len(raw) {
		headEnd--
	}

	tailStart := len(raw) - half
	if tailStart < headEnd {
		tailStart = headEnd
	}
	for tailStart < len(raw) && !utf8.RuneStart(raw[tailStart]) {
		tailStart++
	}

	omitted := tailStart - headEnd
	marker := fmt.Sprintf("\n... (%d bytes omitted; full output: %s) ...\n", omitted, rawPath)
	return raw[:headEnd] + marker + raw[tailStart:]
}
