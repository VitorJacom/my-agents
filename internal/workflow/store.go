package workflow

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	workflowDirectory = ".mya/workflows"
	stateFileName     = "state.json"
	eventsFileName    = "events.jsonl"
	lockFileName      = ".workflow.lock"
)

var workflowIDPattern = regexp.MustCompile(`^wf-[a-f0-9]{24}$`)

type Store struct {
	root string
	mu   sync.Mutex
}

func NewStore(repoDir string) (*Store, error) {
	repoDir = strings.TrimSpace(repoDir)
	if repoDir == "" {
		return nil, fmt.Errorf("%w: repository directory is required", ErrInvalidRequest)
	}
	absolute, err := filepath.Abs(repoDir)
	if err != nil {
		return nil, fmt.Errorf("workflow: resolve repository directory: %w", err)
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return nil, fmt.Errorf("workflow: inspect repository directory: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: repository path is not a directory", ErrInvalidRequest)
	}
	return &Store{root: filepath.Join(absolute, filepath.FromSlash(workflowDirectory))}, nil
}

func (s *Store) Commit(state WorkflowState, eventType string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !workflowIDPattern.MatchString(state.ID) {
		return fmt.Errorf("%w: unsafe workflow identifier %q", ErrInvalidRequest, state.ID)
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	dir := filepath.Join(s.root, state.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("workflow: create state directory: %w", err)
	}
	lock, err := acquireWorkflowLock(dir)
	if err != nil {
		return err
	}
	defer lock.Release()
	logPath := filepath.Join(dir, eventsFileName)
	sequence, err := lastSequence(logPath)
	if err != nil {
		return err
	}
	if state.Sequence != sequence {
		return ErrConcurrentUpdate
	}
	state.SchemaVersion = CurrentSchemaVersion
	state.Sequence = sequence + 1
	state.UpdatedAt = at.UTC()
	state.PersistenceWarning = ""
	if err := validateState(state); err != nil {
		return err
	}
	eventID, err := randomID("ev")
	if err != nil {
		return err
	}
	event := Event{Sequence: state.Sequence, ID: eventID, Type: strings.TrimSpace(eventType), At: at.UTC(), State: state}
	if event.Type == "" {
		return fmt.Errorf("%w: event type is required", ErrInvalidRequest)
	}
	if err := appendEvent(logPath, event); err != nil {
		return err
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("workflow: encode state snapshot: %w", err)
	}
	if err := atomicWrite(filepath.Join(dir, stateFileName), append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("%w: workflow %s event %d is durably recorded in events.jsonl; do not retry the transition, read status after the storage issue is fixed: %v", ErrCommittedSnapshot, state.ID, state.Sequence, err)
	}
	return nil
}

// Events reads the validated log without creating a lock file or repairing a snapshot.
func (s *Store) Events(id string) ([]Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !workflowIDPattern.MatchString(id) {
		return nil, fmt.Errorf("%w: invalid workflow identifier", ErrInvalidRequest)
	}
	dir := filepath.Join(s.root, id)
	repo := filepath.Dir(filepath.Dir(s.root))
	for _, path := range []string{repo, filepath.Dir(s.root), s.root, dir} {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrWorkflowNotFound
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, ErrCorruptState
		}
	}
	for _, name := range []string{eventsFileName, stateFileName} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if name == stateFileName && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrCorruptState
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, ErrCorruptState
		}
	}
	events, err := readEvents(filepath.Join(dir, eventsFileName))
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(events) == 0) {
		return nil, ErrCorruptState
	}
	if err != nil {
		return nil, err
	}
	// A snapshot ahead of the log identifies a missing suffix of whole records.
	snapshot, err := s.loadSnapshotFast(id)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if snapshot.Sequence > events[len(events)-1].Sequence {
		return nil, ErrCorruptState
	}
	return events, nil
}

func (s *Store) Load(id string) (WorkflowState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !workflowIDPattern.MatchString(id) {
		return WorkflowState{}, fmt.Errorf("%w: invalid workflow identifier %q", ErrInvalidRequest, id)
	}
	dir := filepath.Join(s.root, id)
	if _, err := os.Stat(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return WorkflowState{}, ErrWorkflowNotFound
		}
		return WorkflowState{}, fmt.Errorf("workflow: inspect state directory: %w", err)
	}
	lock, err := acquireWorkflowReadLock(dir)
	if err != nil {
		return WorkflowState{}, err
	}
	state, needsRepair, _, loadErr := s.readState(dir, id)
	lock.Release()
	if loadErr != nil {
		return WorkflowState{}, loadErr
	}
	if !needsRepair {
		return state, nil
	}
	return s.loadAndRepairSnapshot(dir, id)
}

