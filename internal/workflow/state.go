package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	pathpkg "path"
	"sort"
	"strings"
	"time"
)

const (
	MinSupportedSchemaVersion = 1
	CurrentSchemaVersion      = 2
)

type Phase string
type Scope string
type WorkflowStatus string
type Stage string
type DirectiveKind string
type ApprovalGate string
type DecisionKind string
type ResultKind string
type WorkerStatus string
type DelegationProfile string

const (
	PhaseInitialization Phase = "initialization"
	PhaseIdeation       Phase = "ideation"
	PhaseInception      Phase = "inception"
	PhaseConstruction   Phase = "construction"
	PhaseOperation      Phase = "operation"

	ScopeQuick   Scope = "quick"
	ScopeFeature Scope = "feature"
	ScopeDeep    Scope = "deep"

	StatusActive           WorkflowStatus = "active"
	StatusAwaitingApproval WorkflowStatus = "awaiting_approval"
	StatusBlocked          WorkflowStatus = "blocked"
	StatusComplete         WorkflowStatus = "complete"
	StatusRejected         WorkflowStatus = "rejected"
	StatusCanceled         WorkflowStatus = "canceled"

	StageInitialize       Stage = "initialize"
	StageIdeate           Stage = "ideate"
	StageSpecify          Stage = "specify"
	StageApproveBolt      Stage = "approve_bolt_plan"
	StagePrepareSandbox   Stage = "prepare_sandbox"
	StageImplement        Stage = "implement"
	StageVerify           Stage = "verify"
	StageReview           Stage = "review"
	StageOperationSummary Stage = "operation_summary"

	DirectiveRunStage DirectiveKind = "run-stage"
	DirectiveAskHuman DirectiveKind = "ask-human"
	DirectiveDispatch DirectiveKind = "dispatch-agent"
	DirectiveWait     DirectiveKind = "wait"
	DirectiveFinish   DirectiveKind = "finish"

	GateIdeationDirection ApprovalGate = "ideation-direction"
	GateInception         ApprovalGate = "inception-specification"
	GateBoltPlan          ApprovalGate = "bolt-plan"
	GateBoltResult        ApprovalGate = "bolt-result"
	GateOperation         ApprovalGate = "operation-result"

	DecisionApprove DecisionKind = "approve"
	DecisionRevise  DecisionKind = "revise"
	DecisionReject  DecisionKind = "reject"

	ResultComplete      ResultKind = "complete"
	ResultNeedsRevision ResultKind = "needs-revision"
	ResultFailed        ResultKind = "failed"

	WorkerPending  WorkerStatus = "pending"
	WorkerActive   WorkerStatus = "active"
	WorkerReported WorkerStatus = "reported"
	WorkerFailed   WorkerStatus = "failed"

	DelegationStandard DelegationProfile = "standard"
	DelegationLean     DelegationProfile = "lean"
)

var (
	ErrWorkflowNotFound  = errors.New("workflow: not found")
	ErrInvalidRequest    = errors.New("workflow: invalid request")
	ErrInvalidTransition = errors.New("workflow: invalid transition")
	ErrApprovalMismatch  = errors.New("workflow: approval does not match pending gate")
	ErrMissingArtifacts  = errors.New("workflow: required artifacts are missing")
	ErrStaleEvidence     = errors.New("workflow: evidence fingerprint is stale")
	ErrDuplicateContext  = errors.New("workflow: execution context must be unique")
	ErrCorruptState      = errors.New("workflow: persisted state is corrupt")
	ErrUnsupportedSchema = errors.New("workflow: unsupported schema version")
	ErrMissingEvidence   = errors.New("workflow: required evidence is missing")
	ErrWorkflowLocked    = errors.New("workflow: another process is updating this workflow")
	ErrCommittedSnapshot = errors.New("workflow: event is committed but snapshot update failed")
	ErrConcurrentUpdate  = errors.New("workflow: state changed in another process; reload before retrying")
	ErrOwnerMismatch     = errors.New("workflow: caller session does not own this workflow")
)

type StartRequest struct {
	Intent            string            `json:"intent"`
	Scope             Scope             `json:"scope"`
	RunIdeation       bool              `json:"run_ideation,omitempty"`
	TwoDecisions      bool              `json:"two_decisions,omitempty"`
	Runtime           string            `json:"runtime,omitempty"`
	DelegationProfile DelegationProfile `json:"delegation_profile,omitempty"`
	OwnerSession      string            `json:"owner_session,omitempty"`
}

