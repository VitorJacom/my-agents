package gate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/contract"
)

// initDocDriftRepo initializes a temporary git repository on branch "main" with baseline code
// and the specified documentation files committed.
func initDocDriftRepo(t *testing.T, docs ...string) string {
	t.Helper()
	dir := t.TempDir()

	writeFile(t, dir, "go.mod", "module example.com/docdrift\n\ngo 1.22\n")
	writeFile(t, dir, "internal/app/app.go", "package app\n\nfunc Run() string { return \"ok\" }\n")
	writeFile(t, dir, "cmd/aidd/main.go", "package main\n\nimport \"example.com/docdrift/internal/app\"\n\nfunc main() { _ = app.Run() }\n")
	writeFile(t, dir, "agents/coder.md", "# Coder\n")
	writeFile(t, dir, "skills/loop/SKILL.md", "# Loop\n")
	writeFile(t, dir, "rules/AGENTS.md", "# Rules\n")

	for _, doc := range docs {
		writeFile(t, dir, doc, "# "+doc+"\n\nInitial content.\n")
	}

	runGitTest(t, dir, "init", "-b", "main")
	runGitTest(t, dir, "add", ".")
	runGitTest(t, dir, "commit", "-m", "chore: initial repo")
	return dir
}

func findDocDriftViolation(rep HygieneReport) (HygieneViolation, bool) {
	for _, v := range rep.Violations {
		if v.Code == ViolationDocDrift {
			return v, true
		}
	}
	return HygieneViolation{}, false
}

func TestDetectStructuralSurfaceChanges(t *testing.T) {
	t.Parallel()

	entries := []diffEntry{
		{Status: "A", Path: "skills/new/SKILL.md"},
		{Status: "D", Path: "agents/old.md"},
		{Status: "A", Path: "internal/app/service.go"},
		{Status: "A", Path: "internal/app/service.go"}, // duplicate should be deduplicated
		{Status: "A", Path: "internal/app/service_test.go"},
		{Status: "D", Path: "internal/app/legacy_test.go"},
		{Status: "M", Path: "internal/app/app.go"},
		{Status: "R", Path: "cmd/aidd/renamed.go", OldPath: "cmd/aidd/old.go"},
		{Status: "A", Path: "docs/notes.md"},
		{Status: "A", Path: "rules/new_rule.md"},
		{Status: "A", Path: "cmd/aidd/sub.go"},
	}

	got := detectStructuralSurfaceChanges(entries)
	want := []string{
		"agents/old.md",
		"cmd/aidd/sub.go",
		"internal/app/service.go",
		"rules/new_rule.md",
		"skills/new/SKILL.md",
	}

	if len(got) != len(want) {
		t.Fatalf("detectStructuralSurfaceChanges len=%d (%+v), want %d (%+v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d]=%q, want %q", i, got[i], want[i])
		}
	}
}

