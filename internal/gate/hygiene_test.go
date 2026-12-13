package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/VitorJacom/my-agents/internal/contract"
)

func initHygieneRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	writeFile(t, dir, "go.mod", "module example.com/demo\n\ngo 1.22\n")
	writeFile(t, dir, "internal/auth/legacy_handler.go", "package auth\n\nfunc LegacyAuth() string { return \"old\" }\n")
	writeFile(t, dir, "cmd/api/main.go", "package main\n\nimport \"example.com/demo/internal/auth\"\n\nfunc main() { _ = auth.LegacyAuth() }\n")

	runGitTest(t, dir, "init", "-b", "main")
	runGitTest(t, dir, "add", ".")
	runGitTest(t, dir, "commit", "-m", "chore: initial repo")
	return dir
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runGitTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func hasViolation(rep HygieneReport, code ViolationCode) bool {
	for _, v := range rep.Violations {
		if v.Code == code {
			return true
		}
	}
	return false
}

func TestHygieneStage1_ReplacementsAndDanglingRefs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("fails when replaced file not deleted and symbol still referenced", func(t *testing.T) {
		dir := initHygieneRepo(t)
		tc := contract.TaskContract{
			Replaces: []string{"internal/auth/legacy_handler.go", "LegacyAuth"},
		}
		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:       dir,
			BaseRef:       "main",
			Contract:      tc,
			StrictOrphans: true,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if rep.Passed {
			t.Fatal("expected hygiene failure")
		}
		if !hasViolation(rep, ViolationUnremovedReplace) {
			t.Fatalf("expected UNREMOVED_REPLACEMENT, got %+v", rep.Violations)
		}
		if !hasViolation(rep, ViolationDanglingReference) {
			t.Fatalf("expected DANGLING_REFERENCE, got %+v", rep.Violations)
		}
	})

	t.Run("passes when replaced file deleted and all callers migrated", func(t *testing.T) {
		dir := initHygieneRepo(t)
		runGitTest(t, dir, "checkout", "-b", "feat/refactor")
		runGitTest(t, dir, "rm", "internal/auth/legacy_handler.go")
		writeFile(t, dir, "internal/auth/handler.go", "package auth\n\nfunc Authenticate() string { return \"ok\" }\n")
		writeFile(t, dir, "cmd/api/main.go", "package main\n\nimport \"example.com/demo/internal/auth\"\n\nfunc main() { _ = auth.Authenticate() }\n")
		runGitTest(t, dir, "add", ".")
		runGitTest(t, dir, "commit", "-m", "refactor: replace legacy auth")

		tc := contract.TaskContract{
			TargetFiles: []string{"internal/auth/*", "cmd/api/main.go"},
			Replaces:    []string{"internal/auth/legacy_handler.go", "LegacyAuth"},
		}
		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:       dir,
			BaseRef:       "main",
			Contract:      tc,
			StrictOrphans: true,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !rep.Passed {
			t.Fatalf("expected PASS, got violations: %+v", rep.Violations)
		}
	})
}

func TestHygieneStage2_ForbiddenNaming(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("blocks _v2 suffix when not whitelisted", func(t *testing.T) {
		dir := initHygieneRepo(t)
		writeFile(t, dir, "internal/auth/handler_v2.go", "package auth\n\nfunc HandleV2() {}\n")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:       dir,
			BaseRef:       "main",
			StrictOrphans: false,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !hasViolation(rep, ViolationForbiddenSuffix) {
			t.Fatalf("expected FORBIDDEN_SUFFIX, got %+v", rep.Violations)
		}
	})

	t.Run("allows exact path in allowed_naming_exceptions", func(t *testing.T) {
		dir := initHygieneRepo(t)
		writeFile(t, dir, "internal/auth/token_v2.go", "package auth\n\nfunc Token() string { return \"t\" }\n")

		tc := contract.TaskContract{
			AllowedNamingExceptions: []string{"internal/auth/token_v2.go"},
		}
		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:       dir,
			BaseRef:       "main",
			Contract:      tc,
			StrictOrphans: false,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !rep.Passed {
			t.Fatalf("expected PASS with exception, got %+v", rep.Violations)
		}
	})
}