type HandoffRequest struct {
	OwnerSession      string            `json:"owner_session,omitempty"`
	ReleaseOwner      bool              `json:"release_owner,omitempty"`
	Runtime           string            `json:"runtime,omitempty"`
	DelegationProfile DelegationProfile `json:"delegation_profile,omitempty"`
	Comment           string            `json:"comment,omitempty"`
}

type Artifact struct {
	Key         string `json:"key"`
	Path        string `json:"path"`
	Fingerprint string `json:"fingerprint"`
}

type TargetAmendment struct {
	Paths  []string  `json:"paths"`
	Reason string    `json:"reason"`
	Stage  Stage     `json:"stage"`
	At     time.Time `json:"at"`
}

type BoltAmendmentSummary struct {
	BoltID string    `json:"bolt_id"`
	Paths  []string  `json:"paths"`
	Reason string    `json:"reason"`
	Stage  Stage     `json:"stage"`
	At     time.Time `json:"at"`
}

// Bolt is a small, reviewable vertical slice. Operational values such as its
// sandbox path are excluded from the specification fingerprint.
type Bolt struct {
	ID                        string            `json:"id"`
	Goal                      string            `json:"goal"`
	DomainRule                string            `json:"domain_rule,omitempty"`
	AcceptanceCriteria        []string          `json:"acceptance_criteria"`
	EdgeCases                 []string          `json:"edge_cases"`
	Dependencies              []string          `json:"dependencies,omitempty"`
	TargetFiles               []string          `json:"target_files"`
	OriginalTargetFiles       []string          `json:"original_target_files,omitempty"`
	TargetAmendments          []TargetAmendment `json:"target_amendments,omitempty"`
	TestEvidence              []string          `json:"test_evidence"`
	DefinitionOfDone          []string          `json:"definition_of_done"`
	SandboxPath               string            `json:"sandbox_path,omitempty"`
	BaseCommit                string            `json:"base_commit,omitempty"`
	ImplementationFingerprint string            `json:"implementation_fingerprint,omitempty"`
}

type EvidenceCheck struct {
	Command  string `json:"command"`
	ExitCode int    `json:"exit_code"`
}

// Evidence stores worker-reported claims as unverified and deterministic gate
// results as verified only after the engine checks their sandbox snapshot.
type Evidence struct {
	Fingerprint        string          `json:"fingerprint"`
	Commit             string          `json:"commit,omitempty"`
	BoltID             string          `json:"bolt_id"`
	Gate               string          `json:"gate"`
	Verdict            string          `json:"verdict"`
	VerificationStatus string          `json:"verification_status"`
	Checks             []EvidenceCheck `json:"checks,omitempty"`
	Coverage           *float64        `json:"coverage,omitempty"`
	MinimumCoverage    *float64        `json:"minimum_coverage,omitempty"`
	ReportPath         string          `json:"report_path,omitempty"`
	RecordedAt         time.Time       `json:"recorded_at"`
}

type ExecutionContext struct {
	BoltID    string `json:"bolt_id"`
	Role      string `json:"role"`
	ContextID string `json:"context_id"`
}

// WorkerRecord persists per-Bolt worker execution state so interrupted waves
// can resume only incomplete or failed Bolts without re-running finished work.
type WorkerRecord struct {
	BoltID      string       `json:"bolt_id"`
	Role        string       `json:"role,omitempty"`
	ContextID   string       `json:"context_id,omitempty"`
	SandboxPath string       `json:"sandbox_path,omitempty"`
	Status      WorkerStatus `json:"status"`
	Attempt     int          `json:"attempt,omitempty"`
	UpdatedAt   time.Time    `json:"updated_at,omitempty"`
}

type ApprovalRequest struct {
	Gate        ApprovalGate `json:"gate"`
	EventID     string       `json:"event_id"`
	Fingerprint string       `json:"fingerprint"`
	Subject     string       `json:"subject"`
	Stage       Stage        `json:"stage"`
	RequestedAt time.Time    `json:"requested_at"`
}

type HumanDecision struct {
	Kind        DecisionKind `json:"kind"`
	Gate        ApprovalGate `json:"gate"`
	EventID     string       `json:"event_id"`
	Fingerprint string       `json:"fingerprint"`
	Comment     string       `json:"comment,omitempty"`
	At          time.Time    `json:"at"`
}

