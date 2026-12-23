package workflow

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// DependencyStatus is a lightweight read-only snapshot of a dependency workflow.
type DependencyStatus struct {
	ID        string         `json:"id"`
	Status    WorkflowStatus `json:"status"`
	Phase     Phase          `json:"phase"`
	Stage     Stage          `json:"stage"`
	UpdatedAt time.Time      `json:"updated_at"`
	Terminal  bool           `json:"terminal"`
}

// WaitResult summarizes the outcome of waiting on a set of workflow dependencies.
type WaitResult struct {
	Completed    bool               `json:"completed"`
	TimedOut     bool               `json:"timed_out"`
	Dependencies []DependencyStatus `json:"dependencies"`
}

func validateDependencies(store *Store, selfID string, dependsOn []string) ([]string, error) {
	seen := make(map[string]struct{}, len(dependsOn))
	var out []string
	for _, raw := range dependsOn {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if id == selfID {
			return nil, fmt.Errorf("%w: workflow %s cannot depend on itself", ErrCyclicDependency, selfID)
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		// Verify target exists and traverse its full transitive dependency graph for cycles.
		visited := map[string]bool{id: true}
		queue := []string{id}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			state, err := store.Load(cur)
			if err != nil {
				return nil, err
			}
			for _, next := range state.DependsOn {
				next = strings.TrimSpace(next)
				if next == "" {
					continue
				}
				if next == selfID {
					return nil, fmt.Errorf("%w: %s -> %s reaches %s", ErrCyclicDependency, selfID, id, selfID)
				}
				if !visited[next] {
					visited[next] = true
					queue = append(queue, next)
				}
			}
		}
		out = append(out, id)
	}
	return out, nil
}

// DependenciesStatus returns lightweight read-only status for each dependency of workflow id.
func (e *Engine) DependenciesStatus(id string) ([]DependencyStatus, error) {
	state, err := e.store.Load(id)
	if err != nil {
		return nil, err
	}
	out := make([]DependencyStatus, 0, len(state.DependsOn))
	for _, depID := range state.DependsOn {
		dep, err := e.store.Load(depID)
		if err != nil {
			return nil, err
		}
		out = append(out, DependencyStatus{
			ID:        dep.ID,
			Status:    dep.Status,
			Phase:     dep.Phase,
			Stage:     dep.Stage,
			UpdatedAt: dep.UpdatedAt,
			Terminal:  isTerminalStatus(dep.Status),
		})
	}
	return out, nil
}

// WaitDependencies blocks until all given workflow IDs reach a terminal status
// (complete, canceled, or rejected) or until ctx expires.
func (e *Engine) WaitDependencies(ctx context.Context, ids []string, pollInterval time.Duration) (WaitResult, error) {
	cleaned := cleanStrings(ids)
	if len(cleaned) == 0 {
		return WaitResult{}, fmt.Errorf("%w: at least one workflow id is required", ErrInvalidRequest)
	}
	if pollInterval <= 0 {
		pollInterval = 250 * time.Millisecond
	}

	eval := func() ([]DependencyStatus, bool, error) {
		statuses := make([]DependencyStatus, 0, len(cleaned))
		allTerminal := true
		for _, id := range cleaned {
			state, err := e.store.Load(id)
			if err != nil {
				return nil, false, err
			}
			term := isTerminalStatus(state.Status)
			if !term {
				allTerminal = false
			}
			statuses = append(statuses, DependencyStatus{
				ID:        state.ID,
				Status:    state.Status,
				Phase:     state.Phase,
				Stage:     state.Stage,
				UpdatedAt: state.UpdatedAt,
				Terminal:  term,
			})
		}
		return statuses, allTerminal, nil
	}

	statuses, allTerminal, err := eval()
	if err != nil {
		return WaitResult{}, err
	}
	if allTerminal {
		return WaitResult{Completed: true, Dependencies: statuses}, nil
	}

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return WaitResult{Completed: false, TimedOut: true, Dependencies: statuses}, ctx.Err()
		case <-ticker.C:
			statuses, allTerminal, err = eval()
			if err != nil {
				return WaitResult{}, err
			}
			if allTerminal {
				return WaitResult{Completed: true, Dependencies: statuses}, nil
			}
		}
	}
}
