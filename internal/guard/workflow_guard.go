package guard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/VitorJacom/my-agents/internal/adapter"
	"github.com/VitorJacom/my-agents/internal/sandbox"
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
	states, err := engine.ListActive()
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
			if sameCanonicalPath(workDir, repoRoot) {
				state, bolt, sandbox, found, ambiguous := owningActiveBolt(repoRoot, target, active)
				if ambiguous {
					return Result{Allowed: false, Rule: "workflow-write", Reason: workflow.ErrWorkflowWriteBlocked.Error() + ": multiple active workflows claim target sandbox"}
				}
				if found {
					if state.Stage == workflow.StageReview || state.Stage == workflow.StageOperationSummary {
						authorizeErr = engine.AuthorizeWriteFromCWD(target, sandbox)
					} else if isSoloBolt(state) || isAGYWriteTool(input.ToolName) || strings.EqualFold(strings.TrimSpace(input.ToolName), "apply_patch") {
						if state.Stage == workflow.StageVerify {
							if hasMergeHead(sandbox) {
								authorizeErr = engine.AuthorizeWriteFromCWD(target, sandbox)
							} else {
								authorizeErr = workflow.ErrWorkflowVerificationWriteBlocked
							}
						} else {
							authorizeErr = engine.AuthorizeWriteForBolt(state.ID, bolt.ID, target, sandbox)
							if authorizeErr != nil && hasMergeHead(sandbox) {
								authorizeErr = engine.AuthorizeWriteFromCWD(target, sandbox)
							}
						}
					} else if hasMergeHead(sandbox) {
						authorizeErr = engine.AuthorizeWriteFromCWD(target, sandbox)
					} else {
						authorizeErr = engine.AuthorizeWriteFromCWD(target, workDir)
					}
				} else {
					authorizeErr = engine.AuthorizeWrite(target)
				}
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
		return authorizeWorkflowCommandWithSession(engine, input.Command, workDir, repoRoot, active, input.SessionID)
	}
	if isNonShellNonWriteTool(input) {
		return Result{
			Allowed: true,
			Rule:    "mcp-passthrough",
			Reason:  fmt.Sprintf("non-shell/non-write tool %q passed through", input.ToolName),
		}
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
	parsedPatterns := parseProtectedPatterns(patterns)
	for _, state := range states {
		if state.Status != workflow.StatusActive || state.Stage != workflow.StageVerify || state.PendingApproval != nil {
			continue
		}
		for _, idx := range workflow.ActiveWaveBoltIndices(state) {
			if idx < 0 || idx >= len(state.Bolts) || strings.TrimSpace(state.Bolts[idx].SandboxPath) == "" {
				continue
			}
			sandbox := filepath.Join(repoRoot, filepath.FromSlash(state.Bolts[idx].SandboxPath))
			resolvedSandbox, err := filepath.EvalSymlinks(sandbox)
			if err != nil || !insidePath(canonicalTarget, resolvedSandbox) {
				continue
			}
			if !insidePath(workDir, resolvedSandbox) && !sameCanonicalPath(workDir, repoRoot) {
				continue
			}
			rel, err := filepath.Rel(resolvedSandbox, canonicalTarget)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			rel = filepath.ToSlash(rel)
			for _, pattern := range parsedPatterns {
				if matchesProtected(rel, pattern) {
					return true
				}
			}
		}
	}
	return false
}

func activeWorkflows(states []workflow.WorkflowState) []workflow.WorkflowState {
	active := make([]workflow.WorkflowState, 0, len(states))
	for _, state := range states {
		if state.Status != workflow.StatusComplete && state.Status != workflow.StatusRejected && state.Status != workflow.StatusCanceled {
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
			// Linked worktrees share the main checkout .git directory.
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

func isAGYWriteTool(toolName string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "write_file", "edit_file", "replace_file_content", "write_to_file", "multi_replace_file_content":
		return true
	default:
		return false
	}
}

func singleActiveWaveExecution(active []workflow.WorkflowState) bool {
	if len(active) != 1 {
		return false
	}
	state := active[0]
	return state.Status == workflow.StatusActive && state.PendingApproval == nil && (state.Stage == workflow.StageImplement || state.Stage == workflow.StageVerify)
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

func authorizeWorkflowCommandWithSession(engine *workflow.Engine, command, workDir, repoRoot string, active []workflow.WorkflowState, sessionID string) Result {
	chain, seps, err := tokenizeWorkflowChainInternal(command, true, true)
	if err != nil || len(chain) == 0 {
		if err != nil && (strings.Contains(err.Error(), "unsupported shell operator '>'") || strings.Contains(err.Error(), "unsupported shell operator '<'")) {
			return Result{
				Allowed: false,
				Rule:    "workflow-command",
				Reason:  "shell command uses redirection or heredoc while a workflow is active",
				Hint:    "use native file tools (write_file, edit_file, apply_patch) instead of shell redirections/heredocs (>, >>, <<)",
			}
		}
		return Result{
			Allowed: false,
			Rule:    "workflow-command",
			Reason:  "shell command is ambiguous while a workflow is active",
			Hint:    "use simple commands, read-only pipelines, read-only semicolon lists, or cd <approved-sandbox> && <command> chains; avoid >, <, $(...), and background &",
		}
	}
	if slices.Contains(seps, ";") {
		allReadOnly := true
		for _, segments := range chain {
			if !isPureReadOnlySegments(segments, repoRoot) {
				allReadOnly = false
				break
			}
		}
		if allReadOnly {
			return Result{Allowed: true, Rule: "workflow-command"}
		}
		if isSafeTrailingEchoVerificationChain(engine, chain, seps, workDir, repoRoot, active) {
			return Result{Allowed: true, Rule: "workflow-command"}
		}
		rejectedSeg := firstRejectedSemicolonSegment(engine, chain, seps, workDir, repoRoot, active)
		reason := "semicolon-chained command contains a non-read-only item"
		if rejectedSeg != "" {
			reason = fmt.Sprintf("semicolon-chained command rejected segment %q: contains a non-read-only item", rejectedSeg)
		}
		return Result{
			Allowed: false,
			Rule:    "workflow-command",
			Reason:  reason,
			Hint:    "use ; only between pure read-only inspection commands or for a trailing literal '; echo ...' after a verification command",
		}
	}
	virtualCWD := workDir
	singleChainItem := len(chain) == 1
	usedCD := false
	for _, segments := range chain {
		if len(segments) == 1 && isCDCommand(segments[0]) {
			nextCWD, ok := resolveAllowedCDTarget(segments[0], virtualCWD, repoRoot, active)
			if !ok {
				return Result{
					Allowed: false,
					Rule:    "workflow-command",
					Reason:  "cd target is outside the active Bolt sandbox",
					Hint:    "cd only into an approved active Bolt sandbox directory",
				}
			}
			virtualCWD = nextCWD
			usedCD = true
			continue
		}
		if usedCD && len(segments) == 1 && isMYAWorkflowCommand(normalizeMYACommand(segments[0], repoRoot)) {
			return Result{
				Allowed: false,
				Rule:    "workflow-command",
				Reason:  "mya workflow commands cannot follow cd in a chain",
				Hint:    "run mya workflow commands directly without chaining after cd",
			}
		}
		res := authorizeWorkflowChainItemWithSession(engine, segments, virtualCWD, repoRoot, active, singleChainItem, sessionID)
		if !res.Allowed {
			return res
		}
	}
	return Result{Allowed: true, Rule: "workflow-command"}
}

func authorizeWorkflowChainItemWithSession(engine *workflow.Engine, segments [][]string, virtualCWD, repoRoot string, active []workflow.WorkflowState, singleChainItem bool, sessionID string) Result {
	if len(segments) == 1 {
		seg := segments[0]
		norm := normalizeMYACommand(seg, repoRoot)
		if len(norm) >= 2 && filepath.Base(norm[0]) == "mya" && isCleanMYAHelpCommand(norm[1:]) {
			return Result{Allowed: true, Rule: "workflow-command"}
		}
		if singleChainItem && isMYAWorkflowCommand(norm) {
			return authorizeMYAWorkflowCommand(engine, norm, virtualCWD, repoRoot, active, sessionID)
		}
		if singleChainItem && isMYALockCommand(norm) {
			return authorizeMYALockCommand(engine, norm, virtualCWD, repoRoot, active, sessionID)
		}
		if isMYAApprovalCommand(norm) && !chatApprovalEnabled(repoRoot) {
			return Result{Allowed: false, Rule: "workflow-command", Reason: "workflow approval requires terminal execution unless approval_mode is chat"}
		}
		if singleChainItem && isMYAApprovalCommand(norm) && chatApprovalEnabled(repoRoot) {
			return Result{Allowed: true, Rule: "workflow-command"}
		}
		if isMYAAllowCmdCommand(norm) {
			if !chatApprovalEnabled(repoRoot) {
				return Result{Allowed: false, Rule: "workflow-command", Reason: "allow-cmd requires terminal execution unless approval_mode is chat"}
			}
			if bin := allowCmdTargetBinary(norm); isScriptInterpreterBinary(bin) {
				return Result{
					Allowed: false,
					Rule:    "workflow-command",
					Reason:  fmt.Sprintf("allow-cmd for script interpreter %q requires terminal execution", bin),
					Hint:    "run 'mya allow-cmd <binary>' directly in your terminal if this project requires it",
				}
			}
			if singleChainItem {
				return Result{Allowed: true, Rule: "workflow-command"}
			}
		}
		if singleChainItem && isWorkflowIntegrationGateCommand(engine, norm, virtualCWD, repoRoot, active) {
			return Result{Allowed: true, Rule: "workflow-command"}
		}
		if singleChainItem {
			if matched, reason, hint := diagnoseWorkflowIntegrationGateCommand(engine, norm, virtualCWD, repoRoot, active); matched && reason != "" {
				return Result{
					Allowed: false,
					Rule:    "workflow-command",
					Reason:  reason,
					Hint:    hint,
				}
			}
		}
		stripped, _, envReason, envOK := stripSafeInlineEnvDetailed(seg)
		if !envOK {
			return Result{
				Allowed: false,
				Rule:    "workflow-command",
				Reason:  envReason,
				Hint:    "remove blocked or invalid inline environment variables; only up to 8 safe UPPER_SNAKE_CASE variables are allowed before build, test, or verification commands",
			}
		}
		if isSandboxVerificationCommand(engine, stripped, virtualCWD, repoRoot, active) {
			return Result{Allowed: true, Rule: "workflow-command"}
		}
		if isReadOnlyWorkflowCommand(stripReadOnlyNegation(norm)) {
			return Result{Allowed: true, Rule: "workflow-command"}
		}
		if isArtifactDirCreationCommand(seg, virtualCWD, repoRoot, active) {
			return Result{Allowed: true, Rule: "workflow-command"}
		}
		if singleChainItem && isSandboxCreationCommand(norm) {
			if activeStage(active, workflow.StagePrepareSandbox) {
				return Result{Allowed: true, Rule: "workflow-command"}
			}
			return Result{Allowed: false, Rule: "workflow-command", Reason: "sandbox creation is allowed only for an approved Bolt"}
		}
		if singleChainItem && isApprovedSandboxLifecycleCommandWithEngine(engine, norm, repoRoot, active) {
			return Result{Allowed: true, Rule: "workflow-command"}
		}
		if isActiveBoltSandboxGitCommand(engine, seg, virtualCWD, repoRoot, active) ||
			isApprovedSandboxGitCommitCommand(seg, virtualCWD, repoRoot, active) {
			return Result{Allowed: true, Rule: "workflow-command"}
		}
		if isSandboxConfinedRM(seg, virtualCWD, repoRoot, active) {
			return Result{Allowed: true, Rule: "workflow-command"}
		}
		if isBuildOrVerificationCommand(stripped) || isProjectAllowedCommand(repoRoot, stripped) {
			if isInlineEvalFileWrite(stripped) {
				return Result{
					Allowed: false,
					Rule:    "workflow-command",
					Reason:  "inline script file mutation is blocked while a workflow is active",
					Hint:    "use structured file edit tools targeting the approved Bolt files instead of inline script writes",
				}
			}
			inSandbox := activeSandboxCWD(engine, virtualCWD, repoRoot, active)
			allowedFromRoot := !inSandbox && isProjectAllowedCommand(repoRoot, stripped) && sameCanonicalPath(virtualCWD, repoRoot) && hasApprovedSandboxPathFlag(stripped, virtualCWD, repoRoot, active)
			if inSandbox || allowedFromRoot {
				if isBuildOrVerificationCommand(stripped) && !verificationWritesAllowed(engine, virtualCWD, repoRoot, active, stripped) {
					return Result{Allowed: false, Rule: "workflow-command", Reason: "command output is outside the approved Bolt files"}
				}
				return Result{Allowed: true, Rule: "workflow-command"}
			}
			return wrongCWDSandboxDenial(active)
		}
		if singleChainItem && chatApprovalEnabled(repoRoot) && sameCanonicalPath(virtualCWD, repoRoot) && isSafeChatApprovalGitIntegrationCommand(seg) {
			return Result{Allowed: true, Rule: "workflow-command"}
		}
		if hint := sandboxFastForwardHint(seg, active); hint != "" {
			return Result{Allowed: false, Rule: "workflow-command", Reason: "sandbox fast-forward blocked by active workflows", Hint: hint}
		}
		return Result{Allowed: false, Rule: "workflow-command", Reason: "command is outside the active workflow's deterministic shell allowlist", Hint: workflowDeniedHintForRepo(repoRoot, norm)}
	}
	if len(segments) > 1 {
		if singleChainItem && pipelineFeedsWorkflowWithRoot(segments, repoRoot) {
			norm := normalizeMYACommand(segments[len(segments)-1], repoRoot)
			return authorizeMYAWorkflowCommand(engine, norm, virtualCWD, repoRoot, active, sessionID)
		}
		allReadOnly := true
		for _, seg := range segments {
			if !isReadOnlyWorkflowCommand(stripReadOnlyNegation(normalizeMYACommand(seg, repoRoot))) {
				allReadOnly = false
				break
			}
		}
		if allReadOnly {
			return Result{Allowed: true, Rule: "workflow-command"}
		}
		// Allow verification or project-allowed command piped to read-only viewers.
		var badPipeSeg []string
		for _, seg := range segments[1:] {
			if !isReadOnlyWorkflowCommand(stripReadOnlyNegation(normalizeMYACommand(seg, repoRoot))) {
				badPipeSeg = seg
				break
			}
		}
		if len(badPipeSeg) == 0 {
			firstRes := authorizeWorkflowChainItemWithSession(engine, segments[:1], virtualCWD, repoRoot, active, false, sessionID)
			if firstRes.Allowed {
				return Result{Allowed: true, Rule: "workflow-command"}
			}
			rejected := formatCommandSegment(segments[0])
			if firstRes.Reason == "sandbox fast-forward blocked by active workflows" {
				return Result{
					Allowed: false,
					Rule:    "workflow-command",
					Reason:  fmt.Sprintf("pipeline segment %q is outside the active workflow's deterministic shell allowlist", rejected),
					Hint:    workflowDeniedHintForRepo(repoRoot, normalizeMYACommand(segments[0], repoRoot)),
				}
			}
			reason := firstRes.Reason
			if rejected != "" && !strings.Contains(reason, rejected) {
				reason = fmt.Sprintf("pipeline segment %q denied: %s", rejected, firstRes.Reason)
			}
			return Result{
				Allowed: false,
				Rule:    firstRes.Rule,
				Reason:  reason,
				Hint:    firstRes.Hint,
			}
		}
		return Result{
			Allowed: false,
			Rule:    "workflow-command",
			Reason:  fmt.Sprintf("pipeline segment %q is outside the active workflow's deterministic shell allowlist", formatCommandSegment(badPipeSeg)),
			Hint:    workflowDeniedHintForRepo(repoRoot, normalizeMYACommand(badPipeSeg, repoRoot)),
		}
	}
	return Result{Allowed: false, Rule: "workflow-command", Reason: "command is outside the active workflow's deterministic shell allowlist", Hint: "use read-only inspection commands, build/test/format commands inside the approved Bolt sandbox, or project executables listed in .mya.json allowed_commands"}
}

func isCDCommand(args []string) bool {
	return len(args) > 0 && args[0] == "cd"
}

func resolveAllowedCDTarget(args []string, virtualCWD, repoRoot string, active []workflow.WorkflowState) (string, bool) {
	if len(args) != 2 || args[0] != "cd" {
		return "", false
	}
	raw := strings.TrimSpace(args[1])
	if raw == "" || raw == "-" || strings.HasPrefix(raw, "-") || strings.HasPrefix(raw, "~") {
		return "", false
	}
	absTarget := raw
	if !filepath.IsAbs(absTarget) {
		absTarget = filepath.Join(virtualCWD, absTarget)
	}
	canonicalTarget, err := resolveCanonicalPath(absTarget)
	if err != nil {
		return "", false
	}
	for _, state := range active {
		if state.Status != workflow.StatusActive || state.PendingApproval != nil || !isBoltExecutionStage(state.Stage) {
			continue
		}
		for _, idx := range workflow.ActiveWaveBoltIndices(state) {
			if idx < 0 || idx >= len(state.Bolts) || strings.TrimSpace(state.Bolts[idx].SandboxPath) == "" {
				continue
			}
			sandbox := filepath.Join(repoRoot, filepath.FromSlash(state.Bolts[idx].SandboxPath))
			resolvedSandbox, err := resolveCanonicalPath(sandbox)
			if err != nil {
				continue
			}
			if canonicalTarget == resolvedSandbox || insidePath(canonicalTarget, resolvedSandbox) {
				return canonicalTarget, true
			}
		}
	}
	if resolvedRoot, err := resolveCanonicalPath(repoRoot); err == nil {
		for _, state := range active {
			if isInsideApprovedBoltSandbox(canonicalTarget, resolvedRoot, workflow.ApprovedBoltSandboxes(state)) {
				return canonicalTarget, true
			}
			for _, intWT := range registeredIntegrationWorktrees(resolvedRoot, state) {
				if canonicalTarget == intWT || insidePath(canonicalTarget, intWT) {
					return canonicalTarget, true
				}
			}
		}
	}
	return "", false
}

func hasApprovedSandboxPathFlag(args []string, workDir, repoRoot string, active []workflow.WorkflowState) bool {
	cmd, _, ok := stripSafeInlineEnv(args)
	if !ok || len(cmd) < 2 {
		return false
	}
	args = cmd
	isCurl := filepath.Base(args[0]) == "curl"
	found := false
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if isCurl && (arg == "-O" || arg == "--remote-name" || arg == "--remote-name-all" ||
			(strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.ContainsRune(arg[1:], 'O'))) {
			return false
		}
		var value string
		matched := false
		switch {
		case arg == "--path" || arg == "--prefix" || arg == "--cwd" || arg == "--dir" || arg == "-C" || (isCurl && (arg == "-o" || arg == "--output")):
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return false
			}
			i++
			value = args[i]
			matched = true
		case strings.HasPrefix(arg, "--path="):
			value = strings.TrimPrefix(arg, "--path=")
			matched = true
		case strings.HasPrefix(arg, "--prefix="):
			value = strings.TrimPrefix(arg, "--prefix=")
			matched = true
		case strings.HasPrefix(arg, "--cwd="):
			value = strings.TrimPrefix(arg, "--cwd=")
			matched = true
		case strings.HasPrefix(arg, "--dir="):
			value = strings.TrimPrefix(arg, "--dir=")
			matched = true
		case isCurl && strings.HasPrefix(arg, "--output="):
			value = strings.TrimPrefix(arg, "--output=")
			matched = true
		case isCurl && strings.HasPrefix(arg, "-o") && len(arg) > 2:
			value = strings.TrimPrefix(arg, "-o")
			matched = true
		case strings.HasPrefix(arg, "-C") && len(arg) > 2:
			value = strings.TrimPrefix(arg, "-C")
			matched = true
		}
		if !matched {
			continue
		}
		if strings.TrimSpace(value) == "" {
			return false
		}
		absTarget := value
		if !filepath.IsAbs(absTarget) {
			absTarget = filepath.Join(workDir, absTarget)
		}
		canonicalTarget, err := resolveCanonicalPath(absTarget)
		if err != nil || !isInsideApprovedWaveSandbox(canonicalTarget, repoRoot, active) {
			return false
		}
		found = true
	}
	return found
}

func isInsideApprovedWaveSandbox(canonicalTarget, repoRoot string, active []workflow.WorkflowState) bool {
	for _, state := range active {
		if state.Status != workflow.StatusActive || state.PendingApproval != nil || !isBoltExecutionStage(state.Stage) {
			continue
		}
		for _, idx := range workflow.ActiveWaveBoltIndices(state) {
			if idx < 0 || idx >= len(state.Bolts) || strings.TrimSpace(state.Bolts[idx].SandboxPath) == "" {
				continue
			}
			sandbox := filepath.Join(repoRoot, filepath.FromSlash(state.Bolts[idx].SandboxPath))
			resolvedSandbox, err := resolveCanonicalPath(sandbox)
			if err != nil {
				continue
			}
			if canonicalTarget == resolvedSandbox || insidePath(canonicalTarget, resolvedSandbox) {
				return true
			}
		}
	}
	return false
}

func isSandboxConfinedRM(args []string, workDir, repoRoot string, active []workflow.WorkflowState) bool {
	if len(args) < 2 || filepath.Base(args[0]) != "rm" {
		return false
	}
	if !hasActiveImplementOrVerify(active) {
		return false
	}
	var targets []string
	endOfFlags := false
	for _, arg := range args[1:] {
		if !endOfFlags && arg == "--" {
			endOfFlags = true
			continue
		}
		if !endOfFlags && strings.HasPrefix(arg, "--") {
			if arg == "--force" || arg == "--recursive" {
				continue
			}
			return false
		}
		if !endOfFlags && strings.HasPrefix(arg, "-") && len(arg) > 1 {
			for _, ch := range arg[1:] {
				if ch != 'f' && ch != 'r' && ch != 'R' && ch != 'v' {
					return false
				}
			}
			continue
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
	for _, raw := range targets {
		if strings.TrimSpace(raw) == "" {
			return false
		}
		absTarget := raw
		if !filepath.IsAbs(absTarget) {
			absTarget = filepath.Join(workDir, absTarget)
		}
		cleanedAbs := filepath.Clean(absTarget)
		canonicalTarget, err := resolveCanonicalPath(absTarget)
		if err != nil {
			return false
		}
		if hasDotGitSegment(canonicalTarget) || hasDotGitSegment(cleanedAbs) {
			return false
		}
		if !isStrictlyInsideSandboxOrTemp(cleanedAbs, canonicalTarget, resolvedRoot, active) {
			return false
		}
	}
	return true
}

func hasActiveImplementOrVerify(active []workflow.WorkflowState) bool {
	for _, state := range active {
		if state.Status == workflow.StatusActive && state.PendingApproval == nil && (state.Stage == workflow.StageImplement || state.Stage == workflow.StageVerify) {
			return true
		}
	}
	return false
}

func hasDotGitSegment(canonicalPath string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(canonicalPath), "/") {
		if seg == ".git" {
			return true
		}
	}
	return false
}

func isStrictlyInsideSandboxOrTemp(absTarget, canonicalTarget, resolvedRoot string, active []workflow.WorkflowState) bool {
	// Never delete the repo root itself, nor allow symlinks originating inside
	// repoRoot to escape outside an approved sandbox (even if both are under /tmp).
	if canonicalTarget == resolvedRoot {
		return false
	}
	for _, state := range active {
		if state.Status != workflow.StatusActive || state.PendingApproval != nil || (state.Stage != workflow.StageImplement && state.Stage != workflow.StageVerify) {
			continue
		}
		for _, idx := range workflow.ActiveWaveBoltIndices(state) {
			if idx < 0 || idx >= len(state.Bolts) || strings.TrimSpace(state.Bolts[idx].SandboxPath) == "" {
				continue
			}
			sandbox := filepath.Join(resolvedRoot, filepath.FromSlash(state.Bolts[idx].SandboxPath))
			resolvedSandbox, err := resolveCanonicalPath(sandbox)
			if err != nil {
				continue
			}
			if canonicalTarget == resolvedSandbox {
				return false
			}
			if insidePath(canonicalTarget, resolvedSandbox) {
				return true
			}
		}
	}
	// If the target path is inside the repository tree (lexically or canonically),
	// it must not bypass sandbox confinement via the /tmp exemption.
	if insidePath(absTarget, resolvedRoot) || insidePath(canonicalTarget, resolvedRoot) {
		return false
	}
	for _, tmpRoot := range []string{"/tmp", "/private/tmp", os.TempDir()} {
		if strings.TrimSpace(tmpRoot) == "" {
			continue
		}
		resolvedTmp, err := resolveCanonicalPath(tmpRoot)
		if err == nil && canonicalTarget != resolvedTmp && insidePath(canonicalTarget, resolvedTmp) {
			return true
		}
	}
	return false
}

func normalizeMYACommand(args []string, repoRoot string) []string {
	if len(args) < 3 || filepath.Base(args[0]) != "go" || args[1] != "run" {
		return args
	}
	pkg := filepath.ToSlash(filepath.Clean(args[2]))
	if pkg != "cmd/mya" {
		return args
	}
	if !isHarnessCheckout(repoRoot) {
		return args
	}
	normalized := make([]string, 0, len(args)-2)
	normalized = append(normalized, "mya")
	normalized = append(normalized, args[3:]...)
	return normalized
}

func isHarnessCheckout(repoRoot string) bool {
	if strings.TrimSpace(repoRoot) == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "go.mod")); err != nil {
		return false
	}
	info, err := os.Stat(filepath.Join(repoRoot, "cmd", "mya"))
	return err == nil && info.IsDir()
}

