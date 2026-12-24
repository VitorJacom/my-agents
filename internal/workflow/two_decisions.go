package workflow

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// An ordinary Bolt plan authorizes the whole dispatch wave. A retry of a
// later Bolt in that wave still needs the original, current specification.
func hasApprovedPlan(state WorkflowState) bool {
	if state.TwoDecisions {
		return hasCurrentApproval(state, GateInception) || hasCurrentApproval(state, GateBoltPlan)
	}
	if !hasCurrentApproval(state, GateInception) {
		return false
	}
	for _, index := range activeWaveBoltIndices(state) {
		state.BoltIndex = index
		if hasCurrentApproval(state, GateBoltPlan) {
			return true
		}
	}
	return false
}

func validateTwoDecisions(state WorkflowState) error {
	if state.Scope != ScopeQuick || state.RunIdeation || state.BoltIndex != 0 || len(state.Bolts) > 1 {
		return fmt.Errorf("%w: two decisions require quick scope without ideation and a single Bolt", ErrCorruptState)
	}
	if state.Phase == PhaseConstruction || state.Phase == PhaseOperation {
		if len(state.Bolts) != 1 || validateRequiredArtifacts(state.Artifacts) != nil {
			return fmt.Errorf("%w: incomplete quick plan", ErrCorruptState)
		}
		if state.Stage != StageApproveBolt && !hasApprovedPlan(state) {
			return fmt.Errorf("%w: missing quick plan approval", ErrCorruptState)
		}
	}
	if pending := state.PendingApproval; pending != nil {
		if pending.Stage != state.Stage ||
			(pending.Gate != GateInception || state.Stage != StageSpecify || len(state.Bolts) != 1) &&
				(pending.Gate != GateBoltPlan || state.Stage != StageApproveBolt) &&
				(pending.Gate != GateOperation || state.Stage != StageOperationSummary) {
			return fmt.Errorf("%w: unexpected quick approval", ErrCorruptState)
		}
	}
	if state.Status == StatusComplete && !hasCurrentApproval(state, GateOperation) {
		return fmt.Errorf("%w: missing quick result approval", ErrCorruptState)
	}
	return nil
}

func quickResultFingerprint(state WorkflowState) (string, error) {
	result, err := gateFingerprint(state, GateBoltResult)
	if err != nil {
		return "", err
	}
	for _, artifact := range state.Artifacts {
		if artifact.Key == "operation_summary" {
			return fingerprint(struct {
				Result  string   `json:"result"`
				Summary Artifact `json:"summary"`
			}{result, artifact})
		}
	}
	return "", ErrMissingArtifacts
}

func (e *Engine) verifyQuickCleanSandbox(bolt *Bolt) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sandbox := filepath.Join(filepath.Dir(filepath.Dir(e.store.root)), filepath.FromSlash(bolt.SandboxPath))
	status, err := runGit(ctx, sandbox, "status", "--porcelain=v1", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return fmt.Errorf("workflow: verify sandbox status: %w", err)
	}
	if status != "" {
		return fmt.Errorf("%w: quick result requires a clean, committed sandbox", ErrStaleEvidence)
	}
	return nil
}

// Only the deterministic gate can establish a passing result for this
// snapshot. Recompute the diff and HEAD before accepting the final decision.
func (e *Engine) verifyQuickResult(state WorkflowState) error {
	bolt := currentBolt(state)
	if bolt == nil || !hasApprovedPlan(state) {
		return ErrApprovalMismatch
	}
	actual, err := e.implementationFingerprint(state)
	if err != nil {
		return err
	}
	if actual != bolt.ImplementationFingerprint {
		return ErrStaleEvidence
	}
	for _, item := range state.Evidence {
		if item.BoltID != bolt.ID || item.Fingerprint != actual || item.Gate != "contract-integration" || item.VerificationStatus != "verified" {
			continue
		}
		if item.Verdict != "PASS" || len(item.Checks) == 0 {
			return ErrMissingEvidence
		}
		for _, check := range item.Checks {
			if check.ExitCode != 0 {
				return ErrMissingEvidence
			}
		}
		if item.MinimumCoverage != nil && (item.Coverage == nil || *item.Coverage < *item.MinimumCoverage) {
			return ErrMissingEvidence
		}
		if err := e.verifyQuickCleanSandbox(bolt); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sandbox := filepath.Join(filepath.Dir(filepath.Dir(e.store.root)), filepath.FromSlash(bolt.SandboxPath))
		head, err := runGit(ctx, sandbox, "rev-parse", "HEAD")
		if err != nil {
			return fmt.Errorf("workflow: verify gate commit: %w", err)
		}
		if strings.TrimSpace(head) != item.Commit {
			return ErrStaleEvidence
		}
		return nil
	}
	return fmt.Errorf("%w: quick result requires a verified passing contract-integration gate", ErrMissingEvidence)
}