func (s *Store) loadAndRepairSnapshot(dir, id string) (WorkflowState, error) {
	lock, err := acquireWorkflowLock(dir)
	if err != nil {
		return WorkflowState{}, err
	}
	defer lock.Release()

	state, needsRepair, warning, err := s.readState(dir, id)
	if err != nil || !needsRepair {
		return state, err
	}
	if err := s.writeSnapshot(filepath.Join(dir, stateFileName), state); err != nil {
		state.PersistenceWarning = warning + err.Error()
	}
	return state, nil
}

func (s *Store) readState(dir, id string) (WorkflowState, bool, string, error) {
	logPath := filepath.Join(dir, eventsFileName)
	statePath := filepath.Join(dir, stateFileName)
	latest, err := readEvents(logPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return WorkflowState{}, false, "", ErrWorkflowNotFound
		}
		return WorkflowState{}, false, "", err
	}
	if len(latest) == 0 {
		return WorkflowState{}, false, "", ErrWorkflowNotFound
	}
	stateData, err := os.ReadFile(statePath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return WorkflowState{}, false, "", fmt.Errorf("%w: read snapshot: %v", ErrCorruptState, err)
		}
		state := latest[len(latest)-1].State
		return state, true, "state snapshot recovery failed; events.jsonl remains authoritative: ", nil
	}
	var snapshot WorkflowState
	if err := json.Unmarshal(stateData, &snapshot); err != nil {
		return WorkflowState{}, false, "", fmt.Errorf("%w: invalid state snapshot: %v", ErrCorruptState, err)
	}
	snapshot, snapshotMigrated, err := MigrateState(snapshot)
	if err != nil {
		return WorkflowState{}, false, "", err
	}
	if err := validateState(snapshot); err != nil {
		return WorkflowState{}, false, "", err
	}
	last := latest[len(latest)-1].State
	if snapshot.ID != id || snapshot.Sequence > last.Sequence {
		return WorkflowState{}, false, "", fmt.Errorf("%w: snapshot does not match event log", ErrCorruptState)
	}
	if snapshot.Sequence == last.Sequence {
		if err := validateState(snapshot); err != nil {
			return WorkflowState{}, false, "", err
		}
		left, _ := json.Marshal(snapshot)
		right, _ := json.Marshal(last)
		if !bytes.Equal(left, right) {
			return WorkflowState{}, false, "", fmt.Errorf("%w: snapshot and event log disagree", ErrCorruptState)
		}
		if snapshotMigrated {
			return snapshot, true, "state snapshot migration update failed; events.jsonl remains authoritative: ", nil
		}
		return snapshot, false, "", nil
	}
	// The event log is the write-ahead source of truth. A crash after the event
	// append but before snapshot rename is recovered deterministically here.
	return last, true, "state snapshot recovery failed; events.jsonl remains authoritative: ", nil
}

func (s *Store) List() ([]WorkflowState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []WorkflowState{}, nil
		}
		return nil, fmt.Errorf("workflow: list state directory: %w", err)
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || !workflowIDPattern.MatchString(entry.Name()) {
			continue
		}
		ids = append(ids, entry.Name())
	}
	sort.Strings(ids)
	states := make([]WorkflowState, 0, len(ids))
	for _, id := range ids {
		state, err := s.loadUnlocked(id)
		if err != nil {
			return nil, err
		}
		states = append(states, state)
	}
	return states, nil
}

// ListActive returns all non-terminal workflows (excluding complete, rejected,
// and canceled) sorted by ID. It reads state.json directly to avoid replaying
// historical events.jsonl files on hot paths, falling back to a read-only WAL
// load when a snapshot is missing or fails validation.
func (s *Store) ListActive() ([]WorkflowState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []WorkflowState{}, nil
		}
		return nil, fmt.Errorf("workflow: list state directory: %w", err)
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || !workflowIDPattern.MatchString(entry.Name()) {
			continue
		}
		ids = append(ids, entry.Name())
	}
	sort.Strings(ids)
	states := make([]WorkflowState, 0, len(ids))
	for _, id := range ids {
		state, err := s.loadSnapshotFast(id)
		if err != nil {
			state, err = s.loadReadOnlyUnlocked(id)
			if err != nil {
				return nil, err
			}
		}
		if state.Status.IsTerminal() {
			continue
		}
		states = append(states, state)
	}
	return states, nil
}