func TestHygieneStage3_OrphanFilesAndSymbols(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("detects orphan Go package file and orphan exported symbol", func(t *testing.T) {
		dir := initHygieneRepo(t)
		writeFile(t, dir, "internal/orphan/dead.go", "package orphan\n\nfunc UnusedHelper() int { return 42 }\n")
		// Test-only reference must NOT count as active consumer.
		writeFile(t, dir, "internal/orphan/dead_test.go", "package orphan\n\nimport \"testing\"\nfunc TestUnused(t *testing.T) { _ = UnusedHelper() }\n")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:       dir,
			BaseRef:       "main",
			StrictOrphans: true,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !hasViolation(rep, ViolationOrphanFile) {
			t.Fatalf("expected ORPHAN_FILE, got %+v", rep.Violations)
		}
		if !hasViolation(rep, ViolationOrphanSymbol) {
			t.Fatalf("expected ORPHAN_SYMBOL, got %+v", rep.Violations)
		}
	})

	t.Run("detects abandoned legacy symbol when its call site is removed in diff", func(t *testing.T) {
		dir := initHygieneRepo(t)
		runGitTest(t, dir, "checkout", "-b", "feat/drop-call")
		// Remove call to LegacyAuth() in main.go, but leave LegacyAuth defined in internal/auth/legacy_handler.go.
		writeFile(t, dir, "cmd/api/main.go", "package main\n\nfunc main() {}\n")
		runGitTest(t, dir, "add", ".")
		runGitTest(t, dir, "commit", "-m", "refactor: drop caller without removing legacy symbol")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:       dir,
			BaseRef:       "main",
			StrictOrphans: true,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !hasViolation(rep, ViolationOrphanSymbol) {
			t.Fatalf("expected ORPHAN_SYMBOL for abandoned LegacyAuth, got %+v", rep.Violations)
		}
	})

	t.Run("detects orphan Go file added in same package as existing sibling", func(t *testing.T) {
		dir := initHygieneRepo(t)
		// Same package as internal/auth/legacy_handler.go, and cmd/api/main.go already imports internal/auth.
		// Mentioning the symbol only in a comment in the sibling must NOT count as consumption.
		writeFile(t, dir, "internal/auth/legacy_handler.go", "package auth\n\n// SiblingOrphan is only mentioned in a comment.\nfunc LegacyAuth() string { return \"old\" }\n")
		writeFile(t, dir, "internal/auth/orphan_sibling.go", "package auth\n\nfunc SiblingOrphan() string { return \"dead\" }\n")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:       dir,
			BaseRef:       "main",
			StrictOrphans: true,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !hasViolation(rep, ViolationOrphanFile) {
			t.Fatalf("expected ORPHAN_FILE for unreferenced same-package Go file, got %+v", rep.Violations)
		}
		if !hasViolation(rep, ViolationOrphanSymbol) {
			t.Fatalf("expected ORPHAN_SYMBOL for SiblingOrphan, got %+v", rep.Violations)
		}
	})

	t.Run("passes when same-package Go file exported symbol is referenced by sibling", func(t *testing.T) {
		dir := initHygieneRepo(t)
		writeFile(t, dir, "internal/auth/defaults.go", "package auth\n\nconst DefaultRealm = \"api\"\n")
		writeFile(t, dir, "internal/auth/legacy_handler.go", "package auth\n\nfunc LegacyAuth() string { return DefaultRealm }\n")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:       dir,
			BaseRef:       "main",
			StrictOrphans: true,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !rep.Passed {
			t.Fatalf("expected PASS when sibling consumes exported const, got %+v", rep.Violations)
		}
	})

	t.Run("detects orphan same-package Go file with only unexported symbols", func(t *testing.T) {
		dir := initHygieneRepo(t)
		writeFile(t, dir, "internal/auth/unexported_dead.go", "package auth\n\nfunc privateHelper() int { return 1 }\n")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:       dir,
			BaseRef:       "main",
			StrictOrphans: true,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !hasViolation(rep, ViolationOrphanFile) {
			t.Fatalf("expected ORPHAN_FILE for unexported-only Go file, got %+v", rep.Violations)
		}
	})

	t.Run("allows Go file with init() when package is blank-imported externally", func(t *testing.T) {
		dir := initHygieneRepo(t)
		writeFile(t, dir, "internal/driver/register.go", "package driver\n\nfunc init() {}\n")
		writeFile(t, dir, "cmd/api/main.go", "package main\n\nimport (\n\t\"example.com/demo/internal/auth\"\n\t_ \"example.com/demo/internal/driver\"\n)\n\nfunc main() { _ = auth.LegacyAuth() }\n")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:       dir,
			BaseRef:       "main",
			StrictOrphans: true,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !rep.Passed {
			t.Fatalf("expected PASS for blank-imported init() file, got %+v", rep.Violations)
		}
	})

	t.Run("detects unused exported var, const, and type added in modified Go file", func(t *testing.T) {
		dir := initHygieneRepo(t)
		runGitTest(t, dir, "checkout", "-b", "feat/add-vars-consts")
		writeFile(t, dir, "internal/auth/legacy_handler.go", `package auth

type UnusedConfig struct {
	Timeout int
}

const (
	UnusedConst = "x"
	hiddenConst = "y"
)

var UnusedVar, PublicOutputVar = 1, 2

func LegacyAuth() string { return "old" }
`)
		runGitTest(t, dir, "add", ".")
		runGitTest(t, dir, "commit", "-m", "feat: add exported type, var, const")

		tc := contract.TaskContract{
			PublicOutputs: []string{"PublicOutputVar"},
		}
		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:       dir,
			BaseRef:       "main",
			Contract:      tc,
			StrictOrphans: true,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		joined := FormatHygieneReport(rep)
		for _, expected := range []string{"UnusedConfig", "UnusedConst", "UnusedVar"} {
			if !strings.Contains(joined, expected) {
				t.Fatalf("expected ORPHAN_SYMBOL for %q in report:\n%s", expected, joined)
			}
		}
		if strings.Contains(joined, "PublicOutputVar") {
			t.Fatalf("did not expect violation for declared PublicOutputVar:\n%s", joined)
		}
		if strings.Contains(joined, "hiddenConst") {
			t.Fatalf("did not expect violation for unexported hiddenConst:\n%s", joined)
		}
	})

	t.Run("detects orphan non-Go file and generic exported function", func(t *testing.T) {
		dir := initHygieneRepo(t)
		writeFile(t, dir, "web/utils/parser.ts", "export function parsePayload(x: string) { return x }\n")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:       dir,
			BaseRef:       "main",
			StrictOrphans: true,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !hasViolation(rep, ViolationOrphanFile) || !hasViolation(rep, ViolationOrphanSymbol) {
			t.Fatalf("expected ORPHAN_FILE and ORPHAN_SYMBOL for TS file, got %+v", rep.Violations)
		}
	})

	t.Run("passes when non-Go file is imported and symbol is consumed", func(t *testing.T) {
		dir := initHygieneRepo(t)
		writeFile(t, dir, "web/utils/parser.ts", "export function parsePayload(x: string) { return x }\n")
		writeFile(t, dir, "web/index.ts", "import { parsePayload } from './utils/parser'\nexport const out = parsePayload('ok')\n")

		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:       dir,
			BaseRef:       "main",
			StrictOrphans: true,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !rep.Passed {
			t.Fatalf("expected PASS for consumed TS file, got %+v", rep.Violations)
		}
	})
}