var forbiddenAllowedCommands = map[string]struct{}{
	"mya": {}, "aidd": {}, "sh": {}, "bash": {}, "zsh": {}, "dash": {}, "fish": {}, "ksh": {}, "csh": {}, "tcsh": {},
	"cmd": {}, "cmd.exe": {}, "powershell": {}, "pwsh": {}, "git": {}, "rm": {}, "mv": {}, "cp": {}, "chmod": {},
	"chown": {}, "sudo": {}, "su": {}, "env": {}, "xargs": {}, "find": {}, "dd": {}, "mkfs": {}, "ln": {}, "tee": {},
	"kill": {}, "pkill": {},
}

func isProjectAllowedCommand(repoRoot string, args []string) bool {
	cmd, _, ok := stripSafeInlineEnv(args)
	if !ok || len(cmd) == 0 {
		return false
	}
	args = cmd
	base := filepath.Base(args[0])
	if base == "" {
		return false
	}
	if _, forbidden := forbiddenAllowedCommands[strings.ToLower(base)]; forbidden {
		return false
	}
	for _, allowed := range effectiveAllowedCommands(repoRoot) {
		if allowed == base {
			return true
		}
	}
	return false
}

func isSafeChatApprovalGitIntegrationCommand(args []string) bool {
	if len(args) < 3 || filepath.Base(args[0]) != "git" {
		return false
	}
	switch args[1] {
	case "merge":
		if len(args) != 4 || args[2] != "--ff-only" {
			return false
		}
		ref := strings.TrimSpace(args[3])
		return ref != "" && !strings.HasPrefix(ref, "-")
	case "switch":
		if len(args) != 3 {
			return false
		}
		branch := strings.TrimSpace(args[2])
		return branch != "" && !strings.HasPrefix(branch, "-") && branch != "." && !strings.Contains(branch, "..")
	default:
		return false
	}
}

func sandboxFastForwardHint(args []string, active []workflow.WorkflowState) string {
	if len(args) != 4 || filepath.Base(args[0]) != "git" || args[1] != "merge" || args[2] != "--ff-only" {
		return ""
	}
	name, ok := strings.CutPrefix(args[3], sandbox.BranchPrefix)
	if !ok {
		return ""
	}
	if valid, err := sandbox.SanitizeName(name); err != nil || valid != name {
		return ""
	}

	var hint strings.Builder
	for _, state := range active {
		fmt.Fprintf(&hint, "%s (%s). ", state.ID, state.Stage)
		if state.PendingApproval != nil {
			fmt.Fprintf(&hint, "Present %s for human approval. ", state.PendingApproval.Gate)
		} else {
			fmt.Fprintf(&hint, "Run mya workflow next %s. ", state.ID)
		}
	}
	if strings.EqualFold(name, "main") || strings.EqualFold(name, "master") {
		fmt.Fprintf(&hint, "%s is a legacy sandbox branch. ", args[3])
	}
	hint.WriteString("Use --base main and --target integration for new integrations. ")
	hint.WriteString("Finish Operation for each workflow with its own reviewed integration SHA while main stays at its base. ")
	hint.WriteString("After all workflows close and the user explicitly approves the merge, verify the destination branch, check git status --short and preserve local edits. ")
	fmt.Fprintf(&hint, "For the requested merge, compare git rev-parse %s with the approved SHA. ", args[3])
	hint.WriteString("Confirm git merge-base --is-ancestor HEAD <approved-SHA> succeeds before git merge --ff-only <approved-SHA>.")
	return hint.String()
}

