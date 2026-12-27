package workflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrWorkflowWriteBlocked means a file write is outside every active workflow's
// currently authorized artifact or Bolt boundary.
var ErrWorkflowWriteBlocked = errors.New("workflow: write blocked by active workflow")
var ErrWorkflowVerificationWriteBlocked = errors.New("workflow: implementation writes are blocked during verification")

// AuthorizeWrite checks whether targetPath is an approved write destination.
// Paths may be absolute or relative to the repository root passed to Open.
func (e *Engine) AuthorizeWrite(targetPath string) error {
	if e == nil || e.store == nil || strings.TrimSpace(targetPath) == "" {
		return fmt.Errorf("%w: target path is required", ErrInvalidRequest)
	}
	repoRoot := filepath.Dir(filepath.Dir(e.store.root))
	repoRoot, err := canonicalPath(repoRoot)
	if err != nil {
		return fmt.Errorf("workflow: resolve repository root: %w", err)
	}
	if !filepath.IsAbs(targetPath) {
		targetPath = filepath.Join(repoRoot, targetPath)
	}
	target, err := canonicalPath(targetPath)
	if err != nil {
		return fmt.Errorf("workflow: resolve target path: %w", err)
	}

	states, err := e.store.List()
	if err != nil {
		return err
	}
	active := make([]WorkflowState, 0, len(states))
	for _, state := range states {
		if isTerminalStatus(state.Status) {
			continue
		}
		active = append(active, state)
	}
	if len(active) == 0 {
		return nil
	}

	// First pass: artifact ownership.
	for _, state := range active {
		if !isWorkflowArtifactTarget(repoRoot, target, state) {
			continue
		}
		if authorizedArtifactWrite(repoRoot, target, state) {
			return nil
		}
		return fmt.Errorf("%w: %s is not authorized for workflow %s stage %s", ErrWorkflowWriteBlocked, target, state.ID, state.Stage)
	}

	// Second pass: sandbox ownership.
	for _, state := range active {
		if !isWorkflowSandboxTarget(repoRoot, target, state) {
			continue
		}
		if state.Status == StatusActive && (state.Stage == StageImplement || state.Stage == StageVerify) {
			if err := e.verifyArtifacts(state); err != nil {
				return fmt.Errorf("workflow: approved specification is no longer valid: %w", err)
			}
		}
		if matchingMergeConflictBolt(repoRoot, target, state) != nil {
			return nil
		}
		if state.Status == StatusActive && state.Stage == StageVerify && state.PendingApproval == nil {
			return fmt.Errorf("%w: verification may add new protected test files only", ErrWorkflowVerificationWriteBlocked)
		}
		if authorizedBoltWrite(repoRoot, target, state) {
			return nil
		}
		return fmt.Errorf("%w: %s is outside Bolt target boundary in workflow %s", ErrWorkflowWriteBlocked, target, state.ID)
	}

	return fmt.Errorf("%w: %s is not an active workflow artifact or approved Bolt target", ErrWorkflowWriteBlocked, target)
}

// AuthorizeWriteFromCWD requires the hook's current working directory to belong
// to the same workflow sandbox as the approved target. It prevents a worker in
// one worktree from writing into another active Bolt's otherwise valid target.
func (e *Engine) AuthorizeWriteFromCWD(targetPath, cwd string) error {
	if e == nil || e.store == nil || strings.TrimSpace(cwd) == "" {
		return fmt.Errorf("%w: hook working directory is required", ErrInvalidRequest)
	}
	if err := e.AuthorizeWrite(targetPath); err != nil {
		return err
	}
	repoRoot, err := canonicalPath(filepath.Dir(filepath.Dir(e.store.root)))
	if err != nil {
		return fmt.Errorf("workflow: resolve repository root: %w", err)
	}
	if !filepath.IsAbs(targetPath) {
		targetPath = filepath.Join(repoRoot, targetPath)
	}
	if !filepath.IsAbs(cwd) {
		cwd = filepath.Join(repoRoot, cwd)
	}
	target, err := canonicalPath(targetPath)
	if err != nil {
		return fmt.Errorf("workflow: resolve target path: %w", err)
	}
	workingDir, err := canonicalPath(cwd)
	if err != nil {
		return fmt.Errorf("workflow: resolve hook working directory: %w", err)
	}
	states, err := e.store.List()
	if err != nil {
		return err
	}
	active := false
	for _, state := range states {
		if isTerminalStatus(state.Status) {
			continue
		}
		active = true
		if authorizedArtifactWrite(repoRoot, target, state) && pathWithinOrEqual(workingDir, repoRoot) {
			return nil
		}
		bolt := matchingAuthorizedBolt(repoRoot, target, state)
		if bolt == nil {
			continue
		}
		sandbox, err := canonicalPath(filepath.Join(repoRoot, filepath.FromSlash(bolt.SandboxPath)))
		if err == nil && pathWithinOrEqual(workingDir, sandbox) {
			return nil
		}
	}
	if !active {
		return nil
	}
	return fmt.Errorf("%w: hook working directory %s does not own target %s", ErrWorkflowWriteBlocked, workingDir, target)
}

