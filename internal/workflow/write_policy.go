package workflow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	active := false
	for _, state := range states {
		if state.Status == StatusComplete || state.Status == StatusRejected {
			continue
		}
		active = true
		if state.Status == StatusActive && (state.Stage == StageImplement || state.Stage == StageVerify) {
			if err := e.verifyArtifacts(state); err != nil {
				return fmt.Errorf("workflow: approved specification is no longer valid: %w", err)
			}
		}
		if state.Status == StatusActive && state.Stage == StageVerify && state.PendingApproval == nil {
			return fmt.Errorf("%w: verification may add new protected test files only", ErrWorkflowVerificationWriteBlocked)
		}
		if authorizedArtifactWrite(repoRoot, target, state) || authorizedBoltWrite(repoRoot, target, state) {
			return nil
		}
	}
	if !active {
		return nil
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
		if state.Status == StatusComplete || state.Status == StatusRejected {
			continue
		}
		active = true
		if authorizedArtifactWrite(repoRoot, target, state) && pathWithinOrEqual(workingDir, repoRoot) {
			return nil
		}
		if !authorizedBoltWrite(repoRoot, target, state) {
			continue
		}
		bolt := currentBolt(state)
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
		if state.Status == StatusComplete || state.Status == StatusRejected {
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
	if state.Status != StatusActive || state.PendingApproval != nil || (state.Stage != StageImplement && state.Stage != StageVerify) {
		return false
	}
	if !hasCurrentApproval(state, GateInception) || !hasCurrentApproval(state, GateBoltPlan) || !validSandbox(state) {
		return false
	}
	bolt := currentBolt(state)
	if bolt == nil {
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
	for _, allowed := range bolt.TargetFiles {
		if rel == normalizePolicyPath(allowed) {
			return true
		}
	}
	return false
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