const maxSafeInlineEnvVars = 8

var safeInlineEnvKeyRe = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

var blockedInlineEnvExact = map[string]struct{}{
	"PATH": {}, "IFS": {}, "ENV": {}, "BASH_ENV": {}, "CDPATH": {}, "FPATH": {},
	"GLOBIGNORE": {}, "SHELL": {}, "SHELLOPTS": {}, "BASHOPTS": {}, "PROMPT_COMMAND": {},
	"PS4": {}, "HOME": {}, "USER": {}, "LOGNAME": {}, "TMPDIR": {}, "EDITOR": {},
	"VISUAL": {}, "PAGER": {}, "NODE_OPTIONS": {}, "NODE_PATH": {}, "GOFLAGS": {},
	"GOROOT": {}, "GOPATH": {}, "GOBIN": {}, "GOMODCACHE": {}, "GOCACHE": {},
	"GOTOOLCHAIN": {}, "GOWORK": {}, "GOPROXY": {}, "GOVCS": {}, "GOAUTH": {},
	"GNUMAKEFLAGS": {}, "PKG_CONFIG": {},
	"CC": {}, "CXX": {}, "AR": {}, "LD": {}, "RUSTFLAGS": {},
	"JAVA_TOOL_OPTIONS": {}, "_JAVA_OPTIONS": {}, "JDK_JAVA_OPTIONS": {},
	"COMPOSER_HOME": {}, "HTTP_PROXY": {}, "HTTPS_PROXY": {}, "ALL_PROXY": {},
	"NO_PROXY": {}, "SSL_CERT_FILE": {}, "SSL_CERT_DIR": {}, "CURL_CA_BUNDLE": {},
	"NODE_EXTRA_CA_CERTS": {}, "DOCKER_HOST": {}, "KUBECONFIG": {},
}

var blockedInlineEnvPrefixes = []string{
	"LD_", "DYLD_", "MYA_", "GIT_", "BASH_FUNC_", "PYTHON", "CGO_",
	"MAKE", "PKG_CONFIG_",
	"NPM_", "YARN_", "PNPM_", "PIP_", "UV_", "CARGO_", "SSH_", "XDG_",
	"PERL", "RUBY", "GEM_", "BUNDLE_", "GOCOVER", "GOENV", "AWS_",
	"AZURE_", "GOOGLE_", "GCP_", "GH_", "GITHUB_",
}

func stripSafeInlineEnv(args []string) (cmd []string, blockedVar string, ok bool) {
	cmd, blockedVar, _, ok = stripSafeInlineEnvDetailed(args)
	return cmd, blockedVar, ok
}

func stripSafeInlineEnvDetailed(args []string) (cmd []string, blockedVar string, reason string, ok bool) {
	if len(args) == 0 {
		return args, "", "", true
	}
	count := 0
	for count < len(args) && strings.Contains(args[count], "=") {
		key, _, _ := strings.Cut(args[count], "=")
		if !safeInlineEnvKeyRe.MatchString(key) {
			name := key
			if name == "" {
				name = args[count]
			}
			return nil, name, fmt.Sprintf("inline env variable %q has an invalid name (must match ^[A-Z_][A-Z0-9_]*$)", name), false
		}
		if isBlockedInlineEnvKey(key) {
			return nil, key, fmt.Sprintf("inline env variable %q is blocked by security policy", key), false
		}
		count++
		if count > maxSafeInlineEnvVars {
			return nil, key, fmt.Sprintf("inline env prefix exceeds maximum of %d variables (blocked at %q)", maxSafeInlineEnvVars, key), false
		}
	}
	if count == 0 {
		return args, "", "", true
	}
	if count >= len(args) {
		return nil, "", "inline env assignment requires a following command", false
	}
	return args[count:], "", "", true
}

