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
func RunAllowCmdCLI(_ context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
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

	remaining := fs.Args()
	if len(remaining) != 1 {
		msg := "usage: mya allow-cmd [--repo <dir>] [--json] <binary>"
		return emitAllowCmdError(*repoDir, "", msg, *asJSON, stdout, stderr, started)
	}

	binary := strings.TrimSpace(remaining[0])
	if binary == "" {
		return emitAllowCmdError(*repoDir, binary, "binary name cannot be empty", *asJSON, stdout, stderr, started)
	}
	if strings.ContainsAny(binary, `/\`) {
		return emitAllowCmdError(*repoDir, binary, fmt.Sprintf("binary %q must be a base name without path separators", binary), *asJSON, stdout, stderr, started)
	}
	if _, forbidden := forbiddenAllowedCommands[strings.ToLower(binary)]; forbidden {
		return emitAllowCmdError(*repoDir, binary, fmt.Sprintf("binary %q is forbidden in allowed_commands", binary), *asJSON, stdout, stderr, started)
	}
	if _, err := lookPath(binary); err != nil {
		return emitAllowCmdError(*repoDir, binary, fmt.Sprintf("binary %q not found on PATH", binary), *asJSON, stdout, stderr, started)
	}

	cfg, _, err := LoadProjectConfig(*repoDir)
	if err != nil {
		return emitAllowCmdError(*repoDir, binary, err.Error(), *asJSON, stdout, stderr, started)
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

	cfgPath := filepath.Join(*repoDir, ProjectConfigFilename)
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return emitAllowCmdError(*repoDir, binary, fmt.Sprintf("failed encoding %s: %v", ProjectConfigFilename, err), *asJSON, stdout, stderr, started)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(cfgPath, raw, 0o644); err != nil {
		return emitAllowCmdError(*repoDir, binary, fmt.Sprintf("failed writing %s: %v", ProjectConfigFilename, err), *asJSON, stdout, stderr, started)
	}

	added := !alreadyPresent
	reason := fmt.Sprintf("added %q to allowed_commands", binary)
	if alreadyPresent {
		reason = fmt.Sprintf("%q already present in allowed_commands", binary)
	}
	audit.Record(*repoDir, cfg.AuditLog, audit.Entry{
		Event:      "guard",
		Runtime:    "cli",
		CWD:        *repoDir,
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
