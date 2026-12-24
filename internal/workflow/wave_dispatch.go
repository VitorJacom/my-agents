package workflow

import (
	"fmt"
	"strings"
)

// activeWaveBoltIndices returns the indices in state.Bolts belonging to the
// execution wave that contains state.BoltIndex. Falls back to [state.BoltIndex]
// when waves are not populated or only one Bolt is in the wave.
func activeWaveBoltIndices(state WorkflowState) []int {
	if state.BoltIndex < 0 || state.BoltIndex >= len(state.Bolts) {
		return nil
	}
	currentID := state.Bolts[state.BoltIndex].ID
	byID := make(map[string]int, len(state.Bolts))
	for i, bolt := range state.Bolts {
		byID[bolt.ID] = i
	}
	for _, wave := range state.ExecutionWaves {
		containsCurrent := false
		for _, id := range wave {
			if id == currentID {
				containsCurrent = true
				break
			}
		}
		if !containsCurrent {
			continue
		}
		indices := make([]int, 0, len(wave))
		for _, id := range wave {
			if idx, ok := byID[id]; ok {
				indices = append(indices, idx)
			}
		}
		if len(indices) > 0 {
			return indices
		}
	}
	return []int{state.BoltIndex}
}

func isMultiBoltWave(state WorkflowState) bool {
	return len(activeWaveBoltIndices(state)) > 1
}

func resolveWaveTargetBoltIndex(state WorkflowState, reportedBoltID string) (int, error) {
	waveIndices := activeWaveBoltIndices(state)
	if len(waveIndices) == 0 {
		return -1, fmt.Errorf("%w: no active Bolt in workflow", ErrInvalidTransition)
	}
	reported := strings.TrimSpace(reportedBoltID)
	if len(waveIndices) == 1 {
		idx := waveIndices[0]
		if reported != "" && reported != state.Bolts[idx].ID {
			return -1, fmt.Errorf("%w: report bolt_id %q does not match active Bolt %q", ErrInvalidRequest, reported, state.Bolts[idx].ID)
		}
		return idx, nil
	}
	if reported == "" {
		return -1, fmt.Errorf("%w: bolt_id is required when reporting inside a multi-Bolt wave", ErrInvalidRequest)
	}
	for _, idx := range waveIndices {
		if state.Bolts[idx].ID == reported {
			return idx, nil
		}
	}
	return -1, fmt.Errorf("%w: report bolt_id %q is not part of the active execution wave", ErrInvalidRequest, reported)
}

func workerRecordFor(state WorkflowState, boltID string) (WorkerRecord, bool) {
	for _, worker := range state.Workers {
		if worker.BoltID == boltID {
			return worker, true
		}
	}
	return WorkerRecord{}, false
}

func waveAllSandboxesReady(state WorkflowState) bool {
	indices := activeWaveBoltIndices(state)
	if len(indices) == 0 {
		return false
	}
	for _, idx := range indices {
		bolt := state.Bolts[idx]
		if strings.TrimSpace(bolt.SandboxPath) == "" || strings.TrimSpace(bolt.BaseCommit) == "" {
			return false
		}
	}
	return true
}

func waveAllImplemented(state WorkflowState) bool {
	indices := activeWaveBoltIndices(state)
	if len(indices) == 0 {
		return false
	}
	for _, idx := range indices {
		bolt := state.Bolts[idx]
		worker, ok := workerRecordFor(state, bolt.ID)
		if !ok || worker.Status != WorkerReported || !validSHA256(bolt.ImplementationFingerprint) {
			return false
		}
	}
	return true
}

func waveAllVerified(state WorkflowState) bool {
	indices := activeWaveBoltIndices(state)
	if len(indices) == 0 {
		return false
	}
	for _, idx := range indices {
		bolt := state.Bolts[idx]
		worker, ok := workerRecordFor(state, bolt.ID)
		if !ok || worker.Role != "quality-engineer" || worker.Status != WorkerReported || !hasReportedPassingEvidenceForBolt(state, idx) {
			return false
		}
	}
	return true
}

func buildWaveVerifyTasks(state WorkflowState) []TaskContract {
	indices := activeWaveBoltIndices(state)
	tasks := make([]TaskContract, 0, len(indices))
	for _, idx := range indices {
		bolt := state.Bolts[idx]
		worker, ok := workerRecordFor(state, bolt.ID)
		if ok && worker.Role == "quality-engineer" && worker.Status == WorkerReported && hasReportedPassingEvidenceForBolt(state, idx) {
			continue
		}
		status := WorkerActive
		attempt := 1
		if ok && worker.Role == "quality-engineer" {
			status = worker.Status
			if worker.Attempt > 0 {
				attempt = worker.Attempt
			}
		}
		tasks = append(tasks, TaskContract{
			BoltID:             bolt.ID,
			Role:               "quality-engineer",
			Goal:               bolt.Goal,
			Mode:               "verify",
			SandboxPath:        bolt.SandboxPath,
			TargetFiles:        append([]string(nil), bolt.TargetFiles...),
			AcceptanceCriteria: append([]string(nil), bolt.AcceptanceCriteria...),
			Status:             status,
			Attempt:            attempt,
		})
	}
	return tasks
}

func buildWaveImplementTasks(state WorkflowState) []TaskContract {
	indices := activeWaveBoltIndices(state)
	tasks := make([]TaskContract, 0, len(indices))
	for _, idx := range indices {
		bolt := state.Bolts[idx]
		worker, ok := workerRecordFor(state, bolt.ID)
		if ok && worker.Status == WorkerReported && validSHA256(bolt.ImplementationFingerprint) {
			// Skip already-completed Bolts so retries/restarts only re-run incomplete work.
			continue
		}
		status := WorkerActive
		attempt := 1
		if ok {
			status = worker.Status
			if worker.Attempt > 0 {
				attempt = worker.Attempt
			}
		}
		tasks = append(tasks, TaskContract{
			BoltID:             bolt.ID,
			Role:               "implementer",
			Goal:               bolt.Goal,
			Mode:               "write",
			SandboxPath:        bolt.SandboxPath,
			TargetFiles:        append([]string(nil), bolt.TargetFiles...),
			AcceptanceCriteria: append([]string(nil), bolt.AcceptanceCriteria...),
			Status:             status,
			Attempt:            attempt,
		})
	}
	return tasks
}

func buildWaveSandboxTasks(state WorkflowState) []TaskContract {
	indices := activeWaveBoltIndices(state)
	tasks := make([]TaskContract, 0, len(indices))
	for _, idx := range indices {
		bolt := state.Bolts[idx]
		if strings.TrimSpace(bolt.SandboxPath) != "" && strings.TrimSpace(bolt.BaseCommit) != "" {
			continue
		}
		tasks = append(tasks, TaskContract{
			BoltID:      bolt.ID,
			Role:        "orchestrator",
			Goal:        bolt.Goal,
			Mode:        "prepare-sandbox",
			TargetFiles: append([]string(nil), bolt.TargetFiles...),
			Status:      WorkerPending,
		})
	}
	return tasks
}