func (s *Store) loadSnapshotFast(id string) (WorkflowState, error) {
	if !workflowIDPattern.MatchString(id) {
		return WorkflowState{}, fmt.Errorf("%w: invalid workflow identifier %q", ErrInvalidRequest, id)
	}
	statePath := filepath.Join(s.root, id, stateFileName)
	data, err := os.ReadFile(statePath)
	if err != nil {
		return WorkflowState{}, err
	}
	var snapshot WorkflowState
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return WorkflowState{}, err
	}
	snapshot, _, err = MigrateState(snapshot)
	if err != nil {
		return WorkflowState{}, err
	}
	if err := validateState(snapshot); err != nil {
		return WorkflowState{}, err
	}
	if snapshot.ID != id {
		return WorkflowState{}, fmt.Errorf("%w: snapshot id does not match directory", ErrCorruptState)
	}
	return snapshot, nil
}

// VerifySandboxPath checks that a reported path exists and is registered by Git
// as a worktree belonging to this repository before any codegen directive issues.
func (s *Store) VerifySandboxPath(raw string) error {
	if err := requireSandboxPath(raw); err != nil {
		return err
	}
	raw = cleanRelativePath(raw)
	repoDir := filepath.Dir(filepath.Dir(s.root))
	repoReal, err := filepath.EvalSymlinks(repoDir)
	if err != nil {
		return fmt.Errorf("workflow: resolve repository for sandbox check: %w", err)
	}
	candidate, err := filepath.EvalSymlinks(filepath.Join(repoDir, filepath.FromSlash(raw)))
	if err != nil {
		return fmt.Errorf("%w: sandbox path does not exist: %s", ErrInvalidTransition, raw)
	}
	info, err := os.Stat(candidate)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("%w: sandbox path is not a directory: %s", ErrInvalidTransition, raw)
	}
	relative, err := filepath.Rel(repoReal, candidate)
	if err != nil {
		return fmt.Errorf("workflow: compare sandbox path: %w", err)
	}
	relative = filepath.ToSlash(relative)
	if !strings.HasPrefix(relative, ".worktrees/") || !safeRelativePath(relative) {
		return fmt.Errorf("%w: sandbox resolves outside this repository's .worktrees directory", ErrInvalidTransition)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	inside, err := runGit(ctx, candidate, "rev-parse", "--is-inside-work-tree")
	if err != nil || strings.TrimSpace(inside) != "true" {
		return fmt.Errorf("%w: sandbox is not a Git worktree", ErrInvalidTransition)
	}
	topLevel, err := runGit(ctx, candidate, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("%w: cannot resolve sandbox worktree root", ErrInvalidTransition)
	}
	topLevel, err = filepath.EvalSymlinks(strings.TrimSpace(topLevel))
	if err != nil || topLevel != candidate {
		return fmt.Errorf("%w: sandbox path is not the root of a Git worktree", ErrInvalidTransition)
	}
	worktrees, err := runGit(ctx, repoReal, "worktree", "list", "--porcelain")
	if err != nil {
		return fmt.Errorf("workflow: list registered worktrees: %w", err)
	}
	for _, line := range strings.Split(worktrees, "\n") {
		if !strings.HasPrefix(line, "worktree ") {
			continue
		}
		registered, resolveErr := filepath.EvalSymlinks(strings.TrimPrefix(line, "worktree "))
		if resolveErr == nil && registered == candidate {
			return nil
		}
	}
	return fmt.Errorf("%w: sandbox is not registered as a worktree of this repository", ErrInvalidTransition)
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %s: %w", strings.Join(args, " "), strings.TrimSpace(string(output)), err)
	}
	return string(output), nil
}

func (s *Store) loadUnlocked(id string) (WorkflowState, error) {
	// List holds the store mutex for a consistent directory scan; use an
	// independent store value to avoid recursively locking the same mutex.
	copy := &Store{root: s.root}
	return copy.Load(id)
}