func isBlockedInlineEnvKey(key string) bool {
	if _, blocked := blockedInlineEnvExact[key]; blocked {
		return true
	}
	for _, prefix := range blockedInlineEnvPrefixes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

var builtinBuildBinaries = map[string]struct{}{
	"go": {}, "gofmt": {}, "make": {},
}

func formatCommandSegment(seg []string) string {
	return strings.TrimSpace(strings.Join(seg, " "))
}

func activeBoltSandboxPaths(active []workflow.WorkflowState) []string {
	seen := make(map[string]struct{})
	var paths []string
	for _, state := range active {
		if state.Status != workflow.StatusActive || state.PendingApproval != nil || !isBoltExecutionStage(state.Stage) {
			continue
		}
		for _, idx := range workflow.ActiveWaveBoltIndices(state) {
			if idx < 0 || idx >= len(state.Bolts) {
				continue
			}
			p := strings.TrimSpace(state.Bolts[idx].SandboxPath)
			if p == "" {
				continue
			}
			if _, ok := seen[p]; !ok {
				seen[p] = struct{}{}
				paths = append(paths, p)
			}
		}
	}
	return paths
}

func wrongCWDSandboxDenial(active []workflow.WorkflowState) Result {
	paths := activeBoltSandboxPaths(active)
	if len(paths) == 0 {
		return Result{
			Allowed: false,
			Rule:    "workflow-command",
			Reason:  "command requires the active Bolt sandbox",
			Hint:    "run build, test, or verification commands inside an approved active Bolt sandbox",
		}
	}
	joined := strings.Join(paths, ", ")
	return Result{
		Allowed: false,
		Rule:    "workflow-command",
		Reason:  fmt.Sprintf("command requires the active Bolt sandbox (%s)", joined),
		Hint:    fmt.Sprintf("run inside active Bolt sandbox: %s (for example: cd %s && <command>)", joined, paths[0]),
	}
}

func firstRejectedSemicolonSegment(engine *workflow.Engine, chain [][][]string, seps []string, workDir, repoRoot string, active []workflow.WorkflowState) string {
	if len(chain) >= 2 && len(seps) == len(chain)-1 && seps[len(seps)-1] == ";" {
		prefixHasSemicolon := false
		for _, sep := range seps[:len(seps)-1] {
			if sep == ";" {
				prefixHasSemicolon = true
				break
			}
		}
		if !prefixHasSemicolon {
			prefix := chain[:len(chain)-1]
			virtualCWD := workDir
			startIdx := 0
			if len(prefix[0]) == 1 && isCDCommand(prefix[0][0]) {
				if nextCWD, ok := resolveAllowedCDTarget(prefix[0][0], virtualCWD, repoRoot, active); ok {
					virtualCWD = nextCWD
					startIdx = 1
				}
			}
			if startIdx < len(prefix) {
				prefixOK := true
				for _, segments := range prefix[startIdx:] {
					if !isAuthorizedBuildOrVerificationItem(engine, segments, virtualCWD, repoRoot, active) {
						prefixOK = false
						break
					}
				}
				if prefixOK {
					last := chain[len(chain)-1]
					if len(last) > 0 {
						return formatCommandSegment(last[0])
					}
				}
			}
		}
	}
	for _, segments := range chain {
		for _, seg := range segments {
			if !isReadOnlyWorkflowCommand(stripReadOnlyNegation(normalizeMYACommand(seg, repoRoot))) {
				return formatCommandSegment(seg)
			}
		}
	}
	return ""
}

func workflowDeniedHint(seg []string) string {
	return workflowDeniedHintForRepo("", seg)
}

func workflowDeniedHintForRepo(repoRoot string, seg []string) string {
	const baseHint = "use read-only inspection commands, build/test/format commands inside the approved Bolt sandbox, or project executables listed in .mya.json allowed_commands"
	if len(seg) == 0 {
		return baseHint
	}
	first := strings.TrimSpace(seg[0])
	if strings.Contains(first, "=") {
		return "inline environment variable prefixes are only allowed before build, test, or project-allowed verification commands inside the active Bolt sandbox"
	}
	bin := filepath.Base(first)
	if bin == "" || strings.ContainsAny(bin, `/\`) {
		return baseHint
	}
	lower := strings.ToLower(bin)
	if lower == "mya" {
		return "use valid mya workflow commands such as 'mya workflow status <id>', 'mya workflow list', 'mya workflow next <id>', or 'mya workflow report <id>'"
	}
	if lower == "git" {
		return "only read-only git inspection and active Bolt sandbox add/commit commands are allowed while a workflow is active"
	}
	if _, forbidden := forbiddenAllowedCommands[lower]; forbidden {
		return baseHint
	}
	if _, builtin := builtinBuildBinaries[lower]; builtin {
		return fmt.Sprintf("command %q is already supported for safe build/verification subcommands inside the active Bolt sandbox; check subcommand and flags", bin)
	}
	if repoRoot != "" && slices.Contains(effectiveAllowedCommands(repoRoot), bin) {
		return fmt.Sprintf("command %q is already allowlisted for this project; run a permitted subcommand/flag inside the active Bolt sandbox", bin)
	}
	return fmt.Sprintf("Run 'mya allow-cmd %s' (or add to .mya.json allowed_commands)", bin)
}

func isWorkflowIntegrationGateCommand(engine *workflow.Engine, args []string, workDir, repoRoot string, active []workflow.WorkflowState) bool {
	matched, reason, _ := diagnoseWorkflowIntegrationGateCommand(engine, args, workDir, repoRoot, active)
	return matched && reason == ""
}

func diagnoseWorkflowIntegrationGateCommand(engine *workflow.Engine, args []string, workDir, repoRoot string, active []workflow.WorkflowState) (matched bool, reason, hint string) {
	if len(args) < 3 || filepath.Base(args[0]) != "mya" || (args[1] != "contract-integration-gate" && args[1] != "gate") || len(active) == 0 {
		return false, "", ""
	}
	values, bools, ok := parseWorkflowGateFlags(args[2:])
	if !ok {
		return true, "invalid or unsupported flags passed to contract-integration-gate", "use supported flags: --workflow-id, --workflow-repo, --repo, --go-test-packages/--go-cover-packages or --test-cmd"
	}
	if values["workflow-id"] == "" || values["workflow-repo"] == "" {
		return true, "contract-integration-gate requires --workflow-id and --workflow-repo", "pass both --workflow-id <id> and --workflow-repo <repo-root>"
	}
	var state workflow.WorkflowState
	found := false
	for _, candidate := range active {
		if candidate.ID == values["workflow-id"] {
			state = candidate
			found = true
			break
		}
	}
	if !found {
		return true, fmt.Sprintf("workflow %q is not active", values["workflow-id"]), "verify --workflow-id matches an active workflow"
	}
	if state.Status != workflow.StatusActive || state.Stage != workflow.StageReview || state.PendingApproval != nil || state.BoltIndex < 0 || state.BoltIndex >= len(state.Bolts) {
		return true, fmt.Sprintf("contract-integration-gate requires workflow %q to be active in review stage", state.ID), "advance the workflow to the review stage before running the integration gate"
	}
	goMode := strings.TrimSpace(values["go-test-packages"]) != ""
	if goMode {
		if values["test-cmd"] != "" || values["coverage"] != "" || values["test-exit-code"] != "" || bools["skip-hygiene"] || bools["hygiene-only"] {
			return true, "go test mode cannot be combined with --test-cmd, --coverage, --test-exit-code, --skip-hygiene, or --hygiene-only", "use --go-test-packages './...' --go-cover-packages './internal/...' alone"
		}
		if !safeWorkflowPackageList(values["go-test-packages"]) || (values["go-cover-packages"] != "" && !safeWorkflowPackageList(values["go-cover-packages"])) {
			return true, "unsafe or malformed package list in --go-test-packages/--go-cover-packages", "pass standard Go package patterns such as './...' or './internal/...'"
		}
	} else {
		if values["test-cmd"] == "" || values["test-exit-code"] != "" || values["go-test-packages"] != "" || values["go-cover-packages"] != "" || bools["skip-hygiene"] || bools["hygiene-only"] {
			return true, "non-Go gate mode requires --test-cmd and forbids --test-exit-code, --skip-hygiene, and --hygiene-only", "pass --test-cmd '<safe verification command or && chain>'"
		}
		if okChain, chainReason := isSafeGateTestCmdChain(repoRoot, values["test-cmd"]); !okChain {
			return true, chainReason, "use only allowlisted build/test/verification commands optionally chained with &&"
		}
	}
	root, err := resolveCanonicalPath(repoRoot)
	if err != nil {
		return true, fmt.Sprintf("cannot resolve repository root: %v", err), ""
	}
	providedRootPath := values["workflow-repo"]
	if !filepath.IsAbs(providedRootPath) {
		providedRootPath = filepath.Join(workDir, providedRootPath)
	}
	providedRoot, err := resolveCanonicalPath(providedRootPath)
	if err != nil || providedRoot != root {
		return true, "--workflow-repo does not match the active repository root", "set --workflow-repo to the main repository root"
	}
	sandbox := filepath.Join(root, filepath.FromSlash(state.Bolts[state.BoltIndex].SandboxPath))
	sandbox, err = resolveCanonicalPath(sandbox)
	if err != nil {
		return true, fmt.Sprintf("cannot resolve Bolt sandbox path: %v", err), ""
	}
	if values["contract"] != "" {
		contractPath := values["contract"]
		if !filepath.IsAbs(contractPath) {
			contractPath = filepath.Join(workDir, contractPath)
		}
		resolvedContract, err := resolveCanonicalPath(contractPath)
		if err != nil || !insidePath(resolvedContract, sandbox) {
			return true, "--contract must point inside the active Bolt sandbox", fmt.Sprintf("place the contract file inside %s", sandbox)
		}
	}
	resolvedWorkDir, err := resolveCanonicalPath(workDir)
	if err != nil {
		return true, fmt.Sprintf("cannot resolve working directory: %v", err), ""
	}
	if resolvedWorkDir != sandbox && resolvedWorkDir != root {
		return true, "contract-integration-gate must run from the repository root or the active Bolt sandbox", "run the gate from the main repo root or the active Bolt sandbox"
	}
	if values["repo"] != "" {
		repoPath := values["repo"]
		if !filepath.IsAbs(repoPath) {
			repoPath = filepath.Join(workDir, repoPath)
		}
		repo, err := resolveCanonicalPath(repoPath)
		if err != nil || repo != sandbox {
			return true, "--repo must point to the active Bolt sandbox", fmt.Sprintf("set --repo %s", sandbox)
		}
	} else if resolvedWorkDir != sandbox {
		return true, "running contract-integration-gate from repository root requires --repo pointing to the active Bolt sandbox", fmt.Sprintf("add --repo %s", sandbox)
	}
	if _, _, err := engine.VerifyImplementationFingerprint(state.ID); err != nil {
		return true, fmt.Sprintf("implementation fingerprint verification failed: %v", err), "ensure the Bolt implementation report matches the current sandbox commit"
	}
	return true, "", ""
}

func isSafeGateTestCmdChain(repoRoot, raw string) (bool, string) {
	chain, seps, err := tokenizeWorkflowChainInternal(raw, true, true)
	if err != nil || len(chain) == 0 {
		return false, "unsafe or unparseable --test-cmd expression"
	}
	if slices.Contains(seps, ";") {
		return false, "--test-cmd forbids ';' chaining; use '&&' between verification commands"
	}
	for _, segments := range chain {
		if len(segments) != 1 {
			return false, "--test-cmd forbids shell pipelines ('|'); use simple commands or '&&' chains"
		}
		cmd, _, envReason, envOK := stripSafeInlineEnvDetailed(segments[0])
		if !envOK {
			return false, fmt.Sprintf("--test-cmd %s", envReason)
		}
		if !isBuildOrVerificationCommand(cmd) && !isProjectAllowedCommand(repoRoot, cmd) {
			return false, fmt.Sprintf("--test-cmd command %q is not in the build/verification allowlist", cmd[0])
		}
		if isInlineEvalFileWrite(cmd) {
			return false, "--test-cmd forbids inline script file mutation"
		}
	}
	return true, ""
}

func authorizeMYAWorkflowCommand(engine *workflow.Engine, normArgs []string, workDir, repoRoot string, active []workflow.WorkflowState, sessionID string) Result {
	if len(normArgs) >= 3 && normArgs[2] == "cancel" {
		if res := checkWorkflowCancelAllowed(engine, normArgs, workDir, repoRoot, active); !res.Allowed {
			return res
		}
	}
	if err := checkWorkflowOwnerMismatchWithEngine(engine, normArgs, repoRoot, active, sessionID); err != nil {
		return Result{
			Allowed: false,
			Rule:    "workflow-owner",
			Reason:  err.Error(),
			Hint:    "ask the owning session to run 'mya workflow handoff <id> --release' to transfer ownership instead of canceling the workflow",
		}
	}
	return Result{Allowed: true, Rule: "workflow-command"}
}

func normalizeWorkflowFlagToken(arg string) (string, string, bool) {
	if !strings.HasPrefix(arg, "-") || arg == "-" || arg == "--" {
		return "", "", false
	}
	trimmed := strings.TrimPrefix(arg, "--")
	if trimmed == arg {
		trimmed = strings.TrimPrefix(arg, "-")
	}
	if idx := strings.Index(trimmed, "="); idx >= 0 {
		return "--" + trimmed[:idx], strings.TrimSpace(trimmed[idx+1:]), true
	}
	return "--" + trimmed, "", false
}

func extractWorkflowSubcommandRepoFlag(normArgs []string) string {
	for i := 3; i < len(normArgs); i++ {
		arg := normArgs[i]
		if arg == "--" {
			break
		}
		name, val, hasEq := normalizeWorkflowFlagToken(arg)
		if name == "--repo" {
			if hasEq {
				return val
			}
			if i+1 < len(normArgs) {
				return strings.TrimSpace(normArgs[i+1])
			}
		}
	}
	return ""
}

var workflowSubcommandValueFlags = map[string]bool{
	"--repo":        true,
	"--owner":       true,
	"--runtime":     true,
	"--delegation":  true,
	"--comment":     true,
	"--bolt":        true,
	"--add":         true,
	"--scope":       true,
	"--intent":      true,
	"--reason":      true,
	"--stage":       true,
	"--outcome":     true,
	"--summary":     true,
	"--fingerprint": true,
	"--decision":    true,
	"--gate":        true,
	"--target":      true,
	"--from":        true,
	"--to":          true,
	"--session":     true,
	"--turn":        true,
	"--note":        true,
}

func extractWorkflowSubcommandTargetID(normArgs []string) string {
	if len(normArgs) < 4 {
		return ""
	}
	var positional string
	afterDoubleDash := false
	for i := 3; i < len(normArgs); i++ {
		arg := normArgs[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(arg, "-") {
			name, val, hasEq := normalizeWorkflowFlagToken(arg)
			if name == "--id" || name == "--workflow-id" {
				if hasEq {
					return val
				}
				if i+1 < len(normArgs) {
					return strings.TrimSpace(normArgs[i+1])
				}
				continue
			}
			if !hasEq && workflowSubcommandValueFlags[name] && i+1 < len(normArgs) {
				i++
			}
			continue
		}
		if positional == "" {
			positional = strings.TrimSpace(arg)
		}
	}
	return positional
}

func resolveWorkflowStateReadOnly(engine *workflow.Engine, targetID, repoRoot string, active []workflow.WorkflowState) (workflow.WorkflowState, bool) {
	for _, st := range active {
		if st.ID == targetID {
			return st, true
		}
	}
	if engine != nil && targetID != "" {
		events, err := engine.Events(targetID)
		if err == nil && len(events) > 0 {
			return events[len(events)-1].State, true
		}
	}
	if strings.TrimSpace(repoRoot) != "" && targetID != "" {
		statePath := filepath.Join(repoRoot, ".mya", "workflows", targetID, "state.json")
		raw, err := os.ReadFile(statePath)
		if err == nil {
			var st workflow.WorkflowState
			if json.Unmarshal(raw, &st) == nil && st.ID != "" {
				return st, true
			}
		}
	}
	return workflow.WorkflowState{}, false
}

func checkWorkflowCancelAllowed(engine *workflow.Engine, normArgs []string, workDir, repoRoot string, active []workflow.WorkflowState) Result {
	const cancelHint = "do not ask the user to run 'mya workflow cancel' as a workaround; recover with 'mya workflow handoff', 'mya workflow amend-targets', or 'mya sandbox sync' instead, and only escalate if genuinely blocked after exhausting recovery while explaining the full impact on remaining Bolts and artifacts"

	if repoFlag := extractWorkflowSubcommandRepoFlag(normArgs); repoFlag != "" {
		resolved := repoFlag
		if !filepath.IsAbs(resolved) && strings.TrimSpace(workDir) != "" {
			resolved = filepath.Join(workDir, resolved)
		}
		if !sameCanonicalPath(resolved, repoRoot) {
			return Result{
				Allowed: false,
				Rule:    "workflow-cancel",
				Reason:  fmt.Sprintf("workflow cancel --repo %q targets a different repository", repoFlag),
				Hint:    cancelHint,
			}
		}
	}

	targetID := extractWorkflowSubcommandTargetID(normArgs)
	var (
		state workflow.WorkflowState
		found bool
	)
	if targetID == "" {
		if len(active) == 1 {
			state = active[0]
			found = true
		}
	} else {
		state, found = resolveWorkflowStateReadOnly(engine, targetID, repoRoot, active)
	}
	if !found {
		return Result{
			Allowed: false,
			Rule:    "workflow-cancel",
			Reason:  fmt.Sprintf("cannot verify workflow %q state before cancel; failing closed", targetID),
			Hint:    cancelHint,
		}
	}
	if state.HasApprovedPlan() {
		return Result{
			Allowed: false,
			Rule:    "workflow-cancel",
			Reason:  fmt.Sprintf("cannot cancel workflow %s after plan approval", state.ID),
			Hint:    cancelHint,
		}
	}
	return Result{Allowed: true, Rule: "workflow-command"}
}

func checkWorkflowOwnerMismatch(normArgs []string, repoRoot, sessionID string) error {
	return checkWorkflowOwnerMismatchWithEngine(nil, normArgs, repoRoot, nil, sessionID)
}

func checkWorkflowOwnerMismatchWithEngine(engine *workflow.Engine, normArgs []string, repoRoot string, active []workflow.WorkflowState, sessionID string) error {
	caller := strings.TrimSpace(sessionID)
	if caller == "" || strings.TrimSpace(repoRoot) == "" || len(normArgs) < 3 {
		return nil
	}
	sub := normArgs[2]
	if sub != "report" && sub != "cancel" && sub != "amend-targets" && sub != "handoff" {
		return nil
	}
	targetID := extractWorkflowSubcommandTargetID(normArgs)
	if targetID == "" && len(active) == 1 {
		targetID = active[0].ID
	}
	if targetID == "" {
		return nil
	}
	state, found := resolveWorkflowStateReadOnly(engine, targetID, repoRoot, active)
	if !found {
		return nil
	}
	owner := strings.TrimSpace(state.OwnerSession)
	if owner != "" && owner != caller {
		return fmt.Errorf("workflow owner mismatch: workflow %s is owned by session %q", targetID, owner)
	}
	return nil
}

func isMYALockCommand(args []string) bool {
	return len(args) >= 3 && filepath.Base(args[0]) == "mya" && args[1] == "lock"
}

func parseMYALockRunArgs(normArgs []string, repoRoot string) (string, []string, string, bool, string) {
	if len(normArgs) < 3 || filepath.Base(normArgs[0]) != "mya" || normArgs[1] != "lock" || normArgs[2] != "run" {
		return "", nil, "", false, "not a mya lock run command"
	}
	valueFlags := map[string]bool{
		"--repo":        true,
		"--timeout":     true,
		"--cmd-timeout": true,
		"--owner":       true,
	}
	boolFlags := map[string]bool{
		"--wait": true,
		"--json": true,
	}
	var repoFlag string
	i := 3
	for i < len(normArgs) {
		arg := normArgs[i]
		if !strings.HasPrefix(arg, "-") {
			break
		}
		if arg == "--" {
			return "", nil, "", false, "mya lock run requires <name> before --"
		}
		name := arg
		hasEq := false
		val := ""
		if idx := strings.Index(arg, "="); idx >= 0 {
			name = arg[:idx]
			val = arg[idx+1:]
			hasEq = true
		}
		if boolFlags[name] {
			i++
			continue
		}
		if valueFlags[name] {
			if !hasEq {
				if i+1 >= len(normArgs) {
					return "", nil, "", false, fmt.Sprintf("mya lock run flag %s requires a value", name)
				}
				val = normArgs[i+1]
				i += 2
			} else {
				i++
			}
			if name == "--repo" {
				repoFlag = strings.TrimSpace(val)
			}
			continue
		}
		return "", nil, "", false, fmt.Sprintf("unsupported mya lock run flag %q", arg)
	}
	if i >= len(normArgs) {
		return "", nil, "", false, "mya lock run requires <name> -- <command...>"
	}
	lockName := strings.TrimSpace(normArgs[i])
	if lockName == "" || strings.HasPrefix(lockName, "-") {
		return "", nil, "", false, "mya lock run requires a valid <name>"
	}
	i++
	if i >= len(normArgs) || normArgs[i] != "--" {
		return "", nil, "", false, "mya lock run requires '--' before the wrapped command"
	}
	innerArgs := normArgs[i+1:]
	if len(innerArgs) == 0 {
		return "", nil, "", false, "mya lock run requires a command after '--'"
	}
	innerNorm := normalizeMYACommand(innerArgs, repoRoot)
	if len(innerNorm) >= 2 && filepath.Base(innerNorm[0]) == "mya" && innerNorm[1] == "lock" {
		return "", nil, "", false, "nested 'mya lock' is forbidden"
	}
	return lockName, innerArgs, repoFlag, true, ""
}

func quoteShellArgs(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		if arg == "" || strings.ContainsAny(arg, " \t\n\"'\\") {
			quoted[i] = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
		} else {
			quoted[i] = arg
		}
	}
	return strings.Join(quoted, " ")
}

func validateMYALockRepoFlag(repoFlag, workDir, repoRoot string) Result {
	if strings.TrimSpace(repoFlag) == "" {
		return Result{Allowed: true, Rule: "workflow-command"}
	}
	resolved := repoFlag
	if !filepath.IsAbs(resolved) && strings.TrimSpace(workDir) != "" {
		resolved = filepath.Join(workDir, resolved)
	}
	if !sameCanonicalPath(resolved, repoRoot) {
		return Result{
			Allowed: false,
			Rule:    "workflow-command",
			Reason:  fmt.Sprintf("mya lock --repo %q is outside the active repository", repoFlag),
			Hint:    "target only the active repository with 'mya lock'",
		}
	}
	return Result{Allowed: true, Rule: "workflow-command"}
}

func authorizeMYALockCommand(engine *workflow.Engine, normArgs []string, virtualCWD, repoRoot string, active []workflow.WorkflowState, sessionID string) Result {
	sub := normArgs[2]
	switch sub {
	case "list", "clean":
		for i := 3; i < len(normArgs); i++ {
			arg := normArgs[i]
			switch {
			case arg == "--json":
			case strings.HasPrefix(arg, "--repo="):
				if res := validateMYALockRepoFlag(strings.TrimPrefix(arg, "--repo="), virtualCWD, repoRoot); !res.Allowed {
					return res
				}
			case arg == "--repo" && i+1 < len(normArgs):
				if res := validateMYALockRepoFlag(normArgs[i+1], virtualCWD, repoRoot); !res.Allowed {
					return res
				}
				i++
			default:
				return Result{Allowed: false, Rule: "workflow-command", Reason: fmt.Sprintf("unsupported flag or argument %q for mya lock %s", arg, sub)}
			}
		}
		return Result{Allowed: true, Rule: "workflow-command"}
	case "wait":
		positional := 0
		for i := 3; i < len(normArgs); i++ {
			arg := normArgs[i]
			switch {
			case arg == "--json":
			case strings.HasPrefix(arg, "--repo="):
				if res := validateMYALockRepoFlag(strings.TrimPrefix(arg, "--repo="), virtualCWD, repoRoot); !res.Allowed {
					return res
				}
			case arg == "--repo" && i+1 < len(normArgs):
				if res := validateMYALockRepoFlag(normArgs[i+1], virtualCWD, repoRoot); !res.Allowed {
					return res
				}
				i++
			case strings.HasPrefix(arg, "--timeout="):
			case arg == "--timeout" && i+1 < len(normArgs):
				i++
			case strings.HasPrefix(arg, "-"):
				return Result{Allowed: false, Rule: "workflow-command", Reason: fmt.Sprintf("unsupported flag %q for mya lock wait", arg)}
			default:
				positional++
			}
		}
		if positional != 1 {
			return Result{Allowed: false, Rule: "workflow-command", Reason: "mya lock wait requires exactly one <name>"}
		}
		return Result{Allowed: true, Rule: "workflow-command"}
	case "run":
		_, innerArgs, repoFlag, ok, errMsg := parseMYALockRunArgs(normArgs, repoRoot)
		if !ok || errMsg != "" {
			return Result{
				Allowed: false,
				Rule:    "lock-command",
				Reason:  errMsg,
				Hint:    "use 'mya lock run [flags] <name> -- <command...>' without nesting 'mya lock'",
			}
		}
		if res := validateMYALockRepoFlag(repoFlag, virtualCWD, repoRoot); !res.Allowed {
			return res
		}
		innerCmd := quoteShellArgs(innerArgs)
		if res := CheckCommandInDir(innerCmd, virtualCWD); !res.Allowed {
			return res
		}
		return authorizeWorkflowChainItemWithSession(engine, [][]string{innerArgs}, virtualCWD, repoRoot, active, true, sessionID)
	default:
		return Result{Allowed: false, Rule: "workflow-command", Reason: fmt.Sprintf("unsupported mya lock subcommand %q", sub)}
	}
}

// parseWorkflowGateFlags accepts only the gate options that preserve measured
// coverage and workflow binding. Values may use either --flag=value or
// --flag value, matching Go flag package.
func parseWorkflowGateFlags(args []string) (map[string]string, map[string]bool, bool) {
	valueFlags := map[string]bool{
		"workflow-id": true, "workflow-repo": true, "repo": true,
		"contract":         true,
		"go-test-packages": true, "go-cover-packages": true,
		"test-cmd": true, "coverage": true, "test-exit-code": true,
		"min-coverage": true, "test-timeout": true,
	}
	boolFlags := map[string]bool{"json": true, "skip-hygiene": true, "hygiene-only": true}
	values := make(map[string]string)
	bools := make(map[string]bool)
	seen := make(map[string]bool)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "--") {
			return nil, nil, false
		}
		flag := strings.TrimPrefix(arg, "--")
		value, hasEquals := "", false
		if at := strings.IndexByte(flag, '='); at >= 0 {
			value, hasEquals = flag[at+1:], true
			flag = flag[:at]
		}
		if seen[flag] {
			return nil, nil, false
		}
		seen[flag] = true
		if valueFlags[flag] {
			if !hasEquals {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
					return nil, nil, false
				}
				i++
				value = args[i]
			}
			if strings.TrimSpace(value) == "" {
				return nil, nil, false
			}
			values[flag] = value
			continue
		}
		if boolFlags[flag] {
			if hasEquals {
				if _, err := strconv.ParseBool(value); err != nil {
					return nil, nil, false
				}
			}
			// The hygiene bypass flags are forbidden by presence, including an
			// explicit false value. json flag value does not affect authorization.
			bools[flag] = flag != "json"
			continue
		}
		return nil, nil, false
	}
	return values, bools, true
}

func safeWorkflowPackageList(raw string) bool {
	patterns := strings.Fields(strings.ReplaceAll(raw, ",", " "))
	if len(patterns) == 0 {
		return false
	}
	for _, pattern := range patterns {
		if !safePackageArgument(pattern) {
			return false
		}
	}
	return true
}

// tokenizeWorkflowCommand accepts simple commands and pipelines only. Other
// shell operators, substitutions, and multiline commands are denied.
func tokenizeWorkflowCommand(command string) ([][]string, error) {
	chain, _, err := tokenizeWorkflowChainInternal(command, false, false)
	if err != nil {
		return nil, err
	}
	if len(chain) != 1 {
		return nil, errors.New("unsupported shell operator \"&&\"")
	}
	return chain[0], nil
}

// tokenizeWorkflowChain splits a command on unquoted && into pipelines while
// rejecting other shell control operators, substitutions, and redirections
// (except exact unquoted 2>&1 which is stripped cleanly).
func tokenizeWorkflowChain(command string) ([][][]string, error) {
	chain, _, err := tokenizeWorkflowChainInternal(command, true, false)
	return chain, err
}

func tokenizeWorkflowChainInternal(command string, allowAndChain, allowSemicolon bool) ([][][]string, []string, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return nil, nil, errors.New("empty command")
	}
	runes := []rune(command)
	var (
		chain    [][][]string
		seps     []string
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
	flushChainItem := func() error {
		if err := flushSegment(); err != nil {
			return err
		}
		if len(segments) == 0 {
			return errors.New("empty chain item")
		}
		chain = append(chain, segments)
		segments = nil
		return nil
	}
	for i := 0; i < len(runes); i++ {
		char := runes[i]
		if escaped {
			token.WriteRune(char)
			hasToken = true
			escaped = false
			continue
		}
		if quote != '\'' && char == '\\' {
			if i+1 < len(runes) && runes[i+1] == '\n' {
				i++
				continue
			}
			if i+2 < len(runes) && runes[i+1] == '\r' && runes[i+2] == '\n' {
				i += 2
				continue
			}
			escaped = true
			hasToken = true
			continue
		}
		if quote != 0 {
			if char == quote {
				quote = 0
			} else if char == '\n' || char == '\r' {
				return nil, nil, fmt.Errorf("unsupported shell operator %q", char)
			} else {
				token.WriteRune(char)
			}
			hasToken = true
			continue
		}
		if allowAndChain && !hasToken && i+4 <= len(runes) && string(runes[i:i+4]) == "2>&1" {
			nextOK := i+4 == len(runes) || runes[i+4] == ' ' || runes[i+4] == '\t' || runes[i+4] == '|' || (allowSemicolon && runes[i+4] == ';') || (i+5 < len(runes) && runes[i+4] == '&' && runes[i+5] == '&')
			if nextOK {
				i += 3
				continue
			}
		}
		const devNullRedirect = "2>/dev/null"
		if allowAndChain && !hasToken && i+len(devNullRedirect) <= len(runes) && string(runes[i:i+len(devNullRedirect)]) == devNullRedirect {
			end := i + len(devNullRedirect)
			nextOK := end == len(runes) || runes[end] == ' ' || runes[end] == '\t' || runes[end] == '|' || (allowSemicolon && runes[end] == ';') || (end+1 < len(runes) && runes[end] == '&' && runes[end+1] == '&')
			if nextOK {
				i = end - 1
				continue
			}
		}
		switch char {
		case '\'', '"':
			quote = char
			hasToken = true
		case '|':
			if err := flushSegment(); err != nil {
				return nil, nil, err
			}
		case '&':
			if allowAndChain && i+1 < len(runes) && runes[i+1] == '&' {
				if err := flushChainItem(); err != nil {
					return nil, nil, err
				}
				seps = append(seps, "&&")
				i++
				continue
			}
			return nil, nil, fmt.Errorf("unsupported shell operator %q", char)
		case ';':
			if allowSemicolon {
				if err := flushChainItem(); err != nil {
					return nil, nil, err
				}
				seps = append(seps, ";")
				continue
			}
			return nil, nil, fmt.Errorf("unsupported shell operator %q", char)
		case ' ', '\t':
			flushToken()
		case '>', '<', '`', '$', '\n', '\r', '(', ')':
			return nil, nil, fmt.Errorf("unsupported shell operator %q", char)
		default:
			token.WriteRune(char)
			hasToken = true
		}
	}
	if quote != 0 || escaped {
		return nil, nil, errors.New("unterminated quote or escape")
	}
	if err := flushChainItem(); err != nil {
		return nil, nil, err
	}
	return chain, seps, nil
}

