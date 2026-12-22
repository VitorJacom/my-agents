package gate

import (
	"context"
	"testing"

	"github.com/VitorJacom/my-agents/internal/contract"
)

func TestHygieneStrictOrphansAllowsLicenseAndCodeowners(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("license and codeowners pass when declared as targets", func(t *testing.T) {
		dir := initHygieneRepo(t)
		runGitTest(t, dir, "checkout", "-b", "feat/legal-files")
		writeFile(t, dir, "LICENSE", "Project license.\n")
		writeFile(t, dir, ".github/CODEOWNERS", "* @maintainers\n")
		runGitTest(t, dir, "add", ".")
		runGitTest(t, dir, "commit", "-m", "docs: add license and owners")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir: dir,
			BaseRef: "main",
			Contract: contract.TaskContract{
				TargetFiles: []string{"LICENSE", ".github/CODEOWNERS"},
			},
			StrictOrphans: true,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !rep.Passed {
			t.Fatalf("expected PASS, got violations: %+v", rep.Violations)
		}
	})

	t.Run("extensionless executable remains an orphan", func(t *testing.T) {
		dir := initHygieneRepo(t)
		runGitTest(t, dir, "checkout", "-b", "feat/script")
		writeFile(t, dir, "myscript", "#!/bin/sh\necho unused\n")
		runGitTest(t, dir, "add", ".")
		runGitTest(t, dir, "commit", "-m", "add script")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir: dir,
			BaseRef: "main",
			Contract: contract.TaskContract{
				TargetFiles: []string{"myscript"},
			},
			StrictOrphans: true,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !hasViolation(rep, ViolationOrphanFile) {
			t.Fatalf("expected ORPHAN_FILE, got %+v", rep.Violations)
		}
	})
}
