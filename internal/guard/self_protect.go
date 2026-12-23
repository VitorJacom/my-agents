package guard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/VitorJacom/my-agents/internal/audit"
)

const (
	circuitBreakerThreshold = 3
	auditTailReadLimit      = 64 * 1024
)

var selfProtectMutatingCmds = map[string]bool{
	"rm":       true,
	"mv":       true,
	"cp":       true,
	"chmod":    true,
	"chown":    true,
	"chgrp":    true,
	"truncate": true,
	"touch":    true,
	"tee":      true,
	"ln":       true,
	"dd":       true,
	"install":  true,
	"unlink":   true,
	"shred":    true,
}

// canonicalizePathForProtect resolves symlinks for existing paths or the
// nearest existing ancestor so symlink indirection cannot bypass protection.
func canonicalizePathForProtect(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return filepath.Clean(trimmed)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	// Walk up until an existing ancestor is found, resolve it, and rejoin suffix.
	var suffix []string
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return filepath.Clean(resolved)
		}
	}
	return filepath.Clean(abs)
}

func expandUserHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return p
		}
		if p == "~" {
			return home
		}
		return filepath.Join(home, p[2:])
	}
	return p
}

// protectedHarnessRoots returns canonical absolute paths for installed harness
// binaries, configs, and plugin directories.
func protectedHarnessRoots() []string {
	var roots []string
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		roots = append(roots, canonicalizePathForProtect(exe))
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		roots = append(roots,
			canonicalizePathForProtect(filepath.Join(home, ".config", "mya")),
			canonicalizePathForProtect(filepath.Join(home, ".codex", "hooks.json")),
			canonicalizePathForProtect(filepath.Join(home, ".gemini", "config", "plugins", "my-agents")),
		)
	}
	return roots
}

func isPathUnderRoot(canonicalTarget, canonicalRoot string) bool {
	if canonicalTarget == "" || canonicalRoot == "" {
		return false
	}
	if canonicalTarget == canonicalRoot {
		return true
	}
	sep := string(filepath.Separator)
	return strings.HasPrefix(canonicalTarget, strings.TrimSuffix(canonicalRoot, sep)+sep)
}

func isProtectedHarnessPath(rawPath, workDir string) (bool, string) {
	trimmed := strings.TrimSpace(stripQuotes(rawPath))
	if trimmed == "" {
		return false, ""
	}
	expanded := expandUserHome(trimmed)
	if !filepath.IsAbs(expanded) && strings.TrimSpace(workDir) != "" {
		expanded = filepath.Join(workDir, expanded)
	}
	canonical := canonicalizePathForProtect(expanded)
	if canonical == "" {
		return false, ""
	}

	// Check installed binary and user-level harness config/hook/plugin paths.
	for _, root := range protectedHarnessRoots() {
		if isPathUnderRoot(canonical, root) {
			return true, fmt.Sprintf("protected harness path %q cannot be mutated", trimmed)
		}
	}

	// Check repo-level .mya.json and .mya/* state/audit files.
	slash := filepath.ToSlash(canonical)
	if filepath.Base(canonical) == ProjectConfigFilename {
		return true, "direct mutation of .mya.json is blocked; use 'mya allow-cmd <binary>'"
	}
	if strings.Contains(slash, "/.mya/audit.jsonl") ||
		strings.Contains(slash, "/.mya/workflows/") && (strings.HasSuffix(slash, "/state.json") || strings.HasSuffix(slash, "/events.jsonl")) {
		return true, fmt.Sprintf("protected harness state/audit file %q cannot be mutated", trimmed)
	}
	return false, ""
}

// checkHarnessSelfProtectionWrite blocks file write tools targeting protected
// harness binaries, configs, hooks, plugins, .mya.json, or .mya/* state files.
func checkHarnessSelfProtectionWrite(targetPath, workDir string) Result {
	if blocked, reason := isProtectedHarnessPath(targetPath, workDir); blocked {
		return Result{
			Allowed: false,
			Rule:    "harness-self-protect",
			Reason:  reason,
			Hint:    "do not modify harness binaries, configs, hooks, audit logs, or workflow state directly",
		}
	}
	return Result{Allowed: true, Rule: "harness-self-protect"}
}