type WorkflowState struct {
	SchemaVersion      int                `json:"schema_version"`
	Sequence           uint64             `json:"sequence"`
	ID                 string             `json:"id"`
	OwnerSession       string             `json:"owner_session,omitempty"`
	Intent             string             `json:"intent"`
	Scope              Scope              `json:"scope"`
	RunIdeation        bool               `json:"run_ideation,omitempty"`
	TwoDecisions       bool               `json:"two_decisions,omitempty"`
	Runtime            string             `json:"runtime,omitempty"`
	DelegationProfile  DelegationProfile  `json:"delegation_profile,omitempty"`
	Phase              Phase              `json:"phase"`
	Stage              Stage              `json:"stage"`
	Status             WorkflowStatus     `json:"status"`
	BoltIndex          int                `json:"bolt_index,omitempty"`
	Artifacts          []Artifact         `json:"artifacts,omitempty"`
	Bolts              []Bolt             `json:"bolts,omitempty"`
	ExecutionWaves     [][]string         `json:"execution_waves,omitempty"`
	Workers            []WorkerRecord     `json:"workers,omitempty"`
	PendingApproval    *ApprovalRequest   `json:"pending_approval,omitempty"`
	Decisions          []HumanDecision    `json:"decisions,omitempty"`
	Evidence           []Evidence         `json:"evidence,omitempty"`
	ExecutionContexts  []ExecutionContext `json:"execution_contexts,omitempty"`
	Findings           []string           `json:"findings,omitempty"`
	Failures           []StageFailure     `json:"failures,omitempty"`
	PersistenceWarning string             `json:"persistence_warning,omitempty"`
	CreatedAt          time.Time          `json:"created_at"`
	UpdatedAt          time.Time          `json:"updated_at"`
}

type StageResult struct {
	Stage                     Stage             `json:"stage"`
	BoltID                    string            `json:"bolt_id,omitempty"`
	Outcome                   ResultKind        `json:"outcome"`
	Artifacts                 []Artifact        `json:"artifacts,omitempty"`
	Bolts                     []Bolt            `json:"bolts,omitempty"`
	SandboxPath               string            `json:"sandbox_path,omitempty"`
	SandboxPaths              map[string]string `json:"sandbox_paths,omitempty"`
	ContextID                 string            `json:"context_id,omitempty"`
	ImplementationFingerprint string            `json:"implementation_fingerprint,omitempty"`
	Findings                  []string          `json:"findings,omitempty"`
	Evidence                  []Evidence        `json:"evidence,omitempty"`
}

// TaskContract describes a bounded worker assignment inside Directive.Tasks.
type TaskContract struct {
	BoltID             string       `json:"bolt_id"`
	Role               string       `json:"role"`
	Goal               string       `json:"goal"`
	Mode               string       `json:"mode"`
	SandboxPath        string       `json:"sandbox_path,omitempty"`
	TargetFiles        []string     `json:"target_files,omitempty"`
	AcceptanceCriteria []string     `json:"acceptance_criteria,omitempty"`
	Status             WorkerStatus `json:"status,omitempty"`
	Attempt            int          `json:"attempt,omitempty"`
}

type StageFailure struct {
	Stage     Stage     `json:"stage"`
	ContextID string    `json:"context_id,omitempty"`
	Findings  []string  `json:"findings"`
	At        time.Time `json:"at"`
}

type Directive struct {
	Kind         DirectiveKind          `json:"kind"`
	Phase        Phase                  `json:"phase,omitempty"`
	Stage        Stage                  `json:"stage,omitempty"`
	Role         string                 `json:"role,omitempty"`
	Task         string                 `json:"task,omitempty"`
	Tasks        []TaskContract         `json:"tasks,omitempty"`
	EventID      string                 `json:"event_id,omitempty"`
	Fingerprint  string                 `json:"fingerprint,omitempty"`
	Inputs       []string               `json:"inputs,omitempty"`
	Outputs      []string               `json:"outputs,omitempty"`
	Findings     []string               `json:"findings,omitempty"`
	Amendments   []BoltAmendmentSummary `json:"amendments,omitempty"`
	SandboxPath  string                 `json:"sandbox_path,omitempty"`
	CommandHint  string                 `json:"command_hint,omitempty"`
	ReportSchema string                 `json:"report_schema,omitempty"`
}

type Event struct {
	Sequence uint64        `json:"sequence"`
	ID       string        `json:"id"`
	Type     string        `json:"type"`
	At       time.Time     `json:"at"`
	State    WorkflowState `json:"state"`
}

func validScope(scope Scope) bool {
	switch scope {
	case ScopeQuick, ScopeFeature, ScopeDeep:
		return true
	default:
		return false
	}
}

