package ctxloader

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/VitorJacom/my-agents/internal/adapter"
	"github.com/VitorJacom/my-agents/internal/workflow"
)

const (
	// DefaultTimeout is the strict upper bound for git metadata commands.
	DefaultTimeout = 10 * time.Second
	// DefaultContextFile is the canonical project context markdown filename.
	DefaultContextFile = "PROJECT_CONTEXT.md"
	maxGitStatusLines  = 20
)

// Snapshot holds the static project context and live volatile git state.
type Snapshot struct {
	ContextFile     string            `json:"context_file,omitempty"`
	ContextBody     string            `json:"context_body,omitempty"`
	Branch          string            `json:"branch"`
	LastCommit      string            `json:"last_commit"`
	GitStatus       string            `json:"git_status"`
	SessionID       string            `json:"session_id,omitempty"`
	Runtime         string            `json:"runtime,omitempty"`
	ActiveWorkflows []WorkflowSummary `json:"active_workflows,omitempty"`
}

// WorkflowSummary is the small resumable slice shown at SessionStart.
type WorkflowSummary struct {
	ID                string `json:"id"`
	Intent            string `json:"intent"`
	Phase             string `json:"phase"`
	Stage             string `json:"stage"`
	Status            string `json:"status"`
	NextAction        string `json:"next_action"`
	PendingGate       string `json:"pending_gate,omitempty"`
	PendingSubject    string `json:"pending_subject,omitempty"`
	Runtime           string `json:"runtime,omitempty"`
	DelegationProfile string `json:"delegation_profile,omitempty"`
	OwnerSession      string `json:"owner_session,omitempty"`
}

// Collect reads PROJECT_CONTEXT.md (if present) and volatile git metadata from repoDir.
func Collect(ctx context.Context, repoDir string, timeout time.Duration) (Snapshot, error) {
	return collect(ctx, repoDir, timeout, true)
}