func isSafeTrailingEchoVerificationChain(engine *workflow.Engine, chain [][][]string, seps []string, workDir, repoRoot string, active []workflow.WorkflowState) bool {
	if len(chain) < 2 || len(seps) != len(chain)-1 {
		return false
	}
	if seps[len(seps)-1] != ";" {
		return false
	}
	for _, sep := range seps[:len(seps)-1] {
		if sep == ";" {
			return false
		}
	}
	last := chain[len(chain)-1]
	if len(last) != 1 || !isSafeTrailingEchoCommand(last[0]) {
		return false
	}
	prefix := chain[:len(chain)-1]
	virtualCWD := workDir
	startIdx := 0
	if len(prefix[0]) == 1 && isCDCommand(prefix[0][0]) {
		nextCWD, ok := resolveAllowedCDTarget(prefix[0][0], virtualCWD, repoRoot, active)
		if !ok {
			return false
		}
		virtualCWD = nextCWD
		startIdx = 1
	}
	if startIdx >= len(prefix) {
		return false
	}
	for _, segments := range prefix[startIdx:] {
		if !isAuthorizedBuildOrVerificationItem(engine, segments, virtualCWD, repoRoot, active) {
			return false
		}
	}
	return true
}

func isSafeTrailingEchoCommand(args []string) bool {
	if len(args) == 0 || filepath.Base(args[0]) != "echo" {
		return false
	}
	rest := args[1:]
	if len(rest) > 0 && rest[0] == "-n" {
		rest = rest[1:]
	}
	for _, arg := range rest {
		if strings.HasPrefix(arg, "-") {
			return false
		}
		if strings.ContainsAny(arg, "$`\n\r") {
			return false
		}
	}
	return true
}

func isAuthorizedBuildOrVerificationItem(engine *workflow.Engine, segments [][]string, virtualCWD, repoRoot string, active []workflow.WorkflowState) bool {
	if len(segments) == 0 {
		return false
	}
	if len(segments) > 1 && !isPureReadOnlySegments(segments[1:], repoRoot) {
		return false
	}
	cmd, _, ok := stripSafeInlineEnv(segments[0])
	if !ok || len(cmd) == 0 {
		return false
	}
	if isSandboxVerificationCommand(engine, cmd, virtualCWD, repoRoot, active) {
		return true
	}
	if isBuildOrVerificationCommand(cmd) || isProjectAllowedCommand(repoRoot, cmd) {
		if isInlineEvalFileWrite(cmd) {
			return false
		}
		inSandbox := activeSandboxCWD(engine, virtualCWD, repoRoot, active)
		allowedFromRoot := !inSandbox && isProjectAllowedCommand(repoRoot, cmd) && sameCanonicalPath(virtualCWD, repoRoot) && hasApprovedSandboxPathFlag(cmd, virtualCWD, repoRoot, active)
		if inSandbox || allowedFromRoot {
			if isBuildOrVerificationCommand(cmd) && !verificationWritesAllowed(engine, virtualCWD, repoRoot, active, cmd) {
				return false
			}
			return true
		}
	}
	return false
}

func isPureReadOnlySegments(segments [][]string, repoRoot string) bool {
	if len(segments) == 0 {
		return false
	}
	for _, seg := range segments {
		if !isReadOnlyWorkflowCommand(stripReadOnlyNegation(normalizeMYACommand(seg, repoRoot))) {
			return false
		}
	}
	return true
}

func stripReadOnlyNegation(args []string) []string {
	if len(args) >= 2 && args[0] == "!" {
		return args[1:]
	}
	return args
}

func isMYAWorkflowCommand(args []string) bool {
	if len(args) < 3 || filepath.Base(args[0]) != "mya" || args[1] != "workflow" {
		return false
	}
	// Approval is a human action and must be executed outside the agent
	// intercepted tool path unless .mya.json explicitly opts into chat mode.
	switch args[2] {
	case "start", "next", "report", "status", "list", "cancel", "amend-targets", "handoff":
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

var scriptInterpreterBinaries = map[string]struct{}{
	"python":  {},
	"python3": {},
	"node":    {},
	"ruby":    {},
	"perl":    {},
	"php":     {},
	"lua":     {},
	"awk":     {},
	"gawk":    {},
	"mawk":    {},
}

func isScriptInterpreterBinary(bin string) bool {
	lower := strings.ToLower(filepath.Base(strings.TrimSpace(bin)))
	if lower == "" {
		return false
	}
	if _, ok := scriptInterpreterBinaries[lower]; ok {
		return true
	}
	return strings.HasPrefix(lower, "python3.") || strings.HasPrefix(lower, "python2")
}

func allowCmdTargetBinary(args []string) string {
	for i := 2; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				return strings.TrimSpace(args[i+1])
			}
			return ""
		}
		if arg == "--repo" || arg == "-repo" {
			i++
			continue
		}
		if strings.HasPrefix(arg, "--repo=") || strings.HasPrefix(arg, "-repo=") ||
			arg == "--json" || arg == "-json" ||
			strings.HasPrefix(arg, "--json=") || strings.HasPrefix(arg, "-json=") {
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return strings.TrimSpace(arg)
	}
	return ""
}

var (
	pyOpenWriteRe = regexp.MustCompile(`open\s*\([^)]*(?:['"](?:w|wb|wt|w\+|wb\+|a|ab|at|a\+|ab\+|x|xb|r\+|rb\+)['"]|mode\s*=\s*['"](?:w|a|x))`)
	rbPlOpenRe    = regexp.MustCompile(`open\s*\([^)]*['"]\s*>`)
)

func isInlineEvalFileWrite(args []string) bool {
	if cmd, _, ok := stripSafeInlineEnv(args); ok {
		args = cmd
	}
	if len(args) < 3 {
		return false
	}
	base := strings.ToLower(filepath.Base(args[0]))
	isPython := base == "python" || base == "python3" || strings.HasPrefix(base, "python3.") || strings.HasPrefix(base, "python2")
	isNode := base == "node"
	isRuby := base == "ruby"
	isPerl := base == "perl"
	if !isPython && !isNode && !isRuby && !isPerl {
		return false
	}
	var scripts []string
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch {
		case isNode && (arg == "-e" || arg == "--eval" || arg == "-p" || arg == "--print"):
			if i+1 < len(args) {
				i++
				scripts = append(scripts, args[i])
			}
		case isNode && strings.HasPrefix(arg, "--eval="):
			scripts = append(scripts, strings.TrimPrefix(arg, "--eval="))
		case isNode && strings.HasPrefix(arg, "--print="):
			scripts = append(scripts, strings.TrimPrefix(arg, "--print="))
		case isNode && strings.HasPrefix(arg, "-e="):
			scripts = append(scripts, strings.TrimPrefix(arg, "-e="))
		case isNode && strings.HasPrefix(arg, "-p="):
			scripts = append(scripts, strings.TrimPrefix(arg, "-p="))
		case strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && len(arg) > 1:
			cluster := arg[1:]
			switch {
			case isPython:
				if idx := strings.IndexByte(cluster, 'c'); idx >= 0 {
					if suffix := cluster[idx+1:]; suffix != "" {
						scripts = append(scripts, suffix)
					} else if i+1 < len(args) {
						i++
						scripts = append(scripts, args[i])
					}
				}
			case isRuby || isPerl:
				if idx := strings.IndexByte(cluster, 'e'); idx >= 0 {
					if suffix := cluster[idx+1:]; suffix != "" {
						scripts = append(scripts, suffix)
					} else if i+1 < len(args) {
						i++
						scripts = append(scripts, args[i])
					}
				}
			case isNode:
				if idx := strings.IndexAny(cluster, "ep"); idx >= 0 {
					if suffix := cluster[idx+1:]; strings.Trim(suffix, "ep") != "" {
						scripts = append(scripts, suffix)
					} else if i+1 < len(args) {
						i++
						scripts = append(scripts, args[i])
					}
				}
			}
		}
	}
	if len(scripts) == 0 {
		return false
	}
	for _, script := range scripts {
		if isPython {
			for _, token := range []string{".write_text(", ".write_bytes(", "os.remove(", "os.unlink(", "os.rename(", "os.replace(", "shutil.rmtree(", "shutil.move(", "shutil.copy"} {
				if strings.Contains(script, token) {
					return true
				}
			}
			if pyOpenWriteRe.MatchString(script) {
				return true
			}
		}
		if isNode {
			for _, token := range []string{"writeFileSync(", "writeFile(", "appendFileSync(", "appendFile(", "rmSync(", "unlinkSync(", "renameSync(", "truncateSync(", "createWriteStream("} {
				if strings.Contains(script, token) {
					return true
				}
			}
		}
		if isRuby || isPerl {
			for _, token := range []string{"File.write", "File.open", "File.delete", "FileUtils."} {
				if strings.Contains(script, token) {
					return true
				}
			}
			if rbPlOpenRe.MatchString(script) {
				return true
			}
		}
	}
	return false
}