func validDelegationProfile(profile DelegationProfile) bool {
	switch profile {
	case DelegationStandard, DelegationLean:
		return true
	default:
		return false
	}
}

func cleanStrings(values []string) []string {
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			cleaned = append(cleaned, value)
		}
	}
	return cleaned
}

func fingerprint(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("workflow: fingerprint: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

type boltFingerprintInput struct {
	ID                 string            `json:"id"`
	Goal               string            `json:"goal"`
	DomainRule         string            `json:"domain_rule,omitempty"`
	AcceptanceCriteria []string          `json:"acceptance_criteria"`
	EdgeCases          []string          `json:"edge_cases"`
	Dependencies       []string          `json:"dependencies,omitempty"`
	TargetFiles        []string          `json:"target_files"`
	TargetAmendments   []TargetAmendment `json:"target_amendments,omitempty"`
	TestEvidence       []string          `json:"test_evidence"`
	DefinitionOfDone   []string          `json:"definition_of_done"`
}

type specFingerprintInput struct {
	TwoDecisions bool       `json:"two_decisions,omitempty"`
	Intent       string     `json:"intent"`
	Scope        Scope      `json:"scope"`
	Artifacts    []Artifact `json:"artifacts"`
	Bolts        []Bolt     `json:"bolts"`
}

func specFingerprint(state WorkflowState) (string, error) {
	artifacts := append([]Artifact(nil), state.Artifacts...)
	if state.TwoDecisions {
		artifacts = removeArtifacts(artifacts, "operation_summary")
	}
	sort.Slice(artifacts, func(i, j int) bool { return artifacts[i].Key < artifacts[j].Key })
	bolts := make([]Bolt, len(state.Bolts))
	for i, bolt := range state.Bolts {
		targetFiles := bolt.OriginalTargetFiles
		if len(targetFiles) == 0 {
			targetFiles = bolt.TargetFiles
		}
		bolts[i] = Bolt{
			ID: bolt.ID, Goal: bolt.Goal, DomainRule: bolt.DomainRule,
			AcceptanceCriteria: cleanStrings(bolt.AcceptanceCriteria), EdgeCases: cleanStrings(bolt.EdgeCases),
			Dependencies: cleanStrings(bolt.Dependencies), TargetFiles: fingerprintTargetPaths(targetFiles),
			TestEvidence: cleanStrings(bolt.TestEvidence), DefinitionOfDone: cleanStrings(bolt.DefinitionOfDone),
		}
	}
	return fingerprint(specFingerprintInput{TwoDecisions: state.TwoDecisions, Intent: strings.TrimSpace(state.Intent), Scope: state.Scope, Artifacts: artifacts, Bolts: bolts})
}

func boltFingerprint(state WorkflowState, index int) (string, error) {
	if index < 0 || index >= len(state.Bolts) {
		return "", fmt.Errorf("%w: invalid bolt index", ErrInvalidTransition)
	}
	spec, err := specFingerprint(state)
	if err != nil {
		return "", err
	}
	b := state.Bolts[index]
	input := boltFingerprintInput{
		ID: b.ID, Goal: b.Goal, DomainRule: b.DomainRule,
		AcceptanceCriteria: cleanStrings(b.AcceptanceCriteria), EdgeCases: cleanStrings(b.EdgeCases),
		Dependencies: cleanStrings(b.Dependencies), TargetFiles: fingerprintTargetPaths(b.TargetFiles),
		TargetAmendments: b.TargetAmendments,
		TestEvidence:     cleanStrings(b.TestEvidence), DefinitionOfDone: cleanStrings(b.DefinitionOfDone),
	}
	return fingerprint(struct {
		Specification string               `json:"specification"`
		Bolt          boltFingerprintInput `json:"bolt"`
	}{Specification: spec, Bolt: input})
}

// boltPlanFingerprint computes the approved Bolt plan fingerprint.
// In two-decisions mode, non-blocking target amendments preserve the originally
// approved target_files in OriginalTargetFiles so an existing GateBoltPlan
// approval (for example from a workflow that transitioned through GateBoltPlan
// before non-blocking amendments) remains valid while GateBoltResult and
// GateOperation continue to bind cryptographically to the amended TargetFiles
// and TargetAmendments via boltFingerprint.
func boltPlanFingerprint(state WorkflowState, index int) (string, error) {
	if !state.TwoDecisions {
		return boltFingerprint(state, index)
	}
	if index < 0 || index >= len(state.Bolts) {
		return "", fmt.Errorf("%w: invalid bolt index", ErrInvalidTransition)
	}
	spec, err := specFingerprint(state)
	if err != nil {
		return "", err
	}
	b := state.Bolts[index]
	targetFiles := b.OriginalTargetFiles
	if len(targetFiles) == 0 {
		targetFiles = b.TargetFiles
	}
	input := boltFingerprintInput{
		ID: b.ID, Goal: b.Goal, DomainRule: b.DomainRule,
		AcceptanceCriteria: cleanStrings(b.AcceptanceCriteria), EdgeCases: cleanStrings(b.EdgeCases),
		Dependencies: cleanStrings(b.Dependencies), TargetFiles: fingerprintTargetPaths(targetFiles),
		TestEvidence: cleanStrings(b.TestEvidence), DefinitionOfDone: cleanStrings(b.DefinitionOfDone),
	}
	return fingerprint(struct {
		Specification string               `json:"specification"`
		Bolt          boltFingerprintInput `json:"bolt"`
	}{Specification: spec, Bolt: input})
}

func normalizeTargetPath(raw string) (string, error) {
	portable := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	if portable == "" {
		return "", fmt.Errorf("%w: invalid target path %q", ErrInvalidRequest, raw)
	}
	if strings.HasPrefix(portable, "/") {
		return "", fmt.Errorf("%w: invalid target path %q", ErrInvalidRequest, raw)
	}
	if len(portable) >= 2 && ((portable[0] >= 'A' && portable[0] <= 'Z') || (portable[0] >= 'a' && portable[0] <= 'z')) && portable[1] == ':' {
		return "", fmt.Errorf("%w: invalid target path %q", ErrInvalidRequest, raw)
	}
	isDir := false
	switch {
	case strings.HasSuffix(portable, "/**/*"):
		portable = strings.TrimSuffix(portable, "/**/*")
		isDir = true
	case strings.HasSuffix(portable, "/**"):
		portable = strings.TrimSuffix(portable, "/**")
		isDir = true
	case strings.HasSuffix(portable, "/"):
		isDir = true
	}
	if strings.ContainsAny(portable, "*?[]") {
		return "", fmt.Errorf("%w: invalid target path %q: arbitrary globs are not supported", ErrInvalidRequest, raw)
	}
	for _, seg := range strings.Split(portable, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: invalid target path %q", ErrInvalidRequest, raw)
		}
	}
	cleaned := pathpkg.Clean(portable)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("%w: invalid target path %q", ErrInvalidRequest, raw)
	}
	if isReservedTargetPath(cleaned) {
		return "", fmt.Errorf("%w: target path %q is in a reserved path", ErrInvalidRequest, raw)
	}
	if isDir {
		return cleaned + "/", nil
	}
	return cleaned, nil
}

