package installer

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"testing/fstest"
)

func createAgentsMapFS() fstest.MapFS {
	return fstest.MapFS{
		"hooks.json": {
			Data: []byte(sampleAGYHooks),
		},
		"adapters/codex/hooks.json": {
			Data: []byte(sampleCodexHooks),
		},
		"plugin.json": {
			Data: []byte(`{"name":"my-agents","version":"1.0.0"}` + "\n"),
		},
		"rules/AGENTS.md": {
			Data: []byte("# Harness Rules\n"),
		},
		"skills/alpha/SKILL.md": {
			Data: []byte("# Alpha Skill\n"),
		},
		"agents/planner/agent.md": {
			Data: []byte("# Planner Agent\n"),
		},
		"agents/coder/agent.md": {
			Data: []byte("# Coder Agent\n"),
		},
		// Non-directory file inside agents/ must be skipped cleanly.
		"agents/README.md": {
			Data: []byte("# Agents Overview\n"),
		},
		// Empty subdirectory without agent.md must be skipped cleanly.
		"agents/empty": {
			Mode: fs.ModeDir | 0o755,
		},
	}
}

func TestInstall_CopiesAgents_AGYAndCodex(t *testing.T) {
	t.Parallel()

	cases := []struct {
		runtime     string
		wantUpdated []string
	}{
		{
			runtime: "agy",
			wantUpdated: []string{
				"agents/coder/agent.md",
				"agents/planner/agent.md",
				"hooks.json",
				"plugin.json",
				"rules/AGENTS.md",
				"skills/alpha/SKILL.md",
			},
		},
		{
			runtime: "codex",
			wantUpdated: []string{
				"AGENTS.md",
				"agents/coder/agent.md",
				"agents/planner/agent.md",
				"hooks.json",
				"rules/AGENTS.md",
				"skills/alpha/SKILL.md",
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.runtime, func(t *testing.T) {
			t.Parallel()
			srcFS := createAgentsMapFS()
			dst := filepath.Join(t.TempDir(), tc.runtime+"-target")

			report1, err := Install(InstallOptions{
				Runtime:   tc.runtime,
				SourceFS:  srcFS,
				TargetDir: dst,
			})
			if err != nil {
				t.Fatalf("Install(%s) failed: %v", tc.runtime, err)
			}

			if !reflect.DeepEqual(report1.UpdatedFiles, tc.wantUpdated) {
				t.Fatalf("UpdatedFiles = %v, want %v", report1.UpdatedFiles, tc.wantUpdated)
			}

			plannerDst := filepath.Join(dst, "agents", "planner", "agent.md")
			coderDst := filepath.Join(dst, "agents", "coder", "agent.md")
			if got := readFileString(t, plannerDst); got != "# Planner Agent\n" {
				t.Fatalf("planner agent.md = %q, want %q", got, "# Planner Agent\n")
			}
			if got := readFileString(t, coderDst); got != "# Coder Agent\n" {
				t.Fatalf("coder agent.md = %q, want %q", got, "# Coder Agent\n")
			}

			// Invalid entries must not be copied to disk.
			if _, err := os.Stat(filepath.Join(dst, "agents", "README.md")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected non-dir agents/README.md to be skipped, stat err=%v", err)
			}
			if _, err := os.Stat(filepath.Join(dst, "agents", "empty")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected empty subdir without agent.md to be skipped, stat err=%v", err)
			}

			// Re-running Install must be idempotent.
			hooksBefore := readFileString(t, filepath.Join(dst, "hooks.json"))
			report2, err := Install(InstallOptions{
				Runtime:   tc.runtime,
				SourceFS:  srcFS,
				TargetDir: dst,
			})
			if err != nil {
				t.Fatalf("second Install(%s) failed: %v", tc.runtime, err)
			}
			if !reflect.DeepEqual(report2.UpdatedFiles, tc.wantUpdated) {
				t.Fatalf("second UpdatedFiles = %v, want %v", report2.UpdatedFiles, tc.wantUpdated)
			}
			if hooksAfter := readFileString(t, filepath.Join(dst, "hooks.json")); hooksAfter != hooksBefore {
				t.Fatalf("hooks.json not idempotent across runs")
			}
			if got := readFileString(t, plannerDst); got != "# Planner Agent\n" {
				t.Fatalf("planner agent.md changed on second run: %q", got)
			}
			if got := readFileString(t, coderDst); got != "# Coder Agent\n" {
				t.Fatalf("coder agent.md changed on second run: %q", got)
			}
		})
	}
}

func TestInstall_Agents_DryRun_WritesNothing(t *testing.T) {
	t.Parallel()

	for _, rt := range []string{"agy", "codex"} {
		rt := rt
		t.Run(rt, func(t *testing.T) {
			t.Parallel()
			srcFS := createAgentsMapFS()
			dst := filepath.Join(t.TempDir(), "dry-run-"+rt)

			report, err := Install(InstallOptions{
				Runtime:   rt,
				SourceFS:  srcFS,
				TargetDir: dst,
				DryRun:    true,
			})
			if err != nil {
				t.Fatalf("Install(%s, dry-run) failed: %v", rt, err)
			}

			var hasPlanner, hasCoder bool
			for _, f := range report.UpdatedFiles {
				if f == "agents/planner/agent.md" {
					hasPlanner = true
				}
				if f == "agents/coder/agent.md" {
					hasCoder = true
				}
			}
			if !hasPlanner || !hasCoder {
				t.Fatalf("expected dry-run UpdatedFiles to list both agents, got %v", report.UpdatedFiles)
			}

			if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("dry-run must not write anything to disk, stat(%s) err=%v", dst, err)
			}
		})
	}
}

