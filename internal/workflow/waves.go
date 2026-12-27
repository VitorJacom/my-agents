package workflow

import (
	"fmt"
	"strings"
)

const defaultMaxConcurrentBolts = 2

// BuildExecutionWaves returns a stable topological schedule for the supplied
// Bolts. A wave contains only ready Bolts with disjoint target-file boundaries.
// Conflicting or dependent work is placed in a later wave.
func BuildExecutionWaves(bolts []Bolt, maxConcurrent int) ([][]string, error) {
	return buildExecutionWaves(bolts, maxConcurrent, false)
}

func buildExecutionWaves(bolts []Bolt, maxConcurrent int, allowLegacyReserved bool) ([][]string, error) {
	if len(bolts) == 0 {
		return nil, fmt.Errorf("%w: execution wave requires at least one Bolt", ErrInvalidRequest)
	}
	if maxConcurrent < 0 {
		return nil, fmt.Errorf("%w: max concurrent Bolts cannot be negative", ErrInvalidRequest)
	}
	if maxConcurrent == 0 {
		maxConcurrent = defaultMaxConcurrentBolts
	}

	ids := make(map[string]int, len(bolts))
	targets := make([][]string, len(bolts))
	for i, bolt := range bolts {
		id := strings.TrimSpace(bolt.ID)
		if id == "" {
			return nil, fmt.Errorf("%w: Bolt at index %d has an empty ID", ErrInvalidRequest, i)
		}
		if _, exists := ids[id]; exists {
			return nil, fmt.Errorf("%w: duplicate Bolt ID %q", ErrInvalidRequest, id)
		}
		ids[id] = i

		normalized := make([]string, 0, len(bolt.TargetFiles))
		for _, rawTarget := range bolt.TargetFiles {
			if strings.TrimSpace(rawTarget) == "" {
				continue
			}
			target, err := normalizeTargetPath(rawTarget)
			if err != nil {
				if allowLegacyReserved && safeRelativePath(rawTarget) {
					fallback := cleanRelativePath(rawTarget)
					if isReservedTargetPath(fallback) {
						normalized = append(normalized, fallback)
						continue
					}
				}
				return nil, fmt.Errorf("%w: Bolt %q has unsafe target file %q", ErrInvalidRequest, id, rawTarget)
			}
			normalized = append(normalized, target)
		}
		cleaned := fingerprintTargetPaths(normalized)
		if len(cleaned) == 0 {
			return nil, fmt.Errorf("%w: Bolt %q requires at least one target file", ErrInvalidRequest, id)
		}
		targets[i] = cleaned
	}

	dependencies := make([][]int, len(bolts))
	for i, bolt := range bolts {
		seen := make(map[int]struct{}, len(bolt.Dependencies))
		for _, rawDependency := range bolt.Dependencies {
			dependency := strings.TrimSpace(rawDependency)
			dependencyIndex, exists := ids[dependency]
			if dependency == "" || !exists {
				return nil, fmt.Errorf("%w: Bolt %q depends on unknown Bolt %q", ErrInvalidRequest, strings.TrimSpace(bolt.ID), dependency)
			}
			if dependencyIndex == i {
				return nil, fmt.Errorf("%w: Bolt %q cannot depend on itself", ErrInvalidRequest, dependency)
			}
			if _, exists := seen[dependencyIndex]; !exists {
				dependencies[i] = append(dependencies[i], dependencyIndex)
				seen[dependencyIndex] = struct{}{}
			}
		}
	}

	completed := make([]bool, len(bolts))
	remaining := len(bolts)
	waves := make([][]string, 0, len(bolts))
	for remaining > 0 {
		ready := make([]int, 0, remaining)
		for i := range bolts {
			if completed[i] || !dependenciesComplete(dependencies[i], completed) {
				continue
			}
			ready = append(ready, i)
		}
		if len(ready) == 0 {
			return nil, fmt.Errorf("%w: Bolt dependencies contain a cycle", ErrInvalidRequest)
		}

		wave := make([]int, 0, maxConcurrent)
		for _, candidate := range ready {
			if len(wave) >= maxConcurrent {
				break
			}
			conflicts := false
			for _, selected := range wave {
				if targetSetsOverlap(targets[candidate], targets[selected]) {
					conflicts = true
					break
				}
			}
			if !conflicts {
				wave = append(wave, candidate)
			}
		}
		if len(wave) == 0 {
			return nil, fmt.Errorf("%w: no conflict-free Bolt can be scheduled", ErrInvalidRequest)
		}

		idsInWave := make([]string, 0, len(wave))
		for _, index := range wave {
			idsInWave = append(idsInWave, strings.TrimSpace(bolts[index].ID))
			completed[index] = true
			remaining--
		}
		waves = append(waves, idsInWave)
	}
	return waves, nil
}

func dependenciesComplete(dependencies []int, completed []bool) bool {
	for _, dependency := range dependencies {
		if !completed[dependency] {
			return false
		}
	}
	return true
}

func targetSetsOverlap(left, right []string) bool {
	for _, leftPath := range left {
		for _, rightPath := range right {
			if pathsOverlap(leftPath, rightPath) {
				return true
			}
		}
	}
	return false
}

func pathsOverlap(left, right string) bool {
	left = cleanRelativePath(left)
	right = cleanRelativePath(right)
	return left == right || strings.HasPrefix(left, right+"/") || strings.HasPrefix(right, left+"/")
}

func equalExecutionWaves(left, right [][]string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if len(left[i]) != len(right[i]) {
			return false
		}
		for j := range left[i] {
			if left[i][j] != right[i][j] {
				return false
			}
		}
	}
	return true
}