// AuthorizeWriteForBolt enforces explicit (workflow_id, bolt_id, cwd, target)
// write isolation for parallel wave workers.
func (e *Engine) AuthorizeWriteForBolt(workflowID, boltID, targetPath, cwd string) error {
	if e == nil || e.store == nil || strings.TrimSpace(workflowID) == "" || strings.TrimSpace(boltID) == "" || strings.TrimSpace(targetPath) == "" || strings.TrimSpace(cwd) == "" {
		return fmt.Errorf("%w: workflow_id, bolt_id, target path, and cwd are required", ErrInvalidRequest)
	}
	state, err := e.store.Load(workflowID)
	if err != nil {
		return err
	}
	if state.Status != StatusActive || state.PendingApproval != nil || state.Stage != StageImplement {
		return fmt.Errorf("%w: workflow %s is not in active implementation", ErrWorkflowWriteBlocked, workflowID)
	}
	if err := e.verifyArtifacts(state); err != nil {
		return fmt.Errorf("workflow: approved specification is no longer valid: %w", err)
	}
	repoRoot, err := canonicalPath(filepath.Dir(filepath.Dir(e.store.root)))
	if err != nil {
		return fmt.Errorf("workflow: resolve repository root: %w", err)
	}
	if !filepath.IsAbs(targetPath) {
		targetPath = filepath.Join(repoRoot, targetPath)
	}
	if !filepath.IsAbs(cwd) {
		cwd = filepath.Join(repoRoot, cwd)
	}
	target, err := canonicalPath(targetPath)
	if err != nil {
		return fmt.Errorf("workflow: resolve target path: %w", err)
	}
	workingDir, err := canonicalPath(cwd)
	if err != nil {
		return fmt.Errorf("workflow: resolve hook working directory: %w", err)
	}
	for _, idx := range activeWaveBoltIndices(state) {
		bolt := state.Bolts[idx]
		if bolt.ID != strings.TrimSpace(boltID) {
			continue
		}
		if worker, ok := workerRecordFor(state, bolt.ID); ok && worker.Status == WorkerReported && validSHA256(bolt.ImplementationFingerprint) {
			return fmt.Errorf("%w: Bolt %s has already reported in the active wave", ErrWorkflowWriteBlocked, bolt.ID)
		}
		if !authorizedBoltWriteAtIndex(repoRoot, target, state, idx) {
			return fmt.Errorf("%w: %s is outside Bolt %s target boundary", ErrWorkflowWriteBlocked, target, bolt.ID)
		}
		sandbox, err := canonicalPath(filepath.Join(repoRoot, filepath.FromSlash(bolt.SandboxPath)))
		if err != nil || !pathWithinOrEqual(workingDir, sandbox) {
			return fmt.Errorf("%w: cwd %s does not match Bolt %s sandbox", ErrWorkflowWriteBlocked, workingDir, bolt.ID)
		}
		return nil
	}
	return fmt.Errorf("%w: Bolt %s is not active in workflow %s", ErrWorkflowWriteBlocked, boltID, workflowID)
}

// verifySandboxAvailable prevents active Bolts from sharing a worktree. A
// separate agent context is not an isolation boundary when both workers can
// write through the same checkout.
func (e *Engine) verifySandboxAvailable(workflowID, boltID, sandboxPath string) error {
	repoRoot, err := canonicalPath(filepath.Dir(filepath.Dir(e.store.root)))
	if err != nil {
		return fmt.Errorf("workflow: resolve repository root: %w", err)
	}
	candidate, err := canonicalPath(filepath.Join(repoRoot, filepath.FromSlash(cleanRelativePath(sandboxPath))))
	if err != nil {
		return fmt.Errorf("workflow: resolve sandbox path: %w", err)
	}
	states, err := e.store.List()
	if err != nil {
		return err
	}
	for _, state := range states {
		if isTerminalStatus(state.Status) {
			continue
		}
		for _, bolt := range state.Bolts {
			if bolt.SandboxPath == "" || (state.ID == workflowID && bolt.ID == boltID) {
				continue
			}
			assigned, err := canonicalPath(filepath.Join(repoRoot, filepath.FromSlash(cleanRelativePath(bolt.SandboxPath))))
			if err != nil {
				continue
			}
			if assigned == candidate {
				return fmt.Errorf("%w: sandbox %q is already assigned to Bolt %q in workflow %q", ErrInvalidTransition, sandboxPath, bolt.ID, state.ID)
			}
		}
	}
	return nil
}