func TestHygieneStage5_DocDriftGuard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("internal bugfix inside existing file passes without doc update", func(t *testing.T) {
		dir := initDocDriftRepo(t, "PROJECT_CONTEXT.md", "README.md")
		runGitTest(t, dir, "checkout", "-b", "fix/internal-bug")
		writeFile(t, dir, "internal/app/app.go", "package app\n\nfunc Run() string { return \"fixed\" }\n")
		runGitTest(t, dir, "add", ".")
		runGitTest(t, dir, "commit", "-m", "fix: adjust return value")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir: dir,
			BaseRef: "main",
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !rep.Passed || len(rep.Violations) != 0 {
			t.Fatalf("expected PASS with 0 violations, got %+v", rep.Violations)
		}
	})

	t.Run("adding only a test file passes without doc update", func(t *testing.T) {
		dir := initDocDriftRepo(t, "PROJECT_CONTEXT.md", "README.md")
		runGitTest(t, dir, "checkout", "-b", "test/add-unit-test")
		writeFile(t, dir, "internal/app/app_test.go", "package app\n\nimport \"testing\"\n\nfunc TestRun(t *testing.T) { _ = Run() }\n")
		runGitTest(t, dir, "add", ".")
		runGitTest(t, dir, "commit", "-m", "test: add app unit test")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir: dir,
			BaseRef: "main",
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !rep.Passed || len(rep.Violations) != 0 {
			t.Fatalf("expected PASS with 0 violations, got %+v", rep.Violations)
		}
	})

	t.Run("adding non-test file in structural directories fails with DOC_DRIFT", func(t *testing.T) {
		cases := []struct {
			name    string
			relPath string
			content string
		}{
			{name: "internal", relPath: "internal/app/helper.go", content: "package app\n\nfunc helper() {}\n"},
			{name: "cmd", relPath: "cmd/aidd/extra.go", content: "package main\n\nfunc extra() {}\n"},
			{name: "agents", relPath: "agents/reviewer.md", content: "# Reviewer\n"},
			{name: "skills", relPath: "skills/audit/SKILL.md", content: "# Audit\n"},
			{name: "rules", relPath: "rules/SECURITY.md", content: "# Security\n"},
		}

		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				dir := initDocDriftRepo(t, "PROJECT_CONTEXT.md", "README.md")
				runGitTest(t, dir, "checkout", "-b", "feat/add-"+tc.name)
				writeFile(t, dir, tc.relPath, tc.content)
				runGitTest(t, dir, "add", ".")
				runGitTest(t, dir, "commit", "-m", "feat: add structural file")

				rep, err := CheckHygiene(ctx, HygieneRequest{
					RepoDir: dir,
					BaseRef: "main",
				})
				if err != nil {
					t.Fatalf("CheckHygiene error: %v", err)
				}
				if rep.Passed {
					t.Fatalf("expected FAIL for %s", tc.relPath)
				}
				v, ok := findDocDriftViolation(rep)
				if !ok {
					t.Fatalf("expected DOC_DRIFT violation, got %+v", rep.Violations)
				}
				if !strings.Contains(v.Target, tc.relPath) {
					t.Fatalf("expected Target %q to contain %q", v.Target, tc.relPath)
				}
				if strings.TrimSpace(v.Action) == "" {
					t.Fatal("expected non-empty Action on DOC_DRIFT violation")
				}
			})
		}
	})

	t.Run("deleting non-test structural file fails with DOC_DRIFT", func(t *testing.T) {
		dir := initDocDriftRepo(t, "PROJECT_CONTEXT.md", "README.md")
		runGitTest(t, dir, "checkout", "-b", "refactor/delete-agent")
		runGitTest(t, dir, "rm", "agents/coder.md")
		runGitTest(t, dir, "commit", "-m", "refactor: remove coder agent")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir: dir,
			BaseRef: "main",
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		v, ok := findDocDriftViolation(rep)
		if !ok {
			t.Fatalf("expected DOC_DRIFT on deleted structural file, got %+v", rep.Violations)
		}
		if !strings.Contains(v.Target, "agents/coder.md") || strings.TrimSpace(v.Action) == "" {
			t.Fatalf("unexpected DOC_DRIFT violation: %+v", v)
		}
	})

	t.Run("modifying cmd file with new MustRegister or flag fails with DOC_DRIFT", func(t *testing.T) {
		cliCases := []struct {
			name string
			body string
		}{
			{
				name: "MustRegister",
				body: "package main\n\nfunc main() { MustRegister(\"audit\") }\n",
			},
			{
				name: "fs.String flag",
				body: "package main\n\nfunc main() { _ = fs.String(\"mode\", \"fast\", \"mode\") }\n",
			},
			{
				name: "fs.Bool flag",
				body: "package main\n\nfunc main() { _ = fs.Bool(\"verbose\", false, \"verbose\") }\n",
			},
		}

		for _, tc := range cliCases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				dir := initDocDriftRepo(t, "PROJECT_CONTEXT.md", "README.md")
				runGitTest(t, dir, "checkout", "-b", "feat/cli-surface")
				writeFile(t, dir, "cmd/aidd/main.go", tc.body)
				runGitTest(t, dir, "add", ".")
				runGitTest(t, dir, "commit", "-m", "feat: add CLI surface")

				rep, err := CheckHygiene(ctx, HygieneRequest{
					RepoDir: dir,
					BaseRef: "main",
				})
				if err != nil {
					t.Fatalf("CheckHygiene error: %v", err)
				}
				v, ok := findDocDriftViolation(rep)
				if !ok {
					t.Fatalf("expected DOC_DRIFT for %s, got %+v", tc.name, rep.Violations)
				}
				if !strings.Contains(v.Target, "cmd/aidd/main.go") || strings.TrimSpace(v.Action) == "" {
					t.Fatalf("unexpected DOC_DRIFT violation: %+v", v)
				}
			})
		}
	})

	t.Run("modifying non-test file with new env var fails with DOC_DRIFT", func(t *testing.T) {
		envCases := []struct {
			name string
			body string
		}{
			{
				name: "AIDD_NEW_VAR constant",
				body: "package app\n\nconst envKey = \"AIDD_NEW_VAR\"\n\nfunc Run() string { return envKey }\n",
			},
			{
				name: "os.Getenv",
				body: "package app\n\nimport \"os\"\n\nfunc Run() string { return os.Getenv(\"MY_VAR\") }\n",
			},
			{
				name: "os.LookupEnv",
				body: "package app\n\nimport \"os\"\n\nfunc Run() string { v, _ := os.LookupEnv(\"MY_VAR\"); return v }\n",
			},
		}

		for _, tc := range envCases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				dir := initDocDriftRepo(t, "PROJECT_CONTEXT.md", "README.md")
				runGitTest(t, dir, "checkout", "-b", "feat/env-surface")
				writeFile(t, dir, "internal/app/app.go", tc.body)
				runGitTest(t, dir, "add", ".")
				runGitTest(t, dir, "commit", "-m", "feat: read env var")

				rep, err := CheckHygiene(ctx, HygieneRequest{
					RepoDir: dir,
					BaseRef: "main",
				})
				if err != nil {
					t.Fatalf("CheckHygiene error: %v", err)
				}
				v, ok := findDocDriftViolation(rep)
				if !ok {
					t.Fatalf("expected DOC_DRIFT for %s, got %+v", tc.name, rep.Violations)
				}
				if !strings.Contains(v.Target, "internal/app/app.go") || strings.TrimSpace(v.Action) == "" {
					t.Fatalf("unexpected DOC_DRIFT violation: %+v", v)
				}
			})
		}
	})

	t.Run("adding non-structural file with env var fails with DOC_DRIFT", func(t *testing.T) {
		dir := initDocDriftRepo(t, "PROJECT_CONTEXT.md", "README.md")
		runGitTest(t, dir, "checkout", "-b", "feat/tool-env")
		writeFile(t, dir, "tools/check.go", "package tools\n\nimport \"os\"\n\nfunc Val() string { return os.Getenv(\"TOOL_VAR\") }\n")
		runGitTest(t, dir, "add", ".")
		runGitTest(t, dir, "commit", "-m", "feat: add tool reading env var")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir: dir,
			BaseRef: "main",
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		v, ok := findDocDriftViolation(rep)
		if !ok {
			t.Fatalf("expected DOC_DRIFT for added file with os.Getenv, got %+v", rep.Violations)
		}
		if !strings.Contains(v.Target, "tools/check.go") {
			t.Fatalf("expected Target to include tools/check.go, got %q", v.Target)
		}
	})

	t.Run("structural and CLI/env changes pass when README.md or PROJECT_CONTEXT.md is updated", func(t *testing.T) {
		for _, docFile := range []string{"README.md", "PROJECT_CONTEXT.md"} {
			docFile := docFile
			t.Run("updated_"+docFile, func(t *testing.T) {
				dir := initDocDriftRepo(t, "PROJECT_CONTEXT.md", "README.md")
				runGitTest(t, dir, "checkout", "-b", "feat/with-docs")
				writeFile(t, dir, "internal/app/feature.go", "package app\n\nfunc Feature() {}\n")
				writeFile(t, dir, "cmd/aidd/main.go", "package main\n\nfunc main() { MustRegister(\"feature\") }\n")
				writeFile(t, dir, docFile, "# "+docFile+"\n\nDocumented new feature and CLI command.\n")
				runGitTest(t, dir, "add", ".")
				runGitTest(t, dir, "commit", "-m", "feat: add feature and update docs")

				rep, err := CheckHygiene(ctx, HygieneRequest{
					RepoDir: dir,
					BaseRef: "main",
				})
				if err != nil {
					t.Fatalf("CheckHygiene error: %v", err)
				}
				if !rep.Passed {
					t.Fatalf("expected PASS when %s is updated, got %+v", docFile, rep.Violations)
				}
			})
		}
	})

	t.Run("structural change passes when contract sets DocExempt=true", func(t *testing.T) {
		dir := initDocDriftRepo(t, "PROJECT_CONTEXT.md", "README.md")
		runGitTest(t, dir, "checkout", "-b", "feat/exempt")
		writeFile(t, dir, "internal/app/exempt.go", "package app\n\nfunc Exempt() {}\n")
		runGitTest(t, dir, "add", ".")
		runGitTest(t, dir, "commit", "-m", "feat: add internal file with doc exemption")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir: dir,
			BaseRef: "main",
			Contract: contract.TaskContract{
				DocExempt: true,
			},
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !rep.Passed {
			t.Fatalf("expected PASS with DocExempt=true, got %+v", rep.Violations)
		}
	})

	t.Run("custom TrackedDocs fails when untouched and passes when updated", func(t *testing.T) {
		dir := initDocDriftRepo(t, "README.md", "docs/ARCH.md")
		runGitTest(t, dir, "checkout", "-b", "feat/custom-tracked")
		writeFile(t, dir, "internal/app/module.go", "package app\n\nfunc Module() {}\n")
		// Updating README.md should NOT satisfy custom TrackedDocs=["docs/ARCH.md"].
		writeFile(t, dir, "README.md", "# README.md\n\nUpdated unrelated doc.\n")
		runGitTest(t, dir, "add", ".")
		runGitTest(t, dir, "commit", "-m", "feat: add module without updating docs/ARCH.md")

		tc := contract.TaskContract{
			TrackedDocs: []string{"docs/ARCH.md"},
		}
		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:  dir,
			BaseRef:  "main",
			Contract: tc,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !hasViolation(rep, ViolationDocDrift) {
			t.Fatalf("expected DOC_DRIFT when custom tracked doc docs/ARCH.md is untouched, got %+v", rep.Violations)
		}

		// Now update docs/ARCH.md -> must PASS.
		writeFile(t, dir, "docs/ARCH.md", "# docs/ARCH.md\n\nDocumented internal/app/module.go.\n")
		runGitTest(t, dir, "add", "docs/ARCH.md")
		runGitTest(t, dir, "commit", "-m", "docs: update architecture guide")

		rep, err = CheckHygiene(ctx, HygieneRequest{
			RepoDir:  dir,
			BaseRef:  "main",
			Contract: tc,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !rep.Passed {
			t.Fatalf("expected PASS after updating docs/ARCH.md, got %+v", rep.Violations)
		}
	})

	t.Run("graceful degradation passes when repo has no tracked doc files", func(t *testing.T) {
		dir := initDocDriftRepo(t) // No README.md or PROJECT_CONTEXT.md
		runGitTest(t, dir, "checkout", "-b", "feat/no-docs-repo")
		writeFile(t, dir, "internal/foo/bar.go", "package foo\n\nfunc Bar() {}\n")
		runGitTest(t, dir, "add", ".")
		runGitTest(t, dir, "commit", "-m", "feat: add internal/foo/bar.go")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir: dir,
			BaseRef: "main",
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !rep.Passed {
			t.Fatalf("expected PASS via graceful degradation when no tracked docs exist, got %+v", rep.Violations)
		}
	})

	t.Run("fail-closed error handling when checkDocDrift receives invalid baseRef", func(t *testing.T) {
		dir := initDocDriftRepo(t, "PROJECT_CONTEXT.md", "README.md")
		entries := []diffEntry{
			{Status: "M", Path: "cmd/aidd/main.go"},
		}

		_, err := checkDocDrift(ctx, dir, "refs/heads/nonexistent-base-ref", 5*time.Second, entries, nil)
		if err == nil {
			t.Fatal("expected non-nil error for invalid baseRef in checkDocDrift")
		}
	})

	t.Run("fail-closed error handling when added file cannot be read", func(t *testing.T) {
		dir := initDocDriftRepo(t, "PROJECT_CONTEXT.md")
		entries := []diffEntry{
			{Status: "A", Path: "tools/missing_file.go"},
		}

		_, err := checkDocDrift(ctx, dir, "main", 5*time.Second, entries, nil)
		if err == nil {
			t.Fatal("expected non-nil error when added file does not exist on disk")
		}
	})

	t.Run("empty baseRef falls back to HEAD diff and doc/config files are skipped", func(t *testing.T) {
		dir := initDocDriftRepo(t, "PROJECT_CONTEXT.md")
		// Modify cmd/aidd/main.go in working tree (uncommitted) with a new CLI flag.
		writeFile(t, dir, "cmd/aidd/main.go", "package main\n\nfunc main() { _ = fs.Bool(\"trace\", false, \"trace\") }\n")
		// Also create a modified config/doc file containing AIDD_ var to verify isDocOrConfigFile skip.
		writeFile(t, dir, "config.json", "{\"env\":\"AIDD_SHOULD_SKIP\"}\n")

		entries := []diffEntry{
			{Status: "M", Path: "config.json"},
			{Status: "M", Path: "cmd/aidd/main.go"},
		}
		violations, err := checkDocDrift(ctx, dir, "", 5*time.Second, entries, nil)
		if err != nil {
			t.Fatalf("checkDocDrift error: %v", err)
		}
		if len(violations) != 1 || violations[0].Code != ViolationDocDrift {
			t.Fatalf("expected 1 DOC_DRIFT violation, got %+v", violations)
		}
		if violations[0].Target != "cmd/aidd/main.go" {
			t.Fatalf("expected Target=cmd/aidd/main.go only, got %q", violations[0].Target)
		}
		// Ensure config.json was not flagged.
		if _, statErr := os.Stat(filepath.Join(dir, "config.json")); statErr != nil {
			t.Fatalf("expected config.json to exist: %v", statErr)
		}
	})
}