func isMYAAllowCmdCommand(args []string) bool {
	return len(args) >= 2 && filepath.Base(args[0]) == "mya" && args[1] == "allow-cmd"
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

func isSoloBolt(state workflow.WorkflowState) bool {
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

func singleActiveSoloBolt(active []workflow.WorkflowState) bool {
	if len(active) != 1 {
		return false
	}
	return isSoloBolt(active[0])
}

func isReadOnlyWorkflowCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch filepath.Base(args[0]) {
	case "pwd", "ls", "cat", "head", "tail", "rg", "grep", "wc", "file", "which",
		"diff", "realpath", "dirname", "basename", "stat", "readlink", "nl", "echo":
		return true
	case "sed":
		return isReadOnlySedCommand(args[1:])
	case "sort":
		return isReadOnlySortCommand(args[1:])
	case "uniq":
		return isReadOnlyUniqCommand(args[1:])
	case "jq":
		for _, arg := range args[1:] {
			if arg == "--rawfile" || arg == "--slurpfile" || arg == "-f" || arg == "--from-file" ||
				strings.HasPrefix(arg, "--rawfile=") || strings.HasPrefix(arg, "--slurpfile=") || strings.HasPrefix(arg, "--from-file=") {
				return false
			}
		}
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
		return isReadOnlyGitCommand(args[1:])
	case "mya":
		return isReadOnlyMYACommand(args[1:])
	case "go":
		return len(args) >= 2 && (args[1] == "version" || args[1] == "list")
	default:
		return false
	}
}

func isReadOnlySedCommand(args []string) bool {
	var exprs []string
	hasExplicitExpr := false
	endOfFlags := false
	hasPositionalExpr := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOfFlags && arg == "--" {
			endOfFlags = true
			continue
		}
		if !endOfFlags && strings.HasPrefix(arg, "--") {
			switch {
			case arg == "--in-place" || strings.HasPrefix(arg, "--in-place="),
				arg == "--file" || strings.HasPrefix(arg, "--file="),
				arg == "--follow-symlinks":
				return false
			case arg == "--expression":
				if i+1 >= len(args) {
					return false
				}
				i++
				exprs = append(exprs, args[i])
				hasExplicitExpr = true
			case strings.HasPrefix(arg, "--expression="):
				exprs = append(exprs, strings.TrimPrefix(arg, "--expression="))
				hasExplicitExpr = true
			case arg == "--quiet" || arg == "--silent" || arg == "--regexp-extended" ||
				arg == "--unbuffered" || arg == "--null-data" || arg == "--posix" || arg == "--separate":
				continue
			default:
				return false
			}
			continue
		}
		if !endOfFlags && strings.HasPrefix(arg, "-") && len(arg) > 1 {
			flags := arg[1:]
			for j := 0; j < len(flags); j++ {
				ch := flags[j]
				switch ch {
				case 'i', 'f':
					return false
				case 'e':
					hasExplicitExpr = true
					if j+1 < len(flags) {
						exprs = append(exprs, flags[j+1:])
					} else {
						if i+1 >= len(args) {
							return false
						}
						i++
						exprs = append(exprs, args[i])
					}
					j = len(flags)
				case 'n', 'E', 'r', 'u', 'z', 's':
					continue
				default:
					return false
				}
			}
			continue
		}
		if !hasExplicitExpr && !hasPositionalExpr {
			exprs = append(exprs, arg)
			hasPositionalExpr = true
		}
	}
	if len(exprs) == 0 {
		return false
	}
	for _, expr := range exprs {
		if !isSafeReadOnlySedExpr(expr) {
			return false
		}
	}
	return true
}

func isSafeReadOnlySedExpr(expr string) bool {
	if strings.ContainsAny(expr, "\n\r") {
		return false
	}
	var clauses []string
	var current strings.Builder
	inRegex := false
	escaped := false
	for _, ch := range expr {
		if escaped {
			current.WriteRune(ch)
			escaped = false
			continue
		}
		if inRegex {
			current.WriteRune(ch)
			if ch == '\\' {
				escaped = true
			} else if ch == '/' {
				inRegex = false
			}
			continue
		}
		if ch == '/' {
			inRegex = true
			current.WriteRune(ch)
			continue
		}
		if ch == ';' {
			clauses = append(clauses, current.String())
			current.Reset()
			continue
		}
		current.WriteRune(ch)
	}
	if inRegex || escaped {
		return false
	}
	clauses = append(clauses, current.String())

	seenCmd := false
	for _, raw := range clauses {
		clause := strings.TrimSpace(raw)
		if clause == "" {
			continue
		}
		if !isSafeReadOnlySedClause(clause) {
			return false
		}
		seenCmd = true
	}
	return seenCmd
}

func isSafeReadOnlySedClause(clause string) bool {
	rest, ok := skipOptionalSedAddress(clause, false)
	if !ok {
		return false
	}
	rest = strings.TrimLeft(rest, " \t")
	if strings.HasPrefix(rest, ",") {
		rest = strings.TrimLeft(rest[1:], " \t")
		var ok2 bool
		rest, ok2 = skipOptionalSedAddress(rest, true)
		if !ok2 || rest == clause {
			return false
		}
		rest = strings.TrimLeft(rest, " \t")
	}
	if strings.HasPrefix(rest, "!") {
		rest = strings.TrimLeft(rest[1:], " \t")
	}
	if len(rest) != 1 {
		return false
	}
	switch rest[0] {
	case 'p', 'P', 'q', 'Q', '=':
		return true
	default:
		return false
	}
}

func skipOptionalSedAddress(s string, allowOffset bool) (string, bool) {
	if s == "" {
		return "", true
	}
	if s[0] == '$' {
		return s[1:], true
	}
	if allowOffset && s[0] == '+' {
		i := 1
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i == 1 {
			return "", false
		}
		return s[i:], true
	}
	if s[0] >= '0' && s[0] <= '9' {
		i := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		return s[i:], true
	}
	if s[0] == '/' {
		escaped := false
		for i := 1; i < len(s); i++ {
			if escaped {
				escaped = false
				continue
			}
			if s[i] == '\\' {
				escaped = true
				continue
			}
			if s[i] == '/' {
				return s[i+1:], true
			}
		}
		return "", false
	}
	return s, true
}

func isReadOnlySortCommand(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return true
		}
		if arg == "--output" || strings.HasPrefix(arg, "--output=") ||
			arg == "--files0-from" || strings.HasPrefix(arg, "--files0-from=") {
			return false
		}
		if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && len(arg) > 1 {
			if strings.ContainsRune(arg[1:], 'o') {
				return false
			}
		}
	}
	return true
}

func isReadOnlyUniqCommand(args []string) bool {
	positional := 0
	endOfFlags := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if endOfFlags {
			positional++
			continue
		}
		if arg == "--" {
			endOfFlags = true
			continue
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			positional++
			continue
		}
		if strings.HasPrefix(arg, "--") {
			switch arg {
			case "--skip-fields", "--skip-chars", "--check-chars":
				if i+1 >= len(args) {
					return false
				}
				i++
			default:
				// Long flags with "=" (including --skip-fields=, --skip-chars=,
				// --check-chars=, --group=, --all-repeated=) and bare boolean or
				// optional-arg long flags (--group, --all-repeated) consume no next arg.
			}
			continue
		}
		// Short flag or cluster; if the trailing flag takes a required argument
		// (-f, -s, -w) and no value is attached in the same token, consume next arg.
		flags := arg[1:]
		for j := 0; j < len(flags); j++ {
			ch := flags[j]
			if ch == 'f' || ch == 's' || ch == 'w' {
				if j == len(flags)-1 {
					if i+1 >= len(args) {
						return false
					}
					i++
				}
				break
			}
		}
	}
	return positional <= 1
}

func isReadOnlyGitCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if args[0] == "-C" {
		if len(args) < 3 || args[1] == "" || strings.HasPrefix(args[1], "-") {
			return false
		}
		args = args[2:]
	} else if strings.HasPrefix(args[0], "-C") {
		if len(args[0]) == 2 {
			return false
		}
		args = args[1:]
	}
	if len(args) < 1 || strings.HasPrefix(args[0], "-") {
		return false
	}
	command := args[0]
	args = args[1:]
	switch command {
	case "status", "diff", "log", "show", "rev-parse", "merge-base":
		for _, arg := range args {
			if arg == "--output" || strings.HasPrefix(arg, "--output=") || strings.HasPrefix(arg, "-o") || arg == "--ext-diff" || arg == "--textconv" {
				return false
			}
		}
		return true
	case "grep":
		for _, arg := range args {
			if arg == "-O" || arg == "--open-files-in-pager" || strings.HasPrefix(arg, "--open-files-in-pager=") || strings.HasPrefix(arg, "-O") {
				return false
			}
		}
		return true
	case "worktree":
		return (len(args) == 1 && args[0] == "list") || (len(args) == 2 && args[0] == "list" && args[1] == "--porcelain")
	case "branch":
		if len(args) == 1 && args[0] == "--show-current" {
			return true
		}
		listingFlag := false
		for _, arg := range args {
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
		for _, arg := range args {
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
	case "check-ignore":
		return isReadOnlyGitCheckIgnore(args)
	default:
		return false
	}
}

func isReadOnlyGitCheckIgnore(args []string) bool {
	paths := 0
	pathMode := false
	for _, arg := range args {
		if pathMode {
			if arg == "" {
				return false
			}
			paths++
			continue
		}
		if arg == "--" {
			pathMode = true
			continue
		}
		switch arg {
		case "-q", "--quiet", "-v", "--verbose", "-n", "--non-matching", "-z", "--null", "--no-index":
			continue
		default:
			if strings.HasPrefix(arg, "-") {
				return false
			}
			paths++
		}
	}
	return paths > 0
}

func isReadOnlyMYACommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if isCleanMYAHelpCommand(args) {
		return true
	}
	switch args[0] {
	case "version":
		return len(args) == 1
	case "workflow":
		return len(args) >= 2 && (args[1] == "status" || args[1] == "next" || args[1] == "list")
	case "validate-interface-contract":
		if len(args) > 2 {
			return false
		}
		for _, arg := range args[1:] {
			if strings.HasPrefix(arg, "-") {
				return false
			}
		}
		return true
	case "trace":
		return readOnlyTraceFlags(args[1:])
	case "audit":
		if len(args) < 2 {
			return false
		}
		switch args[1] {
		case "status", "summary", "tail", "export", "blindspots":
			return true
		default:
			return false
		}
	case "sandbox":
		// integrate and clean mutate worktrees but carry no workflow evidence
		// binding; they remain gated until no workflow is active.
		return len(args) >= 2 && args[1] == "list" && readOnlySandboxListFlags(args[2:])
	case "lock":
		return len(args) >= 2 && args[1] == "list"
	default:
		return false
	}
}

func isCleanMYAHelpCommand(args []string) bool {
	if len(args) == 1 && args[0] == "help" {
		return true
	}
	if len(args) < 1 || len(args) > 3 {
		return false
	}
	last := args[len(args)-1]
	if last != "--help" && last != "-h" {
		return false
	}
	if len(args) == 3 && !isNestedMYAHelpRoot(args[0]) {
		return false
	}
	for _, tok := range args[:len(args)-1] {
		if !isPlainHelpToken(tok) {
			return false
		}
	}
	return true
}

func isNestedMYAHelpRoot(cmd string) bool {
	switch cmd {
	case "workflow", "sandbox", "lock":
		return true
	default:
		return false
	}
}

func isPlainHelpToken(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") {
		return false
	}
	for _, ch := range s {
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-') {
			return false
		}
	}
	return true
}

func isActiveBoltSandboxGitCommand(_ *workflow.Engine, args []string, workDir, repoRoot string, active []workflow.WorkflowState) bool {
	if len(args) < 2 || filepath.Base(args[0]) != "git" || len(active) == 0 {
		return false
	}
	rest := args[1:]
	effectiveDir := workDir
	if rest[0] == "-C" {
		if len(rest) < 3 || strings.TrimSpace(rest[1]) == "" || strings.HasPrefix(rest[1], "-") || hasParentDirSegment(rest[1]) {
			return false
		}
		effectiveDir = rest[1]
		if !filepath.IsAbs(effectiveDir) {
			effectiveDir = filepath.Join(workDir, effectiveDir)
		}
		rest = rest[2:]
	} else if strings.HasPrefix(rest[0], "-C") && len(rest[0]) > 2 {
		dir := strings.TrimPrefix(rest[0], "-C")
		if strings.TrimSpace(dir) == "" || hasParentDirSegment(dir) {
			return false
		}
		effectiveDir = dir
		if !filepath.IsAbs(effectiveDir) {
			effectiveDir = filepath.Join(workDir, effectiveDir)
		}
		rest = rest[1:]
	}
	if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
		return false
	}
	canonicalDir, err := resolveCanonicalPath(effectiveDir)
	if err != nil {
		return false
	}
	resolvedRoot, err := resolveCanonicalPath(repoRoot)
	if err != nil || canonicalDir == resolvedRoot {
		return false
	}
	resolvedWorkDir, err := resolveCanonicalPath(workDir)
	if err != nil {
		return false
	}
	if workSandbox, inBolt := containingAnyBoltSandbox(resolvedWorkDir, resolvedRoot, active); inBolt {
		if canonicalDir != workSandbox && !insidePath(canonicalDir, workSandbox) {
			return false
		}
	}
	targetSandbox, authorized := authorizedActiveBoltGitSandbox(canonicalDir, resolvedRoot, active)
	if !authorized {
		return false
	}
	switch rest[0] {
	case "add":
		return isSafeGitAddArgs(rest[1:])
	case "rm":
		return isSafeGitRmArgs(rest[1:])
	case "commit":
		return isSafeGitCommitArgs(rest[1:], hasMergeHead(targetSandbox))
	default:
		return false
	}
}

