package gate

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/VitorJacom/my-agents/internal/contract"
)

func runSyncTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func writeSyncTestFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func initSyncTestRepo(t *testing.T) (repoDir, boltBaseCommit string) {
	t.Helper()
	repoDir = t.TempDir()
	runSyncTestGit(t, repoDir, "init", "-b", "main")
	runSyncTestGit(t, repoDir, "config", "user.email", "test@example.com")
	runSyncTestGit(t, repoDir, "config", "user.name", "Test User")

	writeSyncTestFile(t, repoDir, "src/shared.ts", "export const base = 1;\nexport const top = 1;\n\n\n\n\n\nexport const bottom = 1;\n")
	writeSyncTestFile(t, repoDir, "src/bolt.ts", "export const bolt = 0;\n")
	runSyncTestGit(t, repoDir, "add", ".")
	runSyncTestGit(t, repoDir, "commit", "-m", "initial")

	// Simulate an unmerged predecessor branch (e.g. B3) that modifies src/shared.ts
	// and serves as the baseCommit for B4.
	runSyncTestGit(t, repoDir, "checkout", "-b", "sandbox/wf-b3")
	writeSyncTestFile(t, repoDir, "src/shared.ts", "export const base = 1;\nexport const top = 2;\n\n\n\n\n\nexport const bottom = 1;\n")
	runSyncTestGit(t, repoDir, "add", ".")
	runSyncTestGit(t, repoDir, "commit", "-m", "b3 change on top of shared.ts")
	boltBaseCommit = runSyncTestGit(t, repoDir, "rev-parse", "HEAD")

	// Meanwhile, main advances with unrelated Studio files and a non-conflicting
	// edit to the bottom of src/shared.ts (creating a clean 3-way merge when synced).
	runSyncTestGit(t, repoDir, "checkout", "main")
	writeSyncTestFile(t, repoDir, "src/studio/canvas.ts", "export const studio = true;\n")
	writeSyncTestFile(t, repoDir, "src/shared.ts", "export const base = 1;\nexport const top = 1;\n\n\n\n\n\nexport const bottom = 2;\n")
	runSyncTestGit(t, repoDir, "add", ".")
	runSyncTestGit(t, repoDir, "commit", "-m", "main: studio feature")

	// Create Bolt B4 from B3's commit.
	runSyncTestGit(t, repoDir, "checkout", "-b", "sandbox/wf-b4", boltBaseCommit)
	writeSyncTestFile(t, repoDir, "src/bolt.ts", "export const bolt = 1;\n")
	runSyncTestGit(t, repoDir, "add", ".")
	runSyncTestGit(t, repoDir, "commit", "-m", "b4: initial work")

	return repoDir, boltBaseCommit
}

func TestCheckHygieneIgnoresFilesFromTrustedMainSyncMerge(t *testing.T) {
	repoDir, baseCommit := initSyncTestRepo(t)

	// Sync main into B4 (clean 3-way merge on src/shared.ts + new src/studio/canvas.ts).
	runSyncTestGit(t, repoDir, "merge", "--no-ff", "-m", "chore: sync main into B4", "main")

	// Additional B4 commit after sync.
	writeSyncTestFile(t, repoDir, "src/bolt.ts", "export const bolt = 2;\n")
	runSyncTestGit(t, repoDir, "add", "src/bolt.ts")
	runSyncTestGit(t, repoDir, "commit", "-m", "b4: follow-up work")

	rep, err := CheckHygiene(context.Background(), HygieneRequest{
		RepoDir: repoDir,
		BaseRef: baseCommit,
		Contract: contract.TaskContract{
			TaskID:      "B4",
			TargetFiles: []string{"src/bolt.ts"},
		},
		StrictOrphans: false,
	})
	if err != nil {
		t.Fatalf("CheckHygiene error: %v", err)
	}
	if !rep.Passed {
		t.Fatalf("expected hygiene to pass after trusted main sync, got violations: %+v", rep.Violations)
	}
}

