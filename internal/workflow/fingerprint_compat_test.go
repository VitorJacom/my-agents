package workflow

import "testing"

func TestFingerprintTargetPathsPreservesLegacyPersistedReservedPaths(t *testing.T) {
	legacy := []string{".mya.json", "src/a.go", "src/sub/**"}
	got := fingerprintTargetPaths(legacy)
	want := []string{".mya.json", "src/a.go", "src/sub/"}
	if len(got) != len(want) {
		t.Fatalf("fingerprintTargetPaths(%v) = %v, want %v", legacy, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("fingerprintTargetPaths[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	// Verify specFingerprint matches the legacy cleanPaths fingerprint when no
	// directory globs are present, keeping historical events.jsonl valid.
	state := WorkflowState{
		Intent: "legacy workflow with .mya.json target",
		Scope:  ScopeFeature,
		Bolts: []Bolt{{
			ID:                 "B1",
			Goal:               "legacy goal",
			AcceptanceCriteria: []string{"done"},
			EdgeCases:          []string{"none"},
			TargetFiles:        []string{".mya.json", "src/a.go"},
			TestEvidence:       []string{"go test ./..."},
			DefinitionOfDone:   []string{"green"},
		}},
	}
	fp, err := specFingerprint(state)
	if err != nil {
		t.Fatalf("specFingerprint: %v", err)
	}
	legacyExpected, err := fingerprint(specFingerprintInput{
		Intent: state.Intent,
		Scope:  state.Scope,
		Bolts: []Bolt{{
			ID:                 "B1",
			Goal:               "legacy goal",
			AcceptanceCriteria: []string{"done"},
			EdgeCases:          []string{"none"},
			TargetFiles:        cleanPaths([]string{".mya.json", "src/a.go"}),
			TestEvidence:       []string{"go test ./..."},
			DefinitionOfDone:   []string{"green"},
		}},
	})
	if err != nil {
		t.Fatalf("legacy fingerprint: %v", err)
	}
	if fp != legacyExpected {
		t.Fatalf("specFingerprint = %s, want legacy %s", fp, legacyExpected)
	}
}

func TestBuildExecutionWavesLegacyReplayAllowsPersistedReservedTarget(t *testing.T) {
	bolts := []Bolt{
		{ID: "B1", TargetFiles: []string{".mya.json", "src/a.go"}},
		{ID: "B2", TargetFiles: []string{"src/b.go"}},
	}
	if _, err := BuildExecutionWaves(bolts, 2); err == nil {
		t.Fatal("expected strict BuildExecutionWaves to reject .mya.json")
	}
	waves, err := buildExecutionWaves(bolts, 2, true)
	if err != nil {
		t.Fatalf("expected legacy replay buildExecutionWaves to succeed, got %v", err)
	}
	if len(waves) != 1 || len(waves[0]) != 2 {
		t.Fatalf("unexpected legacy waves: %v", waves)
	}
}