func (s *Store) loadReadOnlyUnlocked(id string) (WorkflowState, error) {
	if !workflowIDPattern.MatchString(id) {
		return WorkflowState{}, fmt.Errorf("%w: invalid workflow identifier %q", ErrInvalidRequest, id)
	}
	dir := filepath.Join(s.root, id)
	if _, err := os.Stat(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return WorkflowState{}, ErrWorkflowNotFound
		}
		return WorkflowState{}, fmt.Errorf("workflow: inspect state directory: %w", err)
	}
	lock, err := acquireWorkflowReadLock(dir)
	if err != nil {
		return WorkflowState{}, err
	}
	defer lock.Release()
	state, _, _, err := s.readState(dir, id)
	if err != nil {
		return WorkflowState{}, err
	}
	return state, nil
}

func (s *Store) writeSnapshot(path string, state WorkflowState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("workflow: encode state snapshot: %w", err)
	}
	return atomicWrite(path, append(data, '\n'), 0o600)
}

func lastSequence(path string) (uint64, error) {
	events, err := readEvents(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	if len(events) == 0 {
		return 0, nil
	}
	return events[len(events)-1].Sequence, nil
}

func readEvents(path string) ([]Event, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	events := make([]Event, 0)
	var expected uint64 = 1
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			if line[len(line)-1] != '\n' {
				return nil, fmt.Errorf("%w: event log has a truncated final record", ErrCorruptState)
			}
			var event Event
			if err := json.Unmarshal(bytes.TrimSpace(line), &event); err != nil {
				return nil, fmt.Errorf("%w: invalid event record: %v", ErrCorruptState, err)
			}
			if event.Sequence != expected || event.ID == "" || event.Type == "" || event.State.Sequence != event.Sequence {
				return nil, fmt.Errorf("%w: event sequence or metadata is invalid", ErrCorruptState)
			}
			if event.State.ID != filepath.Base(filepath.Dir(path)) {
				return nil, fmt.Errorf("%w: event workflow identifier does not match its directory", ErrCorruptState)
			}
			migrated, _, err := MigrateState(event.State)
			if err != nil {
				return nil, err
			}
			event.State = migrated
			if err := validateState(event.State); err != nil {
				return nil, err
			}
			events = append(events, event)
			expected++
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, fmt.Errorf("workflow: read event log: %w", readErr)
		}
	}
	return events, nil
}

func appendEvent(path string, event Event) error {
	data, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("workflow: encode event: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("workflow: open event log: %w", err)
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return fmt.Errorf("workflow: inspect event log before append: %w", err)
	}
	data = append(data, '\n')
	n, err := file.Write(data)
	if err != nil {
		_ = file.Truncate(before.Size())
		return fmt.Errorf("workflow: append event: %w", err)
	}
	if n != len(data) {
		_ = file.Truncate(before.Size())
		return fmt.Errorf("workflow: append event: short write (%d of %d bytes)", n, len(data))
	}
	if err := file.Sync(); err != nil {
		_ = file.Truncate(before.Size())
		_ = file.Sync()
		return fmt.Errorf("workflow: sync event log: %w", err)
	}
	return nil
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".state-*")
	if err != nil {
		return fmt.Errorf("workflow: create temporary state file: %w", err)
	}
	tempPath := file.Name()
	defer os.Remove(tempPath)
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return fmt.Errorf("workflow: set temporary file mode: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return fmt.Errorf("workflow: write temporary state file: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("workflow: sync temporary state file: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("workflow: close temporary state file: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("workflow: replace state snapshot: %w", err)
	}
	return nil
}

