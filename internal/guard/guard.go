package guard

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
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/VitorJacom/my-agents/internal/adapter"
	"github.com/VitorJacom/my-agents/internal/audit"
	"github.com/VitorJacom/my-agents/internal/workflow"
)

const (
	// DefaultTimeout is the strict upper bound for git subprocess invocations.
	DefaultTimeout = 30 * time.Second

	// DefaultProtectedPrefix is the default comma-separated list of immutable test patterns
	// enforced by the Golden Rule.
	DefaultProtectedPrefix = "internal/**/*_test.go,*_test.go"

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
		pattern: regexp.MustCompile(`(?i)(?:^|[;&|]\s*)(?:mkfs(?:\.[a-z0-9]+)?\b|dd\s+if=|:\(\)\s*\{)`),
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

var (
	gitResetHardPattern       = regexp.MustCompile(`(?i)(?:^|[;&|]\s*)(?:sudo\s+)?git(?:\s+(?:-[a-zA-Z]|--[a-z-]+(?:=\S+)?|-C\s+\S+|-c\s+\S+))*\s+reset\b[^\n;&|]*--hard\b`)
	worktreeFlagPattern       = regexp.MustCompile(`(?:^|\s)(?:-C|cd)\s+["']?([^\s"'&;|]*\.worktrees/[^\s"'&;|]+)`)
	segmentSplitPattern       = regexp.MustCompile(`(?:\r?\n|&&|\|\||[;|])`)
	dropTablePattern          = regexp.MustCompile(`(?i)\bDROP\s+TABLE\b`)
	truncateTablePattern      = regexp.MustCompile(`(?i)\bTRUNCATE\s+TABLE\b`)
	truncateIdentifierPattern = regexp.MustCompile(`(?i)\bTRUNCATE\s+[A-Za-z_][A-Za-z0-9_$]*(?:\.[A-Za-z_][A-Za-z0-9_$]*)*`)
	truncateStandalonePattern = regexp.MustCompile(`(?i)^\s*TRUNCATE\s+[A-Za-z_][A-Za-z0-9_$]*(?:\.[A-Za-z_][A-Za-z0-9_$]*)*\s*(?:;|\b(?:CASCADE|RESTART|CONTINUE|RESTRICT)\b|$)`)
	databaseCommandPattern    = regexp.MustCompile(`(?i)\b(?:psql|mysql|sqlite3|mariadb|sqlcmd|prisma|supabase)\b`)
	quotedStatementPattern    = regexp.MustCompile(`(?s)(?:"([^"\r\n]*)"|'([^'\r\n]*)')`)
	deleteFromPattern         = regexp.MustCompile(`(?i)\bDELETE\s+FROM\b`)
	wherePattern              = regexp.MustCompile(`(?i)\bWHERE\b`)
	sqliteAttachPattern       = regexp.MustCompile(`(?i)\battach\b`)
	myaLockRunPattern         = regexp.MustCompile(`(?i)(?:^|[\s;|&(])(?:[^\s;|&(]*[/\\])?(?:mya(?:\.exe)?|go\s+run\s+\./cmd/mya)\s+lock\s+run\b`)
)

// CheckCommand evaluates a shell command string against deterministic safety rules.
// Empty commands fail closed under the guard policy.
func CheckCommand(command string) Result {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return Result{
			Allowed: false,
			Rule:    "empty-input",
			Reason:  "empty command is rejected under fail-closed guard policy",
			Hint:    "provide a non-empty shell command via --command or PreToolUse JSON on stdin",
		}
	}

	if hasDestructiveRM(trimmed) {
		return Result{
			Allowed: false,
			Rule:    "destructive-fs",
			Reason:  fmt.Sprintf("destructive rm targeting critical path detected: %q", trimmed),
			Hint:    "restrict deletions to project-scoped paths or run manually outside the harness",
		}
	}

	if gitResetHardPattern.MatchString(trimmed) && !targetsWorktreePath(trimmed) {
		return Result{
			Allowed: false,
			Rule:    "git-reset-hard",
			Reason:  fmt.Sprintf("git reset --hard is forbidden outside of a worktree: %q", trimmed),
			Hint:    "run git reset --hard only inside an isolated git worktree or use a non-destructive revert",
		}
	}

	if hasDestructiveStateCommand(trimmed) {
		return Result{
			Allowed: false,
			Rule:    "destructive-state",
			Reason:  fmt.Sprintf("destructive state command detected: %q", trimmed),
			Hint:    "avoid commands that remove database state or schema objects",
		}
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

// CheckCommandInDir evaluates a shell command string with working-directory context.
// When workDir is inside a linked git worktree, `git reset --hard` is permitted.
func CheckCommandInDir(command, workDir string) Result {
	if sp := checkHarnessSelfProtection(command, workDir); !sp.Allowed {
		return sp
	}
	res := CheckCommand(command)
	if !res.Allowed && res.Rule == "git-reset-hard" && isGitWorktree(workDir) {
		return Result{Allowed: true, Rule: "command-safety"}
	}
	if !res.Allowed && res.Rule == "destructive-state" && isTempWorkDir(workDir) {
		return Result{Allowed: true, Rule: "command-safety"}
	}
	if !res.Allowed {
		return res
	}
	if chain, _, err := tokenizeWorkflowChainInternal(command, true, true); err != nil {
		if myaLockRunPattern.MatchString(command) {
			return Result{
				Allowed: false,
				Rule:    "lock-command",
				Reason:  "ambiguous shell syntax in mya lock run is not allowed",
				Hint:    "use simple 'mya lock run [flags] <name> -- <command...>' without shell redirections, subshells, or || operators",
			}
		}
	} else {
		for _, segments := range chain {
			for _, seg := range segments {
				norm := normalizeMYACommand(seg, workDir)
				if len(norm) >= 3 && filepath.Base(norm[0]) == "mya" && norm[1] == "lock" && norm[2] == "run" {
					_, innerArgs, _, ok, errMsg := parseMYALockRunArgs(norm, workDir)
					if !ok || errMsg != "" {
						return Result{
							Allowed: false,
							Rule:    "lock-command",
							Reason:  errMsg,
							Hint:    "use 'mya lock run [flags] <name> -- <command...>' without nesting 'mya lock'",
						}
					}
					innerCmd := quoteShellArgs(innerArgs)
					if innerRes := CheckCommandInDir(innerCmd, workDir); !innerRes.Allowed {
						return innerRes
					}
				}
			}
		}
	}
	return res
}

func isTempWorkDir(workDir string) bool {
	if strings.TrimSpace(workDir) == "" {
		return false
	}
	absDir, err := filepath.Abs(workDir)
	if err != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(absDir); err == nil {
		absDir = resolved
	}
	absDir = filepath.Clean(absDir)

	roots := []string{"/tmp", "/private/tmp", os.TempDir()}
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		absRoot, err := filepath.Abs(filepath.Clean(root))
		if err != nil {
			continue
		}
		rootPaths := []string{filepath.Clean(absRoot)}
		if resolved, err := filepath.EvalSymlinks(absRoot); err == nil {
			rootPaths = append(rootPaths, filepath.Clean(resolved))
		}
		for _, candidate := range rootPaths {
			rel, err := filepath.Rel(candidate, absDir)
			if err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))) {
				return true
			}
		}
	}
	return false
}