// IsTerminal reports whether a workflow has finished and cannot be resumed.
func (status WorkflowStatus) IsTerminal() bool {
	return status == StatusComplete || status == StatusRejected || status == StatusCanceled
}

func isTerminalStatus(status WorkflowStatus) bool {
	return status.IsTerminal()
}

func isWorkflowArtifactTarget(repoRoot, target string, state WorkflowState) bool {
	base := filepath.Join(repoRoot, filepath.FromSlash(workflowDirectory), state.ID, "artifacts")
	resolvedBase, err := canonicalPath(base)
	if err != nil || resolvedBase != base {
		return false
	}
	return insideDirectory(target, resolvedBase)
}

func isWorkflowSandboxTarget(repoRoot, target string, state WorkflowState) bool {
	for _, bolt := range state.Bolts {
		if strings.TrimSpace(bolt.SandboxPath) == "" {
			continue
		}
		sandbox, err := canonicalPath(filepath.Join(repoRoot, filepath.FromSlash(bolt.SandboxPath)))
		if err != nil {
			continue
		}
		if insideDirectory(target, sandbox) {
			return true
		}
	}
	return false
}

func authorizedArtifactWrite(repoRoot, target string, state WorkflowState) bool {
	if state.Status != StatusActive || state.PendingApproval != nil {
		return false
	}
	switch state.Stage {
	case StageInitialize, StageIdeate, StageSpecify, StageOperationSummary:
	default:
		return false
	}
	base := filepath.Join(repoRoot, filepath.FromSlash(workflowDirectory), state.ID, "artifacts")
	base, err := canonicalPath(base)
	if err != nil || base != filepath.Join(repoRoot, filepath.FromSlash(workflowDirectory), state.ID, "artifacts") {
		return false // Workflow artifact roots must not redirect through a symlink.
	}
	return insideDirectory(target, base)
}

func authorizedBoltWrite(repoRoot, target string, state WorkflowState) bool {
	return matchingAuthorizedBolt(repoRoot, target, state) != nil
}

func matchingAuthorizedBolt(repoRoot, target string, state WorkflowState) *Bolt {
	if state.Status != StatusActive || state.PendingApproval != nil {
		return nil
	}
	if !hasApprovedPlan(state) {
		return nil
	}
	if bolt := matchingMergeConflictBolt(repoRoot, target, state); bolt != nil {
		return bolt
	}
	if state.Stage != StageImplement && state.Stage != StageVerify {
		return nil
	}
	if state.Stage == StageImplement {
		activeSandboxes := ActiveConstructionBoltSandboxes(state)
		for _, idx := range activeWaveBoltIndices(state) {
			bolt := state.Bolts[idx]
			if !activeSandboxes[cleanRelativePath(bolt.SandboxPath)] {
				continue
			}
			if worker, ok := workerRecordFor(state, bolt.ID); ok && worker.Status == WorkerReported && validSHA256(bolt.ImplementationFingerprint) {
				continue
			}
			if authorizedBoltWriteAtIndex(repoRoot, target, state, idx) {
				b := state.Bolts[idx]
				return &b
			}
		}
		return nil
	}
	if !validSandbox(state) || state.BoltIndex < 0 || state.BoltIndex >= len(state.Bolts) {
		return nil
	}
	if authorizedBoltWriteAtIndex(repoRoot, target, state, state.BoltIndex) {
		b := state.Bolts[state.BoltIndex]
		return &b
	}
	return nil
}

func matchingMergeConflictBolt(repoRoot, target string, state WorkflowState) *Bolt {
	if state.Status != StatusActive || state.PendingApproval != nil || !hasApprovedPlan(state) {
		return nil
	}
	if state.Phase != PhaseConstruction && state.Stage != StageOperationSummary {
		return nil
	}
	for idx := range state.Bolts {
		if authorizedMergeConflictWriteAtIndex(repoRoot, target, state, idx) {
			b := state.Bolts[idx]
			return &b
		}
	}
	return nil
}