func TestCheckHygieneStillCatchesBoltEditToSyncedOutOfScopeFile(t *testing.T) {
	repoDir, baseCommit := initSyncTestRepo(t)
	runSyncTestGit(t, repoDir, "merge", "--no-ff", "-m", "chore: sync main into B4", "main")

	// Bolt explicitly edits a file that came from main, outside its target_files.
	writeSyncTestFile(t, repoDir, "src/studio/canvas.ts", "export const studio = false;\n")
	runSyncTestGit(t, repoDir, "add", "src/studio/canvas.ts")
	runSyncTestGit(t, repoDir, "commit", "-m", "b4: out-of-scope edit to studio")

	rep, err := CheckHygiene(context.Background(), HygieneRequest{
		RepoDir: repoDir,
		BaseRef: baseCommit,
		Contract: contract.TaskContract{
			TaskID:      "B4",
			TargetFiles: []string{"src/bolt.ts"},
		},
		StrictOrphans: false,
	})
	if err != nil {
		t.Fatalf("CheckHygiene error: %v", err)
	}
	if rep.Passed {
		t.Fatalf("expected OUT_OF_SCOPE_FILE when Bolt edits synced file")
	}
	found := false
	for _, v := range rep.Violations {
		if v.Code == ViolationOutOfScopeFile && v.Target == "src/studio/canvas.ts" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected OUT_OF_SCOPE_FILE for src/studio/canvas.ts, got %+v", rep.Violations)
	}
}

func TestCheckHygieneStillCatchesEvilMergeFileNotInUpstream(t *testing.T) {
	repoDir, baseCommit := initSyncTestRepo(t)
	runSyncTestGit(t, repoDir, "merge", "--no-ff", "--no-commit", "main")
	// Smuggle an unrelated file into the merge commit.
	writeSyncTestFile(t, repoDir, "src/smuggled.ts", "export const sneak = true;\n")
	runSyncTestGit(t, repoDir, "add", "src/smuggled.ts")
	runSyncTestGit(t, repoDir, "commit", "-m", "chore: sync main with smuggled file")

	rep, err := CheckHygiene(context.Background(), HygieneRequest{
		RepoDir: repoDir,
		BaseRef: baseCommit,
		Contract: contract.TaskContract{
			TaskID:      "B4",
			TargetFiles: []string{"src/bolt.ts"},
		},
		StrictOrphans: false,
	})
	if err != nil {
		t.Fatalf("CheckHygiene error: %v", err)
	}
	if rep.Passed {
		t.Fatalf("expected OUT_OF_SCOPE_FILE for smuggled file in merge commit")
	}
	found := false
	for _, v := range rep.Violations {
		if v.Code == ViolationOutOfScopeFile && v.Target == "src/smuggled.ts" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected OUT_OF_SCOPE_FILE for src/smuggled.ts, got %+v", rep.Violations)
	}
}

func TestCheckHygieneStillRejectsUntrustedSideBranchMerge(t *testing.T) {
	repoDir, baseCommit := initSyncTestRepo(t)

	// Create an untrusted side branch (not an ancestor of main).
	runSyncTestGit(t, repoDir, "checkout", "-b", "rogue-branch", baseCommit)
	writeSyncTestFile(t, repoDir, "src/rogue.ts", "export const rogue = true;\n")
	runSyncTestGit(t, repoDir, "add", "src/rogue.ts")
	runSyncTestGit(t, repoDir, "commit", "-m", "rogue out-of-scope commit")

	runSyncTestGit(t, repoDir, "checkout", "sandbox/wf-b4")
	runSyncTestGit(t, repoDir, "merge", "--no-ff", "-m", "merge rogue branch", "rogue-branch")

	rep, err := CheckHygiene(context.Background(), HygieneRequest{
		RepoDir: repoDir,
		BaseRef: baseCommit,
		Contract: contract.TaskContract{
			TaskID:      "B4",
			TargetFiles: []string{"src/bolt.ts"},
		},
		StrictOrphans: false,
	})
	if err != nil {
		t.Fatalf("CheckHygiene error: %v", err)
	}
	if rep.Passed {
		t.Fatalf("expected OUT_OF_SCOPE_FILE for untrusted side branch merge")
	}
	found := false
	for _, v := range rep.Violations {
		if v.Code == ViolationOutOfScopeFile && v.Target == "src/rogue.ts" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected OUT_OF_SCOPE_FILE for src/rogue.ts, got %+v", rep.Violations)
	}
}