func isTempTargetPath(raw string) bool {
	for _, segment := range strings.Split(filepath.ToSlash(raw), "/") {
		if segment == ".." {
			return false
		}
	}
	cleaned := filepath.Clean(raw)
	roots := []string{"/tmp", "/private/tmp", filepath.Clean(os.TempDir())}
	for _, root := range roots {
		if root != string(filepath.Separator) && strings.HasPrefix(cleaned, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func targetsWorktreePath(command string) bool {
	matches := worktreeFlagPattern.FindAllStringSubmatch(command, -1)
	if len(matches) == 0 {
		return false
	}
	for _, m := range matches {
		if len(m) > 1 && !strings.Contains(m[1], "..") {
			return true
		}
	}
	return false
}

// isGitWorktree reports whether dir (or an ancestor) is a linked git worktree
// rather than a main repository working tree.
func isGitWorktree(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	cur := absDir
	for {
		dotGit := filepath.Join(cur, ".git")
		info, err := os.Stat(dotGit)
		if err == nil {
			if info.IsDir() {
				return false
			}
			content, readErr := os.ReadFile(dotGit)
			if readErr != nil {
				return false
			}
			line := filepath.ToSlash(strings.TrimSpace(string(content)))
			return strings.HasPrefix(line, "gitdir:") && strings.Contains(line, "/worktrees/")
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

var rmWrapperTokens = map[string]bool{
	"sudo":    true,
	"command": true,
	"env":     true,
	"exec":    true,
	"nohup":   true,
	"nice":    true,
	"time":    true,
}

func hasDestructiveRM(command string) bool {
	for _, parsed := range parseRMCommands(command) {
		if !((parsed.recursive && parsed.force) || (parsed.recursive && parsed.noPreserveRoot)) {
			continue
		}
		for _, target := range parsed.targets {
			if isCriticalPath(target) {
				return true
			}
		}
	}
	return false
}

type parsedRMCommand struct {
	recursive      bool
	force          bool
	noPreserveRoot bool
	targets        []string
}

func parseRMCommands(command string) []parsedRMCommand {
	var commands []parsedRMCommand
	segments := segmentSplitPattern.Split(command, -1)
	for _, seg := range segments {
		tokens := strings.Fields(seg)
		if len(tokens) == 0 {
			continue
		}
		idx := 0
		for idx < len(tokens) {
			tok := stripQuotes(tokens[idx])
			if strings.Contains(tok, "=") && !strings.HasPrefix(tok, "-") {
				idx++
				continue
			}
			if rmWrapperTokens[strings.ToLower(tok)] {
				idx++
				// Skip wrapper flags (e.g. sudo -u root or env -i).
				for idx < len(tokens) && strings.HasPrefix(tokens[idx], "-") {
					idx++
				}
				continue
			}
			break
		}
		if idx >= len(tokens) {
			continue
		}
		cmdToken := strings.ToLower(stripQuotes(tokens[idx]))
		if cmdToken != "rm" && !strings.HasSuffix(cmdToken, "/rm") {
			continue
		}

		parsed := parsedRMCommand{}
		var endOfFlags bool
		for _, rawTok := range tokens[idx+1:] {
			tok := stripQuotes(rawTok)
			if !endOfFlags && tok == "--" {
				endOfFlags = true
				continue
			}
			if !endOfFlags && strings.HasPrefix(tok, "--") {
				switch strings.ToLower(tok) {
				case "--recursive":
					parsed.recursive = true
				case "--force":
					parsed.force = true
				case "--no-preserve-root":
					parsed.noPreserveRoot = true
				}
				continue
			}
			if !endOfFlags && strings.HasPrefix(tok, "-") && len(tok) > 1 {
				for _, ch := range tok[1:] {
					switch ch {
					case 'r', 'R':
						parsed.recursive = true
					case 'f':
						parsed.force = true
					}
				}
				continue
			}
			parsed.targets = append(parsed.targets, tok)
		}
		commands = append(commands, parsed)
	}
	return commands
}

func hasDestructiveStateCommand(command string) bool {
	if hasDestructiveSQL(command) || hasDestructiveDockerVolume(command) {
		return true
	}
	for _, parsed := range parseRMCommands(command) {
		if !((parsed.recursive && parsed.force) || (parsed.recursive && parsed.noPreserveRoot)) {
			continue
		}
		for _, target := range parsed.targets {
			if !isTempTargetPath(target) && hasStateDirectorySegment(target) {
				return true
			}
		}
	}
	return false
}

func hasStateDirectorySegment(target string) bool {
	stateDirs := map[string]bool{
		"data": true, "db": true, "migrations": true, "prisma": true, "supabase": true,
	}
	generatedDirs := map[string]bool{
		"build": true, "dist": true, ".next": true, "target": true, ".godot": true, "generated": true, "cache": true,
	}
	segments := strings.Split(filepath.ToSlash(target), "/")
	hasDotDot := false
	firstStateIdx := -1
	firstGeneratedIdx := -1
	hasMigrations := false
	hasPrismaGenerated := false
	for i, segment := range segments {
		if segment == ".." {
			hasDotDot = true
		}
		lower := strings.ToLower(segment)
		if stateDirs[lower] && firstStateIdx < 0 {
			firstStateIdx = i
		}
		if generatedDirs[lower] && firstGeneratedIdx < 0 {
			firstGeneratedIdx = i
		}
		if lower == "migrations" {
			hasMigrations = true
		}
		if i > 0 && strings.ToLower(segments[i-1]) == "prisma" && lower == "generated" {
			hasPrismaGenerated = true
		}
	}
	if firstStateIdx < 0 {
		return false
	}
	if !hasDotDot {
		if firstGeneratedIdx >= 0 && firstGeneratedIdx < firstStateIdx {
			return false
		}
		if hasPrismaGenerated && !hasMigrations {
			return false
		}
	}
	return true
}

func hasDestructiveSQL(command string) bool {
	if isBenignSQLMentionCommand(command) {
		return false
	}
	if isEphemeralSQLiteCommand(command) {
		return false
	}
	if dropTablePattern.MatchString(command) || truncateTablePattern.MatchString(command) {
		return true
	}
	if databaseCommandPattern.MatchString(command) && truncateIdentifierPattern.MatchString(command) {
		return true
	}
	for _, quoted := range quotedStatementPattern.FindAllStringSubmatch(command, -1) {
		for _, statement := range quoted[1:] {
			if truncateStandalonePattern.MatchString(statement) {
				return true
			}
		}
	}

	for _, match := range deleteFromPattern.FindAllStringIndex(command, -1) {
		end := len(command)
		for i := match[1]; i < len(command); i++ {
			if command[i] == ';' || command[i] == '"' || command[i] == '\'' || command[i] == '\n' || command[i] == '\r' {
				end = i
				break
			}
		}
		if !wherePattern.MatchString(command[match[0]:end]) {
			return true
		}
	}
	return false
}

func isBenignSQLMentionCommand(command string) bool {
	if strings.Contains(command, "$(") || strings.Contains(command, "`") {
		return false
	}
	if segments, err := tokenizeWorkflowCommand(command); err == nil && pipelineFeedsWorkflowWithRoot(segments, "") {
		return true
	}
	pipeParts := strings.Split(command, "|")
	if len(pipeParts) > 1 {
		// Any other pipe containing a DB or shell client must not be exempted.
		if databaseCommandPattern.MatchString(command) {
			return false
		}
		for _, part := range pipeParts {
			toks := strings.Fields(part)
			if len(toks) == 0 {
				return false
			}
			base := strings.ToLower(filepath.Base(stripQuotes(toks[0])))
			if base == "sh" || base == "bash" || base == "zsh" || base == "dash" {
				return false
			}
		}
	}
	segments := segmentSplitPattern.Split(command, -1)
	if len(segments) == 0 {
		return false
	}
	for _, seg := range segments {
		tokens := strings.Fields(seg)
		if len(tokens) == 0 {
			continue
		}
		base := strings.ToLower(filepath.Base(stripQuotes(tokens[0])))
		switch base {
		case "grep", "rg", "echo", "cat", "head", "tail":
			continue
		case "go":
			if len(tokens) >= 2 && strings.ToLower(stripQuotes(tokens[1])) == "test" {
				continue
			}
			return false
		default:
			return false
		}
	}
	return true
}

func isEphemeralSQLiteCommand(command string) bool {
	if sqliteAttachPattern.MatchString(command) {
		return false
	}
	segments, err := tokenizeWorkflowCommand(command)
	if err != nil || len(segments) != 1 {
		return false
	}
	tokens := segments[0]
	if len(tokens) < 2 {
		return false
	}
	if strings.ToLower(filepath.Base(stripQuotes(tokens[0]))) != "sqlite3" {
		return false
	}
	for _, raw := range tokens[1:] {
		tok := stripQuotes(raw)
		if strings.HasPrefix(tok, "-") || tok == "" {
			continue
		}
		if isTempTargetPath(tok) || isWorktreeTargetPath(tok) {
			return true
		}
		return false
	}
	return false
}

func isWorktreeTargetPath(raw string) bool {
	slashed := filepath.ToSlash(raw)
	for _, seg := range strings.Split(slashed, "/") {
		if seg == ".." {
			return false
		}
	}
	return strings.HasPrefix(slashed, ".worktrees/") || strings.Contains(slashed, "/.worktrees/")
}

func hasDestructiveDockerVolume(command string) bool {
	for _, segment := range segmentSplitPattern.Split(command, -1) {
		tokens := strings.Fields(segment)
		if len(tokens) == 0 {
			continue
		}
		idx := 0
		for idx < len(tokens) {
			tok := stripQuotes(tokens[idx])
			if strings.Contains(tok, "=") && !strings.HasPrefix(tok, "-") {
				idx++
				continue
			}
			if rmWrapperTokens[strings.ToLower(tok)] {
				idx++
				for idx < len(tokens) && strings.HasPrefix(tokens[idx], "-") {
					idx++
				}
				continue
			}
			break
		}
		if idx >= len(tokens) {
			continue
		}
		binary := strings.ToLower(stripQuotes(tokens[idx]))
		if binary == "docker-compose" || strings.HasSuffix(binary, "/docker-compose") {
			if dockerComposeDownHasVolumes(tokens[idx+1:]) {
				return true
			}
			continue
		}
		if binary != "docker" && !strings.HasSuffix(binary, "/docker") {
			continue
		}
		args := tokens[idx+1:]
		for len(args) > 0 && strings.HasPrefix(stripQuotes(args[0]), "-") {
			option := stripQuotes(args[0])
			args = args[1:]
			if dockerOptionTakesValue(option) && len(args) > 0 {
				args = args[1:]
			}
		}
		if len(args) == 0 {
			continue
		}
		subcommand := strings.ToLower(stripQuotes(args[0]))
		if subcommand == "volume" {
			for _, arg := range args[1:] {
				operation := strings.ToLower(stripQuotes(arg))
				if strings.HasPrefix(operation, "-") {
					continue
				}
				if operation == "rm" || operation == "remove" || operation == "prune" {
					return true
				}
				break
			}
		}
		if subcommand == "compose" && dockerComposeDownHasVolumes(args[1:]) {
			return true
		}
	}
	return false
}

func dockerOptionTakesValue(option string) bool {
	option = strings.ToLower(option)
	return option == "-h" || option == "--host" || option == "--context" || option == "--log-level" || option == "--config" || option == "--tlscacert" || option == "--tlscert" || option == "--tlskey" || option == "--api-cors-header"
}

func dockerComposeDownHasVolumes(args []string) bool {
	commandIndex := -1
	for i := 0; i < len(args); i++ {
		arg := strings.ToLower(stripQuotes(args[i]))
		if strings.HasPrefix(arg, "-") {
			if (arg == "-f" || arg == "--file" || arg == "-p" || arg == "--project-name" || arg == "--profile" || arg == "--env-file") && i+1 < len(args) {
				i++
			}
			continue
		}
		if arg == "down" {
			commandIndex = i
		}
		break
	}
	if commandIndex < 0 {
		return false
	}
	for _, raw := range args[commandIndex+1:] {
		arg := strings.ToLower(stripQuotes(raw))
		if arg == "--volumes" {
			return true
		}
		if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg[1:], "v") {
			return true
		}
	}
	return false
}

func stripQuotes(s string) string {
	return strings.Trim(s, `"'`)
}

var criticalExactPaths = map[string]bool{
	"/":         true,
	"/*":        true,
	"/**":       true,
	"*":         true,
	"~":         true,
	"~/":        true,
	"~/*":       true,
	"$HOME":     true,
	"$HOME/":    true,
	"$HOME/*":   true,
	"${HOME}":   true,
	"${HOME}/":  true,
	"${HOME}/*": true,
	".":         true,
	"./":        true,
	"./*":       true,
	"..":        true,
	"../":       true,
	"../*":      true,
}

var criticalSystemDirs = []string{
	"/etc", "/usr", "/var", "/bin", "/sbin", "/lib", "/lib64",
	"/boot", "/dev", "/proc", "/sys", "/root", "/opt", "/srv",
	"/run", "/mnt", "/media", "/System", "/Library", "/Applications", "/Windows",
}

var criticalHomeContainers = []string{"/home", "/Users"}

func isCriticalPath(raw string) bool {
	p := strings.TrimSpace(stripQuotes(raw))
	if p == "" {
		return false
	}
	if criticalExactPaths[p] {
		return true
	}
	if strings.HasPrefix(p, "../") {
		return true
	}
	// Collapse repeated leading slashes (e.g. "//" or "///etc").
	for strings.HasPrefix(p, "//") {
		p = p[1:]
	}
	if p == "/" || p == "/*" {
		return true
	}

	cleaned := strings.TrimRight(p, "/")
	for _, sysDir := range criticalSystemDirs {
		if cleaned == sysDir || strings.HasPrefix(cleaned, sysDir+"/") {
			return true
		}
	}

	for _, container := range criticalHomeContainers {
		if cleaned == container || cleaned == container+"/*" {
			return true
		}
		if strings.HasPrefix(cleaned, container+"/") {
			rest := strings.TrimPrefix(cleaned, container+"/")
			// Block direct user home directory (e.g. /home/user), allow deeper project subpaths.
			if rest != "" && !strings.Contains(rest, "/") {
				return true
			}
		}
	}
	return false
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
// Empty or missing input fails closed by returning ErrInvalidInput.
func ExtractCommandFromHookJSON(r io.Reader) (string, error) {
	if r == nil {
		return "", fmt.Errorf("%w: empty stdin (nil reader)", ErrInvalidInput)
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		return "", fmt.Errorf("guard: failed reading stdin: %w", err)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", fmt.Errorf("%w: empty hook JSON payload on stdin", ErrInvalidInput)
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
	return "", fmt.Errorf("%w: hook JSON payload contains no command field", ErrInvalidInput)
}

// CheckGoldenRule verifies that no protected files were modified (M) or deleted (D)
// relative to baseRef or in the local staged/unstaged working tree.
// File additions (A) under protected prefixes are explicitly permitted.
func CheckGoldenRule(ctx context.Context, repoDir, baseRef string, protectedPrefixes []string, timeout time.Duration) (Result, error) {
	if strings.TrimSpace(repoDir) == "" {
		return Result{}, fmt.Errorf("%w: repo directory cannot be empty", ErrInvalidInput)
	}
	prefixes, bypassReason, err := resolveGoldenRulePolicy(repoDir, protectedPrefixes)
	if err != nil {
		return Result{}, err
	}
	if bypassReason != "" {
		return Result{
			Allowed: true,
			Rule:    "golden-rule",
			Reason:  bypassReason,
		}, nil
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	if !isInsideGitRepo(ctx, repoDir, timeout) {
		return Result{
			Allowed: true,
			Rule:    "golden-rule",
			Reason:  "directory is not a git repository; skipping golden-rule check",
		}, nil
	}
	if !hasGitHead(ctx, repoDir, timeout) {
		return Result{
			Allowed: true,
			Rule:    "golden-rule",
			Reason:  "git repository has no HEAD commit yet; skipping golden-rule check",
		}, nil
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
			for _, pattern := range prefixes {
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
		Hint:       "revert modifications/deletions to protected test files; only adding new tests is permitted",
		Violations: violations,
	}, nil
}

func parseProtectedPatterns(raw []string) []string {
	var patterns []string
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				patterns = append(patterns, trimmed)
			}
		}
	}
	return patterns
}

func matchesProtected(file, pattern string) bool {
	p := filepath.ToSlash(strings.TrimSpace(pattern))
	if p == "" {
		return false
	}
	f := filepath.ToSlash(strings.TrimSpace(file))
	// Support recursive glob patterns like "internal/**/*_test.go" or "src/**/test_*.py".
	if strings.Contains(p, "**") {
		parts := strings.SplitN(p, "**", 2)
		prefix := parts[0]
		suffix := strings.TrimPrefix(parts[1], "/")
		if prefix != "" && !strings.HasPrefix(f, prefix) {
			return false
		}
		if suffix == "" {
			return true
		}
		rest := strings.TrimPrefix(f, prefix)
		if !strings.Contains(suffix, "/") {
			if matched, err := path.Match(suffix, path.Base(f)); err == nil && matched {
				return true
			}
		} else {
			for cur := rest; cur != ""; {
				if matched, err := path.Match(suffix, cur); err == nil && matched {
					return true
				}
				idx := strings.IndexByte(cur, '/')
				if idx < 0 {
					break
				}
				cur = cur[idx+1:]
			}
		}
		if strings.HasPrefix(suffix, "*") {
			return strings.HasSuffix(f, strings.TrimPrefix(suffix, "*"))
		}
		return strings.HasSuffix(f, suffix)
	}
	if strings.Contains(p, "*") {
		if matched, err := path.Match(p, f); err == nil && matched {
			return true
		}
		if !strings.Contains(p, "/") {
			if matched, err := path.Match(p, path.Base(f)); err == nil && matched {
				return true
			}
		}
		if strings.HasPrefix(p, "*") && !strings.Contains(p[1:], "*") {
			return strings.HasSuffix(f, strings.TrimPrefix(p, "*"))
		}
		return false
	}
	return strings.HasPrefix(f, p)
}

// CheckProtectedFileEdit verifies that a file-edit operation does not modify
// an already-tracked protected test file. Creating brand-new untracked test
// files under protected prefixes is permitted.
func CheckProtectedFileEdit(ctx context.Context, repoDir, targetPath string, protectedPrefixes []string, timeout time.Duration) (Result, error) {
	if strings.TrimSpace(repoDir) == "" {
		return Result{}, fmt.Errorf("%w: repo directory cannot be empty", ErrInvalidInput)
	}
	targetPath = strings.TrimSpace(targetPath)
	if targetPath == "" {
		return Result{}, fmt.Errorf("%w: target path cannot be empty", ErrInvalidInput)
	}
	prefixes, bypassReason, err := resolveGoldenRulePolicy(repoDir, protectedPrefixes)
	if err != nil {
		return Result{}, err
	}
	if bypassReason != "" {
		return Result{
			Allowed: true,
			Rule:    "golden-rule",
			Reason:  bypassReason,
		}, nil
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	if !isInsideGitRepo(ctx, repoDir, timeout) {
		return Result{
			Allowed: true,
			Rule:    "golden-rule",
			Reason:  "directory is not a git repository; skipping golden-rule check",
		}, nil
	}
	if !hasGitHead(ctx, repoDir, timeout) {
		return Result{
			Allowed: true,
			Rule:    "golden-rule",
			Reason:  "git repository has no HEAD commit yet; skipping golden-rule check",
		}, nil
	}

	var relPath string
	if filepath.IsAbs(targetPath) {
		absRepoDir, err := filepath.Abs(repoDir)
		if err != nil {
			return Result{}, fmt.Errorf("guard: failed to resolve repo dir: %w", err)
		}
		rel, err := filepath.Rel(absRepoDir, filepath.Clean(targetPath))
		if err != nil {
			return Result{Allowed: true, Rule: "golden-rule"}, nil
		}
		rel = filepath.ToSlash(rel)
		if rel == ".." || strings.HasPrefix(rel, "../") {
			return Result{Allowed: true, Rule: "golden-rule"}, nil
		}
		relPath = strings.TrimPrefix(rel, "./")
	} else {
		rel := filepath.ToSlash(filepath.Clean(targetPath))
		if rel == ".." || strings.HasPrefix(rel, "../") {
			return Result{Allowed: true, Rule: "golden-rule"}, nil
		}
		relPath = strings.TrimPrefix(rel, "./")
	}

	matched := false
	for _, pattern := range prefixes {
		if matchesProtected(relPath, pattern) {
			matched = true
			break
		}
	}
	if !matched {
		return Result{Allowed: true, Rule: "golden-rule"}, nil
	}

	if _, err := runGit(ctx, repoDir, timeout, "ls-files", "--error-unmatch", "--", relPath); err == nil {
		return Result{
			Allowed:    false,
			Rule:       "golden-rule",
			Reason:     fmt.Sprintf("cannot modify protected test file: %s", relPath),
			Hint:       "do not modify existing protected tests; only adding new tests is permitted",
			Violations: []string{relPath},
		}, nil
	}

	return Result{Allowed: true, Rule: "golden-rule"}, nil
}

func isInsideGitRepo(ctx context.Context, dir string, timeout time.Duration) bool {
	out, err := runGit(ctx, dir, timeout, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(out) == "true"
}

func hasGitHead(ctx context.Context, dir string, timeout time.Duration) bool {
	_, err := runGit(ctx, dir, timeout, "rev-parse", "--verify", "HEAD")
	return err == nil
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

// CategoryForRule maps a guard rule name to its high-level audit category.
func CategoryForRule(rule string) string {
	r := strings.ToLower(strings.TrimSpace(rule))
	switch {
	case strings.HasPrefix(r, "golden-rule"):
		return "golden-rule"
	case strings.HasPrefix(r, "workflow-"):
		return "workflow"
	case r == "mcp-passthrough":
		return "mcp"
	default:
		return "safety"
	}
}

// FormatCategorizedReason formats a blocked guard Result as
// "[mya:<category>/<rule>] <reason>" (preserving the original reason substring
// and avoiding double-prefixing when already categorized).
func FormatCategorizedReason(res Result) string {
	reason := strings.TrimSpace(res.Reason)
	if strings.HasPrefix(reason, "[mya:") {
		return reason
	}
	rule := strings.TrimSpace(res.Rule)
	if rule == "" {
		rule = "guard"
	}
	category := CategoryForRule(rule)
	if reason == "" {
		return fmt.Sprintf("[mya:%s/%s] blocked by mya guard", category, rule)
	}
	return fmt.Sprintf("[mya:%s/%s] %s", category, rule, reason)
}

func recordGuardAudit(
	ctx context.Context,
	repoDir string,
	runtimeName string,
	toolName string,
	target string,
	res Result,
	meta adapter.SessionMeta,
	started time.Time,
	timeout time.Duration,
) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MYA_AUDIT"))) {
	case "0", "false":
		return
	}
	auditRepo := strings.TrimSpace(repoDir)
	if auditRepo == "" {
		auditRepo = "."
	}
	hasRepoRoot := false
	if root, err := workflowRepositoryRoot(ctx, auditRepo, timeout); err == nil && root != "" {
		auditRepo = root
		hasRepoRoot = true
	}
	var repoAuditLog *bool
	if cfg, found, err := LoadProjectConfig(auditRepo); err == nil && found {
		repoAuditLog = cfg.AuditLog
	}
	if !audit.ResolveStatus(auditRepo, repoAuditLog, os.Getenv).Enabled {
		return
	}
	var wfID, stage, boltID string
	if hasRepoRoot {
		if engine, openErr := workflow.Open(auditRepo); openErr == nil {
			if states, listErr := engine.List(); listErr == nil {
				if active := activeWorkflows(states); len(active) > 0 {
					attrTarget := target
					if strings.EqualFold(strings.TrimSpace(toolName), "apply_patch") && strings.Contains(target, "***") {
						if patchPaths := extractPatchPaths(target); len(patchPaths) > 0 {
							attrTarget = patchPaths[0]
						}
					}
					wfID, stage, boltID = attributeActiveWorkflow(auditRepo, repoDir, attrTarget, active)
				}
			}
		}
	}
	decision := "allow"
	if res.Rule == "mcp-passthrough" {
		decision = "pass-through"
	} else if !res.Allowed {
		decision = "block"
	}
	audit.Record(auditRepo, repoAuditLog, audit.Entry{
		Event:      "guard",
		Runtime:    runtimeName,
		CWD:        repoDir,
		ToolName:   toolName,
		Target:     target,
		Decision:   decision,
		Category:   CategoryForRule(res.Rule),
		Rule:       res.Rule,
		Reason:     res.Reason,
		WorkflowID: wfID,
		Stage:      stage,
		BoltID:     boltID,
		SessionID:  meta.SessionID,
		TurnID:     meta.TurnID,
		DurationMS: time.Since(started).Milliseconds(),
	})
}

// RunCLI executes the `mya guard` subcommand.
func RunCLI(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	started := time.Now()
	fs := flag.NewFlagSet("guard", flag.ContinueOnError)
	fs.SetOutput(stderr)

	commandFlag := fs.String("command", "", "Shell command to evaluate against safety rules")
	goldenRule := fs.Bool("golden-rule", false, "Check repository for illegal modifications/deletions in protected tests")
	workflowPolicy := fs.Bool("workflow", false, "Enforce active workflow write and sandbox policy for runtime hooks")
	repoDir := fs.String("repo", ".", "Repository directory for --golden-rule")
	baseRef := fs.String("base", "", "Optional base git ref (e.g. main) for --golden-rule")
	protected := fs.String("protected", DefaultProtectedPrefix, "Comma-separated list of protected path prefixes")
	timeoutSec := fs.Int("timeout", int(DefaultTimeout.Seconds()), "Timeout in seconds for git operations")
	asJSON := fs.Bool("json", false, "Emit structured JSON verdict")
	runtimeFlag := fs.String("runtime", "cli", "Hook runtime protocol (cli, agy, codex)")

	if err := fs.Parse(args); err != nil {
		return ExitCodeBlocked
	}

	runtimeName := strings.ToLower(strings.TrimSpace(*runtimeFlag))
	if runtimeName != "" && runtimeName != "cli" {
		return runRuntimeGuard(
			ctx,
			runtimeName,
			*commandFlag,
			*goldenRule,
			*workflowPolicy,
			*repoDir,
			*baseRef,
			*protected,
			time.Duration(*timeoutSec)*time.Second,
			stdin,
			stdout,
			stderr,
		)
	}

	if *goldenRule {
		prefixes := parseProtectedPatterns([]string{*protected})
		res, err := CheckGoldenRule(ctx, *repoDir, *baseRef, prefixes, time.Duration(*timeoutSec)*time.Second)
		if err != nil {
			emitError(stdout, stderr, *asJSON, "golden-rule", err.Error())
			recordGuardAudit(ctx, *repoDir, "cli", "golden-rule", *baseRef, Result{Allowed: false, Rule: "golden-rule", Reason: err.Error()}, adapter.SessionMeta{}, started, time.Duration(*timeoutSec)*time.Second)
			return ExitCodeBlocked
		}
		recordGuardAudit(ctx, *repoDir, "cli", "golden-rule", *baseRef, res, adapter.SessionMeta{}, started, time.Duration(*timeoutSec)*time.Second)
		return emitResult(stdout, stderr, *asJSON, res, ExitCodeGoldenRule)
	}
	if *workflowPolicy {
		msg := "--workflow requires a runtime PreToolUse adapter"
		emitError(stdout, stderr, *asJSON, "workflow-write", msg)
		recordGuardAudit(ctx, *repoDir, "cli", "workflow-write", "", Result{Allowed: false, Rule: "workflow-write", Reason: msg}, adapter.SessionMeta{}, started, time.Duration(*timeoutSec)*time.Second)
		return ExitCodeBlocked
	}

	cmdToCheck := strings.TrimSpace(*commandFlag)
	if cmdToCheck == "" {
		extracted, err := ExtractCommandFromHookJSON(stdin)
		if err != nil {
			emitError(stdout, stderr, *asJSON, "hook-input", err.Error())
			recordGuardAudit(ctx, *repoDir, "cli", "command", "", Result{Allowed: false, Rule: "hook-input", Reason: err.Error()}, adapter.SessionMeta{}, started, time.Duration(*timeoutSec)*time.Second)
			return ExitCodeBlocked
		}
		cmdToCheck = extracted
	}

	res := CheckCommandInDir(cmdToCheck, *repoDir)
	recordGuardAudit(ctx, *repoDir, "cli", "command", cmdToCheck, res, adapter.SessionMeta{}, started, time.Duration(*timeoutSec)*time.Second)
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
		if res.Reason != "" {
			fmt.Fprintf(stderr, "WARN [guard/%s]: %s\n", res.Rule, res.Reason)
		}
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

func runRuntimeGuard(
	ctx context.Context,
	runtimeName string,
	commandFlag string,
	goldenRule bool,
	workflowPolicy bool,
	repoDir string,
	baseRef string,
	protected string,
	timeout time.Duration,
	stdin io.Reader,
	stdout, stderr io.Writer,
) int {
	started := time.Now()
	adp, err := adapter.Get(runtimeName)
	if err != nil {
		fmt.Fprintf(stderr, "FAIL [guard/runtime]: %v\n", err)
		recordGuardAudit(ctx, repoDir, runtimeName, "", "", Result{Allowed: false, Rule: "runtime", Reason: err.Error()}, adapter.SessionMeta{}, started, timeout)
		return ExitCodeBlocked
	}

	input, meta, err := adapter.DecodePreToolUseWithMeta(adp, stdin)
	if err != nil {
		res := Result{Allowed: false, Rule: "hook-input", Reason: err.Error()}
		fmt.Fprintf(stderr, "FAIL [guard/hook-input]: %v\n", err)
		recordGuardAudit(ctx, repoDir, runtimeName, "", "", res, meta, started, timeout)
		exitCode, encErr := adp.EncodePreToolUse(stdout, adapter.HookDecision{
			Allowed: false,
			Rule:    "hook-input",
			Reason:  FormatCategorizedReason(res),
		})
		if encErr != nil {
			fmt.Fprintf(stderr, "FAIL [guard/runtime]: %v\n", encErr)
			return ExitCodeBlocked
		}
		return exitCode
	}

	workDir := repoDir
	if strings.TrimSpace(input.CWD) != "" && repoDir == "." {
		workDir = strings.TrimSpace(input.CWD)
	}
	auditTarget := strings.TrimSpace(input.Command)
	if auditTarget == "" {
		auditTarget = strings.TrimSpace(input.TargetPath)
	}

	if isNonShellNonWriteTool(input) {
		res := Result{
			Allowed: true,
			Rule:    "mcp-passthrough",
			Reason:  fmt.Sprintf("non-shell/non-write tool %q passed through", input.ToolName),
		}
		recordGuardAudit(ctx, workDir, runtimeName, input.ToolName, auditTarget, res, meta, started, timeout)
		exitCode, encErr := adp.EncodePreToolUse(stdout, adapter.HookDecision{
			Allowed: true,
			Rule:    res.Rule,
			Reason:  res.Reason,
		})
		if encErr != nil {
			fmt.Fprintf(stderr, "FAIL [guard/runtime]: %v\n", encErr)
			return ExitCodeBlocked
		}
		return exitCode
	}

	if isWorkflowWriteTool(input.ToolName) {
		writeTargets := uniquePaths(targetPaths(input.TargetPaths), input.TargetPath)
		if len(writeTargets) == 0 && strings.EqualFold(strings.TrimSpace(input.ToolName), "apply_patch") {
			writeTargets = extractPatchPaths(input.Command)
		}
		for _, target := range writeTargets {
			if sp := checkHarnessSelfProtectionWrite(target, workDir); !sp.Allowed {
				fmt.Fprintf(stderr, "FAIL [guard/%s]: %s\n", sp.Rule, sp.Reason)
				if sp.Hint != "" {
					fmt.Fprintf(stderr, "Hint: %s\n", sp.Hint)
				}
				recordGuardAudit(ctx, workDir, runtimeName, input.ToolName, auditTarget, sp, meta, started, timeout)
				exitCode, encErr := adp.EncodePreToolUse(stdout, adapter.HookDecision{Allowed: false, Rule: sp.Rule, Reason: FormatCategorizedReason(sp), Hint: sp.Hint})
				if encErr != nil {
					fmt.Fprintf(stderr, "FAIL [guard/runtime]: %v\n", encErr)
					return ExitCodeBlocked
				}
				return exitCode
			}
		}
	}

	if workflowPolicy {
		workflowInput := input
		if strings.TrimSpace(workflowInput.SessionID) == "" {
			workflowInput.SessionID = strings.TrimSpace(meta.SessionID)
		}
		if strings.TrimSpace(workflowInput.TurnID) == "" {
			workflowInput.TurnID = strings.TrimSpace(meta.TurnID)
		}
		if strings.TrimSpace(commandFlag) != "" {
			workflowInput.Command = commandFlag
		}
		res := checkWorkflowPreToolUse(ctx, workflowInput, timeout)
		if !res.Allowed {
			fmt.Fprintf(stderr, "FAIL [guard/%s]: %s\n", res.Rule, res.Reason)
			if res.Hint != "" {
				fmt.Fprintf(stderr, "Hint: %s\n", res.Hint)
			}
			recordGuardAudit(ctx, workDir, runtimeName, input.ToolName, auditTarget, res, meta, started, timeout)
			exitCode, encErr := adp.EncodePreToolUse(stdout, adapter.HookDecision{Allowed: false, Rule: res.Rule, Reason: FormatCategorizedReason(res), Hint: res.Hint})
			if encErr != nil {
				fmt.Fprintf(stderr, "FAIL [guard/runtime]: %v\n", encErr)
				return ExitCodeBlocked
			}
			return exitCode
		}
		if isWorkflowWriteTool(input.ToolName) && !goldenRule {
			recordGuardAudit(ctx, workDir, runtimeName, input.ToolName, auditTarget, res, meta, started, timeout)
			exitCode, encErr := adp.EncodePreToolUse(stdout, adapter.HookDecision{Allowed: true, Rule: "workflow-write"})
			if encErr != nil {
				fmt.Fprintf(stderr, "FAIL [guard/runtime]: %v\n", encErr)
				return ExitCodeBlocked
			}
			return exitCode
		}
	}

	if goldenRule {
		prefixes := parseProtectedPatterns([]string{protected})
		targetPaths := targetPaths(input.TargetPaths)
		var (
			res Result
			err error
		)
		if len(targetPaths) > 1 {
			res = Result{Allowed: true, Rule: "golden-rule"}
			for _, target := range targetPaths {
				fileResult, fileErr := CheckProtectedFileEdit(ctx, workDir, target, prefixes, timeout)
				if fileErr != nil {
					err = fileErr
					break
				}
				if !fileResult.Allowed {
					res = fileResult
					break
				}
			}
		} else if strings.TrimSpace(input.TargetPath) != "" {
			res, err = CheckProtectedFileEdit(ctx, workDir, input.TargetPath, prefixes, timeout)
		} else if isWorkflowShellTool(input.ToolName) && strings.TrimSpace(input.Command) != "" && (isReadOnlyShellForGoldenRule(input.Command) || (workflowPolicy && isVerificationChainForGoldenRule(input.Command))) {
			res = Result{Allowed: true, Rule: "golden-rule"}
		} else {
			res, err = CheckGoldenRule(ctx, workDir, baseRef, prefixes, timeout)
		}
		if err != nil {
			errRes := Result{Allowed: false, Rule: "golden-rule", Reason: err.Error()}
			fmt.Fprintf(stderr, "FAIL [guard/golden-rule]: %v\n", err)
			recordGuardAudit(ctx, workDir, runtimeName, input.ToolName, auditTarget, errRes, meta, started, timeout)
			exitCode, encErr := adp.EncodePreToolUse(stdout, adapter.HookDecision{
				Allowed: false,
				Rule:    "golden-rule",
				Reason:  FormatCategorizedReason(errRes),
			})
			if encErr != nil {
				fmt.Fprintf(stderr, "FAIL [guard/runtime]: %v\n", encErr)
				return ExitCodeBlocked
			}
			return exitCode
		}
		if !res.Allowed {
			fmt.Fprintf(stderr, "FAIL [guard/%s]: %s\n", res.Rule, res.Reason)
			if res.Hint != "" {
				fmt.Fprintf(stderr, "Hint: %s\n", res.Hint)
			}
			recordGuardAudit(ctx, workDir, runtimeName, input.ToolName, auditTarget, res, meta, started, timeout)
			exitCode, encErr := adp.EncodePreToolUse(stdout, adapter.HookDecision{
				Allowed: false,
				Rule:    res.Rule,
				Reason:  FormatCategorizedReason(res),
				Hint:    res.Hint,
			})
			if encErr != nil {
				fmt.Fprintf(stderr, "FAIL [guard/runtime]: %v\n", encErr)
				return ExitCodeBlocked
			}
			return exitCode
		}
		if res.Reason != "" {
			fmt.Fprintf(stderr, "WARN [guard/golden-rule]: %s\n", res.Reason)
		}
		if !workflowPolicy || !isWorkflowShellTool(input.ToolName) {
			recordGuardAudit(ctx, workDir, runtimeName, input.ToolName, auditTarget, res, meta, started, timeout)
			exitCode, encErr := adp.EncodePreToolUse(stdout, adapter.HookDecision{
				Allowed: true,
				Rule:    res.Rule,
			})
			if encErr != nil {
				fmt.Fprintf(stderr, "FAIL [guard/runtime]: %v\n", encErr)
				return ExitCodeBlocked
			}
			return exitCode
		}
	}

	cmdToCheck := strings.TrimSpace(commandFlag)
	if cmdToCheck == "" {
		cmdToCheck = input.Command
	}

	res := CheckCommandInDir(cmdToCheck, workDir)
	reason := res.Reason
	if !res.Allowed {
		fmt.Fprintf(stderr, "FAIL [guard/%s]: %s\n", res.Rule, res.Reason)
		if res.Hint != "" {
			fmt.Fprintf(stderr, "Hint: %s\n", res.Hint)
		}
		reason = FormatCategorizedReason(res)
	}
	recordGuardAudit(ctx, workDir, runtimeName, input.ToolName, cmdToCheck, res, meta, started, timeout)

	exitCode, encErr := adp.EncodePreToolUse(stdout, adapter.HookDecision{
		Allowed: res.Allowed,
		Rule:    res.Rule,
		Reason:  reason,
		Hint:    res.Hint,
	})
	if encErr != nil {
		fmt.Fprintf(stderr, "FAIL [guard/runtime]: %v\n", encErr)
		return ExitCodeBlocked
	}
	return exitCode
}

func isNonShellNonWriteTool(input adapter.PreToolUseInput) bool {
	tool := strings.TrimSpace(input.ToolName)
	if tool == "" {
		return false
	}
	if isWorkflowShellTool(tool) || isWorkflowWriteTool(tool) {
		return false
	}
	if strings.TrimSpace(input.Command) != "" {
		return false
	}
	if strings.TrimSpace(input.TargetPath) != "" || len(targetPaths(input.TargetPaths)) > 0 {
		return false
	}
	return true
}

func isReadOnlyShellForGoldenRule(cmd string) bool {
	chain, err := tokenizeWorkflowChain(cmd)
	if err != nil || len(chain) == 0 {
		return false
	}
	for _, segments := range chain {
		for _, seg := range segments {
			if len(seg) == 0 || isCDCommand(seg) || !isReadOnlyWorkflowCommand(seg) {
				return false
			}
		}
	}
	return true
}

func isVerificationChainForGoldenRule(cmd string) bool {
	chain, err := tokenizeWorkflowChain(cmd)
	if err != nil || len(chain) == 0 {
		return false
	}
	for _, segments := range chain {
		for _, seg := range segments {
			if len(seg) == 0 || isCDCommand(seg) || (!isReadOnlyWorkflowCommand(seg) && !isVerificationShellForGoldenRule(seg)) {
				return false
			}
		}
	}
	return true
}

func isVerificationShellForGoldenRule(args []string) bool {
	if len(args) == 0 {
		return false
	}
	base := filepath.Base(args[0])
	switch base {
	case "go":
		if len(args) < 2 {
			return false
		}
		return args[1] == "vet" || args[1] == "build"
	case "make":
		if len(args) < 2 {
			return false
		}
		for _, arg := range args[1:] {
			switch arg {
			case "vet", "check", "verify", "build":
			default:
				return false
			}
		}
		return true
	default:
		return false
	}
}
