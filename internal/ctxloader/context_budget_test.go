package ctxloader

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

const (
	maxProjectContextBytes = 4000
	maxAgentsRulesBytes    = 2500
)

func TestContextFileSizeBudgets(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to resolve caller path")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))

	cases := []struct {
		relPath  string
		maxBytes int
		hint     string
	}{
		{
			relPath:  DefaultContextFile,
			maxBytes: maxProjectContextBytes,
			hint:     "keep PROJECT_CONTEXT.md as a compact repo map and move feature/error/test details to docs/architecture-notes.md",
		},
		{
			relPath:  filepath.Join("rules", "AGENTS.md"),
			maxBytes: maxAgentsRulesBytes,
			hint:     "keep rules/AGENTS.md concise and enforce verifiable rules in Go",
		},
	}

	for _, tc := range cases {
		t.Run(tc.relPath, func(t *testing.T) {
			info, err := os.Stat(filepath.Join(repoRoot, tc.relPath))
			if err != nil {
				t.Fatalf("stat %s: %v", tc.relPath, err)
			}
			if info.Size() > int64(tc.maxBytes) {
				t.Fatalf("%s is %d bytes (limit %d bytes): %s", tc.relPath, info.Size(), tc.maxBytes, tc.hint)
			}
		})
	}
}