func validateState(state WorkflowState) error {
	if state.SchemaVersion != CurrentSchemaVersion {
		return fmt.Errorf("%w: got %d, want %d", ErrUnsupportedSchema, state.SchemaVersion, CurrentSchemaVersion)
	}
	if !workflowIDPattern.MatchString(state.ID) || strings.TrimSpace(state.Intent) == "" || !validScope(state.Scope) || state.Stage == "" || state.Phase == "" || state.Status == "" {
		return fmt.Errorf("%w: required workflow fields are missing", ErrCorruptState)
	}
	if state.Status == StatusAwaitingApproval && state.PendingApproval == nil {
		return fmt.Errorf("%w: approval status has no pending approval", ErrCorruptState)
	}
	if state.PendingApproval != nil && (state.Status != StatusAwaitingApproval || state.PendingApproval.EventID == "" || !validSHA256(state.PendingApproval.Fingerprint)) {
		return fmt.Errorf("%w: pending approval is malformed", ErrCorruptState)
	}
	if !validPhase(state.Phase) || !validStage(state.Stage) || !validStatus(state.Status) {
		return fmt.Errorf("%w: unknown lifecycle value", ErrCorruptState)
	}
	if state.TwoDecisions {
		if err := validateTwoDecisions(state); err != nil {
			return err
		}
	}
	if state.PendingApproval != nil {
		current, err := gateFingerprint(state, state.PendingApproval.Gate)
		if err != nil || current != state.PendingApproval.Fingerprint {
			return fmt.Errorf("%w: pending approval fingerprint is stale", ErrCorruptState)
		}
	}
	if state.BoltIndex < 0 || state.BoltIndex > len(state.Bolts) {
		return fmt.Errorf("%w: Bolt index is out of range", ErrCorruptState)
	}
	if len(state.Bolts) == 0 {
		if len(state.ExecutionWaves) != 0 {
			return fmt.Errorf("%w: execution waves exist without Bolts", ErrCorruptState)
		}
	} else if len(state.ExecutionWaves) > 0 {
		waves, err := buildExecutionWaves(state.Bolts, defaultMaxConcurrentBolts, true)
		if err != nil || !equalExecutionWaves(waves, state.ExecutionWaves) {
			return fmt.Errorf("%w: execution wave plan is invalid", ErrCorruptState)
		}
	}
	if state.Stage == StageImplement && (!hasApprovedPlan(state) || !validSandbox(state)) {
		return fmt.Errorf("%w: implementation stage lacks valid approvals or sandbox", ErrCorruptState)
	}
	if state.Stage == StageVerify || state.Stage == StageReview {
		bolt := currentBolt(state)
		if bolt == nil || !validSHA256(bolt.ImplementationFingerprint) {
			return fmt.Errorf("%w: verification or review stage lacks an implementation fingerprint", ErrCorruptState)
		}
	}
	for _, evidence := range state.Evidence {
		trusted := evidence.VerificationStatus == "verified" && evidence.Gate == "contract-integration" && strings.TrimSpace(evidence.Commit) != ""
		reported := evidence.VerificationStatus == "reported_unverified" && strings.TrimSpace(evidence.Commit) == ""
		if evidence.BoltID == "" || (!reported && !trusted) || !validSHA256(evidence.Fingerprint) {
			return fmt.Errorf("%w: evidence is malformed or incorrectly marked as trusted", ErrCorruptState)
		}
		if trusted && len(evidence.Checks) == 0 {
			return fmt.Errorf("%w: verified gate evidence has no checks", ErrCorruptState)
		}
		for _, check := range evidence.Checks {
			if strings.TrimSpace(check.Command) == "" {
				return fmt.Errorf("%w: evidence has an unnamed check", ErrCorruptState)
			}
		}
		for _, value := range []*float64{evidence.Coverage, evidence.MinimumCoverage} {
			if value != nil && (math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 || *value > 100) {
				return fmt.Errorf("%w: evidence coverage is invalid", ErrCorruptState)
			}
		}
	}
	seen := make(map[string]struct{}, len(state.ExecutionContexts))
	for _, execution := range state.ExecutionContexts {
		if execution.ContextID == "" || execution.Role != roleForStage(stageForRole(execution.Role)) {
			return fmt.Errorf("%w: invalid execution context", ErrCorruptState)
		}
		if _, ok := seen[execution.ContextID]; ok {
			return ErrDuplicateContext
		}
		seen[execution.ContextID] = struct{}{}
	}
	if err := validateWorkers(state); err != nil {
		return err
	}
	return nil
}

func stageForRole(role string) Stage {
	switch role {
	case "implementer":
		return StageImplement
	case "quality-engineer":
		return StageVerify
	case "reviewer":
		return StageReview
	default:
		return ""
	}
}

func validPhase(phase Phase) bool {
	switch phase {
	case PhaseInitialization, PhaseIdeation, PhaseInception, PhaseConstruction, PhaseOperation:
		return true
	default:
		return false
	}
}

func validStage(stage Stage) bool {
	switch stage {
	case StageInitialize, StageIdeate, StageSpecify, StageApproveBolt, StagePrepareSandbox, StageImplement, StageVerify, StageReview, StageOperationSummary:
		return true
	default:
		return false
	}
}

func validStatus(status WorkflowStatus) bool {
	switch status {
	case StatusActive, StatusAwaitingApproval, StatusBlocked, StatusComplete, StatusRejected, StatusCanceled:
		return true
	default:
		return false
	}
}