func TestHygieneOrphanHelpers(t *testing.T) {
	t.Parallel()

	t.Run("extractGoExportedSymbols extracts func, type, var, and const", func(t *testing.T) {
		src := `package demo

type ExportedType struct{}
type unexportedType struct{}

const ExportedConst = 1
const (
	GroupedConstA = iota
	groupedConstB
)

var ExportedVar = "a"
var (
	MultiVarA, multiVarB, MultiVarC = 1, 2, 3
)

func ExportedFunc() {}
func unexportedFunc() {}
`
		decls := extractGoExportedSymbols("demo.go", src)
		got := make(map[string]bool, len(decls))
		for _, d := range decls {
			got[d.Name] = true
		}
		for _, want := range []string{"ExportedType", "ExportedConst", "GroupedConstA", "ExportedVar", "MultiVarA", "MultiVarC", "ExportedFunc"} {
			if !got[want] {
				t.Fatalf("expected exported symbol %q, got %+v", want, decls)
			}
		}
		for _, unwanted := range []string{"unexportedType", "groupedConstB", "multiVarB", "unexportedFunc"} {
			if got[unwanted] {
				t.Fatalf("unexpected unexported symbol %q in %+v", unwanted, decls)
			}
		}
	})

	t.Run("extractGoExportedSymbols and hasGoInitFunc handle invalid Go syntax", func(t *testing.T) {
		if decls := extractGoExportedSymbols("broken.go", "package {{{"); decls != nil {
			t.Fatalf("expected nil on syntax error, got %+v", decls)
		}
		if hasGoInitFunc("broken.go", "package {{{") {
			t.Fatal("expected false on syntax error")
		}
	})

	t.Run("readGoModulePath handles missing and module-less go.mod", func(t *testing.T) {
		emptyDir := t.TempDir()
		if mod := readGoModulePath(emptyDir); mod != "" {
			t.Fatalf("expected empty module path when go.mod missing, got %q", mod)
		}
		writeFile(t, emptyDir, "go.mod", "go 1.22\n")
		if mod := readGoModulePath(emptyDir); mod != "" {
			t.Fatalf("expected empty module path when module directive missing, got %q", mod)
		}
	})

	t.Run("matchesAnyTarget supports exact, glob, and recursive patterns", func(t *testing.T) {
		targets := []string{"cmd/aidd/main.go", "internal/gate/**", "internal/cli/**/*.go", "pkg/*.go"}
		cases := []struct {
			path string
			want bool
		}{
			{"cmd/aidd/main.go", true},
			{"internal/gate/sub/deep.go", true},
			{"internal/cli/sub/registry.go", true},
			{"internal/cli/sub/notes.txt", false},
			{"pkg/foo.go", true},
			{"other/bar.go", false},
		}
		for _, tc := range cases {
			if got := matchesAnyTarget(tc.path, targets); got != tc.want {
				t.Fatalf("matchesAnyTarget(%q) = %v, want %v", tc.path, got, tc.want)
			}
		}
	})
}

