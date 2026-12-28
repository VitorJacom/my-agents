package workflow

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type implementationEntry struct {
	Path       string `json:"path"`
	Mode       string `json:"mode"`
	Content    []byte `json:"content,omitempty"`
	LinkTarget string `json:"link_target,omitempty"`
	Missing    bool   `json:"missing,omitempty"`
}

type implementationSnapshot struct {
	Version int                   `json:"version"`
	GitDiff []byte                `json:"git_diff"`
	Files   []implementationEntry `json:"files"`
}

type Engine struct {
	store *Store
	mu    sync.Mutex
}

func Open(repoDir string) (*Engine, error) {
	store, err := NewStore(repoDir)
	if err != nil {
		return nil, err
	}
	return &Engine{store: store}, nil
}

func (e *Engine) Start(req StartRequest, now time.Time) (WorkflowState, Directive, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	req.Intent = strings.TrimSpace(req.Intent)
	req.OwnerSession = strings.TrimSpace(req.OwnerSession)
	req.Runtime = strings.ToLower(strings.TrimSpace(req.Runtime))
	req.DelegationProfile = DelegationProfile(strings.ToLower(strings.TrimSpace(string(req.DelegationProfile))))
	if req.DelegationProfile == "" {
		req.DelegationProfile = DelegationStandard
	}
	if !validDelegationProfile(req.DelegationProfile) {
		return WorkflowState{}, Directive{}, fmt.Errorf("%w: delegation_profile must be standard or lean", ErrInvalidRequest)
	}
	if req.Intent == "" || !validScope(req.Scope) {
		return WorkflowState{}, Directive{}, fmt.Errorf("%w: intent and scope (quick|feature|deep) are required", ErrInvalidRequest)
	}
	if req.TwoDecisions && ((req.Scope != ScopeQuick && req.Scope != ScopeFeature) || req.RunIdeation) {
		return WorkflowState{}, Directive{}, fmt.Errorf("%w: two decisions require quick or feature scope without ideation", ErrInvalidRequest)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	id, err := randomID("wf")
	if err != nil {
		return WorkflowState{}, Directive{}, err
	}
	state := WorkflowState{
		SchemaVersion:     CurrentSchemaVersion,
		ID:                id,
		OwnerSession:      req.OwnerSession,
		Intent:            req.Intent,
		Scope:             req.Scope,
		RunIdeation:       req.RunIdeation || req.Scope == ScopeDeep,
		TwoDecisions:      req.TwoDecisions,
		Runtime:           req.Runtime,
		DelegationProfile: req.DelegationProfile,
		Phase:             PhaseInitialization,
		Stage:             StageInitialize,
		Status:            StatusActive,
		CreatedAt:         now.UTC(),
		UpdatedAt:         now.UTC(),
	}
	if err := e.store.Commit(state, "workflow_started", now.UTC()); err != nil {
		return WorkflowState{}, Directive{}, err
	}
	state, err = e.store.Load(id)
	if err != nil {
		return WorkflowState{}, Directive{}, err
	}
	directive, err := e.directiveFor(state)
	return state, directive, err
}

// Next returns the current action without changing state, so callers can safely
// ask again after a runtime restart.
func (e *Engine) Next(id string) (Directive, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	state, err := e.store.Load(id)
	if err != nil {
		return Directive{}, err
	}
	directive, err := e.directiveFor(state)
	if err != nil {
		return Directive{}, err
	}
	if directive.Kind == DirectiveDispatch && (directive.Role == "implementer" || directive.Role == "quality-engineer" || directive.Role == "reviewer") {
		bolt := currentBolt(state)
		if bolt == nil {
			return Directive{}, fmt.Errorf("%w: implementation directive has no active Bolt", ErrCorruptState)
		}
		if err := e.store.VerifySandboxPath(bolt.SandboxPath); err != nil {
			return Directive{}, err
		}
	}
	return directive, nil
}

const (
	maxReportRetries  = 5
	reportJSONExample = `{"stage":"implement","outcome":"complete","bolt_id":"B1","context_id":"..."}`
)

// CheckOwner verifies that callerSession is allowed to mutate workflow id.
// An empty owner on the workflow (legacy) or an empty callerSession (human terminal)
// is permitted; a non-empty mismatch returns ErrOwnerMismatch.
func (e *Engine) CheckOwner(id, callerSession string) error {
	state, err := e.store.Load(id)
	if err != nil {
		return err
	}
	return checkStateOwner(state, callerSession)
}

func checkStateOwner(state WorkflowState, callerSession string) error {
	caller := strings.TrimSpace(callerSession)
	if state.OwnerSession != "" && caller != "" && state.OwnerSession != caller {
		return fmt.Errorf("%w: workflow %s is owned by session %s", ErrOwnerMismatch, state.ID, state.OwnerSession)
	}
	return nil
}

func (e *Engine) Report(id string, result StageResult, now time.Time) (Directive, error) {
	return e.ReportAs(id, result, "", now)
}

func (e *Engine) ReportAs(id string, result StageResult, callerSession string, now time.Time) (Directive, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var lastErr error
	for attempt := 0; attempt < maxReportRetries; attempt++ {
		directive, err := e.reportOnce(id, result, callerSession, now)
		if err == nil || !errors.Is(err, ErrConcurrentUpdate) {
			return directive, err
		}
		lastErr = err
		time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
	}
	return Directive{}, lastErr
}

func (e *Engine) reportOnce(id string, result StageResult, callerSession string, now time.Time) (Directive, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	state, err := e.store.Load(id)
	if err != nil {
		return Directive{}, err
	}
	if err := checkStateOwner(state, callerSession); err != nil {
		return Directive{}, err
	}
	if state.Status != StatusActive || state.PendingApproval != nil || result.Stage != state.Stage {
		return Directive{}, fmt.Errorf("%w: report stage %q is not the active stage %q", ErrInvalidTransition, result.Stage, state.Stage)
	}
	targetBoltIdx := state.BoltIndex
	if state.Stage == StageImplement || (state.Stage == StageVerify && strings.TrimSpace(result.BoltID) != "") {
		var resolveErr error
		targetBoltIdx, resolveErr = resolveWaveTargetBoltIndex(state, result.BoltID)
		if resolveErr != nil {
			return Directive{}, resolveErr
		}
	} else if state.Stage == StagePrepareSandbox && len(result.SandboxPaths) == 0 && strings.TrimSpace(result.BoltID) != "" {
		var resolveErr error
		targetBoltIdx, resolveErr = resolveWaveTargetBoltIndex(state, result.BoltID)
		if resolveErr != nil {
			return Directive{}, resolveErr
		}
	} else if err := validateReportBoltID(state, result); err != nil {
		return Directive{}, err
	}
	if result.Outcome == ResultFailed {
		state, err = cloneState(state)
		if err != nil {
			return Directive{}, err
		}
		if isWorkerStage(state.Stage) {
			if err := recordContextForBolt(&state, state.Bolts[targetBoltIdx].ID, result.Stage, result.ContextID); err != nil {
				return Directive{}, err
			}
		}
		findings := cleanStrings(result.Findings)
		if len(findings) == 0 {
			findings = []string{"stage reported failure without diagnostic details"}
		}
		state.Failures = append(state.Failures, StageFailure{Stage: state.Stage, ContextID: strings.TrimSpace(result.ContextID), Findings: findings, At: now.UTC()})
		state.Findings = append([]string(nil), findings...)
		state.Status = StatusActive
		if targetBoltIdx >= 0 && targetBoltIdx < len(state.Bolts) && isConstructionStage(state.Stage) {
			bolt := state.Bolts[targetBoltIdx]
			setWorkerState(&state, bolt.ID, roleForStage(state.Stage), result.ContextID, bolt.SandboxPath, WorkerFailed, state.Stage == StageImplement, now.UTC())
		}
		if state.Stage == StageVerify || state.Stage == StageReview {
			state.Stage = StageImplement
		}
		state.UpdatedAt = now.UTC()
		if err := e.store.Commit(state, "stage_failed", now.UTC()); err != nil {
			return Directive{}, err
		}
		return e.directiveFor(state)
	}
	if result.Outcome != ResultComplete && result.Outcome != ResultNeedsRevision {
		return Directive{}, fmt.Errorf("%w: unsupported result outcome %q (valid outcomes: complete, needs-revision, failed; example: %s)", ErrInvalidRequest, result.Outcome, reportJSONExample)
	}

	state, err = cloneState(state)
	if err != nil {
		return Directive{}, err
	}
	if result.Outcome == ResultNeedsRevision {
		state.Findings = cleanStrings(result.Findings)
		if len(state.Findings) == 0 {
			state.Findings = []string{"stage requested revision without diagnostic details"}
		}
		if isWorkerStage(state.Stage) {
			if err := recordContextForBolt(&state, state.Bolts[targetBoltIdx].ID, result.Stage, result.ContextID); err != nil {
				return Directive{}, err
			}
		}
		if targetBoltIdx >= 0 && targetBoltIdx < len(state.Bolts) && isConstructionStage(state.Stage) {
			bolt := state.Bolts[targetBoltIdx]
			setWorkerState(&state, bolt.ID, roleForStage(state.Stage), result.ContextID, bolt.SandboxPath, WorkerFailed, state.Stage == StageImplement, now.UTC())
		}
		if state.Stage == StageVerify || state.Stage == StageReview {
			state.Stage = StageImplement
		}
		state.UpdatedAt = now.UTC()
		if err := e.store.Commit(state, "stage_needs_revision", now.UTC()); err != nil {
			return Directive{}, err
		}
		return e.directiveFor(state)
	}

	switch state.Stage {
	case StageInitialize:
		if err := requireNoWorkerPayload(result); err != nil {
			return Directive{}, err
		}
		if state.RunIdeation {
			state.Phase, state.Stage = PhaseIdeation, StageIdeate
		} else {
			state.Phase, state.Stage = PhaseInception, StageSpecify
		}
	case StageIdeate:
		if err := e.mergeArtifacts(&state, result.Artifacts); err != nil {
			return Directive{}, err
		}
		if err := e.requestApproval(&state, GateIdeationDirection, StageIdeate, "Approve the selected direction", now.UTC()); err != nil {
			return Directive{}, err
		}
	case StageSpecify:
		if err := e.mergeArtifacts(&state, result.Artifacts); err != nil {
			return Directive{}, err
		}
		if err := validateRequiredArtifacts(state.Artifacts); err != nil {
			return Directive{}, err
		}
		if state.Scope == ScopeQuick && len(result.Bolts) != 1 {
			return Directive{}, fmt.Errorf("%w: quick scope requires exactly one Bolt", ErrInvalidRequest)
		}
		if err := validateBolts(result.Bolts); err != nil {
			return Directive{}, err
		}
		state.Bolts = normalizeBolts(result.Bolts)
		state.ExecutionWaves, err = BuildExecutionWaves(state.Bolts, 0)
		if err != nil {
			return Directive{}, err
		}
		state.Workers = initWorkers(state.Bolts, now.UTC())
		state.Phase = PhaseInception
		if err := e.requestApproval(&state, GateInception, StageSpecify, "Approve requirements, edge cases, architecture, tests, and Bolt plan", now.UTC()); err != nil {
			return Directive{}, err
		}
	case StagePrepareSandbox:
		if err := os.MkdirAll(e.store.root, 0o700); err != nil {
			return Directive{}, fmt.Errorf("workflow: create sandbox reservation directory: %w", err)
		}
		reservationLock, err := acquireWorkflowLock(e.store.root)
		if err != nil {
			return Directive{}, err
		}
		defer reservationLock.Release()

		assignments := make(map[int]string)
		if len(result.SandboxPaths) > 0 {
			for boltID, rawPath := range result.SandboxPaths {
				idx, err := resolveWaveTargetBoltIndex(state, boltID)
				if err != nil {
					return Directive{}, err
				}
				assignments[idx] = rawPath
			}
		} else {
			if err := requireSandboxPath(result.SandboxPath); err != nil {
				return Directive{}, err
			}
			assignments[targetBoltIdx] = result.SandboxPath
		}

		// Reject duplicate sandbox assignments within the same request and across active workflows.
		seenSandboxes := make(map[string]string, len(assignments))
		repoRoot := filepath.Dir(filepath.Dir(e.store.root))
		for idx, rawPath := range assignments {
			if err := requireSandboxPath(rawPath); err != nil {
				return Directive{}, err
			}
			if err := e.store.VerifySandboxPath(rawPath); err != nil {
				return Directive{}, err
			}
			if err := e.verifySandboxAvailable(state.ID, state.Bolts[idx].ID, rawPath); err != nil {
				return Directive{}, err
			}
			sandboxRelative := cleanRelativePath(rawPath)
			canonical, err := canonicalPath(filepath.Join(repoRoot, filepath.FromSlash(sandboxRelative)))
			if err != nil {
				return Directive{}, fmt.Errorf("workflow: resolve sandbox path: %w", err)
			}
			if prevBolt, dup := seenSandboxes[canonical]; dup {
				return Directive{}, fmt.Errorf("%w: sandbox %q cannot be shared between Bolt %q and Bolt %q", ErrInvalidTransition, rawPath, prevBolt, state.Bolts[idx].ID)
			}
			for _, otherIdx := range activeWaveBoltIndices(state) {
				if otherIdx == idx || strings.TrimSpace(state.Bolts[otherIdx].SandboxPath) == "" {
					continue
				}
				otherCanon, err := canonicalPath(filepath.Join(repoRoot, filepath.FromSlash(cleanRelativePath(state.Bolts[otherIdx].SandboxPath))))
				if err == nil && otherCanon == canonical {
					return Directive{}, fmt.Errorf("%w: sandbox %q is already assigned to Bolt %q in this wave", ErrInvalidTransition, rawPath, state.Bolts[otherIdx].ID)
				}
			}
			seenSandboxes[canonical] = state.Bolts[idx].ID

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			baseCommit, err := runGit(ctx, canonical, "rev-parse", "HEAD")
			cancel()
			if err != nil {
				return Directive{}, fmt.Errorf("workflow: resolve Bolt base commit: %w", err)
			}
			state.Bolts[idx].SandboxPath = sandboxRelative
			state.Bolts[idx].BaseCommit = strings.TrimSpace(baseCommit)
			setWorkerState(&state, state.Bolts[idx].ID, "implementer", "", sandboxRelative, WorkerActive, true, now.UTC())
		}
		if waveAllSandboxesReady(state) {
			state.Stage = StageImplement
		}
	case StageImplement:
		if !hasApprovedPlan(state) || !waveAllSandboxesReady(state) {
			return Directive{}, fmt.Errorf("%w: implementation requires approved specification, approved Bolt, and recorded sandbox", ErrInvalidTransition)
		}
		bolt := &state.Bolts[targetBoltIdx]
		if existing, ok := workerRecordFor(state, bolt.ID); ok && existing.Status == WorkerReported && validSHA256(bolt.ImplementationFingerprint) {
			return Directive{}, fmt.Errorf("%w: Bolt %q has already been reported in the active wave", ErrInvalidTransition, bolt.ID)
		}
		if err := e.store.VerifySandboxPath(bolt.SandboxPath); err != nil {
			return Directive{}, err
		}
		if state.TwoDecisions {
			if err := e.verifyQuickCleanSandbox(bolt); err != nil {
				return Directive{}, err
			}
		}
		implementationFingerprint, err := e.implementationFingerprintForBolt(state, targetBoltIdx)
		if err != nil {
			return Directive{}, err
		}
		reportedFingerprint := strings.ToLower(strings.TrimSpace(result.ImplementationFingerprint))
		if reportedFingerprint != "" && reportedFingerprint != implementationFingerprint {
			return Directive{}, ErrStaleEvidence
		}
		if err := recordContextForBolt(&state, bolt.ID, StageImplement, result.ContextID); err != nil {
			return Directive{}, err
		}
		bolt.ImplementationFingerprint = implementationFingerprint
		if state.DelegationProfile == DelegationLean {
			// Lean mode skips StageVerify; clear prior Bolt evidence so retries require a fresh gate run.
			boltID := bolt.ID
			kept := make([]Evidence, 0, len(state.Evidence))
			for _, item := range state.Evidence {
				if item.BoltID != boltID {
					kept = append(kept, item)
				}
			}
			state.Evidence = kept
		}
		setWorkerState(&state, bolt.ID, "implementer", result.ContextID, bolt.SandboxPath, WorkerReported, false, now.UTC())
		if waveAllImplemented(state) {
			if state.DelegationProfile == DelegationLean {
				state.Stage = StageReview
			} else {
				state.Stage = StageVerify
			}
		}
	case StageVerify:
		bolt := &state.Bolts[targetBoltIdx]
		if err := recordContextForBolt(&state, bolt.ID, StageVerify, result.ContextID); err != nil {
			return Directive{}, err
		}
		if err := e.store.VerifySandboxPath(bolt.SandboxPath); err != nil {
			return Directive{}, err
		}
		verifiedSnapshot, err := e.implementationFingerprintForBolt(state, targetBoltIdx)
		if err != nil {
			return Directive{}, err
		}
		// Verification may add new protected test files. Bind its evidence to
		// the resulting sandbox snapshot, then reject any later drift at gates.
		bolt.ImplementationFingerprint = verifiedSnapshot
		if state.TwoDecisions {
			// A retry must produce fresh QA and gate evidence for this Bolt even for an identical snapshot.
			boltID := bolt.ID
			kept := make([]Evidence, 0, len(state.Evidence))
			for _, item := range state.Evidence {
				if item.BoltID != boltID {
					kept = append(kept, item)
				}
			}
			state.Evidence = kept
		}
		hasBlockingFail := false
		for _, evidence := range result.Evidence {
			if strings.ToUpper(strings.TrimSpace(evidence.Verdict)) == "FAIL" {
				hasBlockingFail = true
			}
			if err := addEvidenceForBolt(&state, targetBoltIdx, evidence, now.UTC()); err != nil {
				return Directive{}, err
			}
		}
		if len(cleanStrings(result.Findings)) > 0 {
			state.Findings = cleanStrings(result.Findings)
		}
		if hasBlockingFail {
			setWorkerState(&state, bolt.ID, "implementer", "", bolt.SandboxPath, WorkerFailed, false, now.UTC())
			state.Stage = StageImplement
			break
		}
		if !hasReportedPassingEvidenceForBolt(state, targetBoltIdx) {
			return Directive{}, ErrMissingEvidence
		}
		setWorkerState(&state, bolt.ID, "quality-engineer", result.ContextID, bolt.SandboxPath, WorkerReported, false, now.UTC())
		if strings.TrimSpace(result.BoltID) == "" || waveAllVerified(state) {
			state.Stage = StageReview
		}
	case StageReview:
		if err := recordContext(&state, StageReview, result.ContextID); err != nil {
			return Directive{}, err
		}
		if len(cleanStrings(result.Findings)) > 0 {
			state.Findings = cleanStrings(result.Findings)
			setWorkerState(&state, state.Bolts[state.BoltIndex].ID, "implementer", "", state.Bolts[state.BoltIndex].SandboxPath, WorkerFailed, false, now.UTC())
			state.Stage = StageImplement
			break
		}
		state.Findings = nil
		if state.TwoDecisions {
			if err := e.verifyTwoDecisionsBoltResult(state, state.BoltIndex); err != nil {
				return Directive{}, err
			}
			if state.BoltIndex+1 < len(state.Bolts) {
				state.BoltIndex++
				state.Phase = PhaseConstruction
				next := state.Bolts[state.BoltIndex]
				worker, ok := workerRecordFor(state, next.ID)
				if ok && worker.Role == "quality-engineer" && worker.Status == WorkerReported && validSHA256(next.ImplementationFingerprint) && strings.TrimSpace(next.SandboxPath) != "" && hasReportedPassingEvidenceForBolt(state, state.BoltIndex) {
					state.Stage = StageReview
				} else if ok && worker.Status == WorkerReported && validSHA256(next.ImplementationFingerprint) && strings.TrimSpace(next.SandboxPath) != "" {
					if state.DelegationProfile == DelegationLean {
						state.Stage = StageReview
					} else {
						state.Stage = StageVerify
					}
				} else if strings.TrimSpace(next.SandboxPath) != "" {
					state.Stage = StageImplement
				} else {
					state.Stage = StagePrepareSandbox
				}
			} else {
				state.Phase, state.Stage = PhaseOperation, StageOperationSummary
			}
			break
		}
		if state.DelegationProfile == DelegationLean {
			if err := e.verifyLeanBoltGateEvidence(state, state.BoltIndex); err != nil {
				return Directive{}, err
			}
		}
		if err := e.requestApproval(&state, GateBoltResult, StageReview, "Approve the reviewed Bolt result", now.UTC()); err != nil {
			return Directive{}, err
		}
	case StageOperationSummary:
		if state.TwoDecisions && !hasArtifact(result.Artifacts, "operation_summary") {
			return Directive{}, fmt.Errorf("%w: operation_summary artifact is required", ErrMissingArtifacts)
		}
		if err := e.mergeArtifacts(&state, result.Artifacts); err != nil {
			return Directive{}, err
		}
		if !hasArtifact(state.Artifacts, "operation_summary") {
			return Directive{}, fmt.Errorf("%w: operation_summary artifact is required", ErrMissingArtifacts)
		}
		if state.TwoDecisions {
			verified := VerifiedBoltSandboxes(state)
			for _, bolt := range state.Bolts {
				if !verified[cleanRelativePath(bolt.SandboxPath)] {
					return Directive{}, fmt.Errorf("%w: Bolt %q sandbox is not verified", ErrMissingEvidence, bolt.ID)
				}
			}
			if err := e.verifyQuickResult(state); err != nil {
				return Directive{}, err
			}
		}
		if err := e.requestApproval(&state, GateOperation, StageOperationSummary, "Approve the completed workflow result", now.UTC()); err != nil {
			return Directive{}, err
		}
	default:
		return Directive{}, fmt.Errorf("%w: stage %q cannot accept a report", ErrInvalidTransition, state.Stage)
	}

	state.UpdatedAt = now.UTC()
	eventType := "stage_reported"
	if state.PendingApproval != nil {
		eventType = "approval_requested"
	}
	if err := e.store.Commit(state, eventType, now.UTC()); err != nil {
		return Directive{}, err
	}
	return e.directiveFor(state)
}

func (e *Engine) Approve(id string, decision HumanDecision, now time.Time) (Directive, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	state, err := e.store.Load(id)
	if err != nil {
		return Directive{}, err
	}
	pending := state.PendingApproval
	if pending == nil || decision.EventID != pending.EventID || decision.Fingerprint != pending.Fingerprint {
		return Directive{}, ErrApprovalMismatch
	}
	// Revising or rejecting a quick result must remain possible after its summary
	// changes. Keep the original metadata for the pending gate fingerprint check.
	toVerify := state
	if state.TwoDecisions && pending.Gate == GateOperation && (decision.Kind == DecisionRevise || decision.Kind == DecisionReject) {
		toVerify.Artifacts = removeArtifacts(state.Artifacts, "operation_summary")
	}
	if err := e.verifyArtifacts(toVerify); err != nil {
		return Directive{}, err
	}
	currentFingerprint, fingerprintErr := gateFingerprint(state, pending.Gate)
	if fingerprintErr != nil || currentFingerprint != pending.Fingerprint {
		return Directive{}, ErrApprovalMismatch
	}
	if decision.Kind != DecisionApprove && decision.Kind != DecisionRevise && decision.Kind != DecisionReject {
		return Directive{}, fmt.Errorf("%w: decision must be approve, revise, or reject", ErrInvalidRequest)
	}
	if decision.Gate != "" && decision.Gate != pending.Gate {
		return Directive{}, ErrApprovalMismatch
	}
	if state.TwoDecisions && pending.Gate == GateOperation && decision.Kind == DecisionApprove {
		if err := e.verifyQuickResult(state); err != nil {
			return Directive{}, err
		}
	}
	state, err = cloneState(state)
	if err != nil {
		return Directive{}, err
	}
	pending = state.PendingApproval
	decision.Gate = pending.Gate
	decision.At = now.UTC()
	decision.Comment = strings.TrimSpace(decision.Comment)
	state.Decisions = append(state.Decisions, decision)
	state.PendingApproval = nil

	if decision.Kind == DecisionReject {
		state.Status = StatusRejected
		if state.TwoDecisions && pending.Gate == GateOperation {
			for _, artifact := range state.Artifacts {
				if artifact.Key == "operation_summary" && e.verifyArtifactFile(state.ID, artifact) != nil {
					state.Artifacts = toVerify.Artifacts
					break
				}
			}
		}
	} else if decision.Kind == DecisionRevise {
		state.Status = StatusActive
		switch pending.Gate {
		case GateIdeationDirection:
			state.Phase, state.Stage = PhaseIdeation, StageIdeate
		case GateInception, GateBoltPlan:
			state.Phase, state.Stage = PhaseInception, StageSpecify
			state.Bolts = nil
			state.ExecutionWaves = nil
			state.Workers = nil
			state.BoltIndex = 0
			state.Artifacts = removeArtifacts(state.Artifacts, "bolt_plan")
		case GateBoltResult:
			state.Phase, state.Stage = PhaseConstruction, StageImplement
		case GateOperation:
			state.Phase, state.Stage = PhaseOperation, StageOperationSummary
			if state.TwoDecisions {
				state.Phase, state.Stage = PhaseConstruction, StageImplement
				state.Artifacts = removeArtifacts(state.Artifacts, "operation_summary")
				bolt := currentBolt(state)
				bolt.ImplementationFingerprint = ""
				setWorkerState(&state, bolt.ID, "implementer", "", bolt.SandboxPath, WorkerFailed, false, now.UTC())
			}
		}
	} else {
		state.Status = StatusActive
		switch pending.Gate {
		case GateIdeationDirection:
			state.Phase, state.Stage = PhaseInception, StageSpecify
		case GateInception:
			if state.TwoDecisions {
				state.Phase, state.Stage = PhaseConstruction, StagePrepareSandbox
				break
			}
			state.Phase, state.Stage = PhaseConstruction, StageApproveBolt
			if err := e.requestApproval(&state, GateBoltPlan, StageApproveBolt, "Approve the current Bolt plan", now.UTC()); err != nil {
				return Directive{}, err
			}
		case GateBoltPlan:
			bolt := currentBolt(state)
			if bolt != nil && strings.TrimSpace(bolt.SandboxPath) != "" && e.store.VerifySandboxPath(bolt.SandboxPath) == nil {
				if !state.TwoDecisions && !hasCurrentApproval(state, GateInception) {
					if specFP, fpErr := specFingerprint(state); fpErr == nil {
						state.Decisions = append(state.Decisions, HumanDecision{
							Kind:        DecisionApprove,
							Gate:        GateInception,
							EventID:     decision.EventID,
							Fingerprint: specFP,
							Comment:     strings.TrimSpace("amended Bolt plan approval: " + decision.Comment),
							At:          now.UTC(),
						})
					}
				}
				state.Phase, state.Stage = PhaseConstruction, StageImplement
			} else {
				state.Phase, state.Stage = PhaseConstruction, StagePrepareSandbox
			}
		case GateBoltResult:
			state.BoltIndex++
			if state.BoltIndex < len(state.Bolts) {
				nextBolt := state.Bolts[state.BoltIndex]
				worker, ok := workerRecordFor(state, nextBolt.ID)
				if ok && worker.Status == WorkerReported && validSHA256(nextBolt.ImplementationFingerprint) && strings.TrimSpace(nextBolt.SandboxPath) != "" {
					if state.DelegationProfile == DelegationLean {
						state.Phase, state.Stage = PhaseConstruction, StageReview
					} else {
						state.Phase, state.Stage = PhaseConstruction, StageVerify
					}
				} else {
					state.Phase, state.Stage = PhaseConstruction, StageApproveBolt
					if err := e.requestApproval(&state, GateBoltPlan, StageApproveBolt, "Approve the next Bolt plan", now.UTC()); err != nil {
						return Directive{}, err
					}
				}
			} else {
				state.Phase, state.Stage = PhaseOperation, StageOperationSummary
			}
		case GateOperation:
			state.Status = StatusComplete
		}
	}

	state.UpdatedAt = now.UTC()
	if err := e.store.Commit(state, "human_decision_"+string(decision.Kind), now.UTC()); err != nil {
		return Directive{}, err
	}
	return e.directiveFor(state)
}

// Events returns the workflow history without snapshot recovery.
func (e *Engine) Events(id string) ([]Event, error) {
	return e.store.Events(id)
}

func (e *Engine) State(id string) (WorkflowState, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.store.Load(id)
}

// VerifyImplementationFingerprint recomputes the active Bolt snapshot and
// rejects reports when the sandbox changed after implementation was recorded.
func (e *Engine) VerifyImplementationFingerprint(id string) (string, WorkflowState, error) {
	state, err := e.State(id)
	if err != nil {
		return "", WorkflowState{}, err
	}
	if state.Status != StatusActive || (state.Stage != StageVerify && state.Stage != StageReview) {
		return "", WorkflowState{}, fmt.Errorf("%w: integration evidence requires an active verify or review stage", ErrInvalidTransition)
	}
	bolt := currentBolt(state)
	if bolt == nil || !validSHA256(bolt.ImplementationFingerprint) {
		return "", WorkflowState{}, fmt.Errorf("%w: active Bolt has no implementation fingerprint", ErrMissingEvidence)
	}
	actual, err := e.implementationFingerprint(state)
	if err != nil {
		return "", WorkflowState{}, err
	}
	if actual != bolt.ImplementationFingerprint {
		return "", WorkflowState{}, ErrStaleEvidence
	}
	return actual, state, nil
}

const (
	maxGateFindingsCount   = 10
	maxGateFindingChars    = 240
	defaultGateFailFinding = "contract integration gate failed; inspect the deterministic gate report"
)

func sanitizeGateFindings(findings []string) []string {
	sanitized := make([]string, 0, len(findings))
	for _, raw := range findings {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		runes := []rune(trimmed)
		if len(runes) > maxGateFindingChars {
			trimmed = strings.TrimSpace(string(runes[:maxGateFindingChars]))
			if trimmed == "" {
				continue
			}
		}
		sanitized = append(sanitized, trimmed)
		if len(sanitized) >= maxGateFindingsCount {
			break
		}
	}
	if len(sanitized) == 0 {
		return []string{defaultGateFailFinding}
	}
	return sanitized
}

// RecordGateEvidence persists a deterministic integration result only when its
// implementation fingerprint and commit still match the active Bolt sandbox.
func (e *Engine) RecordGateEvidence(id, fingerprintValue, commit, verdict string, checks []EvidenceCheck, coverage, minimumCoverage *float64, now time.Time) (WorkflowState, error) {
	return e.RecordGateEvidenceWithFindings(id, fingerprintValue, commit, verdict, checks, coverage, minimumCoverage, nil, now)
}

// RecordGateEvidenceWithFindings persists a deterministic integration result
// and, on FAIL, records sanitized diagnostic findings into WorkflowState.Findings.
func (e *Engine) RecordGateEvidenceWithFindings(id, fingerprintValue, commit, verdict string, checks []EvidenceCheck, coverage, minimumCoverage *float64, findings []string, now time.Time) (WorkflowState, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	state, err := e.store.Load(id)
	if err != nil {
		return WorkflowState{}, err
	}
	if state.Status != StatusActive || state.Stage != StageReview {
		return WorkflowState{}, fmt.Errorf("%w: integration evidence requires an active review stage", ErrInvalidTransition)
	}
	bolt := currentBolt(state)
	if bolt == nil {
		return WorkflowState{}, fmt.Errorf("%w: active Bolt is missing", ErrInvalidTransition)
	}
	actual, err := e.implementationFingerprint(state)
	if err != nil {
		return WorkflowState{}, err
	}
	if actual != bolt.ImplementationFingerprint || strings.TrimSpace(fingerprintValue) != actual {
		return WorkflowState{}, ErrStaleEvidence
	}
	commit = strings.TrimSpace(commit)
	if commit == "" {
		return WorkflowState{}, fmt.Errorf("%w: gate evidence requires a commit", ErrInvalidRequest)
	}
	repoRoot := filepath.Dir(filepath.Dir(e.store.root))
	sandbox := filepath.Join(repoRoot, filepath.FromSlash(bolt.SandboxPath))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	currentCommit, err := runGit(ctx, sandbox, "rev-parse", "HEAD")
	if err != nil {
		return WorkflowState{}, fmt.Errorf("workflow: verify gate commit: %w", err)
	}
	if strings.TrimSpace(currentCommit) != commit {
		return WorkflowState{}, ErrStaleEvidence
	}
	verdict = strings.ToUpper(strings.TrimSpace(verdict))
	if (verdict != "PASS" && verdict != "FAIL") || len(checks) == 0 {
		return WorkflowState{}, fmt.Errorf("%w: gate evidence requires PASS/FAIL and executed checks", ErrInvalidRequest)
	}
	for _, check := range checks {
		if strings.TrimSpace(check.Command) == "" || (verdict == "PASS" && check.ExitCode != 0) {
			return WorkflowState{}, fmt.Errorf("%w: passing gate evidence requires named checks with exit code zero", ErrInvalidRequest)
		}
	}
	if coverage != nil && (math.IsNaN(*coverage) || math.IsInf(*coverage, 0) || *coverage < 0 || *coverage > 100) {
		return WorkflowState{}, fmt.Errorf("%w: coverage must be between 0 and 100", ErrInvalidRequest)
	}
	if minimumCoverage != nil && (math.IsNaN(*minimumCoverage) || math.IsInf(*minimumCoverage, 0) || *minimumCoverage < 0 || *minimumCoverage > 100) {
		return WorkflowState{}, fmt.Errorf("%w: minimum coverage must be between 0 and 100", ErrInvalidRequest)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	state.Evidence = removeGateEvidence(state.Evidence, bolt.ID, actual, "contract-integration")
	state.Evidence = append(state.Evidence, Evidence{
		Fingerprint: actual, Commit: commit, BoltID: bolt.ID, Gate: "contract-integration",
		Verdict: verdict, VerificationStatus: "verified",
		Checks: append([]EvidenceCheck(nil), checks...), Coverage: cloneFloat(coverage),
		MinimumCoverage: cloneFloat(minimumCoverage), RecordedAt: now.UTC(),
	})
	if verdict == "FAIL" {
		state.Stage = StageImplement
		state.Findings = sanitizeGateFindings(findings)
		setWorkerState(&state, bolt.ID, "implementer", "", bolt.SandboxPath, WorkerFailed, false, now.UTC())
	}
	state.UpdatedAt = now.UTC()
	if err := e.store.Commit(state, "gate_evidence_recorded", now.UTC()); err != nil {
		return WorkflowState{}, err
	}
	return e.store.Load(id)
}

func (e *Engine) List() ([]WorkflowState, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.store.List()
}

// ListActive returns all non-terminal workflows using fast snapshot loading.
func (e *Engine) ListActive() ([]WorkflowState, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.store.ListActive()
}

// ActiveWaveBoltIndices returns the Bolt indices in the currently active wave.
func ActiveWaveBoltIndices(state WorkflowState) []int {
	return activeWaveBoltIndices(state)
}

// ActiveConstructionBoltSandboxes returns the set of Bolt sandbox names and
// clean relative paths for active-wave Bolts currently in Construction
// (implement, verify, or review).
func ActiveConstructionBoltSandboxes(state WorkflowState) map[string]bool {
	active := make(map[string]bool)
	if state.Status != StatusActive || state.PendingApproval != nil || state.Phase != PhaseConstruction {
		return active
	}
	if state.Stage != StageImplement && state.Stage != StageVerify && state.Stage != StageReview {
		return active
	}
	for _, idx := range activeWaveBoltIndices(state) {
		if idx < state.BoltIndex || idx < 0 || idx >= len(state.Bolts) {
			continue
		}
		addSandboxEntries(active, state.Bolts[idx].SandboxPath)
	}
	return active
}

// VerifiedBoltSandboxes returns the set of Bolt sandbox names and clean
// relative paths that have completed technical verification and review.
// In two-decisions mode, this includes Bolts with index < state.BoltIndex or
// all Bolts in PhaseOperation/StatusComplete. In legacy mode, it delegates to
// ApprovedBoltSandboxes.
func VerifiedBoltSandboxes(state WorkflowState) map[string]bool {
	if !state.TwoDecisions {
		return ApprovedBoltSandboxes(state)
	}
	verified := make(map[string]bool)
	if state.Status == StatusRejected || state.Status == StatusCanceled {
		return verified
	}
	limit := 0
	switch state.Phase {
	case PhaseConstruction:
		limit = state.BoltIndex
	case PhaseOperation:
		limit = len(state.Bolts)
	}
	if state.Status == StatusComplete {
		limit = len(state.Bolts)
	}
	if limit > len(state.Bolts) {
		limit = len(state.Bolts)
	}
	for i := 0; i < limit; i++ {
		addSandboxEntries(verified, state.Bolts[i].SandboxPath)
	}
	return verified
}

func addSandboxEntries(dst map[string]bool, rawPath string) {
	sandbox := cleanRelativePath(rawPath)
	if sandbox == "" || sandbox == "." || !strings.HasPrefix(sandbox, ".worktrees/") {
		return
	}
	dst[sandbox] = true
	dst[filepath.Base(filepath.FromSlash(sandbox))] = true
}

// ApprovedBoltSandboxes returns the set of Bolt sandbox names and clean
// relative paths whose result has already been approved.
func ApprovedBoltSandboxes(state WorkflowState) map[string]bool {
	approved := make(map[string]bool)
	limit := state.BoltIndex
	if state.TwoDecisions {
		if state.Status == StatusComplete && hasCurrentApproval(state, GateOperation) {
			limit = len(state.Bolts)
		} else {
			limit = 0
		}
	}
	if limit > len(state.Bolts) {
		limit = len(state.Bolts)
	}
	activeWave := make(map[int]bool)
	if state.Phase == PhaseConstruction && (state.Status == StatusActive || state.Status == StatusAwaitingApproval) {
		for _, idx := range activeWaveBoltIndices(state) {
			activeWave[idx] = true
		}
	}
	for i := 0; i < limit; i++ {
		if activeWave[i] {
			continue
		}
		sandbox := cleanRelativePath(state.Bolts[i].SandboxPath)
		if sandbox == "" || sandbox == "." || !strings.HasPrefix(sandbox, ".worktrees/") {
			continue
		}
		approved[sandbox] = true
		approved[filepath.Base(filepath.FromSlash(sandbox))] = true
	}
	return approved
}

// Cancel transitions a non-terminal workflow to StatusCanceled without deleting
// any worktrees or event logs.
func (e *Engine) Cancel(id, comment string, now time.Time) (WorkflowState, error) {
	return e.CancelAs(id, comment, "", now)
}

// CancelAs transitions a non-terminal workflow to StatusCanceled after verifying
// callerSession ownership.
func (e *Engine) CancelAs(id, comment, callerSession string, now time.Time) (WorkflowState, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	state, err := e.store.Load(id)
	if err != nil {
		return WorkflowState{}, err
	}
	if err := checkStateOwner(state, callerSession); err != nil {
		return WorkflowState{}, err
	}
	if state.Status == StatusComplete || state.Status == StatusRejected || state.Status == StatusCanceled {
		return WorkflowState{}, fmt.Errorf("%w: workflow %s is already terminal (%s)", ErrInvalidTransition, id, state.Status)
	}
	state, err = cloneState(state)
	if err != nil {
		return WorkflowState{}, err
	}
	comment = strings.TrimSpace(comment)
	if comment != "" {
		state.Findings = append([]string(nil), "canceled: "+comment)
	} else {
		state.Findings = []string{"canceled"}
	}
	state.Status = StatusCanceled
	state.PendingApproval = nil
	state.UpdatedAt = now.UTC()
	if err := e.store.Commit(state, "workflow_canceled", now.UTC()); err != nil {
		return WorkflowState{}, err
	}
	return e.store.Load(id)
}

// Handoff updates workflow ownership, runtime, or delegation profile without
// altering plan fingerprints, pending approvals, Bolts, or evidence.
func (e *Engine) Handoff(id string, req HandoffRequest, now time.Time) (WorkflowState, Directive, error) {
	return e.HandoffAs(id, req, "", now)
}

// HandoffAs updates workflow ownership, runtime, or delegation profile after
// verifying callerSession ownership.
func (e *Engine) HandoffAs(id string, req HandoffRequest, callerSession string, now time.Time) (WorkflowState, Directive, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}

	req.OwnerSession = strings.TrimSpace(req.OwnerSession)
	req.Runtime = strings.ToLower(strings.TrimSpace(req.Runtime))
	req.DelegationProfile = DelegationProfile(strings.ToLower(strings.TrimSpace(string(req.DelegationProfile))))
	req.Comment = strings.TrimSpace(req.Comment)

	if !req.ReleaseOwner && req.OwnerSession == "" && req.Runtime == "" && req.DelegationProfile == "" {
		return WorkflowState{}, Directive{}, fmt.Errorf("%w: handoff requires at least one of release_owner, owner_session, runtime, or delegation_profile", ErrInvalidRequest)
	}
	if req.ReleaseOwner && req.OwnerSession != "" {
		return WorkflowState{}, Directive{}, fmt.Errorf("%w: release_owner and owner_session cannot both be set", ErrInvalidRequest)
	}
	if req.Runtime != "" && !validRuntime(req.Runtime) {
		return WorkflowState{}, Directive{}, fmt.Errorf("%w: runtime must be agy or codex", ErrInvalidRequest)
	}
	if req.DelegationProfile != "" && !validDelegationProfile(req.DelegationProfile) {
		return WorkflowState{}, Directive{}, fmt.Errorf("%w: delegation_profile must be standard or lean", ErrInvalidRequest)
	}

	state, err := e.store.Load(id)
	if err != nil {
		return WorkflowState{}, Directive{}, err
	}
	if err := checkStateOwner(state, callerSession); err != nil {
		return WorkflowState{}, Directive{}, err
	}
	if state.Status.IsTerminal() {
		return WorkflowState{}, Directive{}, fmt.Errorf("%w: workflow %s is already terminal (%s)", ErrInvalidTransition, id, state.Status)
	}

	state, err = cloneState(state)
	if err != nil {
		return WorkflowState{}, Directive{}, err
	}
	if req.ReleaseOwner {
		state.OwnerSession = ""
	} else if req.OwnerSession != "" {
		state.OwnerSession = req.OwnerSession
	}
	if req.Runtime != "" {
		state.Runtime = req.Runtime
	}
	if req.DelegationProfile != "" {
		state.DelegationProfile = req.DelegationProfile
	}
	state.UpdatedAt = now.UTC()

	if err := e.store.Commit(state, "workflow_handed_off", now.UTC()); err != nil {
		return WorkflowState{}, Directive{}, err
	}
	state, err = e.store.Load(id)
	if err != nil {
		return WorkflowState{}, Directive{}, err
	}
	directive, err := e.directiveFor(state)
	return state, directive, err
}

// AmendBoltTargets adds validated target_files paths to an active Bolt and
// requests a fresh human-gated GateBoltPlan approval before implementation resumes.
func (e *Engine) AmendBoltTargets(id, boltID string, addTargets []string, comment string, now time.Time) (Directive, error) {
	return e.AmendBoltTargetsAs(id, boltID, addTargets, comment, "", now)
}

// AmendBoltTargetsAs adds validated target_files paths to an active Bolt after
// verifying callerSession ownership.
func (e *Engine) AmendBoltTargetsAs(id, boltID string, addTargets []string, comment, callerSession string, now time.Time) (Directive, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	state, err := e.store.Load(id)
	if err != nil {
		return Directive{}, err
	}
	if err := checkStateOwner(state, callerSession); err != nil {
		return Directive{}, err
	}
	if state.Status != StatusActive || state.PendingApproval != nil || state.Phase != PhaseConstruction || (state.Stage != StageImplement && state.Stage != StageVerify && state.Stage != StageReview) {
		return Directive{}, fmt.Errorf("%w: amend-targets requires an active construction stage (implement|verify|review)", ErrInvalidTransition)
	}
	boltID = strings.TrimSpace(boltID)
	boltIdx := -1
	for i, bolt := range state.Bolts {
		if bolt.ID == boltID {
			boltIdx = i
			break
		}
	}
	if boltIdx < 0 {
		return Directive{}, fmt.Errorf("%w: unknown Bolt %q", ErrInvalidRequest, boltID)
	}
	inActiveWave := false
	for _, idx := range activeWaveBoltIndices(state) {
		if idx == boltIdx {
			inActiveWave = true
			break
		}
	}
	if !inActiveWave {
		return Directive{}, fmt.Errorf("%w: Bolt %q is not in the active construction wave", ErrInvalidTransition, boltID)
	}
	if len(addTargets) == 0 {
		return Directive{}, fmt.Errorf("%w: at least one target path is required", ErrInvalidRequest)
	}

	existing := make(map[string]struct{}, len(state.Bolts[boltIdx].TargetFiles))
	for _, p := range state.Bolts[boltIdx].TargetFiles {
		if norm, normErr := normalizeTargetPath(p); normErr == nil {
			existing[norm] = struct{}{}
		} else {
			existing[cleanRelativePath(p)] = struct{}{}
		}
	}
	added := make([]string, 0, len(addTargets))
	for _, raw := range addTargets {
		normalized, normErr := normalizeTargetPath(raw)
		if normErr != nil {
			return Directive{}, normErr
		}
		if _, dup := existing[normalized]; dup {
			continue
		}
		existing[normalized] = struct{}{}
		added = append(added, normalized)
	}
	if len(added) == 0 {
		return Directive{}, fmt.Errorf("%w: no new target paths to add", ErrInvalidRequest)
	}
	reason := strings.TrimSpace(comment)
	if state.TwoDecisions && reason == "" {
		return Directive{}, fmt.Errorf("%w: amend-targets in two-decisions mode requires a non-empty reason (--comment)", ErrInvalidRequest)
	}
	if len(state.ExecutionWaves) > 0 {
		for _, wave := range state.ExecutionWaves {
			inWave := false
			for _, id := range wave {
				if id == boltID {
					inWave = true
					break
				}
			}
			if !inWave {
				continue
			}
			for _, siblingID := range wave {
				if siblingID == boltID {
					continue
				}
				for _, other := range state.Bolts {
					if other.ID != siblingID {
						continue
					}
					for _, p := range added {
						for _, otherPath := range other.TargetFiles {
							if pathsOverlap(p, otherPath) {
								return Directive{}, fmt.Errorf("%w: target path %q overlaps Bolt %q in the same wave", ErrInvalidRequest, p, other.ID)
							}
						}
					}
				}
			}
		}
	}

	state, err = cloneState(state)
	if err != nil {
		return Directive{}, err
	}
	bolt := &state.Bolts[boltIdx]
	if state.TwoDecisions && len(bolt.OriginalTargetFiles) == 0 {
		bolt.OriginalTargetFiles = append([]string(nil), bolt.TargetFiles...)
	}
	bolt.TargetFiles = cleanTargetPaths(append(bolt.TargetFiles, added...))
	if len(state.ExecutionWaves) > 0 {
		waves, waveErr := BuildExecutionWaves(state.Bolts, defaultMaxConcurrentBolts)
		if waveErr != nil || !equalExecutionWaves(waves, state.ExecutionWaves) {
			return Directive{}, fmt.Errorf("%w: target amendment conflicts with execution wave plan", ErrInvalidRequest)
		}
	}
	if state.TwoDecisions {
		bolt.TargetAmendments = append(bolt.TargetAmendments, TargetAmendment{
			Paths:  append([]string(nil), added...),
			Reason: reason,
			Stage:  state.Stage,
			At:     now.UTC(),
		})
		bolt.ImplementationFingerprint = ""
		if bolt.SandboxPath != "" {
			setWorkerState(&state, bolt.ID, "implementer", "", bolt.SandboxPath, WorkerActive, false, now.UTC())
		}
		if boltIdx < state.BoltIndex {
			state.BoltIndex = boltIdx
		}
		state.Stage = StageImplement
		state.Status = StatusActive
		state.PendingApproval = nil
		state.UpdatedAt = now.UTC()
		if err := e.store.Commit(state, "bolt_targets_amended", now.UTC()); err != nil {
			return Directive{}, err
		}
		return e.directiveFor(state)
	}

	bolt.ImplementationFingerprint = ""
	if bolt.SandboxPath != "" {
		setWorkerState(&state, bolt.ID, "implementer", "", bolt.SandboxPath, WorkerActive, false, now.UTC())
	}
	if boltIdx < state.BoltIndex {
		state.BoltIndex = boltIdx
	}
	state.Stage = StageApproveBolt
	subject := fmt.Sprintf("Approve amended target_files for Bolt %s: %s", boltID, strings.Join(added, ", "))
	if reason != "" {
		subject += " (" + reason + ")"
	}
	if err := e.requestApproval(&state, GateBoltPlan, StageApproveBolt, subject, now.UTC()); err != nil {
		return Directive{}, err
	}
	state.UpdatedAt = now.UTC()
	if err := e.store.Commit(state, "bolt_targets_amended", now.UTC()); err != nil {
		return Directive{}, err
	}
	return e.directiveFor(state)
}

func (e *Engine) requestApproval(state *WorkflowState, gate ApprovalGate, stage Stage, subject string, now time.Time) error {
	fp, err := gateFingerprint(*state, gate)
	if err != nil {
		return err
	}
	eventID, err := randomID("ev")
	if err != nil {
		return err
	}
	state.PendingApproval = &ApprovalRequest{
		Gate: gate, EventID: eventID, Fingerprint: fp, Subject: subject,
		Stage: stage, RequestedAt: now,
	}
	state.Status = StatusAwaitingApproval
	return nil
}

func (e *Engine) directiveFor(state WorkflowState) (Directive, error) {
	if len(state.Artifacts) > 0 && (state.Phase == PhaseConstruction || state.Phase == PhaseOperation) {
		if err := e.verifyArtifacts(state); err != nil {
			return Directive{}, err
		}
	}
	switch state.Status {
	case StatusComplete, StatusRejected, StatusCanceled:
		return Directive{Kind: DirectiveFinish, Phase: state.Phase, Stage: state.Stage, Task: string(state.Status)}, nil
	case StatusBlocked:
		return Directive{Kind: DirectiveWait, Phase: state.Phase, Stage: state.Stage, Task: "workflow is blocked"}, nil
	case StatusAwaitingApproval:
		if state.PendingApproval == nil {
			return Directive{}, fmt.Errorf("%w: approval state has no pending gate", ErrCorruptState)
		}
		dir := Directive{Kind: DirectiveAskHuman, Phase: state.Phase, Stage: state.Stage, Task: state.PendingApproval.Subject, EventID: state.PendingApproval.EventID, Fingerprint: state.PendingApproval.Fingerprint}
		if state.PendingApproval.Gate == GateOperation {
			dir.Amendments = allAmendmentSummaries(state)
		}
		return dir, nil
	case StatusActive:
	default:
		return Directive{}, fmt.Errorf("%w: unknown workflow status %q", ErrCorruptState, state.Status)
	}
	if state.Stage == StageImplement {
		if !hasApprovedPlan(state) || !validSandbox(state) {
			return Directive{}, fmt.Errorf("%w: code generation requires valid approvals and a recorded sandbox", ErrInvalidTransition)
		}
	}
	switch state.Stage {
	case StageInitialize, StageIdeate, StageSpecify, StageOperationSummary:
		dir := Directive{Kind: DirectiveRunStage, Phase: state.Phase, Stage: state.Stage, Task: stageTask(state.Stage), Inputs: directiveInputs(state), Outputs: directiveOutputs(state)}
		switch state.Stage {
		case StageInitialize:
			dir.ReportSchema = `{"stage":"initialize","outcome":"complete"}`
		case StageIdeate:
			dir.ReportSchema = fmt.Sprintf(`{"stage":"ideate","outcome":"complete","artifacts":[{"key":"intent","path":".mya/workflows/%s/artifacts/intent.md"}]}`, state.ID)
		case StageSpecify:
			dir.CommandHint = fmt.Sprintf("Write artifacts under .mya/workflows/%s/artifacts/ with keys: requirements, edge_cases, architecture, test_plan, bolt_plan", state.ID)
			dir.ReportSchema = fmt.Sprintf(`{"stage":"specify","outcome":"complete","artifacts":[{"key":"requirements","path":".mya/workflows/%s/artifacts/requirements.md"}],"bolts":[{"id":"B1","goal":"...","acceptance_criteria":["..."],"edge_cases":["..."],"target_files":["..."],"test_evidence":["..."],"definition_of_done":["..."]}]}`, state.ID)
		case StageOperationSummary:
			dir.Amendments = allAmendmentSummaries(state)
			dir.ReportSchema = fmt.Sprintf(`{"stage":"operation_summary","outcome":"complete","artifacts":[{"key":"operation_summary","path":".mya/workflows/%s/artifacts/operation_summary.md"}]}`, state.ID)
		}
		return dir, nil
	case StagePrepareSandbox:
		dir := Directive{Kind: DirectiveRunStage, Phase: state.Phase, Stage: state.Stage, Task: stageTask(state.Stage), Tasks: buildWaveSandboxTasks(state), Inputs: directiveInputs(state), Outputs: directiveOutputs(state)}
		sandboxTarget := "<name>"
		if len(dir.Tasks) > 0 && strings.TrimSpace(dir.Tasks[0].BoltID) != "" {
			sandboxTarget = dir.Tasks[0].BoltID
		} else if bolt := currentBolt(state); bolt != nil && strings.TrimSpace(bolt.ID) != "" {
			sandboxTarget = bolt.ID
		}
		dir.CommandHint = fmt.Sprintf("mya sandbox create --json %s", sandboxTarget)
		if isMultiBoltWave(state) {
			dir.ReportSchema = `{"stage":"prepare_sandbox","outcome":"complete","sandbox_paths":{"<bolt_id>":".worktrees/<bolt_id>"}}`
		} else {
			dir.ReportSchema = fmt.Sprintf(`{"stage":"prepare_sandbox","outcome":"complete","bolt_id":"%s","sandbox_path":".worktrees/%s"}`, sandboxTarget, sandboxTarget)
		}
		if overlaps, err := e.OverlappingWorkflowTargets(state.ID); err == nil && len(overlaps) > 0 {
			for _, ov := range overlaps {
				dir.Findings = append(dir.Findings, fmt.Sprintf("target overlap with workflow %s bolt %s (local bolt %s): %s", ov.OtherWorkflow, ov.OtherBoltID, ov.BoltID, strings.Join(ov.Paths, ", ")))
			}
		}
		return dir, nil
	case StageImplement:
		waveIndices := activeWaveBoltIndices(state)
		if len(waveIndices) == 0 {
			return Directive{}, fmt.Errorf("%w: implementation directive has no active Bolt", ErrCorruptState)
		}
		for _, idx := range waveIndices {
			if err := e.store.VerifySandboxPath(state.Bolts[idx].SandboxPath); err != nil {
				return Directive{}, err
			}
		}
		dir := dispatchDirective(state, "implementer", "Implement the approved Bolt in the isolated sandbox")
		dir.Tasks = buildWaveImplementTasks(state)
		boltID := activeTaskBoltID(state, dir.Tasks)
		if sandboxPath := activeTaskSandboxPath(state, dir.Tasks); sandboxPath != "" {
			dir.SandboxPath = sandboxPath
		}
		dir.ReportSchema = fmt.Sprintf(`{"stage":"implement","outcome":"complete|needs-revision|failed","bolt_id":"%s","context_id":"<unique-per-attempt>","findings":[]}`, boltID)
		if overlaps, err := e.OverlappingWorkflowTargets(state.ID); err == nil && len(overlaps) > 0 {
			for _, ov := range overlaps {
				dir.Findings = append(dir.Findings, fmt.Sprintf("target overlap with workflow %s bolt %s (local bolt %s): %s", ov.OtherWorkflow, ov.OtherBoltID, ov.BoltID, strings.Join(ov.Paths, ", ")))
			}
		}
		return dir, nil
	case StageVerify:
		dir := dispatchDirective(state, "quality-engineer", "Check acceptance criteria and report observed checks as unverified evidence in an independent context")
		dir.Tasks = buildWaveVerifyTasks(state)
		boltID := activeTaskBoltID(state, dir.Tasks)
		if sandboxPath := activeTaskSandboxPath(state, dir.Tasks); sandboxPath != "" {
			dir.SandboxPath = sandboxPath
		}
		dir.ReportSchema = fmt.Sprintf(`{"stage":"verify","outcome":"complete|needs-revision|failed","bolt_id":"%s","context_id":"<unique-per-attempt>","evidence":[{"gate":"unit-tests","verdict":"PASS","checks":[{"command":"<test-command>","exit_code":0}]}],"findings":[]}`, boltID)
		return dir, nil
	case StageReview:
		dir := dispatchDirective(state, "reviewer", "Review the Bolt diff and evidence in an independent context")
		boltID := "<bolt_id>"
		if bolt := currentBolt(state); bolt != nil {
			dir.Amendments = amendmentSummariesForBolt(*bolt)
			dir.SandboxPath = bolt.SandboxPath
			if strings.TrimSpace(bolt.ID) != "" {
				boltID = bolt.ID
			}
			repoRoot := filepath.Dir(filepath.Dir(e.store.root))
			sandboxArg := bolt.SandboxPath
			if sandboxArg != "" && !filepath.IsAbs(sandboxArg) {
				sandboxArg = filepath.Join(repoRoot, filepath.FromSlash(sandboxArg))
			}
			dir.CommandHint = fmt.Sprintf("mya contract-integration-gate --workflow-id %s --workflow-repo %s --repo %s --json", state.ID, repoRoot, sandboxArg)
		}
		dir.ReportSchema = fmt.Sprintf(`{"stage":"review","outcome":"complete|needs-revision|failed","bolt_id":"%s","context_id":"<unique-per-attempt>","findings":[]}`, boltID)
		return dir, nil
	case StageApproveBolt:
		return Directive{}, fmt.Errorf("%w: Bolt approval has no pending approval event", ErrCorruptState)
	default:
		return Directive{}, fmt.Errorf("%w: unknown stage %q", ErrCorruptState, state.Stage)
	}
}

func amendmentSummariesForBolt(bolt Bolt) []BoltAmendmentSummary {
	if len(bolt.TargetAmendments) == 0 {
		return nil
	}
	out := make([]BoltAmendmentSummary, 0, len(bolt.TargetAmendments))
	for _, a := range bolt.TargetAmendments {
		out = append(out, BoltAmendmentSummary{
			BoltID: bolt.ID,
			Paths:  append([]string(nil), a.Paths...),
			Reason: a.Reason,
			Stage:  a.Stage,
			At:     a.At,
		})
	}
	return out
}

func allAmendmentSummaries(state WorkflowState) []BoltAmendmentSummary {
	var out []BoltAmendmentSummary
	for _, bolt := range state.Bolts {
		out = append(out, amendmentSummariesForBolt(bolt)...)
	}
	return out
}

func dispatchDirective(state WorkflowState, role, task string) Directive {
	bolt := currentBolt(state)
	inputs := []string{}
	sandboxPath := ""
	if bolt != nil && bolt.SandboxPath != "" {
		inputs = append(inputs, bolt.SandboxPath)
		sandboxPath = bolt.SandboxPath
	}
	return Directive{Kind: DirectiveDispatch, Phase: state.Phase, Stage: state.Stage, Role: role, Task: task, Inputs: inputs, Outputs: []string{"context_id", "findings", "evidence"}, Findings: append([]string(nil), state.Findings...), SandboxPath: sandboxPath}
}

func activeTaskBoltID(state WorkflowState, tasks []TaskContract) string {
	if len(tasks) > 0 && strings.TrimSpace(tasks[0].BoltID) != "" {
		return tasks[0].BoltID
	}
	if bolt := currentBolt(state); bolt != nil && strings.TrimSpace(bolt.ID) != "" {
		return bolt.ID
	}
	return "<bolt_id>"
}

func activeTaskSandboxPath(state WorkflowState, tasks []TaskContract) string {
	if len(tasks) > 0 && strings.TrimSpace(tasks[0].SandboxPath) != "" {
		return tasks[0].SandboxPath
	}
	if bolt := currentBolt(state); bolt != nil {
		return bolt.SandboxPath
	}
	return ""
}

func stageTask(stage Stage) string {
	switch stage {
	case StageInitialize:
		return "Inspect repository context and active worktrees"
	case StageIdeate:
		return "Compare material alternatives and record the proposed direction"
	case StageSpecify:
		return "Produce requirements, edge cases, architecture, test plan, and Bolt plan"
	case StagePrepareSandbox:
		return "Create and report an isolated sandbox for the approved Bolt"
	case StageOperationSummary:
		return "Record local delivery summary and evidence"
	default:
		return "Complete the active workflow stage"
	}
}

func directiveInputs(state WorkflowState) []string {
	if state.Stage == StageSpecify {
		return []string{"intent", "repository-context", "approved-ideation-direction"}
	}
	return []string{"intent", "repository-context"}
}

func directiveOutputs(state WorkflowState) []string {
	switch state.Stage {
	case StageInitialize:
		return []string{"repository-context"}
	case StageIdeate:
		return []string{"alternatives", "tradeoffs", "recommended-direction"}
	case StageSpecify:
		return []string{"requirements", "edge_cases", "architecture", "test_plan", "bolt_plan"}
	case StagePrepareSandbox:
		return []string{"sandbox_path"}
	case StageOperationSummary:
		return []string{"operation_summary", "evidence"}
	default:
		return nil
	}
}

func isWorkerStage(stage Stage) bool {
	return stage == StageImplement || stage == StageVerify || stage == StageReview
}

func recordContext(state *WorkflowState, stage Stage, contextID string) error {
	if state.BoltIndex < 0 || state.BoltIndex >= len(state.Bolts) {
		return fmt.Errorf("%w: worker report must include context_id and active Bolt", ErrInvalidRequest)
	}
	return recordContextForBolt(state, state.Bolts[state.BoltIndex].ID, stage, contextID)
}

func recordContextForBolt(state *WorkflowState, boltID string, stage Stage, contextID string) error {
	contextID = strings.TrimSpace(contextID)
	if contextID == "" || strings.TrimSpace(boltID) == "" {
		return fmt.Errorf("%w: worker report must include context_id and active Bolt", ErrInvalidRequest)
	}
	role := roleForStage(stage)
	for _, prior := range state.ExecutionContexts {
		if prior.ContextID == contextID {
			return fmt.Errorf("%w: context_id %q was already used (bolt %s, role %s)", ErrDuplicateContext, contextID, prior.BoltID, prior.Role)
		}
	}
	state.ExecutionContexts = append(state.ExecutionContexts, ExecutionContext{BoltID: boltID, Role: role, ContextID: contextID})
	return nil
}

func roleForStage(stage Stage) string {
	switch stage {
	case StageImplement:
		return "implementer"
	case StageVerify:
		return "quality-engineer"
	case StageReview:
		return "reviewer"
	default:
		return ""
	}
}

func (e *Engine) mergeArtifacts(state *WorkflowState, artifacts []Artifact) error {
	if len(artifacts) == 0 {
		return fmt.Errorf("%w: stage %q reported no artifacts", ErrMissingArtifacts, state.Stage)
	}
	verified := append([]Artifact(nil), artifacts...)
	for i, item := range verified {
		actual, err := e.artifactFileFingerprint(state.ID, item)
		if err != nil {
			return err
		}
		reported := strings.ToLower(strings.TrimSpace(item.Fingerprint))
		if reported != "" && reported != actual {
			return fmt.Errorf("%w: artifact %q fingerprint does not match file contents", ErrStaleEvidence, item.Key)
		}
		verified[i].Fingerprint = actual
	}
	return mergeArtifactMetadata(state, verified)
}

func (e *Engine) verifyArtifacts(state WorkflowState) error {
	for _, item := range state.Artifacts {
		if err := e.verifyArtifactFile(state.ID, item); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) implementationFingerprintForBolt(state WorkflowState, boltIndex int) (string, error) {
	if boltIndex < 0 || boltIndex >= len(state.Bolts) {
		return "", fmt.Errorf("%w: Bolt index out of range", ErrInvalidTransition)
	}
	state.BoltIndex = boltIndex
	return e.implementationFingerprint(state)
}

func (e *Engine) implementationFingerprint(state WorkflowState) (string, error) {
	bolt := currentBolt(state)
	if bolt == nil || !validSandbox(state) {
		return "", fmt.Errorf("%w: implementation fingerprint requires an active Bolt sandbox", ErrInvalidTransition)
	}
	if err := e.verifyArtifacts(state); err != nil {
		return "", err
	}
	if err := e.store.VerifySandboxPath(bolt.SandboxPath); err != nil {
		return "", err
	}
	repoRoot := filepath.Dir(filepath.Dir(e.store.root))
	sandbox := filepath.Join(repoRoot, filepath.FromSlash(bolt.SandboxPath))
	sandbox, err := canonicalPath(sandbox)
	if err != nil {
		return "", fmt.Errorf("workflow: resolve implementation sandbox: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	diff, err := runGit(ctx, sandbox, "diff", "--binary", "HEAD", "--")
	if err != nil {
		return "", fmt.Errorf("workflow: inspect implementation diff: %w", err)
	}
	untracked, err := runGit(ctx, sandbox, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", fmt.Errorf("workflow: list untracked implementation files: %w", err)
	}
	paths := append([]string(nil), bolt.TargetFiles...)
	for _, name := range strings.Split(untracked, "\x00") {
		if strings.TrimSpace(name) != "" {
			paths = append(paths, name)
		}
	}
	paths = cleanPaths(paths)
	entries := make([]implementationEntry, 0, len(paths))
	for _, name := range paths {
		if !safeRelativePath(name) {
			return "", fmt.Errorf("%w: unsafe implementation path %q", ErrInvalidRequest, name)
		}
		target := filepath.Join(sandbox, filepath.FromSlash(name))
		info, statErr := os.Lstat(target)
		if errors.Is(statErr, os.ErrNotExist) {
			entries = append(entries, implementationEntry{Path: name, Missing: true})
			continue
		}
		if statErr != nil {
			return "", fmt.Errorf("workflow: inspect implementation file %q: %w", name, statErr)
		}
		canonical, err := canonicalPath(target)
		if err != nil || !insideDirectory(canonical, sandbox) {
			return "", fmt.Errorf("%w: implementation file %q resolves outside its sandbox", ErrInvalidRequest, name)
		}
		entry := implementationEntry{Path: name, Mode: info.Mode().String()}
		if info.Mode()&os.ModeSymlink != 0 {
			entry.LinkTarget, err = os.Readlink(target)
			if err != nil {
				return "", fmt.Errorf("workflow: read implementation symlink %q: %w", name, err)
			}
		} else if info.Mode().IsRegular() {
			entry.Content, err = os.ReadFile(target)
			if err != nil {
				return "", fmt.Errorf("workflow: read implementation file %q: %w", name, err)
			}
		}
		entries = append(entries, entry)
	}
	return fingerprint(implementationSnapshot{Version: 1, GitDiff: []byte(diff), Files: entries})
}

func (e *Engine) verifyArtifactFile(workflowID string, item Artifact) error {
	actual, err := e.artifactFileFingerprint(workflowID, item)
	if err != nil {
		return err
	}
	item.Fingerprint = strings.ToLower(strings.TrimSpace(item.Fingerprint))
	if actual != item.Fingerprint {
		return fmt.Errorf("%w: artifact %q fingerprint does not match file contents", ErrStaleEvidence, item.Key)
	}
	return nil
}

func (e *Engine) artifactFileFingerprint(workflowID string, item Artifact) (string, error) {
	item.Path = cleanRelativePath(item.Path)
	if !safeRelativePath(item.Path) {
		return "", fmt.Errorf("%w: artifact requires a safe relative path", ErrInvalidRequest)
	}
	repoRoot := filepath.Dir(filepath.Dir(e.store.root))
	repoRoot, err := canonicalPath(repoRoot)
	if err != nil {
		return "", fmt.Errorf("workflow: resolve repository for artifact: %w", err)
	}
	canonicalRoot := filepath.Join(repoRoot, filepath.FromSlash(workflowDirectory), workflowID, "artifacts")
	resolvedRoot, err := canonicalPath(canonicalRoot)
	if err != nil {
		return "", fmt.Errorf("workflow: resolve artifact directory: %w", err)
	}
	if resolvedRoot != canonicalRoot {
		return "", fmt.Errorf("%w: workflow artifact directory cannot resolve through a symlink", ErrInvalidRequest)
	}
	target := filepath.Join(repoRoot, filepath.FromSlash(item.Path))
	canonicalTarget, err := canonicalPath(target)
	if err != nil {
		return "", fmt.Errorf("workflow: resolve artifact %q: %w", item.Key, err)
	}
	relativeTarget, err := filepath.Rel(canonicalRoot, filepath.Join(repoRoot, filepath.FromSlash(item.Path)))
	if err != nil || relativeTarget == ".." || strings.HasPrefix(relativeTarget, ".."+string(filepath.Separator)) || !insideDirectory(canonicalTarget, canonicalRoot) {
		return "", fmt.Errorf("%w: artifact %q must be stored under %s", ErrInvalidRequest, item.Key, filepath.ToSlash(filepath.Join(workflowDirectory, workflowID, "artifacts")))
	}
	if canonicalTarget != filepath.Join(canonicalRoot, relativeTarget) {
		return "", fmt.Errorf("%w: artifact %q cannot resolve through a symlink", ErrInvalidRequest, item.Key)
	}
	data, err := os.ReadFile(canonicalTarget)
	if err != nil {
		return "", fmt.Errorf("%w: artifact %q cannot be read: %v", ErrMissingArtifacts, item.Key, err)
	}
	actual := sha256.Sum256(data)
	return hex.EncodeToString(actual[:]), nil
}

func mergeArtifactMetadata(state *WorkflowState, artifacts []Artifact) error {
	if len(artifacts) == 0 {
		return fmt.Errorf("%w: stage %q reported no artifacts", ErrMissingArtifacts, state.Stage)
	}
	byKey := make(map[string]Artifact, len(state.Artifacts)+len(artifacts))
	for _, item := range state.Artifacts {
		byKey[item.Key] = item
	}
	for _, item := range artifacts {
		item.Key = strings.TrimSpace(item.Key)
		item.Path = cleanRelativePath(item.Path)
		item.Fingerprint = strings.ToLower(strings.TrimSpace(item.Fingerprint))
		if item.Key == "" || item.Path == "" || !safeRelativePath(item.Path) || !validSHA256(item.Fingerprint) {
			return fmt.Errorf("%w: artifact requires a key, safe relative path, and SHA-256 fingerprint", ErrInvalidRequest)
		}
		byKey[item.Key] = item
	}
	merged := make([]Artifact, 0, len(byKey))
	for _, item := range byKey {
		merged = append(merged, item)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].Key < merged[j].Key })
	state.Artifacts = merged
	return nil
}

func validateRequiredArtifacts(artifacts []Artifact) error {
	for _, required := range []string{"requirements", "edge_cases", "architecture", "test_plan", "bolt_plan"} {
		if !hasArtifact(artifacts, required) {
			return fmt.Errorf("%w: missing %q", ErrMissingArtifacts, required)
		}
	}
	return nil
}

func hasArtifact(artifacts []Artifact, key string) bool {
	for _, artifact := range artifacts {
		if artifact.Key == key {
			return true
		}
	}
	return false
}

func validateBolts(bolts []Bolt) error {
	if len(bolts) == 0 {
		return fmt.Errorf("%w: specification must contain at least one Bolt", ErrMissingArtifacts)
	}
	ids := make(map[string]struct{}, len(bolts))
	for i := range bolts {
		b := &bolts[i]
		b.ID = strings.TrimSpace(b.ID)
		b.Goal = strings.TrimSpace(b.Goal)
		b.AcceptanceCriteria = cleanStrings(b.AcceptanceCriteria)
		b.EdgeCases = cleanStrings(b.EdgeCases)
		b.Dependencies = cleanStrings(b.Dependencies)
		normalizedTargets := make([]string, 0, len(b.TargetFiles))
		for _, rawTarget := range b.TargetFiles {
			if strings.TrimSpace(rawTarget) == "" {
				continue
			}
			norm, err := normalizeTargetPath(rawTarget)
			if err != nil {
				return fmt.Errorf("%w: Bolt %q has unsafe target file %q", ErrInvalidRequest, b.ID, rawTarget)
			}
			normalizedTargets = append(normalizedTargets, norm)
		}
		b.TargetFiles = cleanTargetPaths(normalizedTargets)
		b.TestEvidence = cleanStrings(b.TestEvidence)
		b.DefinitionOfDone = cleanStrings(b.DefinitionOfDone)
		if b.ID == "" || b.Goal == "" || len(b.AcceptanceCriteria) == 0 || len(b.EdgeCases) == 0 || len(b.TargetFiles) == 0 || len(b.TestEvidence) == 0 || len(b.DefinitionOfDone) == 0 {
			return fmt.Errorf("%w: Bolt %q is missing required behavior, edge cases, target files, test evidence, or Definition of Done", ErrInvalidRequest, b.ID)
		}
		if _, exists := ids[b.ID]; exists {
			return fmt.Errorf("%w: duplicate Bolt ID %q", ErrInvalidRequest, b.ID)
		}
		ids[b.ID] = struct{}{}
	}
	for _, bolt := range bolts {
		for _, dep := range bolt.Dependencies {
			if dep == bolt.ID {
				return fmt.Errorf("%w: Bolt %q cannot depend on itself", ErrInvalidRequest, bolt.ID)
			}
			if _, exists := ids[dep]; !exists {
				return fmt.Errorf("%w: Bolt %q depends on unknown Bolt %q", ErrInvalidRequest, bolt.ID, dep)
			}
		}
	}
	return nil
}

func normalizeBolts(bolts []Bolt) []Bolt {
	out := make([]Bolt, len(bolts))
	for i, bolt := range bolts {
		bolt.SandboxPath = ""
		bolt.BaseCommit = ""
		bolt.ImplementationFingerprint = ""
		out[i] = bolt
	}
	return out
}

func requireNoWorkerPayload(result StageResult) error {
	if result.ContextID != "" || len(result.Evidence) > 0 {
		return fmt.Errorf("%w: non-worker stage cannot report execution context or gate evidence", ErrInvalidRequest)
	}
	return nil
}

func requireSandboxPath(raw string) error {
	p := cleanRelativePath(raw)
	if !strings.HasPrefix(p, ".worktrees/") || !safeRelativePath(p) {
		return fmt.Errorf("%w: sandbox path must be a safe path under .worktrees/", ErrInvalidRequest)
	}
	return nil
}

func safeRelativePath(raw string) bool {
	portable := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	p := path.Clean(portable)
	drivePath := len(portable) >= 2 && ((portable[0] >= 'A' && portable[0] <= 'Z') || (portable[0] >= 'a' && portable[0] <= 'z')) && portable[1] == ':'
	return portable != "" && p != "." && !strings.HasPrefix(portable, "/") && !drivePath && p != ".." && !strings.HasPrefix(p, "../")
}

func validSandbox(state WorkflowState) bool {
	bolt := currentBolt(state)
	if bolt == nil {
		return false
	}
	return requireSandboxPath(bolt.SandboxPath) == nil
}

func validSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func currentBolt(state WorkflowState) *Bolt {
	if state.BoltIndex < 0 || state.BoltIndex >= len(state.Bolts) {
		return nil
	}
	return &state.Bolts[state.BoltIndex]
}

func gateFingerprint(state WorkflowState, gate ApprovalGate) (string, error) {
	switch gate {
	case GateIdeationDirection, GateInception:
		return specFingerprint(state)
	case GateBoltPlan:
		return boltPlanFingerprint(state, state.BoltIndex)
	case GateBoltResult:
		base, err := boltFingerprint(state, state.BoltIndex)
		if err != nil {
			return "", err
		}
		evidence := make([]Evidence, 0, len(state.Evidence))
		bolt := currentBolt(state)
		for _, item := range state.Evidence {
			if item.BoltID == bolt.ID {
				evidence = append(evidence, item)
			}
		}
		sort.Slice(evidence, func(i, j int) bool {
			if evidence[i].Gate == evidence[j].Gate {
				return evidence[i].Fingerprint < evidence[j].Fingerprint
			}
			return evidence[i].Gate < evidence[j].Gate
		})
		return fingerprint(struct {
			Bolt                      string     `json:"bolt"`
			ImplementationFingerprint string     `json:"implementation_fingerprint"`
			Sandbox                   string     `json:"sandbox"`
			Evidence                  []Evidence `json:"evidence"`
		}{base, currentBolt(state).ImplementationFingerprint, currentBolt(state).SandboxPath, evidence})
	case GateOperation:
		if state.TwoDecisions {
			return quickResultFingerprint(state)
		}
		values := make([]string, 0, len(state.Bolts))
		for i := range state.Bolts {
			value, err := boltFingerprint(state, i)
			if err != nil {
				return "", err
			}
			values = append(values, value)
		}
		boltApprovals := make([]string, 0, len(state.Decisions))
		for _, decision := range state.Decisions {
			if decision.Gate == GateBoltResult && decision.Kind == DecisionApprove {
				boltApprovals = append(boltApprovals, decision.Fingerprint)
			}
		}
		sort.Strings(boltApprovals)
		specification, err := specFingerprint(state)
		if err != nil {
			return "", err
		}
		operationSummary := ""
		for _, artifact := range state.Artifacts {
			if artifact.Key == "operation_summary" {
				operationSummary = artifact.Fingerprint
			}
		}
		return fingerprint(struct {
			Specification    string   `json:"specification"`
			OperationSummary string   `json:"operation_summary_fingerprint"`
			Bolts            []string `json:"bolts"`
			Approvals        []string `json:"approvals"`
		}{specification, operationSummary, values, boltApprovals})
	default:
		return "", fmt.Errorf("%w: unknown approval gate %q", ErrInvalidRequest, gate)
	}
}

func hasCurrentApproval(state WorkflowState, gate ApprovalGate) bool {
	current, err := gateFingerprint(state, gate)
	if err != nil {
		return false
	}
	for i := len(state.Decisions) - 1; i >= 0; i-- {
		decision := state.Decisions[i]
		if decision.Gate == gate && decision.Kind == DecisionApprove && decision.Fingerprint == current {
			return true
		}
	}
	return false
}

func addEvidence(state *WorkflowState, evidence Evidence, now time.Time) error {
	return addEvidenceForBolt(state, state.BoltIndex, evidence, now)
}

func addEvidenceForBolt(state *WorkflowState, boltIdx int, evidence Evidence, now time.Time) error {
	if boltIdx < 0 || boltIdx >= len(state.Bolts) {
		return fmt.Errorf("%w: no active Bolt", ErrInvalidTransition)
	}
	bolt := &state.Bolts[boltIdx]
	current := strings.ToLower(strings.TrimSpace(bolt.ImplementationFingerprint))
	if !validSHA256(current) {
		return fmt.Errorf("%w: evidence requires a reported implementation fingerprint", ErrInvalidTransition)
	}
	reportedFingerprint := strings.ToLower(strings.TrimSpace(evidence.Fingerprint))
	evidence.Gate = strings.TrimSpace(evidence.Gate)
	evidence.Verdict = strings.ToUpper(strings.TrimSpace(evidence.Verdict))
	if reportedFingerprint != "" && reportedFingerprint != current {
		return ErrStaleEvidence
	}
	evidence.Fingerprint = current
	evidence.Commit = ""
	evidence.Coverage = nil
	evidence.MinimumCoverage = nil
	if evidence.Gate == "" || (evidence.Verdict != "PASS" && evidence.Verdict != "FAIL") {
		return fmt.Errorf("%w: evidence requires a gate name and PASS or FAIL verdict (expected item shape: {\"gate\":\"unit-tests\",\"verdict\":\"PASS\",\"checks\":[{\"command\":\"go test ./...\",\"exit_code\":0}]})", ErrInvalidRequest)
	}
	for _, check := range evidence.Checks {
		if strings.TrimSpace(check.Command) == "" {
			return fmt.Errorf("%w: evidence check command cannot be empty", ErrInvalidRequest)
		}
		if evidence.Verdict == "PASS" && check.ExitCode != 0 {
			return fmt.Errorf("%w: PASS evidence cannot contain a failing command", ErrInvalidRequest)
		}
	}
	if evidence.Verdict == "PASS" && len(evidence.Checks) == 0 {
		return fmt.Errorf("%w: PASS evidence requires at least one executed check", ErrMissingEvidence)
	}
	if evidence.RecordedAt.IsZero() {
		evidence.RecordedAt = now
	}
	evidence.BoltID = bolt.ID
	// This package stores worker claims; Stage 3 must verify them with the real gate.
	evidence.VerificationStatus = "reported_unverified"
	state.Evidence = append(state.Evidence, evidence)
	return nil
}

func hasReportedPassingEvidence(state WorkflowState) bool {
	return hasReportedPassingEvidenceForBolt(state, state.BoltIndex)
}

func hasReportedPassingEvidenceForBolt(state WorkflowState, boltIdx int) bool {
	if boltIdx < 0 || boltIdx >= len(state.Bolts) {
		return false
	}
	bolt := &state.Bolts[boltIdx]
	if !validSHA256(bolt.ImplementationFingerprint) {
		return false
	}
	for _, evidence := range state.Evidence {
		if evidence.BoltID == bolt.ID && evidence.Fingerprint == bolt.ImplementationFingerprint && evidence.Verdict == "PASS" && (evidence.VerificationStatus == "reported_unverified" || evidence.VerificationStatus == "verified") {
			return true
		}
	}
	return false
}

func removeGateEvidence(items []Evidence, boltID, snapshot, gateName string) []Evidence {
	filtered := make([]Evidence, 0, len(items))
	for _, item := range items {
		if item.BoltID == boltID && item.Fingerprint == snapshot && item.Gate == gateName && item.VerificationStatus == "verified" {
			continue
		}
		filtered = append(filtered, item)
	}
	return filtered
}

func cloneFloat(value *float64) *float64 {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func removeArtifacts(artifacts []Artifact, key string) []Artifact {
	filtered := make([]Artifact, 0, len(artifacts))
	for _, artifact := range artifacts {
		if artifact.Key != key {
			filtered = append(filtered, artifact)
		}
	}
	return filtered
}

func cloneState(state WorkflowState) (WorkflowState, error) {
	data, err := json.Marshal(state)
	if err != nil {
		return WorkflowState{}, fmt.Errorf("workflow: clone state: %w", err)
	}
	var clone WorkflowState
	if err := json.Unmarshal(data, &clone); err != nil {
		return WorkflowState{}, fmt.Errorf("workflow: clone state: %w", err)
	}
	return clone, nil
}

func (e *Engine) verifyLeanBoltGateEvidence(state WorkflowState, boltIndex int) error {
	if boltIndex < 0 || boltIndex >= len(state.Bolts) {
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
	return fmt.Errorf("%w: lean delegation requires a verified passing contract-integration gate", ErrMissingEvidence)
}

func randomID(prefix string) (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("workflow: generate identifier: %w", err)
	}
	return prefix + "-" + hex.EncodeToString(raw[:]), nil
}