func authorizedMergeConflictWriteAtIndex(repoRoot, target string, state WorkflowState, idx int) bool {
	if idx < 0 || idx >= len(state.Bolts) {
		return false
	}
	bolt := state.Bolts[idx]
	if strings.TrimSpace(bolt.SandboxPath) == "" || strings.TrimSpace(bolt.BaseCommit) == "" {
		return false
	}
	sandbox, err := canonicalPath(filepath.Join(repoRoot, filepath.FromSlash(bolt.SandboxPath)))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(sandbox, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	rel = normalizePolicyPath(rel)
	if isReservedTargetPath(rel) {
		return false
	}
	conflicts, active := activeMergeConflictFiles(sandbox)
	if !active || len(conflicts) == 0 {
		return false
	}
	for _, conflictFile := range conflicts {
		if rel == conflictFile {
			candidate := filepath.Join(sandbox, filepath.FromSlash(rel))
			if info, statErr := os.Lstat(candidate); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
				return false
			}
			canonicalCandidate, canonErr := canonicalPath(candidate)
			return canonErr == nil && canonicalCandidate == target && insideDirectory(canonicalCandidate, sandbox)
		}
	}
	return false
}

func activeMergeConflictFiles(sandboxDir string) ([]string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := runGit(ctx, sandboxDir, "rev-parse", "--verify", "-q", "MERGE_HEAD"); err != nil {
		return nil, false
	}
	out, err := runGit(ctx, sandboxDir, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil, true
	}
	lines := strings.Split(out, "\n")
	files := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		cleaned := cleanRelativePath(trimmed)
		if !safeRelativePath(trimmed) || cleaned == "" || cleaned == "." || isReservedTargetPath(cleaned) {
			continue
		}
		files = append(files, cleaned)
	}
	return files, true
}

func authorizedBoltWriteAtIndex(repoRoot, target string, state WorkflowState, idx int) bool {
	if idx < 0 || idx >= len(state.Bolts) {
		return false
	}
	bolt := state.Bolts[idx]
	if strings.TrimSpace(bolt.SandboxPath) == "" || strings.TrimSpace(bolt.BaseCommit) == "" {
		return false
	}
	sandbox := filepath.Join(repoRoot, filepath.FromSlash(bolt.SandboxPath))
	sandbox, err := canonicalPath(sandbox)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(sandbox, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	rel = normalizePolicyPath(rel)
	if isReservedTargetPath(rel) {
		return false
	}
	for _, allowed := range bolt.TargetFiles {
		normAllowed, normErr := normalizeTargetPath(allowed)
		if normErr != nil {
			normAllowed = normalizePolicyPath(allowed)
		}
		isExplicitDir := strings.HasSuffix(normAllowed, "/")
		dirPrefix := strings.TrimSuffix(normAllowed, "/")
		if !isExplicitDir && rel == dirPrefix {
			return true
		}
		if isAllowedDirectoryTarget(sandbox, normAllowed, dirPrefix, rel) {
			return true
		}
	}
	if state.Status == StatusActive && state.PendingApproval == nil && (state.Phase == PhaseConstruction || state.Stage == StageOperationSummary) {
		return authorizedMergeConflictWriteAtIndex(repoRoot, target, state, idx)
	}
	return false
}

func isAllowedDirectoryTarget(sandbox, rawAllowed, normalized, rel string) bool {
	if normalized == "" || normalized == "." || !strings.HasPrefix(rel, normalized+"/") {
		return false
	}
	allowedPath := filepath.Join(sandbox, filepath.FromSlash(normalized))
	info, err := os.Lstat(allowedPath)
	if err == nil {
		return info.Mode()&os.ModeSymlink == 0 && info.IsDir()
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false
	}
	portableRaw := strings.ReplaceAll(strings.TrimSpace(rawAllowed), `\`, "/")
	if !strings.HasSuffix(portableRaw, "/") && filepath.Ext(filepath.Base(normalized)) != "" {
		return false
	}
	canonicalAllowed, err := canonicalPath(allowedPath)
	return err == nil && canonicalAllowed == allowedPath && pathWithinOrEqual(canonicalAllowed, sandbox)
}

func insideDirectory(target, directory string) bool {
	rel, err := filepath.Rel(directory, target)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func pathWithinOrEqual(target, directory string) bool {
	rel, err := filepath.Rel(directory, target)
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}

func canonicalPath(raw string) (string, error) {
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

func normalizePolicyPath(raw string) string {
	return filepath.ToSlash(filepath.Clean(strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")))
}
