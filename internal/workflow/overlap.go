package workflow

import (
	"fmt"
	"sort"
	"strings"
)

// TargetOverlap reports overlapping target files or directory prefixes between
// Bolts belonging to two concurrent non-terminal workflows.
type TargetOverlap struct {
	WorkflowID    string   `json:"workflow_id"`
	OtherWorkflow string   `json:"other_workflow"`
	BoltID        string   `json:"bolt_id"`
	OtherBoltID   string   `json:"other_bolt_id"`
	Paths         []string `json:"paths"`
}

// OverlappingWorkflowTargets inspects all non-terminal workflows and returns
// deterministically sorted target-file overlaps between workflowID and every
// other active workflow.
func (e *Engine) OverlappingWorkflowTargets(workflowID string) ([]TargetOverlap, error) {
	if e == nil || e.store == nil || strings.TrimSpace(workflowID) == "" {
		return nil, fmt.Errorf("%w: workflow ID is required", ErrInvalidRequest)
	}
	workflowID = strings.TrimSpace(workflowID)
	states, err := e.store.ListActive()
	if err != nil {
		return nil, err
	}

	var current *WorkflowState
	others := make([]WorkflowState, 0, len(states))
	for i := range states {
		state := states[i]
		if isTerminalStatus(state.Status) {
			continue
		}
		if state.ID == workflowID {
			copyState := state
			current = &copyState
			continue
		}
		others = append(others, state)
	}
	if current == nil || len(others) == 0 {
		return nil, nil
	}

	var overlaps []TargetOverlap
	for _, bolt := range current.Bolts {
		for _, other := range others {
			for _, otherBolt := range other.Bolts {
				shared := findOverlappingTargetPaths(bolt.TargetFiles, otherBolt.TargetFiles)
				if len(shared) == 0 {
					continue
				}
				overlaps = append(overlaps, TargetOverlap{
					WorkflowID:    current.ID,
					OtherWorkflow: other.ID,
					BoltID:        bolt.ID,
					OtherBoltID:   otherBolt.ID,
					Paths:         shared,
				})
			}
		}
	}

	sort.Slice(overlaps, func(i, j int) bool {
		if overlaps[i].OtherWorkflow != overlaps[j].OtherWorkflow {
			return overlaps[i].OtherWorkflow < overlaps[j].OtherWorkflow
		}
		if overlaps[i].BoltID != overlaps[j].BoltID {
			return overlaps[i].BoltID < overlaps[j].BoltID
		}
		return overlaps[i].OtherBoltID < overlaps[j].OtherBoltID
	})
	return overlaps, nil
}

func findOverlappingTargetPaths(left, right []string) []string {
	matched := make(map[string]struct{})
	for _, rawA := range left {
		a := normalizePolicyPath(rawA)
		if a == "" || a == "." {
			continue
		}
		for _, rawB := range right {
			b := normalizePolicyPath(rawB)
			if b == "" || b == "." {
				continue
			}
			if a == b {
				matched[a] = struct{}{}
			} else if strings.HasPrefix(a, b+"/") {
				matched[a] = struct{}{}
			} else if strings.HasPrefix(b, a+"/") {
				matched[b] = struct{}{}
			}
		}
	}
	if len(matched) == 0 {
		return nil
	}
	paths := make([]string, 0, len(matched))
	for p := range matched {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths
}
