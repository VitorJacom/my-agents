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
		if hasCurrentApproval(state, GateInception) {
			return true
		}
		for i := range state.Bolts {
			s := state
			s.BoltIndex = i
			if hasCurrentApproval(s, GateBoltPlan) {
				return true
			}
		}
		return false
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

// HasApprovedPlan reports whether the workflow has an approved execution plan
// in construction or operation. It returns false in initialization, ideation,
// and inception (including after revising back to specify).
func (s WorkflowState) HasApprovedPlan() bool {
	if s.Phase == PhaseInitialization || s.Phase == PhaseIdeation || s.Phase == PhaseInception {
		return false
	}
	if hasApprovedPlan(s) {
		return true
	}
	if s.Phase == PhaseConstruction || s.Phase == PhaseOperation {
		for _, decision := range s.Decisions {
			if decision.Kind == DecisionApprove && (decision.Gate == GateInception || decision.Gate == GateBoltPlan) {
				return true
			}
		}
	}
	return false
}

func validateTwoDecisions(state WorkflowState) error {
	if (state.Scope != ScopeQuick && state.Scope != ScopeFeature) || state.RunIdeation {
		return fmt.Errorf("%w: two decisions require quick or feature scope without ideation", ErrCorruptState)
	}
	if state.Scope == ScopeQuick && len(state.Bolts) > 1 {
		return fmt.Errorf("%w: two decisions quick scope allows at most one Bolt", ErrCorruptState)
	}
	if state.Phase == PhaseConstruction || state.Phase == PhaseOperation {
		if len(state.Bolts) < 1 || validateRequiredArtifacts(state.Artifacts) != nil {
			return fmt.Errorf("%w: incomplete two-decisions plan", ErrCorruptState)
		}
		if state.Stage != StageApproveBolt && !hasApprovedPlan(state) {
			return fmt.Errorf("%w: missing two-decisions plan approval", ErrCorruptState)
		}
	}
	if pending := state.PendingApproval; pending != nil {
		if pending.Stage != state.Stage ||
			(pending.Gate != GateInception || state.Stage != StageSpecify || len(state.Bolts) < 1) &&
				(pending.Gate != GateBoltPlan || state.Stage != StageApproveBolt) &&
				(pending.Gate != GateOperation || state.Stage != StageOperationSummary) {
			return fmt.Errorf("%w: unexpected two-decisions approval", ErrCorruptState)
		}
	}
	if state.Status == StatusComplete && !hasCurrentApproval(state, GateOperation) {
		return fmt.Errorf("%w: missing two-decisions result approval", ErrCorruptState)
	}
	return nil
}

func quickResultFingerprint(state WorkflowState) (string, error) {
	results := make([]string, 0, len(state.Bolts))
	for i := range state.Bolts {
		s := state
		s.BoltIndex = i
		result, err := gateFingerprint(s, GateBoltResult)
		if err != nil {
			return "", err
		}
		results = append(results, result)
	}
	for _, artifact := range state.Artifacts {
		if artifact.Key == "operation_summary" {
			return fingerprint(struct {
				Results []string `json:"results"`
				Summary Artifact `json:"summary"`
			}{results, artifact})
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
func (e *Engine) verifyTwoDecisionsBoltResult(state WorkflowState, boltIndex int) error {
	if boltIndex < 0 || boltIndex >= len(state.Bolts) || !hasApprovedPlan(state) {
		return ErrApprovalMismatch
	}
	bolt := &state.Bolts[boltIndex]
	actual, err := e.implementationFingerprintForBolt(state, boltIndex)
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

func (e *Engine) verifyQuickResult(state WorkflowState) error {
	if len(state.Bolts) < 1 || !state.HasApprovedPlan() || !hasApprovedPlan(state) {
		return ErrApprovalMismatch
	}
	for i := range state.Bolts {
		if err := e.verifyTwoDecisionsBoltResult(state, i); err != nil {
			return err
		}
	}
	return nil
}
