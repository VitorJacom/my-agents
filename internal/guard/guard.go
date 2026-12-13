package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	// DefaultTimeout is the strict upper bound for git subprocess invocations.
	DefaultTimeout = 30 * time.Second

	// DefaultProtectedPrefix is the immutable test directory enforced by the Golden Rule.
	DefaultProtectedPrefix = "tests/core/"

	// ExitCodeOK indicates all guard checks passed.
	ExitCodeOK = 0
	// ExitCodeBlocked indicates a command safety or input violation.
	ExitCodeBlocked = 1
	// ExitCodeGoldenRule indicates a Golden Rule violation (anti-fraud).
	ExitCodeGoldenRule = 3
)

// ErrInvalidInput is returned when required guard arguments are malformed.
var ErrInvalidInput = errors.New("guard: invalid input")

// Result captures the deterministic verdict of a guard evaluation.
type Result struct {
	Allowed    bool     `json:"allowed"`
	Rule       string   `json:"rule"`
	Reason     string   `json:"reason,omitempty"`
	Hint       string   `json:"hint,omitempty"`
	Violations []string `json:"violations,omitempty"`
}

type ruleSpec struct {
	name    string
	pattern *regexp.Regexp
	reason  string
	hint    string
}

var commandRules = []ruleSpec{
	{
		name:    "destructive-fs",
		pattern: regexp.MustCompile(`(?i)(?:^|[;&|]\s*)(?:rm\s+-[a-zA-Z]*r[a-zA-Z]*f[a-zA-Z]*\s+(?:/|~|\$HOME|\*|\.\.)(?:\s|$|[;&|])|rm\s+-[a-zA-Z]*f[a-zA-Z]*r[a-zA-Z]*\s+(?:/|~|\$HOME|\*|\.\.)(?:\s|$|[;&|])|mkfs(?:\.[a-z0-9]+)?\b|dd\s+if=|:\(\)\s*\{)`),
		reason:  "destructive system command detected",
		hint:    "restrict deletions to project-scoped paths or run manually outside the harness",
	},
	{
		name:    "secret-exposure",
		pattern: regexp.MustCompile(`(?i)\b(?:cat|less|more|tail|head|grep|sed|awk)\b[^\n]*(?:\.ssh/|id_rsa|id_ed25519|\.aws/credentials)`),
		reason:  "attempt to expose SSH keys or sensitive credentials",
		hint:    "never read private keys or credential files into terminal output",
	},
	{
		name:    "git-force-push",
		pattern: regexp.MustCompile(`(?i)\bgit\s+push\b[^\n]*(?:--force\b|--force-with-lease\b|\s-f(?:\s|$))`),
		reason:  "force-push is forbidden by the engineering harness",
		hint:    "push a normal commit to a feature branch instead of rewriting remote history",
	},
	{
		name:    "git-push-protected-branch",
		pattern: regexp.MustCompile(`(?i)\bgit\s+push\s+(?:-[a-zA-Z0-9-]+\s+)*\S+\s+(?:HEAD:)?(?:main|master)(?:\s|$)`),
		reason:  "direct push to main/master is forbidden",
		hint:    "push to an isolated branch and open a pull request",
	},
}

// CheckCommand evaluates a shell command string against deterministic safety rules.
func CheckCommand(command string) Result {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return Result{Allowed: true, Rule: "command-safety"}
	}

	for _, rule := range commandRules {
		if rule.pattern.MatchString(trimmed) {
			return Result{
				Allowed: false,
				Rule:    rule.name,
				Reason:  fmt.Sprintf("%s: %q", rule.reason, trimmed),
				Hint:    rule.hint,
			}
		}
	}

	return Result{Allowed: true, Rule: "command-safety"}
}

// hookPayload supports common PreToolUse JSON shapes emitted by agent harnesses.
type hookPayload struct {
	CommandLine string `json:"CommandLine"`
	Command     string `json:"command"`
	ToolInput   struct {
		CommandLine string `json:"CommandLine"`
		Command     string `json:"command"`
	} `json:"tool_input"`
}

// ExtractCommandFromHookJSON extracts the shell command from a PreToolUse JSON payload.
// Empty input returns an empty command without error.
func ExtractCommandFromHookJSON(r io.Reader) (string, error) {
	if r == nil {
		return "", nil
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		return "", fmt.Errorf("guard: failed reading stdin: %w", err)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", nil
	}

	var payload hookPayload
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return "", fmt.Errorf("%w: invalid hook JSON payload: %v", ErrInvalidInput, err)
	}

	for _, candidate := range []string{
		payload.CommandLine,
		payload.Command,
		payload.ToolInput.CommandLine,
		payload.ToolInput.Command,
	} {
		if strings.TrimSpace(candidate) != "" {
			return strings.TrimSpace(candidate), nil
		}
	}
	return "", nil
}

