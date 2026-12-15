package workflow

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMigrateStateV1ToV2AndIdempotency(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	v1 := WorkflowState{
		SchemaVersion: 1,
		Sequence:      4,
		ID:            "wf-0123456789abcdef01234567",
		Intent:        "migrate v1 workflow",
		Scope:         ScopeFeature,
		Phase:         PhaseConstruction,
		Stage:         StageImplement,
		Status:        StatusActive,
		BoltIndex:     1,
		Bolts: []Bolt{
			{ID: "bolt-1", Goal: "first", TargetFiles: []string{"a.go"}, SandboxPath: ".worktrees/b1"},
			{ID: "bolt-2", Goal: "second", TargetFiles: []string{"b.go"}, SandboxPath: ".worktrees/b2"},
			{ID: "bolt-3", Goal: "third", TargetFiles: []string{"c.go"}},
		},
		ExecutionContexts: []ExecutionContext{
			{BoltID: "bolt-1", Role: "implementer", ContextID: "ctx-b1"},
			{BoltID: "bolt-2", Role: "implementer", ContextID: "ctx-b2"},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}

	v2, migrated, err := MigrateState(v1)
	if err != nil {
		t.Fatalf("MigrateState(v1) error = %v", err)
	}
	if !migrated || v2.SchemaVersion != CurrentSchemaVersion {
		t.Fatalf("MigrateState(v1) migrated=%v version=%d", migrated, v2.SchemaVersion)
	}
	if len(v2.Workers) != 3 {
		t.Fatalf("expected 3 worker records, got %+v", v2.Workers)
	}
	if v2.Workers[0].Status != WorkerReported || v2.Workers[0].ContextID != "ctx-b1" {
		t.Fatalf("bolt-1 worker = %+v, want reported/ctx-b1", v2.Workers[0])
	}
	if v2.Workers[1].Status != WorkerActive || v2.Workers[1].ContextID != "ctx-b2" || v2.Workers[1].Attempt != 1 {
		t.Fatalf("bolt-2 worker = %+v, want active/ctx-b2/attempt=1", v2.Workers[1])
	}
	if v2.Workers[2].Status != WorkerPending || v2.Workers[2].Attempt != 0 {
		t.Fatalf("bolt-3 worker = %+v, want pending/attempt=0", v2.Workers[2])
	}

	// Idempotent when already at CurrentSchemaVersion.
	again, migrated, err := MigrateState(v2)
	if err != nil || migrated || again.SchemaVersion != CurrentSchemaVersion {
		t.Fatalf("second MigrateState = migrated=%v version=%d err=%v", migrated, again.SchemaVersion, err)
	}

	// Unsupported versions fail closed.
	for _, badVer := range []int{-1, 0, CurrentSchemaVersion + 1, 99} {
		bad := v1
		bad.SchemaVersion = badVer
		if _, _, err := MigrateState(bad); !errors.Is(err, ErrUnsupportedSchema) {
			t.Errorf("version %d: err = %v, want ErrUnsupportedSchema", badVer, err)
		}
	}
}

func TestStoreLoadsAndMigratesPersistedV1WorkflowOnDisk(t *testing.T) {
	root, engine := newWorkflowTestEngine(t)
	now := time.Now().UTC().Truncate(time.Second)
	state, _, err := engine.Start(StartRequest{Intent: "upgrade v1 on disk", Scope: ScopeQuick}, now)
	if err != nil {
		t.Fatal(err)
	}

	// Downgrade persisted snapshot and WAL record to schema_version 1 to simulate
	// an existing workflow written by an older aidd binary.
	dir := filepath.Join(root, workflowDirectory, state.ID)
	v1State := state
	v1State.SchemaVersion = 1
	v1State.Workers = nil

	snapBytes, err := json.MarshalIndent(v1State, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, stateFileName), append(snapBytes, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	evBytes, err := json.Marshal(Event{
		Sequence: 1,
		ID:       "ev-v1-init",
		Type:     "workflow_started",
		At:       now,
		State:    v1State,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, eventsFileName), append(evBytes, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := reopened.State(state.ID)
	if err != nil {
		t.Fatalf("Load migrated v1 workflow error = %v", err)
	}
	if loaded.SchemaVersion != CurrentSchemaVersion {
		t.Fatalf("loaded schema_version = %d, want %d", loaded.SchemaVersion, CurrentSchemaVersion)
	}

	// Continuing transitions writes v2 events seamlessly.
	if _, err := reopened.Report(state.ID, StageResult{Stage: StageInitialize, Outcome: ResultComplete}, now.Add(time.Second)); err != nil {
		t.Fatalf("Report after v1->v2 migration error = %v", err)
	}
	after, err := reopened.State(state.ID)
	if err != nil || after.Stage != StageSpecify || after.SchemaVersion != CurrentSchemaVersion {
		t.Fatalf("post-migration state = %+v err=%v", after, err)
	}
}

func TestValidateWorkersRejectsMalformedRecords(t *testing.T) {
	base := WorkflowState{
		Bolts: []Bolt{{ID: "bolt-1"}},
	}
	cases := []struct {
		name    string
		workers []WorkerRecord
	}{
		{name: "empty bolt_id", workers: []WorkerRecord{{BoltID: "", Status: WorkerPending}}},
		{name: "unknown bolt_id", workers: []WorkerRecord{{BoltID: "bolt-99", Status: WorkerPending}}},
		{name: "duplicate bolt_id", workers: []WorkerRecord{{BoltID: "bolt-1", Status: WorkerPending}, {BoltID: "bolt-1", Status: WorkerActive}}},
		{name: "invalid status", workers: []WorkerRecord{{BoltID: "bolt-1", Status: WorkerStatus("bogus")}}},
		{name: "negative attempt", workers: []WorkerRecord{{BoltID: "bolt-1", Status: WorkerFailed, Attempt: -1}}},
	}
	for _, tc := range cases {
		st := base
		st.Workers = tc.workers
		if err := validateWorkers(st); !errors.Is(err, ErrCorruptState) {
			t.Errorf("%s: err = %v, want ErrCorruptState", tc.name, err)
		}
	}
}

func TestReportValidatesBoltIDAndTracksWorkerLifecycle(t *testing.T) {
	_, engine, state := startAtVerifyStage(t)

	// After startAtVerifyStage, bolt-1 implementer should be recorded as WorkerReported.
	st, err := engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Workers) != 1 || st.Workers[0].BoltID != "bolt-1" || st.Workers[0].Status != WorkerReported || st.Workers[0].Attempt < 1 {
		t.Fatalf("unexpected worker state at verify: %+v", st.Workers)
	}

	// Wrong bolt_id is rejected without mutating state.
	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageVerify,
		BoltID:    "bolt-wrong",
		Outcome:   ResultFailed,
		ContextID: "ctx-wrong-bolt",
		Findings:  []string{"mismatch"},
	}, time.Now()); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("wrong bolt_id err = %v, want ErrInvalidRequest", err)
	}

	// Correct bolt_id with ResultFailed transitions worker to WorkerFailed and returns to StageImplement.
	if _, err := engine.Report(state.ID, StageResult{
		Stage:     StageVerify,
		BoltID:    "bolt-1",
		Outcome:   ResultFailed,
		ContextID: "ctx-qa-fail",
		Findings:  []string{"edge case failed"},
	}, time.Now()); err != nil {
		t.Fatalf("Report(failed) error = %v", err)
	}
	failedState, err := engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if failedState.Stage != StageImplement || failedState.Workers[0].Status != WorkerFailed {
		t.Fatalf("after failed verify: stage=%q worker=%+v", failedState.Stage, failedState.Workers[0])
	}
}
