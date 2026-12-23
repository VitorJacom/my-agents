package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	StatusPass = "pass"
	StatusWarn = "warn"
	StatusFail = "fail"
)

// CheckResult holds the outcome of a single read-only environment check.
type CheckResult struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
	FixCmd  string `json:"fix_cmd,omitempty"`
}

// Report aggregates all doctor check results.
type Report struct {
	OK     bool          `json:"ok"`
	Checks []CheckResult `json:"checks"`
}

// Options configures a doctor run.
type Options struct {
	RepoDir  string
	HomeDir  string
	LookPath func(file string) (string, error)
}

// Run executes all read-only health checks and returns the aggregated Report.
// Report.OK is true if and only if zero checks have StatusFail.
func Run(ctx context.Context, opts Options) Report {
	repoDir := opts.RepoDir
	if repoDir == "" {
		if wd, err := os.Getwd(); err == nil {
			repoDir = wd
		} else {
			repoDir = "."
		}
	}

	homeDir := opts.HomeDir
	if homeDir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			homeDir = h
		}
	}

	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}

	configRoot := repoDir
	if topOut, err := exec.CommandContext(ctx, "git", "-C", repoDir, "rev-parse", "--show-toplevel").Output(); err == nil {
		if trimmed := strings.TrimSpace(string(topOut)); trimmed != "" {
			configRoot = trimmed
		}
	}

	checks := []CheckResult{
		checkMyaBinary(lookPath),
		checkGitRepo(ctx, repoDir),
		checkProjectConfig(configRoot),
		checkRuntimeHooks(homeDir),
		checkProjectContext(configRoot),
	}

	ok := true
	for _, c := range checks {
		if c.Status == StatusFail {
			ok = false
			break
		}
	}

	return Report{OK: ok, Checks: checks}
}

func checkMyaBinary(lookPath func(string) (string, error)) CheckResult {
	if p, err := lookPath("mya"); err == nil && p != "" {
		return CheckResult{
			Name:    "mya-binary",
			Status:  StatusPass,
			Message: fmt.Sprintf("mya found on PATH (%s)", p),
		}
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		return CheckResult{
			Name:    "mya-binary",
			Status:  StatusWarn,
			Message: fmt.Sprintf("mya not found on PATH (running from %s)", exe),
			FixCmd:  "make build && go install ./cmd/mya",
		}
	}
	return CheckResult{
		Name:    "mya-binary",
		Status:  StatusFail,
		Message: "mya binary not found on PATH",
		FixCmd:  "make build && go install ./cmd/mya",
	}
}

func checkGitRepo(ctx context.Context, repoDir string) CheckResult {
	cmd := exec.CommandContext(ctx, "git", "-C", repoDir, "rev-parse", "--is-inside-work-tree")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil || strings.TrimSpace(stdout.String()) != "true" {
		return CheckResult{
			Name:    "git-repo",
			Status:  StatusFail,
			Message: fmt.Sprintf("%s is not a git repository", repoDir),
			FixCmd:  "git init",
		}
	}

	wtCmd := exec.CommandContext(ctx, "git", "-C", repoDir, "worktree", "list", "--porcelain")
	var wtOut bytes.Buffer
	wtCmd.Stdout = &wtOut
	if err := wtCmd.Run(); err == nil {
		prunable := 0
		for _, line := range strings.Split(wtOut.String(), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "prunable") {
				prunable++
			}
		}
		if prunable > 0 {
			return CheckResult{
				Name:    "git-repo",
				Status:  StatusWarn,
				Message: fmt.Sprintf("git repository ok, but %d prunable/stale worktree(s) detected", prunable),
				FixCmd:  "git worktree prune",
			}
		}
	}

	return CheckResult{
		Name:    "git-repo",
		Status:  StatusPass,
		Message: "git repository and worktrees look healthy",
	}
}

func checkProjectConfig(repoDir string) CheckResult {
	cfgPath := filepath.Join(repoDir, ".mya.json")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			return CheckResult{
				Name:    "project-config",
				Status:  StatusWarn,
				Message: ".mya.json not found in repository root",
				FixCmd:  "mya init",
			}
		}
		return CheckResult{
			Name:    "project-config",
			Status:  StatusFail,
			Message: fmt.Sprintf("unable to read .mya.json: %v", err),
			FixCmd:  "check permissions on .mya.json",
		}
	}

	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil || obj == nil {
		return CheckResult{
			Name:    "project-config",
			Status:  StatusFail,
			Message: fmt.Sprintf("invalid JSON in .mya.json: %v", err),
			FixCmd:  "fix invalid JSON in .mya.json",
		}
	}

	return CheckResult{
		Name:    "project-config",
		Status:  StatusPass,
		Message: ".mya.json is valid JSON",
	}
}

func checkRuntimeHooks(homeDir string) CheckResult {
	if homeDir == "" {
		return CheckResult{
			Name:    "runtime-hooks",
			Status:  StatusWarn,
			Message: "unable to determine home directory to inspect runtime hooks",
			FixCmd:  "mya install",
		}
	}

	var found []string
	agyPath := filepath.Join(homeDir, ".gemini", "config", "plugins", "my-agents", "hooks.json")
	if info, err := os.Stat(agyPath); err == nil && !info.IsDir() {
		found = append(found, "AGY")
	}
	codexPath := filepath.Join(homeDir, ".codex", "hooks.json")
	if info, err := os.Stat(codexPath); err == nil && !info.IsDir() {
		found = append(found, "Codex")
	}

	if len(found) == 0 {
		return CheckResult{
			Name:    "runtime-hooks",
			Status:  StatusWarn,
			Message: "no AGY or Codex hooks.json found",
			FixCmd:  "mya install",
		}
	}

	return CheckResult{
		Name:    "runtime-hooks",
		Status:  StatusPass,
		Message: fmt.Sprintf("runtime hooks installed for: %s", strings.Join(found, ", ")),
	}
}

func checkProjectContext(repoDir string) CheckResult {
	ctxPath := filepath.Join(repoDir, "PROJECT_CONTEXT.md")
	info, err := os.Stat(ctxPath)
	if err != nil {
		if os.IsNotExist(err) {
			return CheckResult{
				Name:    "project-context",
				Status:  StatusWarn,
				Message: "PROJECT_CONTEXT.md not found in repository root",
				FixCmd:  "mya init",
			}
		}
		return CheckResult{
			Name:    "project-context",
			Status:  StatusFail,
			Message: fmt.Sprintf("unable to stat PROJECT_CONTEXT.md: %v", err),
			FixCmd:  "check permissions on PROJECT_CONTEXT.md",
		}
	}
	if info.IsDir() {
		return CheckResult{
			Name:    "project-context",
			Status:  StatusFail,
			Message: "PROJECT_CONTEXT.md is a directory, expected a file",
			FixCmd:  "mya init",
		}
	}
	return CheckResult{
		Name:    "project-context",
		Status:  StatusPass,
		Message: "PROJECT_CONTEXT.md present",
	}
}