func TestHygieneStage4_ScopeBoundariesAndCLI(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("blocks out-of-scope edits", func(t *testing.T) {
		dir := initHygieneRepo(t)
		writeFile(t, dir, "README.md", "# touched outside scope\n")

		tc := contract.TaskContract{
			TargetFiles: []string{"internal/auth/*"},
		}
		rep, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:       dir,
			BaseRef:       "main",
			Contract:      tc,
			StrictOrphans: true,
		})
		if err != nil {
			t.Fatalf("CheckHygiene error: %v", err)
		}
		if !hasViolation(rep, ViolationOutOfScopeFile) {
			t.Fatalf("expected OUT_OF_SCOPE_FILE, got %+v", rep.Violations)
		}
		formatted := FormatHygieneReport(rep)
		if !strings.Contains(formatted, "[FAIL] HYGIENE_GATE") || !strings.Contains(formatted, "[OUT_OF_SCOPE_FILE]") {
			t.Fatalf("unexpected formatted output:\n%s", formatted)
		}
	})

	t.Run("CLI --hygiene-only passes and fails with JSON and text output", func(t *testing.T) {
		dir := initHygieneRepo(t)
		contractFile := filepath.Join(dir, "contract.json")
		writeFile(t, dir, "contract.json", `{"task_id":"clean-check"}`)

		// Clean repo passes --hygiene-only
		var out, errBuf bytes.Buffer
		code := RunCLI(ctx, []string{"--repo", dir, "--base-ref", "main", "--contract", contractFile, "--hygiene-only"}, &out, &errBuf)
		if code != 0 || !strings.Contains(out.String(), "[PASS] HYGIENE_GATE") {
			t.Fatalf("expected PASS (code 0), got code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		// Add forbidden file -> --hygiene-only --json fails fast
		writeFile(t, dir, "internal/auth/service_v2.go", "package auth\n\nfunc DeadV2() {}\n")
		out.Reset()
		errBuf.Reset()
		code = RunCLI(ctx, []string{"--repo", dir, "--base-ref", "main", "--hygiene-only", "--json"}, &out, &errBuf)
		if code != 1 {
			t.Fatalf("expected exit 1 on hygiene violation, got %d", code)
		}
		var rep HygieneReport
		if err := json.Unmarshal(out.Bytes(), &rep); err != nil || rep.Passed {
			t.Fatalf("expected failed JSON HygieneReport, got err=%v out=%s", err, out.String())
		}
	})

	t.Run("empty repo dir returns error", func(t *testing.T) {
		if _, err := CheckHygiene(ctx, HygieneRequest{RepoDir: ""}); err == nil {
			t.Fatal("expected error for empty RepoDir")
		}
	})
}