func hasParentDirSegment(raw string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(raw), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func hasMergeHead(dir string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := runGit(ctx, dir, 2*time.Second, "rev-parse", "--verify", "-q", "MERGE_HEAD")
	return err == nil
}

func containingAnyBoltSandbox(canonicalDir, resolvedRoot string, active []workflow.WorkflowState) (string, bool) {
	for _, state := range active {
		for _, bolt := range state.Bolts {
			key := filepath.ToSlash(filepath.Clean(bolt.SandboxPath))
			if !strings.HasPrefix(key, ".worktrees/") {
				continue
			}
			sandbox := filepath.Join(resolvedRoot, filepath.FromSlash(key))
			resolvedSandbox, err := resolveCanonicalPath(sandbox)
			if err != nil {
				continue
			}
			if canonicalDir == resolvedSandbox || insidePath(canonicalDir, resolvedSandbox) {
				return resolvedSandbox, true
			}
		}
	}
	return "", false
}

func authorizedActiveBoltGitSandbox(canonicalDir, resolvedRoot string, active []workflow.WorkflowState) (string, bool) {
	for _, state := range active {
		if state.Status != workflow.StatusActive || state.PendingApproval != nil {
			continue
		}
		if state.Phase == workflow.PhaseConstruction && isBoltExecutionStage(state.Stage) {
			activeSandboxes := workflow.ActiveConstructionBoltSandboxes(state)
			if sandbox, ok := matchingBoltSandboxDir(canonicalDir, resolvedRoot, activeSandboxes); ok {
				return sandbox, true
			}
		}
		if state.Stage == workflow.StageOperationSummary {
			for _, bolt := range state.Bolts {
				key := filepath.ToSlash(filepath.Clean(bolt.SandboxPath))
				if !strings.HasPrefix(key, ".worktrees/") {
					continue
				}
				sandbox := filepath.Join(resolvedRoot, filepath.FromSlash(key))
				resolvedSandbox, err := resolveCanonicalPath(sandbox)
				if err != nil {
					continue
				}
				if (canonicalDir == resolvedSandbox || insidePath(canonicalDir, resolvedSandbox)) && hasMergeHead(resolvedSandbox) {
					return resolvedSandbox, true
				}
			}
		}
	}
	return "", false
}

func matchingBoltSandboxDir(canonicalDir, resolvedRoot string, sandboxes map[string]bool) (string, bool) {
	for key, ok := range sandboxes {
		if !ok || !strings.HasPrefix(key, ".worktrees/") {
			continue
		}
		sandbox := filepath.Join(resolvedRoot, filepath.FromSlash(key))
		resolvedSandbox, err := resolveCanonicalPath(sandbox)
		if err != nil {
			continue
		}
		if canonicalDir == resolvedSandbox || insidePath(canonicalDir, resolvedSandbox) {
			return resolvedSandbox, true
		}
	}
	return "", false
}

func isApprovedSandboxGitCommitCommand(args []string, workDir, repoRoot string, active []workflow.WorkflowState) bool {
	if len(args) < 2 || filepath.Base(args[0]) != "git" || len(active) == 0 {
		return false
	}
	approved := make(map[string]bool)
	for _, state := range active {
		for k, ok := range workflow.ApprovedBoltSandboxes(state) {
			if ok {
				approved[k] = true
			}
		}
	}
	if len(approved) == 0 {
		return false
	}
	rest := args[1:]
	effectiveDir := workDir
	if rest[0] == "-C" {
		if len(rest) < 3 || strings.TrimSpace(rest[1]) == "" || strings.HasPrefix(rest[1], "-") || hasParentDirSegment(rest[1]) {
			return false
		}
		effectiveDir = rest[1]
		if !filepath.IsAbs(effectiveDir) {
			effectiveDir = filepath.Join(workDir, effectiveDir)
		}
		rest = rest[2:]
	} else if strings.HasPrefix(rest[0], "-C") && len(rest[0]) > 2 {
		dir := strings.TrimPrefix(rest[0], "-C")
		if strings.TrimSpace(dir) == "" || hasParentDirSegment(dir) {
			return false
		}
		effectiveDir = dir
		if !filepath.IsAbs(effectiveDir) {
			effectiveDir = filepath.Join(workDir, effectiveDir)
		}
		rest = rest[1:]
	}
	if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
		return false
	}
	canonicalDir, err := resolveCanonicalPath(effectiveDir)
	if err != nil {
		return false
	}
	resolvedRoot, err := resolveCanonicalPath(repoRoot)
	if err != nil || canonicalDir == resolvedRoot {
		return false
	}
	resolvedWorkDir, err := resolveCanonicalPath(workDir)
	if err != nil {
		return false
	}
	if workSandbox, inBolt := containingAnyBoltSandbox(resolvedWorkDir, resolvedRoot, active); inBolt {
		if canonicalDir != workSandbox && !insidePath(canonicalDir, workSandbox) {
			return false
		}
	}
	if !isInsideApprovedBoltSandbox(canonicalDir, resolvedRoot, approved) {
		return false
	}
	switch rest[0] {
	case "add":
		return isSafeGitAddArgs(rest[1:])
	case "commit":
		return isSafeGitCommitArgs(rest[1:], hasMergeHead(canonicalDir))
	default:
		return false
	}
}

func isInsideApprovedBoltSandbox(canonicalDir, resolvedRoot string, approved map[string]bool) bool {
	for key, ok := range approved {
		if !ok || !strings.HasPrefix(key, ".worktrees/") {
			continue
		}
		sandbox := filepath.Join(resolvedRoot, filepath.FromSlash(key))
		resolvedSandbox, err := resolveCanonicalPath(sandbox)
		if err != nil {
			continue
		}
		if canonicalDir == resolvedSandbox || insidePath(canonicalDir, resolvedSandbox) {
			return true
		}
	}
	return false
}

func isSafeGitAddArgs(args []string) bool {
	if len(args) == 0 {
		return false
	}
	hasTarget := false
	endOfFlags := false
	for _, arg := range args {
		if !endOfFlags && arg == "--" {
			endOfFlags = true
			continue
		}
		if !endOfFlags && strings.HasPrefix(arg, "-") {
			switch arg {
			case "-A", "--all", "-u", "--update":
				hasTarget = true
				continue
			default:
				return false
			}
		}
		if !isSafeRelativeGitPath(arg) {
			return false
		}
		hasTarget = true
	}
	return hasTarget
}

func isSafeGitRmArgs(args []string) bool {
	if len(args) == 0 {
		return false
	}
	hasTarget := false
	endOfFlags := false
	for _, arg := range args {
		if !endOfFlags && arg == "--" {
			endOfFlags = true
			continue
		}
		if !endOfFlags && strings.HasPrefix(arg, "-") {
			switch arg {
			case "-r", "--cached":
				continue
			default:
				return false
			}
		}
		if !isSafeRelativeGitPath(arg) || filepath.Clean(arg) == "." {
			return false
		}
		hasTarget = true
	}
	return hasTarget
}

func isSafeGitCommitArgs(args []string, allowNoEdit bool) bool {
	hasMessage := false
	hasNoEdit := false
	endOfFlags := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOfFlags && arg == "--" {
			endOfFlags = true
			continue
		}
		if !endOfFlags && strings.HasPrefix(arg, "-") {
			switch {
			case arg == "-m" || arg == "--message":
				if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
					return false
				}
				i++
				hasMessage = true
			case strings.HasPrefix(arg, "-m") && len(arg) > 2:
				if strings.TrimSpace(strings.TrimPrefix(arg, "-m")) == "" {
					return false
				}
				hasMessage = true
			case strings.HasPrefix(arg, "--message="):
				if strings.TrimSpace(strings.TrimPrefix(arg, "--message=")) == "" {
					return false
				}
				hasMessage = true
			case arg == "--no-edit":
				if !allowNoEdit {
					return false
				}
				hasNoEdit = true
			default:
				return false
			}
			continue
		}
		if !endOfFlags || !isSafeRelativeGitPath(arg) {
			return false
		}
	}
	return hasMessage || hasNoEdit
}

func isSafeRelativeGitPath(raw string) bool {
	if strings.TrimSpace(raw) == "" || strings.HasPrefix(raw, "/") {
		return false
	}
	for _, seg := range strings.Split(filepath.ToSlash(raw), "/") {
		if seg == ".." || seg == ".git" {
			return false
		}
	}
	return true
}

