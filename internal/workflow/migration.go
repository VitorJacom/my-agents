package workflow

import (
	"fmt"
	"strings"
	"time"
)

// MigrateState upgrades persisted workflow states from older supported schema
// versions to CurrentSchemaVersion deterministically and idempotently.
// Unknown or future schema versions fail closed with ErrUnsupportedSchema.
func MigrateState(state WorkflowState) (WorkflowState, bool, error) {
	if state.SchemaVersion < MinSupportedSchemaVersion || state.SchemaVersion > CurrentSchemaVersion {
		return WorkflowState{}, false, fmt.Errorf("%w: got %d, supported [%d..%d]", ErrUnsupportedSchema, state.SchemaVersion, MinSupportedSchemaVersion, CurrentSchemaVersion)
	}
	if state.SchemaVersion == CurrentSchemaVersion {
		return state, false, nil
	}

	migrated := state
	for migrated.SchemaVersion < CurrentSchemaVersion {
		switch migrated.SchemaVersion {
		case 1:
			migrated = migrateV1ToV2(migrated)
		default:
			return WorkflowState{}, false, fmt.Errorf("%w: no migration path from version %d", ErrUnsupportedSchema, migrated.SchemaVersion)
		}
	}
	return migrated, true, nil
}

func migrateV1ToV2(state WorkflowState) WorkflowState {
	if len(state.Bolts) > 0 && len(state.Workers) == 0 {
		workers := make([]WorkerRecord, 0, len(state.Bolts))
		for i, bolt := range state.Bolts {
			rec := WorkerRecord{
				BoltID:      bolt.ID,
				Role:        "implementer",
				SandboxPath: bolt.SandboxPath,
				Status:      WorkerPending,
				UpdatedAt:   state.UpdatedAt,
			}
			for _, ctx := range state.ExecutionContexts {
				if ctx.BoltID == bolt.ID && ctx.Role == "implementer" {
					rec.ContextID = ctx.ContextID
					rec.Attempt++
				}
			}
			switch {
			case i < state.BoltIndex || state.Phase == PhaseOperation || state.Status == StatusComplete:
				rec.Status = WorkerReported
				if rec.Attempt == 0 {
					rec.Attempt = 1
				}
			case i == state.BoltIndex:
				switch state.Stage {
				case StageImplement:
					rec.Status = WorkerActive
					if rec.Attempt == 0 {
						rec.Attempt = 1
					}
				case StageVerify, StageReview:
					rec.Status = WorkerReported
					if rec.Attempt == 0 {
						rec.Attempt = 1
					}
				}
			}
			workers = append(workers, rec)
		}
		state.Workers = workers
	}
	state.SchemaVersion = 2
	return state
}

func validWorkerStatus(status WorkerStatus) bool {
	switch status {
	case WorkerPending, WorkerActive, WorkerReported, WorkerFailed:
		return true
	default:
		return false
	}
}

func validateWorkers(state WorkflowState) error {
	if len(state.Workers) == 0 {
		return nil
	}
	bolts := make(map[string]struct{}, len(state.Bolts))
	for _, bolt := range state.Bolts {
		bolts[bolt.ID] = struct{}{}
	}
	seen := make(map[string]struct{}, len(state.Workers))
	for _, worker := range state.Workers {
		id := strings.TrimSpace(worker.BoltID)
		if id == "" {
			return fmt.Errorf("%w: worker record is missing bolt_id", ErrCorruptState)
		}
		if _, exists := bolts[id]; !exists {
			return fmt.Errorf("%w: worker record references unknown Bolt %q", ErrCorruptState, id)
		}
		if _, dup := seen[id]; dup {
			return fmt.Errorf("%w: duplicate worker record for Bolt %q", ErrCorruptState, id)
		}
		seen[id] = struct{}{}
		if !validWorkerStatus(worker.Status) {
			return fmt.Errorf("%w: invalid worker status %q for Bolt %q", ErrCorruptState, worker.Status, id)
		}
		if worker.Attempt < 0 {
			return fmt.Errorf("%w: negative worker attempt for Bolt %q", ErrCorruptState, id)
		}
	}
	return nil
}

func isConstructionStage(stage Stage) bool {
	switch stage {
	case StagePrepareSandbox, StageImplement, StageVerify, StageReview:
		return true
	default:
		return false
	}
}

func validateReportBoltID(state WorkflowState, result StageResult) error {
	reported := strings.TrimSpace(result.BoltID)
	if reported == "" {
		return nil
	}
	if !isConstructionStage(state.Stage) {
		return fmt.Errorf("%w: bolt_id %q is only valid during Construction stages", ErrInvalidRequest, reported)
	}
	bolt := currentBolt(state)
	if bolt == nil || reported != bolt.ID {
		expected := ""
		if bolt != nil {
			expected = bolt.ID
		}
		return fmt.Errorf("%w: report bolt_id %q does not match active Bolt %q", ErrInvalidRequest, reported, expected)
	}
	return nil
}

func initWorkers(bolts []Bolt, at time.Time) []WorkerRecord {
	workers := make([]WorkerRecord, 0, len(bolts))
	for _, bolt := range bolts {
		workers = append(workers, WorkerRecord{
			BoltID:    bolt.ID,
			Role:      "implementer",
			Status:    WorkerPending,
			UpdatedAt: at,
		})
	}
	return workers
}

func setWorkerState(state *WorkflowState, boltID, role, contextID, sandboxPath string, status WorkerStatus, incrementAttempt bool, at time.Time) {
	boltID = strings.TrimSpace(boltID)
	if boltID == "" {
		return
	}
	for i := range state.Workers {
		if state.Workers[i].BoltID == boltID {
			if role != "" {
				state.Workers[i].Role = role
			}
			if strings.TrimSpace(contextID) != "" {
				state.Workers[i].ContextID = strings.TrimSpace(contextID)
			}
			if strings.TrimSpace(sandboxPath) != "" {
				state.Workers[i].SandboxPath = strings.TrimSpace(sandboxPath)
			}
			state.Workers[i].Status = status
			if incrementAttempt {
				state.Workers[i].Attempt++
			} else if state.Workers[i].Attempt == 0 && (status == WorkerActive || status == WorkerReported || status == WorkerFailed) {
				state.Workers[i].Attempt = 1
			}
			state.Workers[i].UpdatedAt = at
			return
		}
	}
	attempt := 0
	if incrementAttempt || status == WorkerActive || status == WorkerReported || status == WorkerFailed {
		attempt = 1
	}
	state.Workers = append(state.Workers, WorkerRecord{
		BoltID:      boltID,
		Role:        role,
		ContextID:   strings.TrimSpace(contextID),
		SandboxPath: strings.TrimSpace(sandboxPath),
		Status:      status,
		Attempt:     attempt,
		UpdatedAt:   at,
	})
}