// checkHarnessSelfProtection blocks shell commands that attempt to mutate
// protected harness paths or run `mya audit clear`.
func checkHarnessSelfProtection(command, workDir string) Result {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return Result{Allowed: true, Rule: "harness-self-protect"}
	}

	segments := segmentSplitPattern.Split(trimmed, -1)
	for _, seg := range segments {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			continue
		}

		// Block `mya audit clear` when invoked via agent/guard.
		if isAgentAuditClear(fields) {
			return Result{
				Allowed: false,
				Rule:    "harness-self-protect",
				Reason:  "agent invocation of 'mya audit clear' is forbidden",
				Hint:    "audit logs are tamper-protected; only a human running in a direct terminal may clear them",
			}
		}

		// Check shell output redirection (> / >>) targeting protected paths.
		for i, tok := range fields {
			clean := stripQuotes(tok)
			if (clean == ">" || clean == ">>" || clean == "1>" || clean == "1>>") && i+1 < len(fields) {
				if blocked, reason := isProtectedHarnessPath(fields[i+1], workDir); blocked {
					return Result{
						Allowed: false,
						Rule:    "harness-self-protect",
						Reason:  reason,
						Hint:    "do not redirect output into protected harness paths",
					}
				}
			}
		}

		// Skip env assignments and wrapper prefixes to find the command binary.
		idx := 0
		for idx < len(fields) {
			tok := stripQuotes(fields[idx])
			if strings.Contains(tok, "=") && !strings.HasPrefix(tok, "-") {
				idx++
				continue
			}
			if rmWrapperTokens[strings.ToLower(tok)] {
				idx++
				for idx < len(fields) && strings.HasPrefix(fields[idx], "-") {
					idx++
				}
				continue
			}
			break
		}
		if idx >= len(fields) {
			continue
		}
		cmdBase := strings.ToLower(filepath.Base(stripQuotes(fields[idx])))
		args := fields[idx+1:]

		isMutating := selfProtectMutatingCmds[cmdBase]
		if !isMutating && (cmdBase == "sed" || cmdBase == "perl") {
			for _, a := range args {
				if strings.HasPrefix(a, "-i") {
					isMutating = true
					break
				}
			}
		}
		if !isMutating {
			continue
		}

		for _, a := range args {
			if strings.HasPrefix(a, "-") {
				continue
			}
			if blocked, reason := isProtectedHarnessPath(a, workDir); blocked {
				return Result{
					Allowed: false,
					Rule:    "harness-self-protect",
					Reason:  reason,
					Hint:    "do not mutate protected harness binaries, configs, hooks, audit logs, or workflow state",
				}
			}
		}
	}

	return Result{Allowed: true, Rule: "harness-self-protect"}
}

func isAgentAuditClear(fields []string) bool {
	if len(fields) < 3 {
		return false
	}
	base := strings.ToLower(filepath.Base(stripQuotes(fields[0])))
	if base != "mya" {
		return false
	}
	return strings.EqualFold(stripQuotes(fields[1]), "audit") && strings.EqualFold(stripQuotes(fields[2]), "clear")
}

// maybeAppendCircuitBreakerHint reads a bounded tail of .mya/audit.jsonl and
// appends a deterministic circuit-breaker hint when the session accumulates
// >= circuitBreakerThreshold consecutive blocks.
func maybeAppendCircuitBreakerHint(repoDir, sessionID string, res Result) Result {
	if res.Allowed || strings.TrimSpace(sessionID) == "" {
		return res
	}
	consecutive := countRecentConsecutiveBlocks(repoDir, sessionID) + 1
	if consecutive < circuitBreakerThreshold {
		return res
	}
	cbHint := fmt.Sprintf("repeated deterministic block (attempt %d): stop retrying workarounds and report this block to the user", consecutive)
	if res.Hint == "" {
		res.Hint = cbHint
	} else if !strings.Contains(res.Hint, "repeated deterministic block") {
		res.Hint = res.Hint + "; " + cbHint
	}
	return res
}

func countRecentConsecutiveBlocks(repoDir, sessionID string) int {
	logPath := filepath.Join(repoDir, ".mya", "audit.jsonl")
	f, err := os.Open(logPath)
	if err != nil {
		return 0
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return 0
	}

	offset := info.Size() - auditTailReadLimit
	if offset < 0 {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return 0
	}
	data, err := io.ReadAll(io.LimitReader(f, auditTailReadLimit))
	if err != nil || len(data) == 0 {
		return 0
	}

	lines := bytes.Split(data, []byte("\n"))
	count := 0
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		var entry audit.Entry
		if err := json.Unmarshal(line, &entry); err != nil {
			continue
		}
		if entry.SessionID != sessionID {
			continue
		}
		if entry.Decision == "block" {
			count++
		} else {
			break
		}
	}
	return count
}
