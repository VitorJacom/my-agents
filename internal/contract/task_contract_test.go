package contract

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseTaskContract(t *testing.T) {
	t.Parallel()

	t.Run("valid full contract normalizes paths", func(t *testing.T) {
		raw := `{
			"task_id": "auth-refactor",
			"target_files": ["./internal/auth/handler.go", "internal\\auth\\handler_test.go"],
			"replaces": ["./internal/auth/legacy_handler.go", "LegacyAuthMiddleware"],
			"allowed_naming_exceptions": ["./internal/auth/token_v2.go"],
			"entrypoints": ["./cmd/api/main.go"],
			"public_outputs": ["AuthHandler"]
		}`
		tc, err := ParseTaskContract([]byte(raw))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if tc.TaskID != "auth-refactor" {
			t.Fatalf("TaskID=%q, want auth-refactor", tc.TaskID)
		}
		if len(tc.TargetFiles) != 2 || tc.TargetFiles[0] != "internal/auth/handler.go" || tc.TargetFiles[1] != "internal/auth/handler_test.go" {
			t.Fatalf("unexpected TargetFiles: %+v", tc.TargetFiles)
		}
		if len(tc.Replaces) != 2 || tc.Replaces[0] != "internal/auth/legacy_handler.go" || tc.Replaces[1] != "LegacyAuthMiddleware" {
			t.Fatalf("unexpected Replaces: %+v", tc.Replaces)
		}
		if len(tc.AllowedNamingExceptions) != 1 || tc.AllowedNamingExceptions[0] != "internal/auth/token_v2.go" {
			t.Fatalf("unexpected AllowedNamingExceptions: %+v", tc.AllowedNamingExceptions)
		}
		if len(tc.Entrypoints) != 1 || tc.Entrypoints[0] != "cmd/api/main.go" {
			t.Fatalf("unexpected Entrypoints: %+v", tc.Entrypoints)
		}
		if len(tc.PublicOutputs) != 1 || tc.PublicOutputs[0] != "AuthHandler" {
			t.Fatalf("unexpected PublicOutputs: %+v", tc.PublicOutputs)
		}
	})

	t.Run("empty JSON object is valid (backward compatible)", func(t *testing.T) {
		tc, err := ParseTaskContract([]byte(`{}`))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(tc.TargetFiles) != 0 || len(tc.Replaces) != 0 {
			t.Fatalf("expected empty slices: %+v", tc)
		}
	})

	t.Run("wildcard in allowed_naming_exceptions is rejected", func(t *testing.T) {
		_, err := ParseTaskContract([]byte(`{"allowed_naming_exceptions": ["internal/auth/*_v2.go"]}`))
		if err == nil {
			t.Fatal("expected error for wildcard in allowed_naming_exceptions")
		}
	})

	t.Run("invalid JSON is rejected", func(t *testing.T) {
		_, err := ParseTaskContract([]byte(`{invalid`))
		if err == nil {
			t.Fatal("expected error for malformed JSON")
		}
	})
}

func TestLoadTaskContract(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	fp := filepath.Join(dir, "contract.json")
	if err := os.WriteFile(fp, []byte(`{"task_id":"t1","target_files":["a.go"]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	tc, err := LoadTaskContract(fp)
	if err != nil {
		t.Fatalf("LoadTaskContract failed: %v", err)
	}
	if tc.TaskID != "t1" || len(tc.TargetFiles) != 1 || tc.TargetFiles[0] != "a.go" {
		t.Fatalf("unexpected contract: %+v", tc)
	}

	if _, err := LoadTaskContract(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("expected error for missing file")
	}
}