func readOnlyTraceFlags(args []string) bool {
	seen := make(map[string]bool)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		flag, value, hasValue := arg, "", false
		if at := strings.IndexByte(arg, '='); at >= 0 {
			flag, value, hasValue = arg[:at], arg[at+1:], true
		}
		if seen[flag] {
			return false
		}
		seen[flag] = true
		switch flag {
		case "--blocks-only":
			if hasValue {
				if _, err := strconv.ParseBool(value); err != nil {
					return false
				}
			}
		case "--tail", "--log-path":
			if !hasValue {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
					return false
				}
				i++
				value = args[i]
			}
			if value == "" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func readOnlySandboxListFlags(args []string) bool {
	seen := make(map[string]bool)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		flag, value, hasValue := arg, "", false
		if at := strings.IndexByte(arg, '='); at >= 0 {
			flag, value, hasValue = arg[:at], arg[at+1:], true
		}
		if seen[flag] {
			return false
		}
		seen[flag] = true
		switch flag {
		case "--json":
			if hasValue {
				if _, err := strconv.ParseBool(value); err != nil {
					return false
				}
			}
		case "--repo":
			if !hasValue {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
					return false
				}
				i++
				value = args[i]
			}
			if value == "" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func isBuildOrVerificationCommand(args []string) bool {
	cmd, _, ok := stripSafeInlineEnv(args)
	if !ok || len(cmd) == 0 {
		return false
	}
	args = cmd
	base := filepath.Base(args[0])
	if base == "go" && len(args) >= 2 {
		action := args[1]
		for i := 2; i < len(args); i++ {
			arg := args[i]
			switch action {
			case "test":
				if arg == "-race" || arg == "-cover" || arg == "-v" || arg == "-short" {
					continue
				}
				if arg == "-run" {
					if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
						return false
					}
					i++
					continue
				}
				if strings.HasPrefix(arg, "-run=") {
					if strings.TrimSpace(strings.TrimPrefix(arg, "-run=")) == "" {
						return false
					}
					continue
				}
				if arg == "-count" {
					if i+1 >= len(args) || !isDigitsOnly(args[i+1]) {
						return false
					}
					i++
					continue
				}
				if strings.HasPrefix(arg, "-count=") {
					if !isDigitsOnly(strings.TrimPrefix(arg, "-count=")) {
						return false
					}
					continue
				}
				if arg == "-timeout" {
					if i+1 >= len(args) || !isSafeDuration(args[i+1]) {
						return false
					}
					i++
					continue
				}
				if strings.HasPrefix(arg, "-timeout=") {
					if !isSafeDuration(strings.TrimPrefix(arg, "-timeout=")) {
						return false
					}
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

func isDigitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func isSafeDuration(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t\n\r") {
		return false
	}
	d, err := time.ParseDuration(s)
	return err == nil && d >= 0
}

func verificationWritesAllowed(engine *workflow.Engine, workDir, repoRoot string, active []workflow.WorkflowState, args []string) bool {
	cmd, _, ok := stripSafeInlineEnv(args)
	if !ok || len(cmd) == 0 {
		return false
	}
	args = cmd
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
	fromRepoRoot := sameCanonicalPath(workDir, repoRoot)
	for _, target := range targets {
		if !filepath.IsAbs(target) {
			target = filepath.Join(workDir, target)
		}
		if fromRepoRoot {
			state, bolt, sandbox, ok, ambiguous := owningActiveBolt(repoRoot, target, active)
			if ambiguous || !ok || state.Stage == workflow.StageVerify || engine.AuthorizeWriteForBolt(state.ID, bolt.ID, target, sandbox) != nil {
				return false
			}
			continue
		}
		if err := engine.AuthorizeWriteFromCWD(target, workDir); err != nil {
			return false
		}
	}
	return true
}

func owningActiveBolt(repoRoot, target string, active []workflow.WorkflowState) (workflow.WorkflowState, workflow.Bolt, string, bool, bool) {
	var matchedState workflow.WorkflowState
	var matchedBolt workflow.Bolt
	var matchedSandbox string
	found := false
	for _, state := range active {
		if state.Status != workflow.StatusActive || state.PendingApproval != nil {
			continue
		}
		var (
			bolt    workflow.Bolt
			sandbox string
			ok      bool
		)
		switch state.Stage {
		case workflow.StageImplement, workflow.StageVerify:
			bolt, sandbox, ok = owningWaveBolt(repoRoot, target, state)
		case workflow.StageReview, workflow.StageOperationSummary:
			bolt, sandbox, ok = owningMergeHeadBolt(repoRoot, target, state)
		default:
			continue
		}
		if !ok {
			continue
		}
		if found {
			return workflow.WorkflowState{}, workflow.Bolt{}, "", false, true
		}
		matchedState = state
		matchedBolt = bolt
		matchedSandbox = sandbox
		found = true
	}
	return matchedState, matchedBolt, matchedSandbox, found, false
}

func owningMergeHeadBolt(repoRoot, target string, state workflow.WorkflowState) (workflow.Bolt, string, bool) {
	resolvedTarget, err := resolveCanonicalPath(target)
	if err != nil {
		return workflow.Bolt{}, "", false
	}
	for _, bolt := range state.Bolts {
		if strings.TrimSpace(bolt.SandboxPath) == "" {
			continue
		}
		sandbox := filepath.Join(repoRoot, filepath.FromSlash(bolt.SandboxPath))
		resolvedSandbox, err := resolveCanonicalPath(sandbox)
		if err != nil {
			continue
		}
		if insidePath(resolvedTarget, resolvedSandbox) && hasMergeHead(resolvedSandbox) {
			return bolt, resolvedSandbox, true
		}
	}
	return workflow.Bolt{}, "", false
}

func attributeActiveWorkflow(repoRoot, cwd, targetPath string, active []workflow.WorkflowState) (wfID, stage, boltID string) {
	if len(active) == 0 {
		return "", "", ""
	}
	if len(active) == 1 {
		wfID = active[0].ID
		stage = string(active[0].Stage)
		if active[0].BoltIndex >= 0 && active[0].BoltIndex < len(active[0].Bolts) {
			boltID = active[0].Bolts[active[0].BoltIndex].ID
		}
		return wfID, stage, boltID
	}
	resolvedRoot, err := resolveCanonicalPath(repoRoot)
	if err != nil {
		return "", "", ""
	}
	var candidates []string
	for _, raw := range []string{targetPath, cwd} {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		// Skip shell command strings for artifact/sandbox path matching.
		if !strings.ContainsAny(raw, " \t\n\r") {
			abs := raw
			if !filepath.IsAbs(abs) {
				if strings.TrimSpace(cwd) != "" {
					abs = filepath.Join(cwd, abs)
				} else {
					abs = filepath.Join(resolvedRoot, abs)
				}
			}
			if canon, err := resolveCanonicalPath(abs); err == nil {
				candidates = append(candidates, canon)
			}
		}
	}
	// First check artifact directories: .mya/workflows/<id>/
	for _, canon := range candidates {
		for _, state := range active {
			wfDir := filepath.Join(resolvedRoot, ".mya", "workflows", state.ID)
			if canon == wfDir || insidePath(canon, wfDir) {
				return state.ID, string(state.Stage), ""
			}
		}
	}
	// Next check Bolt sandboxes (active wave first, then all bolts).
	for _, canon := range candidates {
		for _, state := range active {
			for _, idx := range workflow.ActiveWaveBoltIndices(state) {
				if idx < 0 || idx >= len(state.Bolts) || strings.TrimSpace(state.Bolts[idx].SandboxPath) == "" {
					continue
				}
				sandbox := filepath.Join(resolvedRoot, filepath.FromSlash(state.Bolts[idx].SandboxPath))
				resolvedSandbox, err := resolveCanonicalPath(sandbox)
				if err != nil {
					continue
				}
				if canon == resolvedSandbox || insidePath(canon, resolvedSandbox) {
					return state.ID, string(state.Stage), state.Bolts[idx].ID
				}
			}
			for _, bolt := range state.Bolts {
				if strings.TrimSpace(bolt.SandboxPath) == "" {
					continue
				}
				sandbox := filepath.Join(resolvedRoot, filepath.FromSlash(bolt.SandboxPath))
				resolvedSandbox, err := resolveCanonicalPath(sandbox)
				if err != nil {
					continue
				}
				if canon == resolvedSandbox || insidePath(canon, resolvedSandbox) {
					return state.ID, string(state.Stage), bolt.ID
				}
			}
		}
	}
	return "", "", ""
}

func activeStage(states []workflow.WorkflowState, stage workflow.Stage) bool {
	for _, state := range states {
		if state.Status == workflow.StatusActive && state.Stage == stage && state.PendingApproval == nil {
			return true
		}
	}
	return false
}

func owningWaveBolt(repoRoot, target string, state workflow.WorkflowState) (workflow.Bolt, string, bool) {
	resolvedTarget, err := resolveCanonicalPath(target)
	if err != nil {
		return workflow.Bolt{}, "", false
	}
	for _, idx := range workflow.ActiveWaveBoltIndices(state) {
		if idx < 0 || idx >= len(state.Bolts) {
			continue
		}
		bolt := state.Bolts[idx]
		if strings.TrimSpace(bolt.SandboxPath) == "" {
			continue
		}
		sandbox := filepath.Join(repoRoot, filepath.FromSlash(bolt.SandboxPath))
		resolvedSandbox, err := resolveCanonicalPath(sandbox)
		if err != nil {
			continue
		}
		if insidePath(resolvedTarget, resolvedSandbox) {
			return bolt, resolvedSandbox, true
		}
	}
	return workflow.Bolt{}, "", false
}

func isApprovedSandboxLifecycleCommand(args []string, repoRoot string, active []workflow.WorkflowState) bool {
	return isApprovedSandboxLifecycleCommandWithEngine(nil, args, repoRoot, active)
}

func isApprovedSandboxLifecycleCommandWithEngine(engine *workflow.Engine, args []string, repoRoot string, active []workflow.WorkflowState) bool {
	if len(args) < 4 || filepath.Base(args[0]) != "mya" || args[1] != "sandbox" {
		return false
	}
	sub := args[2]
	if sub != "integrate" && sub != "clean" && sub != "sync" {
		return false
	}
	names := make([]string, 0, len(args)-3)
	for i := 3; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "--") {
			flag, value, hasEq := arg, "", false
			if at := strings.IndexByte(arg, '='); at >= 0 {
				flag, value, hasEq = arg[:at], arg[at+1:], true
			}
			switch flag {
			case "--repo":
				if !hasEq {
					if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
						return false
					}
					i++
					value = args[i]
				}
				if strings.TrimSpace(value) == "" || (strings.TrimSpace(repoRoot) != "" && !sameCanonicalPath(value, repoRoot)) {
					return false
				}
			case "--target":
				if sub != "integrate" {
					return false
				}
				if !hasEq {
					if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
						return false
					}
					i++
					value = args[i]
				}
				target, err := sandbox.SanitizeName(value)
				if err != nil {
					return false
				}
				if strings.EqualFold(target, "main") || strings.EqualFold(target, "master") {
					return false
				}
				for _, state := range active {
					for _, b := range state.Bolts {
						if strings.TrimSpace(b.SandboxPath) != "" && filepath.Base(filepath.FromSlash(b.SandboxPath)) == target {
							return false
						}
					}
				}
			case "--base":
				if sub != "integrate" && sub != "sync" {
					return false
				}
				if !hasEq {
					if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
						return false
					}
					i++
					value = args[i]
				}
				if !isSafeGitBaseRef(value) {
					return false
				}
			case "--keep-conflict":
				if sub != "sync" {
					return false
				}
				if hasEq {
					if _, err := strconv.ParseBool(value); err != nil {
						return false
					}
				}
			case "--delete-branch":
				if sub != "clean" {
					return false
				}
				if hasEq {
					if _, err := strconv.ParseBool(value); err != nil {
						return false
					}
				}
			case "--json":
				if hasEq {
					if _, err := strconv.ParseBool(value); err != nil {
						return false
					}
				}
			default:
				return false
			}
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return false
		}
		names = append(names, strings.TrimSpace(arg))
	}
	if len(names) == 0 {
		return false
	}
	allowed := make(map[string]bool)
	for _, state := range active {
		switch sub {
		case "sync":
			mergeSandboxSet(allowed, workflow.ApprovedBoltSandboxes(state))
			if state.Phase == workflow.PhaseConstruction || isOperationSummaryStage(state) {
				mergeSandboxSet(allowed, workflow.ActiveConstructionBoltSandboxes(state))
				mergeSandboxSet(allowed, workflow.VerifiedBoltSandboxes(state))
			}
		case "integrate":
			mergeSandboxSet(allowed, workflow.VerifiedBoltSandboxes(state))
			mergeSandboxSet(allowed, workflow.ApprovedBoltSandboxes(state))
		case "clean":
			mergeSandboxSet(allowed, workflow.ApprovedBoltSandboxes(state))
		}
	}
	if engine != nil {
		if allStates, err := engine.List(); err == nil {
			for _, state := range allStates {
				if state.Status == workflow.StatusComplete {
					mergeSandboxSet(allowed, workflow.ApprovedBoltSandboxes(state))
				}
			}
		}
	}
	if len(allowed) == 0 {
		return false
	}
	for _, name := range names {
		clean := filepath.ToSlash(filepath.Clean(name))
		if name == "" || (!allowed[name] && !allowed[clean]) {
			return false
		}
	}
	return true
}

func mergeSandboxSet(dst, src map[string]bool) {
	for k, ok := range src {
		if ok {
			dst[k] = true
		}
	}
}

func isSafeGitBaseRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "-") || strings.Contains(ref, "..") {
		return false
	}
	if strings.ContainsAny(ref, " \t\n\r;&|\x60$<>()") {
		return false
	}
	return true
}

func isOperationSummaryStage(state workflow.WorkflowState) bool {
	return state.Stage == workflow.StageOperationSummary &&
		(state.Status == workflow.StatusActive || state.Status == workflow.StatusAwaitingApproval)
}

func registeredIntegrationWorktrees(repoRoot string, state workflow.WorkflowState) []string {
	if !isOperationSummaryStage(state) {
		return nil
	}
	root, err := resolveCanonicalPath(repoRoot)
	if err != nil {
		return nil
	}
	worktreesDir := filepath.Join(root, ".worktrees")
	entries, err := os.ReadDir(worktreesDir)
	if err != nil {
		return nil
	}
	var paths []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == "integration" || strings.Contains(name, "integration") {
			candidate := filepath.Join(worktreesDir, name)
			resolved, err := resolveCanonicalPath(candidate)
			if err != nil || !insidePath(resolved, root) {
				continue
			}
			paths = append(paths, resolved)
		}
	}
	return paths
}

func activeSandboxCWD(engine *workflow.Engine, workDir, repoRoot string, states []workflow.WorkflowState) bool {
	workDir, err := filepath.Abs(workDir)
	if err != nil {
		return false
	}
	for _, state := range states {
		if isOperationSummaryStage(state) {
			for _, intWT := range registeredIntegrationWorktrees(repoRoot, state) {
				if insidePath(workDir, intWT) {
					return true
				}
			}
		}
		if state.Status != workflow.StatusActive || state.PendingApproval != nil || (state.Stage != workflow.StageImplement && state.Stage != workflow.StageVerify && state.Stage != workflow.StageReview) {
			continue
		}
		for _, idx := range workflow.ActiveWaveBoltIndices(state) {
			if idx < 0 || idx >= len(state.Bolts) || strings.TrimSpace(state.Bolts[idx].SandboxPath) == "" {
				continue
			}
			bolt := state.Bolts[idx]
			sandbox := filepath.Join(repoRoot, filepath.FromSlash(bolt.SandboxPath))
			if !insidePath(workDir, sandbox) {
				continue
			}
			return true
		}
	}
	return false
}

func isSandboxVerificationCommand(engine *workflow.Engine, args []string, workDir, repoRoot string, states []workflow.WorkflowState) bool {
	cmd, _, ok := stripSafeInlineEnv(args)
	if !ok || len(cmd) == 0 {
		return false
	}
	args = cmd
	base := filepath.Base(args[0])
	switch base {
	case "go":
		if len(args) < 2 || (args[1] != "test" && args[1] != "vet") {
			return false
		}
		command := []string{args[0], args[1]}
		var sandboxFlag string
		for i := 2; i < len(args); i++ {
			arg := args[i]
			if arg == "-C" {
				if sandboxFlag != "" || i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") || args[i+1] == "" {
					return false
				}
				i++
				sandboxFlag = args[i]
				continue
			}
			if strings.HasPrefix(arg, "-C") {
				if sandboxFlag != "" || len(arg) == 2 {
					return false
				}
				sandboxFlag = strings.TrimPrefix(arg, "-C")
				continue
			}
			command = append(command, arg)
		}
		if !isBuildOrVerificationCommand(command) {
			return false
		}
		return approvedBoltSandboxForCommand(engine, workDir, repoRoot, states, sandboxFlag)
	case "make":
		var sandboxFlag string
		targets := make([]string, 0, len(args)-1)
		for i := 1; i < len(args); i++ {
			arg := args[i]
			if arg == "-C" {
				if sandboxFlag != "" || i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") || args[i+1] == "" {
					return false
				}
				i++
				sandboxFlag = args[i]
				continue
			}
			if strings.HasPrefix(arg, "-C") {
				if sandboxFlag != "" || len(arg) == 2 {
					return false
				}
				sandboxFlag = strings.TrimPrefix(arg, "-C")
				continue
			}
			if strings.HasPrefix(arg, "-") || strings.Contains(arg, "=") || !allowedSandboxMakeTarget(arg) {
				return false
			}
			targets = append(targets, arg)
		}
		return len(targets) > 0 && approvedBoltSandboxForCommand(engine, workDir, repoRoot, states, sandboxFlag)
	default:
		return false
	}
}

func allowedSandboxMakeTarget(target string) bool {
	switch target {
	case "vet", "demo", "test":
		return true
	default:
		return false
	}
}

func approvedBoltSandboxForCommand(engine *workflow.Engine, workDir, repoRoot string, states []workflow.WorkflowState, sandboxFlag string) bool {
	if engine == nil || len(states) == 0 {
		return false
	}
	root, err := resolveCanonicalPath(repoRoot)
	if err != nil {
		return false
	}
	resolvedWorkDir, err := resolveCanonicalPath(workDir)
	if err != nil {
		return false
	}
	var requestedSandbox string
	if sandboxFlag != "" {
		requestedPath := sandboxFlag
		if !filepath.IsAbs(requestedPath) {
			requestedPath = filepath.Join(workDir, requestedPath)
		}
		requestedSandbox, err = resolveCanonicalPath(requestedPath)
		if err != nil {
			return false
		}
	}
	for _, state := range states {
		if isOperationSummaryStage(state) {
			for _, intWT := range registeredIntegrationWorktrees(root, state) {
				if sandboxFlag == "" {
					if insidePath(resolvedWorkDir, intWT) {
						return true
					}
					continue
				}
				if requestedSandbox == intWT && (resolvedWorkDir == root || insidePath(resolvedWorkDir, intWT)) {
					return true
				}
			}
		}
		if state.Status != workflow.StatusActive || state.PendingApproval != nil || !isBoltExecutionStage(state.Stage) {
			continue
		}
		directive, err := engine.Next(state.ID)
		if err != nil || directive.Kind != workflow.DirectiveDispatch || directive.Role != workflowRoleForStage(state.Stage) {
			continue
		}
		for _, idx := range workflow.ActiveWaveBoltIndices(state) {
			if idx < 0 || idx >= len(state.Bolts) || strings.TrimSpace(state.Bolts[idx].SandboxPath) == "" {
				continue
			}
			sandbox := filepath.Join(root, filepath.FromSlash(state.Bolts[idx].SandboxPath))
			sandbox, err = resolveCanonicalPath(sandbox)
			if err != nil || !insidePath(sandbox, root) {
				continue
			}
			if sandboxFlag == "" {
				if insidePath(resolvedWorkDir, sandbox) {
					return true
				}
				continue
			}
			if requestedSandbox == sandbox && (resolvedWorkDir == root || insidePath(resolvedWorkDir, sandbox)) {
				return true
			}
		}
	}
	return false
}

func isBoltExecutionStage(stage workflow.Stage) bool {
	return stage == workflow.StageImplement || stage == workflow.StageVerify || stage == workflow.StageReview
}

func workflowRoleForStage(stage workflow.Stage) string {
	switch stage {
	case workflow.StageImplement:
		return "implementer"
	case workflow.StageVerify:
		return "quality-engineer"
	case workflow.StageReview:
		return "reviewer"
	default:
		return ""
	}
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

func pipelineFeedsWorkflowWithRoot(segments [][]string, repoRoot string) bool {
	if len(segments) < 2 || !isMYAWorkflowCommand(normalizeMYACommand(segments[len(segments)-1], repoRoot)) {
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
