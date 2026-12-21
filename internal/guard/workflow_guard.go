package guard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/VitorJacom/my-agents/internal/adapter"
	"github.com/VitorJacom/my-agents/internal/workflow"
)

func checkWorkflowPreToolUse(ctx context.Context, input adapter.PreToolUseInput, timeout time.Duration) Result {
	workDir := strings.TrimSpace(input.CWD)
	if workDir == "" {
		return Result{Allowed: false, Rule: "workflow-write", Reason: "hook did not provide a working directory"}
	}
	repoRoot, err := workflowRepositoryRoot(ctx, workDir, timeout)
	if err != nil {
		return Result{Allowed: false, Rule: "workflow-write", Reason: fmt.Sprintf("cannot resolve workflow repository: %v", err)}
	}
	engine, err := workflow.Open(repoRoot)
	if err != nil {
		return Result{Allowed: false, Rule: "workflow-write", Reason: fmt.Sprintf("cannot load workflow policy: %v", err)}
	}
	states, err := engine.List()
	if err != nil {
		return Result{Allowed: false, Rule: "workflow-write", Reason: fmt.Sprintf("cannot load workflow state: %v", err)}
	}
	active := activeWorkflows(states)
	if len(active) == 0 {
		return Result{Allowed: true, Rule: "workflow-write"}
	}

	if isWorkflowWriteTool(input.ToolName) {
		paths := uniquePaths(targetPaths(input.TargetPaths), input.TargetPath)
		if len(paths) == 0 && strings.EqualFold(strings.TrimSpace(input.ToolName), "apply_patch") {
			paths = extractPatchPaths(input.Command)
		}
		if len(paths) == 0 {
			return Result{Allowed: false, Rule: "workflow-write", Reason: "write target cannot be identified while a workflow is active"}
		}
		for _, target := range paths {
			if !filepath.IsAbs(target) {
				target = filepath.Join(workDir, target)
			}
			var authorizeErr error
			if sameCanonicalPath(workDir, repoRoot) && singleActiveSoloBolt(active) {
				authorizeErr = engine.AuthorizeWrite(target)
			} else {
				authorizeErr = engine.AuthorizeWriteFromCWD(target, workDir)
			}
			if authorizeErr != nil {
				if errors.Is(authorizeErr, workflow.ErrWorkflowVerificationWriteBlocked) && authorizeVerificationTestWrite(target, workDir, repoRoot, active) {
					continue
				}
				return Result{Allowed: false, Rule: "workflow-write", Reason: authorizeErr.Error(), Hint: "write specifications only under the active workflow artifact directory; implementation changes must target the approved Bolt files; verification may add only new protected test files"}
			}
		}
		return Result{Allowed: true, Rule: "workflow-write"}
	}

	if isWorkflowShellTool(input.ToolName) {
		return authorizeWorkflowCommand(engine, input.Command, workDir, repoRoot, active)
	}
	return Result{Allowed: false, Rule: "workflow-write", Reason: fmt.Sprintf("tool %q is not authorized while a workflow is active", input.ToolName)}
}