func isReservedTargetPath(cleaned string) bool {
	base := strings.TrimSuffix(cleaned, "/")
	return base == ".git" || strings.HasPrefix(base, ".git/") ||
		base == ".mya" || strings.HasPrefix(base, ".mya/") ||
		base == ".worktrees" || strings.HasPrefix(base, ".worktrees/") ||
		base == ".mya.json" || strings.HasPrefix(base, ".mya.json/")
}

func cleanTargetPaths(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		normalized, err := normalizeTargetPath(value)
		if err != nil {
			continue
		}
		if _, dup := seen[normalized]; dup {
			continue
		}
		seen[normalized] = struct{}{}
		cleaned = append(cleaned, normalized)
	}
	sort.Strings(cleaned)
	return cleaned
}

// fingerprintTargetPaths normalizes target paths for cryptographic
// fingerprinting while preserving legacy persisted paths (such as .mya.json in
// workflows created before reserved-path rejection) so historical event-log
// replay remains backwards compatible.
func fingerprintTargetPaths(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		normalized, err := normalizeTargetPath(value)
		if err != nil {
			fallback := cleanRelativePath(value)
			if fallback == "" || fallback == "." {
				continue
			}
			normalized = fallback
		}
		if _, dup := seen[normalized]; dup {
			continue
		}
		seen[normalized] = struct{}{}
		cleaned = append(cleaned, normalized)
	}
	sort.Strings(cleaned)
	return cleaned
}

func cleanPaths(values []string) []string {
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		value = cleanRelativePath(value)
		if value != "" && value != "." {
			cleaned = append(cleaned, value)
		}
	}
	sort.Strings(cleaned)
	return cleaned
}

func cleanRelativePath(raw string) string {
	return pathpkg.Clean(strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/"))
}