func TestInstall_Agents_ErrorPaths(t *testing.T) {
	t.Parallel()

	t.Run("agents entry is regular file returns error for agy and codex", func(t *testing.T) {
		t.Parallel()
		badFS := fstest.MapFS{
			"hooks.json":                {Data: []byte(sampleAGYHooks)},
			"adapters/codex/hooks.json": {Data: []byte(sampleCodexHooks)},
			"agents":                    {Data: []byte("not-a-directory")},
		}
		for _, rt := range []string{"agy", "codex"} {
			if _, err := Install(InstallOptions{
				Runtime:   rt,
				SourceFS:  badFS,
				TargetDir: t.TempDir(),
			}); err == nil {
				t.Fatalf("expected error for %s when agents is a regular file", rt)
			}
		}
	})

	t.Run("agent.md is directory returns read error", func(t *testing.T) {
		t.Parallel()
		badFS := fstest.MapFS{
			"hooks.json":              {Data: []byte(sampleAGYHooks)},
			"agents/broken/agent.md":  {Mode: fs.ModeDir | 0o755},
		}
		if _, err := Install(InstallOptions{
			Runtime:   "agy",
			SourceFS:  badFS,
			TargetDir: t.TempDir(),
		}); err == nil {
			t.Fatal("expected error when agents/broken/agent.md is a directory")
		}
	})

	t.Run("target agents path blocked by regular file returns mkdir error", func(t *testing.T) {
		t.Parallel()
		srcFS := createAgentsMapFS()
		dst := t.TempDir()
		writeFixtureFile(t, filepath.Join(dst, "agents"), "blocking-file")

		if _, err := Install(InstallOptions{
			Runtime:   "agy",
			SourceFS:  srcFS,
			TargetDir: dst,
		}); err == nil {
			t.Fatal("expected error when destination agents path is blocked by regular file")
		}
	})

	t.Run("target agent.md path blocked by directory returns write error", func(t *testing.T) {
		t.Parallel()
		srcFS := createAgentsMapFS()
		dst := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dst, "agents", "coder", "agent.md"), 0o755); err != nil {
			t.Fatal(err)
		}

		if _, err := Install(InstallOptions{
			Runtime:   "codex",
			SourceFS:  srcFS,
			TargetDir: dst,
		}); err == nil {
			t.Fatal("expected error when destination agent.md is an existing directory")
		}
	})
}
