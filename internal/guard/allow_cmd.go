package guard

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/VitorJacom/my-agents/internal/audit"
)

// lookPath is injectable for deterministic unit tests.
var lookPath = exec.LookPath

type allowCmdOutput struct {
	Allowed  bool     `json:"allowed"`
	Binary   string   `json:"binary"`
	Config   string   `json:"config"`
	Added    bool     `json:"added"`
	Commands []string `json:"commands,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// RunAllowCmdCLI executes `mya allow-cmd [--repo <dir>] [--json] <binary>`.
// It validates the executable name against forbiddenAllowCommands and $PATH,
// then idempotently adds it to .mya.json allowed_commands.
func RunAllowCmdCLI(ctx context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	started := time.Now()
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	fs := flag.NewFlagSet("allow-cmd", flag.ContinueOnError)
	fs.SetOutput(stderr)

	repoDir := fs.String("repo", ".", "Repository directory containing .mya.json")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")

	if err := fs.Parse(args); err != nil {
		return ExitCodeBlocked
	}

	effectiveRepo := *repoDir
	if resolved, err := workflowRepositoryRoot(ctx, *repoDir, DefaultTimeout); err == nil && strings.TrimSpace(resolved) != "" {
		effectiveRepo = resolved
	}

	remaining := fs.Args()
	if len(remaining) != 1 {
		msg := "usage: mya allow-cmd [--repo <dir>] [--json] <binary>"
		return emitAllowCmdError(effectiveRepo, "", msg, *asJSON, stdout, stderr, started)
	}

	binary := strings.TrimSpace(remaining[0])
	if binary == "" {
		return emitAllowCmdError(effectiveRepo, binary, "binary name cannot be empty", *asJSON, stdout, stderr, started)
	}
	if strings.ContainsAny(binary, `/\`) {
		return emitAllowCmdError(effectiveRepo, binary, fmt.Sprintf("binary %q must be a base name without path separators", binary), *asJSON, stdout, stderr, started)
	}
	if _, forbidden := forbiddenAllowedCommands[strings.ToLower(binary)]; forbidden {
		return emitAllowCmdError(effectiveRepo, binary, fmt.Sprintf("binary %q is forbidden in allowed_commands", binary), *asJSON, stdout, stderr, started)
	}
	if _, err := lookPath(binary); err != nil {
		return emitAllowCmdError(effectiveRepo, binary, fmt.Sprintf("binary %q not found on PATH", binary), *asJSON, stdout, stderr, started)
	}

	unlock, lockErr := acquireProjectConfigLock(effectiveRepo)
	if lockErr != nil {
		return emitAllowCmdError(effectiveRepo, binary, lockErr.Error(), *asJSON, stdout, stderr, started)
	}
	defer unlock()

	cfg, _, err := LoadProjectConfig(effectiveRepo)
	if err != nil {
		return emitAllowCmdError(effectiveRepo, binary, err.Error(), *asJSON, stdout, stderr, started)
	}

	seen := make(map[string]struct{}, len(cfg.AllowedCommands)+1)
	for _, existing := range cfg.AllowedCommands {
		trimmed := strings.TrimSpace(existing)
		if trimmed != "" {
			seen[trimmed] = struct{}{}
		}
	}
	_, alreadyPresent := seen[binary]
	seen[binary] = struct{}{}

	merged := make([]string, 0, len(seen))
	for cmd := range seen {
		merged = append(merged, cmd)
	}
	sort.Strings(merged)
	cfg.AllowedCommands = merged

	cfgPath := filepath.Join(effectiveRepo, ProjectConfigFilename)
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return emitAllowCmdError(effectiveRepo, binary, fmt.Sprintf("failed encoding %s: %v", ProjectConfigFilename, err), *asJSON, stdout, stderr, started)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(cfgPath, raw, 0o644); err != nil {
		return emitAllowCmdError(effectiveRepo, binary, fmt.Sprintf("failed writing %s: %v", ProjectConfigFilename, err), *asJSON, stdout, stderr, started)
	}

	added := !alreadyPresent
	reason := fmt.Sprintf("added %q to allowed_commands", binary)
	if alreadyPresent {
		reason = fmt.Sprintf("%q already present in allowed_commands", binary)
	}
	audit.Record(effectiveRepo, cfg.AuditLog, audit.Entry{
		Event:      "guard",
		Runtime:    "cli",
		CWD:        effectiveRepo,
		ToolName:   "allow-cmd",
		Target:     binary,
		Decision:   "allow",
		Category:   "workflow",
		Rule:       "allow-cmd",
		Reason:     reason,
		DurationMS: time.Since(started).Milliseconds(),
	})

	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(allowCmdOutput{
			Allowed:  true,
			Binary:   binary,
			Config:   cfgPath,
			Added:    added,
			Commands: merged,
		})
		return ExitCodeOK
	}
	fmt.Fprintf(stdout, "PASS [allow-cmd]: %s (%s)\n", reason, cfgPath)
	return ExitCodeOK
}

// acquireProjectConfigLock acquires an exclusive advisory lock file at
// <repoRoot>/.mya/.config.lock using O_CREATE|O_EXCL (portable stdlib-only).
func acquireProjectConfigLock(repoRoot string) (func(), error) {
	lockDir := filepath.Join(repoRoot, ".mya")
	if err := os.MkdirAll(lockDir, 0o755); err != nil {
		return nil, fmt.Errorf("failed creating lock directory: %w", err)
	}
	lockPath := filepath.Join(lockDir, ".config.lock")
	deadline := time.Now().Add(5 * time.Second)
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			return func() {
				_ = os.Remove(lockPath)
			}, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("failed acquiring config lock: %w", err)
		}
		if info, statErr := os.Stat(lockPath); statErr == nil && time.Since(info.ModTime()) > 30*time.Second {
			stalePath := fmt.Sprintf("%s.stale.%d.%d", lockPath, os.Getpid(), time.Now().UnixNano())
			if renameErr := os.Rename(lockPath, stalePath); renameErr == nil {
				_ = os.Remove(stalePath)
			}
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("timed out waiting for config lock %s", lockPath)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func emitAllowCmdError(repoDir, binary, msg string, asJSON bool, stdout, stderr io.Writer, started time.Time) int {
	audit.Record(repoDir, audit.LoadRepoAuditLog(repoDir), audit.Entry{
		Event:      "guard",
		Runtime:    "cli",
		CWD:        repoDir,
		ToolName:   "allow-cmd",
		Target:     binary,
		Decision:   "block",
		Category:   "workflow",
		Rule:       "allow-cmd",
		Reason:     msg,
		DurationMS: time.Since(started).Milliseconds(),
	})
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(allowCmdOutput{
			Allowed: false,
			Binary:  binary,
			Error:   msg,
		})
	} else {
		fmt.Fprintf(stderr, "FAIL [allow-cmd]: %s\n", msg)
	}
	return ExitCodeBlocked
}