func authorizeVerificationTestWrite(target, workDir, repoRoot string, states []workflow.WorkflowState) bool {
	absoluteTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	if _, err := os.Lstat(absoluteTarget); err == nil || !errors.Is(err, os.ErrNotExist) {
		return false // QA may create a test, but may not overwrite one.
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(absoluteTarget))
	if err != nil {
		return false // Require an existing, resolved parent for QA file creation.
	}
	canonicalTarget := filepath.Join(parent, filepath.Base(absoluteTarget))
	cfg, found, err := LoadProjectConfig(repoRoot)
	if err != nil || (found && cfg.DisableGoldenRule) {
		return false
	}
	patterns := cfg.ProtectedTests
	if len(patterns) == 0 {
		patterns = []string{DefaultProtectedPrefix}
	}
	rel, err := filepath.Rel(repoRoot, canonicalTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	rel = filepath.ToSlash(rel)
	protected := false
	for _, pattern := range parseProtectedPatterns(patterns) {
		if matchesProtected(rel, pattern) {
			protected = true
			break
		}
	}
	if !protected {
		return false
	}
	for _, state := range states {
		if state.Status != workflow.StatusActive || state.Stage != workflow.StageVerify || state.PendingApproval != nil || state.BoltIndex < 0 || state.BoltIndex >= len(state.Bolts) {
			continue
		}
		sandbox := filepath.Join(repoRoot, filepath.FromSlash(state.Bolts[state.BoltIndex].SandboxPath))
		resolvedSandbox, err := filepath.EvalSymlinks(sandbox)
		if err == nil && insidePath(canonicalTarget, resolvedSandbox) && (insidePath(workDir, resolvedSandbox) || (sameCanonicalPath(workDir, repoRoot) && singleActiveSoloBolt(states))) {
			return true
		}
	}
	return false
}

func activeWorkflows(states []workflow.WorkflowState) []workflow.WorkflowState {
	active := make([]workflow.WorkflowState, 0, len(states))
	for _, state := range states {
		if state.Status != workflow.StatusComplete && state.Status != workflow.StatusRejected {
			active = append(active, state)
		}
	}
	return active
}

func workflowRepositoryRoot(ctx context.Context, workDir string, timeout time.Duration) (string, error) {
	info, err := os.Stat(workDir)
	if err != nil || !info.IsDir() {
		if err == nil {
			err = errors.New("working directory is not a directory")
		}
		return "", err
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	commonDir, err := runGit(ctx, workDir, timeout, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err == nil {
		commonDir = strings.TrimSpace(commonDir)
		if commonDir != "" {
			abs, absErr := filepath.Abs(commonDir)
			if absErr != nil {
				return "", absErr
			}
			// Linked worktrees share the main checkout's .git directory.
			if filepath.Base(filepath.Clean(abs)) == ".git" {
				return filepath.Dir(abs), nil
			}
		}
		root, rootErr := runGit(ctx, workDir, timeout, "rev-parse", "--show-toplevel")
		if rootErr != nil {
			return "", rootErr
		}
		return filepath.Abs(strings.TrimSpace(root))
	}
	// Workflows can also be used in a local non-Git directory.
	return filepath.Abs(workDir)
}

func isWorkflowWriteTool(toolName string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "write_file", "edit_file", "replace_file_content", "write_to_file", "multi_replace_file_content", "apply_patch", "edit", "write", "notebookedit", "multiedit":
		return true
	default:
		return false
	}
}

func isWorkflowShellTool(toolName string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "run_command", "bash":
		return true
	default:
		return false
	}
}

func authorizeWorkflowCommand(engine *workflow.Engine, command, workDir, repoRoot string, active []workflow.WorkflowState) Result {
	segments, err := tokenizeWorkflowCommand(command)
	if err != nil || len(segments) == 0 {
		return Result{
			Allowed: false,
			Rule:    "workflow-command",
			Reason:  "shell command is ambiguous while a workflow is active",
			Hint:    "run one simple command per call without &&, ;, >, or < (pipes like printf '{...}' | ./bin/mya workflow report <id> are allowed); use file write/patch tools to create or edit files",
		}
	}
	if len(segments) == 1 && isMYAWorkflowCommand(segments[0]) {
		return Result{Allowed: true, Rule: "workflow-command"}
	}
	if len(segments) > 0 && isMYAApprovalCommand(segments[0]) && !chatApprovalEnabled(repoRoot) {
		return Result{Allowed: false, Rule: "workflow-command", Reason: "workflow approval requires terminal execution unless approval_mode is chat"}
	}
	if len(segments) == 1 && isMYAApprovalCommand(segments[0]) && chatApprovalEnabled(repoRoot) {
		return Result{Allowed: true, Rule: "workflow-command"}
	}
	if len(segments) == 1 && isWorkflowIntegrationGateCommand(engine, segments[0], workDir, repoRoot, active) {
		return Result{Allowed: true, Rule: "workflow-command"}
	}
	if len(segments) == 1 && isReadOnlyWorkflowCommand(segments[0]) {
		return Result{Allowed: true, Rule: "workflow-command"}
	}
	if len(segments) == 1 && isArtifactDirCreationCommand(segments[0], workDir, repoRoot, active) {
		return Result{Allowed: true, Rule: "workflow-command"}
	}
	if len(segments) == 1 && isSandboxCreationCommand(segments[0]) {
		if activeStage(active, workflow.StagePrepareSandbox) {
			return Result{Allowed: true, Rule: "workflow-command"}
		}
		return Result{Allowed: false, Rule: "workflow-command", Reason: "sandbox creation is allowed only for an approved Bolt"}
	}
	if len(segments) == 1 && (isBuildOrVerificationCommand(segments[0]) || isProjectAllowedCommand(repoRoot, segments[0])) {
		if activeSandboxCWD(engine, workDir, repoRoot, active) {
			if isBuildOrVerificationCommand(segments[0]) && !verificationWritesAllowed(engine, workDir, segments[0]) {
				return Result{Allowed: false, Rule: "workflow-command", Reason: "command output is outside the approved Bolt files"}
			}
			return Result{Allowed: true, Rule: "workflow-command"}
		}
		return Result{Allowed: false, Rule: "workflow-command", Reason: "command requires the active Bolt sandbox"}
	}
	if len(segments) > 1 && pipelineFeedsWorkflow(segments) {
		return Result{Allowed: true, Rule: "workflow-command"}
	}
	return Result{Allowed: false, Rule: "workflow-command", Reason: "command is outside the active workflow's deterministic shell allowlist", Hint: "use read-only inspection commands, build/test/format commands inside the approved Bolt sandbox, or project executables listed in .mya.json allowed_commands"}
}

var forbiddenAllowedCommands = map[string]struct{}{
	"mya": {}, "aidd": {}, "sh": {}, "bash": {}, "zsh": {}, "dash": {}, "fish": {}, "ksh": {}, "csh": {}, "tcsh": {},
	"cmd": {}, "cmd.exe": {}, "powershell": {}, "pwsh": {}, "git": {}, "rm": {}, "mv": {}, "cp": {}, "chmod": {},
	"chown": {}, "sudo": {}, "su": {}, "env": {}, "xargs": {}, "find": {}, "dd": {}, "mkfs": {}, "ln": {}, "tee": {},
	"kill": {}, "pkill": {},
}

func isProjectAllowedCommand(repoRoot string, args []string) bool {
	if len(args) == 0 {
		return false
	}
	cfg, found, err := LoadProjectConfig(repoRoot)
	if err != nil || !found || len(cfg.AllowedCommands) == 0 {
		return false
	}
	base := filepath.Base(args[0])
	if base == "" {
		return false
	}
	if _, forbidden := forbiddenAllowedCommands[strings.ToLower(base)]; forbidden {
		return false
	}
	for _, allowed := range cfg.AllowedCommands {
		allowed = strings.TrimSpace(allowed)
		if allowed == "" || strings.ContainsAny(allowed, `/\`) {
			continue
		}
		if _, forbidden := forbiddenAllowedCommands[strings.ToLower(allowed)]; forbidden {
			continue
		}
		if allowed == base {
			return true
		}
	}
	return false
}

func isWorkflowIntegrationGateCommand(engine *workflow.Engine, args []string, workDir, repoRoot string, active []workflow.WorkflowState) bool {
	if len(args) < 3 || filepath.Base(args[0]) != "mya" || (args[1] != "contract-integration-gate" && args[1] != "gate") || len(active) != 1 {
		return false
	}
	state := active[0]
	if state.Status != workflow.StatusActive || state.Stage != workflow.StageReview || state.PendingApproval != nil || state.BoltIndex < 0 || state.BoltIndex >= len(state.Bolts) {
		return false
	}
	values := make(map[string]string)
	for i := 2; i < len(args); i++ {
		if strings.HasPrefix(args[i], "--") {
			key := strings.TrimPrefix(args[i], "--")
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
				values[key] = args[i+1]
				i++
			}
		}
	}
	if values["workflow-id"] != state.ID || values["workflow-repo"] == "" || values["test-cmd"] == "" || values["test-exit-code"] != "" || values["coverage"] == "" {
		return false
	}
	for _, arg := range args {
		if arg == "--skip-hygiene" || arg == "--hygiene-only" {
			return false
		}
	}
	testCommand, err := tokenizeWorkflowCommand(values["test-cmd"])
	if err != nil || len(testCommand) != 1 || !isBuildOrVerificationCommand(testCommand[0]) {
		return false
	}
	root, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return false
	}
	providedRoot, err := filepath.EvalSymlinks(values["workflow-repo"])
	if err != nil || providedRoot != root {
		return false
	}
	sandbox := filepath.Join(root, filepath.FromSlash(state.Bolts[state.BoltIndex].SandboxPath))
	sandbox, err = filepath.EvalSymlinks(sandbox)
	if err != nil {
		return false
	}
	workDir, err = filepath.EvalSymlinks(workDir)
	if err != nil || workDir != sandbox {
		return false
	}
	if values["repo"] != "" {
		repo, err := filepath.EvalSymlinks(values["repo"])
		if err != nil || repo != sandbox {
			return false
		}
	}
	if _, _, err := engine.VerifyImplementationFingerprint(state.ID); err != nil {
		return false
	}
	return true
}

// tokenizeWorkflowCommand accepts simple commands and pipelines only. Other
// shell operators, substitutions, and multiline commands are denied.
func tokenizeWorkflowCommand(command string) ([][]string, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return nil, errors.New("empty command")
	}
	var (
		segments [][]string
		tokens   []string
		token    strings.Builder
		quote    rune
		escaped  bool
		hasToken bool
	)
	flushToken := func() {
		if hasToken {
			tokens = append(tokens, token.String())
			token.Reset()
			hasToken = false
		}
	}
	flushSegment := func() error {
		flushToken()
		if len(tokens) == 0 {
			return errors.New("empty pipeline segment")
		}
		segments = append(segments, tokens)
		tokens = nil
		return nil
	}
	for _, char := range command {
		if escaped {
			token.WriteRune(char)
			hasToken = true
			escaped = false
			continue
		}
		if quote != '\'' && char == '\\' {
			escaped = true
			hasToken = true
			continue
		}
		if quote != 0 {
			if char == quote {
				quote = 0
			} else {
				token.WriteRune(char)
			}
			hasToken = true
			continue
		}
		switch char {
		case '\'', '"':
			quote = char
			hasToken = true
		case '|':
			if err := flushSegment(); err != nil {
				return nil, err
			}
		case ' ', '\t':
			flushToken()
		case ';', '&', '>', '<', '`', '$', '\n', '\r', '(', ')':
			return nil, fmt.Errorf("unsupported shell operator %q", char)
		default:
			token.WriteRune(char)
			hasToken = true
		}
	}
	if quote != 0 || escaped {
		return nil, errors.New("unterminated quote or escape")
	}
	if err := flushSegment(); err != nil {
		return nil, err
	}
	return segments, nil
}

func isMYAWorkflowCommand(args []string) bool {
	if len(args) < 3 || filepath.Base(args[0]) != "mya" || args[1] != "workflow" {
		return false
	}
	// Approval is a human action and must be executed outside the agent's
	// intercepted tool path unless .mya.json explicitly opts into chat mode.
	switch args[2] {
	case "start", "next", "report", "status", "list":
		return true
	default:
		return false
	}
}

func isMYAApprovalCommand(args []string) bool {
	if len(args) < 2 || filepath.Base(args[0]) != "mya" {
		return false
	}
	if args[1] == "approve" {
		return true
	}
	return len(args) >= 3 && args[1] == "workflow" && args[2] == "approve"
}

func chatApprovalEnabled(repoRoot string) bool {
	cfg, found, err := LoadProjectConfig(repoRoot)
	if err != nil || !found {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(cfg.ApprovalMode), "chat")
}

func isSandboxCreationCommand(args []string) bool {
	return len(args) >= 3 && filepath.Base(args[0]) == "mya" && args[1] == "sandbox" && args[2] == "create"
}

func isArtifactDirCreationCommand(args []string, workDir, repoRoot string, active []workflow.WorkflowState) bool {
	if len(args) < 2 || filepath.Base(args[0]) != "mkdir" || len(active) == 0 {
		return false
	}
	var targets []string
	for _, arg := range args[1:] {
		if arg == "-p" || arg == "--parents" {
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return false
		}
		targets = append(targets, arg)
	}
	if len(targets) == 0 {
		return false
	}
	resolvedRoot, err := resolveCanonicalPath(repoRoot)
	if err != nil {
		return false
	}
	for _, target := range targets {
		absTarget := target
		if !filepath.IsAbs(absTarget) {
			absTarget = filepath.Join(workDir, absTarget)
		}
		canonicalTarget, err := resolveCanonicalPath(absTarget)
		if err != nil {
			return false
		}
		allowed := false
		for _, state := range active {
			if state.Status != workflow.StatusActive || state.PendingApproval != nil || (state.Stage != workflow.StageInitialize && state.Stage != workflow.StageIdeate && state.Stage != workflow.StageSpecify && state.Stage != workflow.StageOperationSummary) {
				continue
			}
			expectedArtDir := filepath.Join(resolvedRoot, ".mya", "workflows", state.ID, "artifacts")
			resolvedArtDir, err := resolveCanonicalPath(expectedArtDir)
			if err != nil || resolvedArtDir != expectedArtDir {
				continue
			}
			if canonicalTarget == expectedArtDir || insidePath(canonicalTarget, expectedArtDir) {
				allowed = true
				break
			}
		}
		if !allowed {
			return false
		}
	}
	return true
}

func resolveCanonicalPath(raw string) (string, error) {
	abs, err := filepath.Abs(filepath.Clean(strings.TrimSpace(raw)))
	if err != nil {
		return "", err
	}
	cursor := abs
	var missing []string
	for {
		resolved, evalErr := filepath.EvalSymlinks(cursor)
		if evalErr == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(evalErr, os.ErrNotExist) {
			return "", evalErr
		}
		parent := filepath.Dir(cursor)
		if parent == cursor {
			return "", evalErr
		}
		missing = append(missing, filepath.Base(cursor))
		cursor = parent
	}
}

func sameCanonicalPath(left, right string) bool {
	canonicalLeft, err := resolveCanonicalPath(left)
	if err != nil {
		return false
	}
	canonicalRight, err := resolveCanonicalPath(right)
	return err == nil && canonicalLeft == canonicalRight
}

func singleActiveSoloBolt(active []workflow.WorkflowState) bool {
	if len(active) != 1 {
		return false
	}
	state := active[0]
	if state.Status != workflow.StatusActive || state.PendingApproval != nil || (state.Stage != workflow.StageImplement && state.Stage != workflow.StageVerify) || state.BoltIndex < 0 || state.BoltIndex >= len(state.Bolts) {
		return false
	}
	boltID := state.Bolts[state.BoltIndex].ID
	if len(state.ExecutionWaves) == 0 {
		return true
	}
	for _, wave := range state.ExecutionWaves {
		for _, id := range wave {
			if id == boltID {
				return len(wave) == 1
			}
		}
	}
	return false
}

func isReadOnlyWorkflowCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch filepath.Base(args[0]) {
	case "pwd", "ls", "cat", "head", "tail", "rg", "grep", "wc", "file", "which":
		return true
	case "command":
		if len(args) < 3 || (args[1] != "-v" && args[1] != "-V") {
			return false
		}
		for _, arg := range args[2:] {
			if strings.HasPrefix(arg, "-") {
				return false
			}
		}
		return true
	case "find":
		for _, arg := range args[1:] {
			if arg == "-delete" || strings.HasPrefix(arg, "-exec") || strings.HasPrefix(arg, "-ok") || strings.HasPrefix(arg, "-fprint") || arg == "-fls" {
				return false
			}
		}
		return true
	case "git":
		if len(args) < 2 {
			return false
		}
		switch args[1] {
		case "status", "diff", "log", "show", "rev-parse":
			for _, arg := range args[2:] {
				if arg == "--output" || strings.HasPrefix(arg, "--output=") || arg == "-o" {
					return false
				}
			}
			return true
		case "worktree":
			return (len(args) == 3 && args[2] == "list") || (len(args) == 4 && args[2] == "list" && args[3] == "--porcelain")
		case "branch":
			if len(args) == 3 && args[2] == "--show-current" {
				return true
			}
			listingFlag := false
			for _, arg := range args[2:] {
				switch arg {
				case "--list", "-l", "-a", "--all", "-r", "--remotes", "-v", "-vv", "--verbose", "--no-color", "--color", "--abbrev", "--no-abbrev":
					if arg == "--list" || arg == "-l" || arg == "-a" || arg == "--all" || arg == "-r" || arg == "--remotes" {
						listingFlag = true
					}
				default:
					if !strings.HasPrefix(arg, "--sort=") && !strings.HasPrefix(arg, "--format=") && !strings.HasPrefix(arg, "--color=") {
						return false
					}
				}
			}
			return listingFlag
		case "config":
			mode := ""
			positionalCount := 0
			for _, arg := range args[2:] {
				switch arg {
				case "--get", "--get-all", "--get-regexp", "--list", "-l", "--show-origin", "--show-scope", "--local", "--global", "--system", "--worktree", "--null", "-z", "--name-only":
					currentMode := ""
					switch arg {
					case "--get", "--get-all", "--get-regexp":
						currentMode = arg
					case "--list", "-l":
						currentMode = "list"
					}
					if currentMode != "" {
						if mode != "" && mode != currentMode {
							return false
						}
						mode = currentMode
					}
				case "--file", "-f", "--blob", "--unset", "--unset-all", "--add", "--replace-all", "--edit", "-e", "--remove-section", "--rename-section":
					return false
				default:
					if strings.HasPrefix(arg, "-") {
						return false
					}
					positionalCount++
				}
			}
			switch mode {
			case "list":
				return positionalCount == 0
			case "--get", "--get-all", "--get-regexp":
				return positionalCount == 1
			default:
				return false
			}
		default:
			return false
		}
	case "go":
		return len(args) >= 2 && (args[1] == "version" || args[1] == "list")
	default:
		return false
	}
}

func isBuildOrVerificationCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	base := filepath.Base(args[0])
	if base == "go" && len(args) >= 2 {
		action := args[1]
		for i := 2; i < len(args); i++ {
			arg := args[i]
			switch action {
			case "test":
				if arg == "-race" || arg == "-cover" {
					continue
				}
				if strings.HasPrefix(arg, "-") || !safePackageArgument(arg) {
					return false
				}
			case "vet":
				if strings.HasPrefix(arg, "-") || !safePackageArgument(arg) {
					return false
				}
			default:
				return false
			}
		}
		return action == "test" || action == "vet"
	}
	if base == "gofmt" {
		for _, arg := range args[1:] {
			if strings.HasPrefix(arg, "-") && arg != "-w" && arg != "-s" && arg != "-d" && arg != "-l" {
				return false
			}
		}
		return true
	}
	return false
}

func safePackageArgument(arg string) bool {
	if arg == "" || strings.HasPrefix(arg, "/") {
		return false
	}
	for _, segment := range strings.Split(arg, "/") {
		if segment == ".." || segment == "" {
			return false
		}
	}
	for _, char := range arg {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') || strings.ContainsRune("._/-", char) {
			continue
		}
		return false
	}
	return true
}

func verificationWritesAllowed(engine *workflow.Engine, workDir string, args []string) bool {
	base := filepath.Base(args[0])
	var targets []string
	write := false
	if base == "gofmt" {
		for _, arg := range args[1:] {
			if arg == "-w" || strings.HasPrefix(arg, "-w") {
				write = true
				continue
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
			targets = append(targets, arg)
		}
	} else {
		return true
	}
	if !write {
		return true
	}
	if len(targets) == 0 {
		return false
	}
	for _, target := range targets {
		if !filepath.IsAbs(target) {
			target = filepath.Join(workDir, target)
		}
		if err := engine.AuthorizeWriteFromCWD(target, workDir); err != nil {
			return false
		}
	}
	return true
}

func activeStage(states []workflow.WorkflowState, stage workflow.Stage) bool {
	for _, state := range states {
		if state.Status == workflow.StatusActive && state.Stage == stage && state.PendingApproval == nil {
			return true
		}
	}
	return false
}

func activeSandboxCWD(engine *workflow.Engine, workDir, repoRoot string, states []workflow.WorkflowState) bool {
	workDir, err := filepath.Abs(workDir)
	if err != nil {
		return false
	}
	for _, state := range states {
		if state.Status != workflow.StatusActive || state.PendingApproval != nil || (state.Stage != workflow.StageImplement && state.Stage != workflow.StageVerify) || state.BoltIndex < 0 || state.BoltIndex >= len(state.Bolts) {
			continue
		}
		sandbox := filepath.Join(repoRoot, filepath.FromSlash(state.Bolts[state.BoltIndex].SandboxPath))
		if insidePath(workDir, sandbox) {
			directive, err := engine.Next(state.ID)
			if err != nil || directive.Kind != workflow.DirectiveDispatch {
				continue
			}
			if state.Stage == workflow.StageVerify && directive.Role == "quality-engineer" {
				return true
			}
			if state.Stage == workflow.StageImplement && directive.Role == "implementer" {
				for _, target := range state.Bolts[state.BoltIndex].TargetFiles {
					if engine.AuthorizeWriteFromCWD(filepath.Join(sandbox, filepath.FromSlash(target)), workDir) == nil {
						return true
					}
				}
			}
		}
	}
	return false
}

func insidePath(target, root string) bool {
	target, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func pipelineFeedsWorkflow(segments [][]string) bool {
	if len(segments) < 2 || !isMYAWorkflowCommand(segments[len(segments)-1]) {
		return false
	}
	for _, segment := range segments[:len(segments)-1] {
		if len(segment) == 0 {
			return false
		}
		switch filepath.Base(segment[0]) {
		case "printf", "echo", "cat":
		default:
			return false
		}
	}
	return true
}

func uniquePaths(paths []string, first string) []string {
	items := append([]string(nil), paths...)
	if strings.TrimSpace(first) != "" {
		items = append(items, first)
	}
	seen := make(map[string]struct{}, len(items))
	result := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, exists := seen[item]; exists {
			continue
		}
		seen[item] = struct{}{}
		result = append(result, item)
	}
	return result
}

func targetPaths(paths *adapter.TargetPathList) []string {
	if paths == nil {
		return nil
	}
	return []string(*paths)
}

func extractPatchPaths(patch string) []string {
	var paths []string
	for _, line := range strings.Split(patch, "\n") {
		line = strings.TrimSpace(line)
		for _, prefix := range []string{"*** Update File:", "*** Add File:", "*** Delete File:", "*** Move to:"} {
			if strings.HasPrefix(line, prefix) {
				if path := strings.TrimSpace(strings.TrimPrefix(line, prefix)); path != "" {
					paths = append(paths, path)
				}
			}
		}
	}
	return uniquePaths(paths, "")
}