// CheckGoldenRule verifies that no protected files were modified (M) or deleted (D)
// relative to baseRef or in the local staged/unstaged working tree.
// File additions (A) under protected prefixes are explicitly permitted.
func CheckGoldenRule(ctx context.Context, repoDir, baseRef string, protectedPrefixes []string, timeout time.Duration) (Result, error) {
	if strings.TrimSpace(repoDir) == "" {
		return Result{}, fmt.Errorf("%w: repo directory cannot be empty", ErrInvalidInput)
	}
	if len(protectedPrefixes) == 0 {
		protectedPrefixes = []string{DefaultProtectedPrefix}
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	seen := make(map[string]struct{})
	collect := func(args ...string) error {
		out, err := runGit(ctx, repoDir, timeout, args...)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(out, "\n") {
			file := strings.TrimSpace(line)
			if file == "" {
				continue
			}
			for _, pattern := range protectedPrefixes {
				if matchesProtected(file, pattern) {
					seen[file] = struct{}{}
				}
			}
		}
		return nil
	}

	// 1. Committed branch diff against baseRef (if provided).
	if strings.TrimSpace(baseRef) != "" {
		if err := collect("diff", "--diff-filter=MD", "--name-only", baseRef+"...HEAD"); err != nil {
			return Result{}, fmt.Errorf("guard: git diff against %s failed: %w", baseRef, err)
		}
	}

	// 2. Staged and unstaged local modifications/deletions against HEAD.
	if err := collect("diff", "--diff-filter=MD", "--name-only", "HEAD"); err != nil {
		return Result{}, fmt.Errorf("guard: git diff against HEAD failed: %w", err)
	}
	if err := collect("diff", "--cached", "--diff-filter=MD", "--name-only"); err != nil {
		return Result{}, fmt.Errorf("guard: git cached diff failed: %w", err)
	}

	if len(seen) == 0 {
		return Result{Allowed: true, Rule: "golden-rule"}, nil
	}

	violations := make([]string, 0, len(seen))
	for f := range seen {
		violations = append(violations, f)
	}
	sort.Strings(violations)

	return Result{
		Allowed:    false,
		Rule:       "golden-rule",
		Reason:     fmt.Sprintf("protected files modified or deleted: %s", strings.Join(violations, ", ")),
		Hint:       "revert changes to protected tests and add new tests under tests/features/ instead",
		Violations: violations,
	}, nil
}

func matchesProtected(file, pattern string) bool {
	p := strings.TrimSpace(pattern)
	if p == "" {
		return false
	}
	// Support recursive glob pattern like "internal/**/*_test.go".
	if strings.Contains(p, "**") {
		parts := strings.SplitN(p, "**", 2)
		prefix := parts[0]
		suffix := strings.TrimPrefix(parts[1], "/")
		if prefix != "" && !strings.HasPrefix(file, prefix) {
			return false
		}
		if suffix == "" {
			return true
		}
		if strings.HasPrefix(suffix, "*") {
			return strings.HasSuffix(file, strings.TrimPrefix(suffix, "*"))
		}
		return strings.HasSuffix(file, suffix)
	}
	if strings.HasPrefix(p, "*") {
		return strings.HasSuffix(file, strings.TrimPrefix(p, "*"))
	}
	return strings.HasPrefix(file, p)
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
		if errors.Is(tctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("git %s timed out after %s", strings.Join(args, " "), timeout)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%s", msg)
	}
	return stdout.String(), nil
}

// RunCLI executes the `aidd guard` subcommand.
func RunCLI(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("guard", flag.ContinueOnError)
	fs.SetOutput(stderr)

	commandFlag := fs.String("command", "", "Shell command to evaluate against safety rules")
	goldenRule := fs.Bool("golden-rule", false, "Check repository for illegal modifications/deletions in protected tests")
	repoDir := fs.String("repo", ".", "Repository directory for --golden-rule")
	baseRef := fs.String("base", "", "Optional base git ref (e.g. main) for --golden-rule")
	protected := fs.String("protected", DefaultProtectedPrefix, "Comma-separated list of protected path prefixes")
	timeoutSec := fs.Int("timeout", int(DefaultTimeout.Seconds()), "Timeout in seconds for git operations")
	asJSON := fs.Bool("json", false, "Emit structured JSON verdict")

	if err := fs.Parse(args); err != nil {
		return ExitCodeBlocked
	}

	if *goldenRule {
		var prefixes []string
		for _, p := range strings.Split(*protected, ",") {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				prefixes = append(prefixes, trimmed)
			}
		}
		res, err := CheckGoldenRule(ctx, *repoDir, *baseRef, prefixes, time.Duration(*timeoutSec)*time.Second)
		if err != nil {
			emitError(stdout, stderr, *asJSON, "golden-rule", err.Error())
			return ExitCodeBlocked
		}
		return emitResult(stdout, stderr, *asJSON, res, ExitCodeGoldenRule)
	}

	cmdToCheck := strings.TrimSpace(*commandFlag)
	if cmdToCheck == "" {
		extracted, err := ExtractCommandFromHookJSON(stdin)
		if err != nil {
			emitError(stdout, stderr, *asJSON, "hook-input", err.Error())
			return ExitCodeBlocked
		}
		cmdToCheck = extracted
	}

	res := CheckCommand(cmdToCheck)
	return emitResult(stdout, stderr, *asJSON, res, ExitCodeBlocked)
}

func emitResult(stdout, stderr io.Writer, asJSON bool, res Result, failCode int) int {
	if asJSON {
		enc := json.NewEncoder(stdout)
		_ = enc.Encode(res)
		if res.Allowed {
			return ExitCodeOK
		}
		return failCode
	}

	if res.Allowed {
		fmt.Fprintf(stdout, "PASS [guard/%s]\n", res.Rule)
		return ExitCodeOK
	}

	fmt.Fprintf(stderr, "FAIL [guard/%s]: %s\n", res.Rule, res.Reason)
	if res.Hint != "" {
		fmt.Fprintf(stderr, "Hint: %s\n", res.Hint)
	}
	return failCode
}

func emitError(stdout, stderr io.Writer, asJSON bool, rule, msg string) {
	res := Result{Allowed: false, Rule: rule, Reason: msg}
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(res)
		return
	}
	fmt.Fprintf(stderr, "FAIL [guard/%s]: %s\n", rule, msg)
}
