package workflow

import (
	"reflect"
	"testing"
)

func TestBuildExecutionWavesGroupsIndependentBoltsInStableOrder(t *testing.T) {
	bolts := []Bolt{
		{ID: "one", TargetFiles: []string{"internal/one.go"}},
		{ID: "two", TargetFiles: []string{"internal/two.go"}},
		{ID: "three", TargetFiles: []string{"internal/three.go"}},
	}
	waves, err := BuildExecutionWaves(bolts, 2)
	if err != nil {
		t.Fatalf("BuildExecutionWaves() error = %v", err)
	}
	want := [][]string{{"one", "two"}, {"three"}}
	if !reflect.DeepEqual(waves, want) {
		t.Fatalf("waves = %#v, want %#v", waves, want)
	}
}

func TestBuildExecutionWavesSerializesOverlappingPaths(t *testing.T) {
	bolts := []Bolt{
		{ID: "file-owner", TargetFiles: []string{"internal/pkg"}},
		{ID: "child-owner", TargetFiles: []string{"internal/pkg/file.go"}},
		{ID: "other", TargetFiles: []string{"README.md"}},
	}
	waves, err := BuildExecutionWaves(bolts, 3)
	if err != nil {
		t.Fatalf("BuildExecutionWaves() error = %v", err)
	}
	want := [][]string{{"file-owner", "other"}, {"child-owner"}}
	if !reflect.DeepEqual(waves, want) {
		t.Fatalf("waves = %#v, want %#v", waves, want)
	}
}

func TestBuildExecutionWavesRespectDependenciesAndNormalizePaths(t *testing.T) {
	bolts := []Bolt{
		{ID: "dependent", Dependencies: []string{"base"}, TargetFiles: []string{"internal/app.go"}},
		{ID: "independent", TargetFiles: []string{`docs\guide.md`}},
		{ID: "base", TargetFiles: []string{"internal/base.go"}},
	}
	waves, err := BuildExecutionWaves(bolts, 3)
	if err != nil {
		t.Fatalf("BuildExecutionWaves() error = %v", err)
	}
	want := [][]string{{"independent", "base"}, {"dependent"}}
	if !reflect.DeepEqual(waves, want) {
		t.Fatalf("waves = %#v, want %#v", waves, want)
	}
}

func TestBuildExecutionWavesDefaultAndInvalidConcurrency(t *testing.T) {
	bolts := []Bolt{
		{ID: "one", TargetFiles: []string{"one.go"}},
		{ID: "two", TargetFiles: []string{"two.go"}},
		{ID: "three", TargetFiles: []string{"three.go"}},
	}
	waves, err := BuildExecutionWaves(bolts, 0)
	if err != nil {
		t.Fatalf("BuildExecutionWaves(default) error = %v", err)
	}
	if got := len(waves[0]); got != defaultMaxConcurrentBolts {
		t.Fatalf("default wave size = %d, want %d", got, defaultMaxConcurrentBolts)
	}
	if _, err := BuildExecutionWaves(bolts, -1); err == nil {
		t.Fatal("BuildExecutionWaves() accepted negative concurrency")
	}
}

func TestBuildExecutionWavesRejectsInvalidBolts(t *testing.T) {
	tests := []struct {
		name  string
		bolts []Bolt
	}{
		{name: "empty list"},
		{name: "empty id", bolts: []Bolt{{TargetFiles: []string{"a.go"}}}},
		{name: "duplicate id", bolts: []Bolt{{ID: "same", TargetFiles: []string{"a.go"}}, {ID: "same", TargetFiles: []string{"b.go"}}}},
		{name: "empty target", bolts: []Bolt{{ID: "empty-target"}}},
		{name: "unsafe target", bolts: []Bolt{{ID: "unsafe", TargetFiles: []string{"../outside.go"}}}},
		{name: "reserved git target", bolts: []Bolt{{ID: "reserved-git", TargetFiles: []string{".git/config"}}}},
		{name: "reserved mya json", bolts: []Bolt{{ID: "reserved-cfg", TargetFiles: []string{".mya.json"}}}},
		{name: "arbitrary glob", bolts: []Bolt{{ID: "glob", TargetFiles: []string{"internal/*.go"}}}},
		{name: "unknown dependency", bolts: []Bolt{{ID: "dependent", Dependencies: []string{"missing"}, TargetFiles: []string{"a.go"}}}},
		{name: "dependency cycle", bolts: []Bolt{{ID: "one", Dependencies: []string{"two"}, TargetFiles: []string{"a.go"}}, {ID: "two", Dependencies: []string{"one"}, TargetFiles: []string{"b.go"}}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := BuildExecutionWaves(test.bolts, 2); err == nil {
				t.Fatal("BuildExecutionWaves() expected an error")
			}
		})
	}
}

func TestBuildExecutionWavesDetectsDirectoryAndGlobOverlap(t *testing.T) {
	bolts := []Bolt{
		{ID: "dir-glob", TargetFiles: []string{"src/core/**"}},
		{ID: "child-file", TargetFiles: []string{"src/core/file.go"}},
		{ID: "sibling-dir", TargetFiles: []string{"src/core2/file.go"}},
	}
	waves, err := BuildExecutionWaves(bolts, 3)
	if err != nil {
		t.Fatalf("BuildExecutionWaves() error = %v", err)
	}
	want := [][]string{{"dir-glob", "sibling-dir"}, {"child-file"}}
	if !reflect.DeepEqual(waves, want) {
		t.Fatalf("waves = %#v, want %#v", waves, want)
	}
}