func collect(ctx context.Context, repoDir string, timeout time.Duration, includeContext bool) (Snapshot, error) {
	if strings.TrimSpace(repoDir) == "" {
		return Snapshot{}, errors.New("ctxloader: repo directory cannot be empty")
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	snap := Snapshot{
		Branch:     "unknown",
		LastCommit: "none",
		GitStatus:  "clean",
	}

	if includeContext {
		ctxPath := filepath.Join(repoDir, DefaultContextFile)
		if data, err := os.ReadFile(ctxPath); err == nil {
			snap.ContextFile = DefaultContextFile
			snap.ContextBody = strings.TrimSpace(string(data))
		}
	}

	if branch, err := runGit(ctx, repoDir, timeout, "branch", "--show-current"); err == nil && strings.TrimSpace(branch) != "" {
		snap.Branch = strings.TrimSpace(branch)
	}
	if commit, err := runGit(ctx, repoDir, timeout, "log", "-1", "--oneline"); err == nil && strings.TrimSpace(commit) != "" {
		snap.LastCommit = strings.TrimSpace(commit)
	}
	if status, err := runGit(ctx, repoDir, timeout, "status", "--short"); err == nil {
		trimmed := capGitStatus(status)
		if trimmed != "" {
			snap.GitStatus = trimmed
		}
	}
	engine, err := workflow.Open(repoDir)
	if err != nil {
		return Snapshot{}, fmt.Errorf("ctxloader: open workflow state: %w", err)
	}
	// Validate event history before filtering, including workflows with stale snapshots.
	states, err := engine.List()
	if err != nil {
		return Snapshot{}, fmt.Errorf("ctxloader: read workflow state: %w", err)
	}
	for _, state := range states {
		if state.Status.IsTerminal() {
			continue
		}
		summary := WorkflowSummary{
			ID:                state.ID,
			Intent:            summarizeIntent(state.Intent),
			Phase:             string(state.Phase),
			Stage:             string(state.Stage),
			Status:            string(state.Status),
			NextAction:        string(state.Stage),
			Runtime:           strings.TrimSpace(state.Runtime),
			DelegationProfile: strings.TrimSpace(string(state.DelegationProfile)),
			OwnerSession:      strings.TrimSpace(state.OwnerSession),
		}
		if state.PendingApproval != nil {
			summary.NextAction = "human approval: " + string(state.PendingApproval.Gate)
			summary.PendingGate = string(state.PendingApproval.Gate)
			summary.PendingSubject = state.PendingApproval.Subject
		}
		snap.ActiveWorkflows = append(snap.ActiveWorkflows, summary)
	}

	return snap, nil
}

func capGitStatus(status string) string {
	lines := strings.Split(strings.TrimRight(status, "\n"), "\n")
	if len(lines) <= maxGitStatusLines {
		return strings.TrimSpace(status)
	}
	return strings.Join(lines[:maxGitStatusLines], "\n") + fmt.Sprintf("\n+%d more", len(lines)-maxGitStatusLines)
}

func summarizeIntent(intent string) string {
	intent = strings.TrimSpace(intent)
	const limit = 180
	runes := []rune(intent)
	if len(runes) <= limit {
		return intent
	}
	return strings.TrimSpace(string(runes[:limit-1])) + "…"
}

// Render formats the Snapshot into a compact SessionStart text block.
func Render(snap Snapshot) string {
	var b strings.Builder
	if snap.ContextBody != "" {
		b.WriteString(snap.ContextBody)
		b.WriteString("\n\n")
	}
	b.WriteString("## Live Git State\n")
	fmt.Fprintf(&b, "- Branch: %s\n", snap.Branch)
	fmt.Fprintf(&b, "- Last Commit: %s\n", snap.LastCommit)
	fmt.Fprintf(&b, "- Working Tree: %s\n", snap.GitStatus)
	if sessionID := strings.TrimSpace(snap.SessionID); sessionID != "" {
		if runtimeName := strings.TrimSpace(snap.Runtime); runtimeName != "" {
			fmt.Fprintf(&b, "- Session: %s (%s)\n", sessionID, runtimeName)
		} else {
			fmt.Fprintf(&b, "- Session: %s\n", sessionID)
		}
	}
	if len(snap.ActiveWorkflows) > 0 {
		b.WriteString("\n## Active MYA Workflows\n")
		for _, item := range snap.ActiveWorkflows {
			fmt.Fprintf(&b, "- %s (%s/%s, %s): %s — next: %s", item.ID, item.Phase, item.Stage, item.Status, item.Intent, item.NextAction)
			if item.PendingSubject != "" {
				fmt.Fprintf(&b, " — pending: %s", item.PendingSubject)
			}
			var metaParts []string
			if v := strings.TrimSpace(item.Runtime); v != "" {
				metaParts = append(metaParts, "runtime="+v)
			}
			if v := strings.TrimSpace(item.DelegationProfile); v != "" {
				metaParts = append(metaParts, "profile="+v)
			}
			if v := strings.TrimSpace(item.OwnerSession); v != "" {
				metaParts = append(metaParts, "owner="+v)
			}
			if len(metaParts) > 0 {
				fmt.Fprintf(&b, " [%s]", strings.Join(metaParts, ", "))
			}
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func runGit(ctx context.Context, dir string, timeout time.Duration, args ...string) (string, error) {
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(tctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return stdout.String(), nil
}

// RunCLI executes the `mya context` subcommand for SessionStart hooks.
func RunCLI(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("context", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("repo", ".", "Repository directory")
	timeoutSec := fs.Int("timeout", int(DefaultTimeout.Seconds()), "Git timeout in seconds")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	runtimeFlag := fs.String("runtime", "cli", "Hook runtime protocol (cli, agy, codex)")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	runtimeName := strings.ToLower(strings.TrimSpace(*runtimeFlag))
	if runtimeName != "" && runtimeName != "cli" {
		adp, err := adapter.Get(runtimeName)
		if err != nil {
			fmt.Fprintf(stderr, "FAIL [context/runtime]: %v\n", err)
			return 1
		}

		input, meta, err := adapter.DecodeSessionStartWithMeta(adp, stdin)
		if err != nil {
			fmt.Fprintf(stderr, "FAIL [context/hook-input]: %v\n", err)
			return 1
		}

		effectiveDir := *repoDir
		if effectiveDir == "." {
			effectiveDir = adapter.ResolveWorkspaceDir(input, *repoDir)
		}

		source := input.Source
		if strings.TrimSpace(source) == "" || strings.EqualFold(strings.TrimSpace(source), "SessionStart") {
			source = os.Getenv("MYA_SESSION_SOURCE")
		}
		var snap Snapshot
		if isDeltaSource(source) {
			snap, err = collect(ctx, effectiveDir, time.Duration(*timeoutSec)*time.Second, false)
		} else {
			snap, err = Collect(ctx, effectiveDir, time.Duration(*timeoutSec)*time.Second)
		}
		if err != nil {
			fmt.Fprintf(stderr, "FAIL [context]: %v\n", err)
			return 1
		}
		snap.SessionID = meta.SessionID
		snap.Runtime = adp.Name()

		rendered := Render(snap)
		exitCode, err := adp.EncodeSessionStart(stdout, adapter.ContextInjection{Content: rendered})
		if err != nil {
			fmt.Fprintf(stderr, "FAIL [context/runtime]: %v\n", err)
			return 1
		}
		return exitCode
	}

	snap, err := Collect(ctx, *repoDir, time.Duration(*timeoutSec)*time.Second)
	if err != nil {
		fmt.Fprintf(stderr, "FAIL [context]: %v\n", err)
		return 1
	}

	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(snap)
		return 0
	}
	fmt.Fprint(stdout, Render(snap))
	return 0
}

func isDeltaSource(source string) bool {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "resume", "compact":
		return true
	default:
		return false
	}
}
