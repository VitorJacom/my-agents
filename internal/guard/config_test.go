package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func initMultiStackGitRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()

	run := func(args ...string) {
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

	run("init", "-b", "main")
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(full), err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
	run("add", ".")
	run("commit", "-m", "chore: initial multi-stack commit")
	return dir
}

func TestLoadProjectConfig(t *testing.T) {
	t.Parallel()

	t.Run("missing config returns zero value and found false", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		cfg, found, err := LoadProjectConfig(dir)
		if err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
		if found {
			t.Fatal("expected found=false for missing .aidd.json")
		}
		if len(cfg.ProtectedTests) != 0 || cfg.DisableGoldenRule {
			t.Fatalf("expected zero ProjectConfig, got %+v", cfg)
		}
	})

	t.Run("valid config normalizes protected_tests and reads disable_golden_rule", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		raw := `{
			"protected_tests": [" test_*.py , *.test.ts ", "  ", "src/**/*.spec.ts"],
			"disable_golden_rule": true
		}`
		if err := os.WriteFile(filepath.Join(dir, ProjectConfigFilename), []byte(raw), 0o644); err != nil {
			t.Fatalf("write %s: %v", ProjectConfigFilename, err)
		}

		cfg, found, err := LoadProjectConfig(dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !found {
			t.Fatal("expected found=true for existing .aidd.json")
		}
		want := []string{"test_*.py", "*.test.ts", "src/**/*.spec.ts"}
		if !slices.Equal(cfg.ProtectedTests, want) {
			t.Fatalf("ProtectedTests=%v, want %v", cfg.ProtectedTests, want)
		}
		if !cfg.DisableGoldenRule {
			t.Fatal("expected DisableGoldenRule=true")
		}
	})

	t.Run("malformed JSON returns found true and error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ProjectConfigFilename), []byte(`{"protected_tests": [`), 0o644); err != nil {
			t.Fatalf("write %s: %v", ProjectConfigFilename, err)
		}

		_, found, err := LoadProjectConfig(dir)
		if !found {
			t.Fatal("expected found=true when malformed .aidd.json exists")
		}
		if err == nil {
			t.Fatal("expected error for malformed .aidd.json")
		}
		if !strings.Contains(err.Error(), ProjectConfigFilename) {
			t.Fatalf("expected error to mention %s, got %q", ProjectConfigFilename, err.Error())
		}
	})

	t.Run("unreadable config path (directory) returns error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, ProjectConfigFilename), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", ProjectConfigFilename, err)
		}

		_, found, err := LoadProjectConfig(dir)
		if found {
			t.Fatal("expected found=false when reading .aidd.json fails")
		}
		if err == nil {
			t.Fatal("expected error when .aidd.json is a directory")
		}
		if !strings.Contains(err.Error(), ProjectConfigFilename) {
			t.Fatalf("expected error to mention %s, got %q", ProjectConfigFilename, err.Error())
		}
	})
}

func TestIsGoldenRuleBypassed(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "one enables bypass", value: "1", want: true},
		{name: "lowercase true enables bypass", value: "true", want: true},
		{name: "padded uppercase TRUE enables bypass", value: " TRUE ", want: true},
		{name: "zero disables bypass", value: "0", want: false},
		{name: "false disables bypass", value: "false", want: false},
		{name: "empty disables bypass", value: "", want: false},
		{name: "yes does not enable bypass", value: "yes", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := IsGoldenRuleBypassed(func(key string) string {
				if key != "AIDD_ALLOW_TEST_EDIT" {
					t.Fatalf("unexpected env key %q", key)
				}
				return tc.value
			})
			if got != tc.want {
				t.Fatalf("IsGoldenRuleBypassed(%q)=%v, want %v", tc.value, got, tc.want)
			}
		})
	}

	t.Run("nil envLookup falls back to os.Getenv", func(t *testing.T) {
		t.Setenv("AIDD_ALLOW_TEST_EDIT", "1")
		if !IsGoldenRuleBypassed(nil) {
			t.Fatal("expected true when AIDD_ALLOW_TEST_EDIT=1")
		}

		t.Setenv("AIDD_ALLOW_TEST_EDIT", "0")
		if IsGoldenRuleBypassed(nil) {
			t.Fatal("expected false when AIDD_ALLOW_TEST_EDIT=0")
		}
	})
}

func TestGoldenRule_ProjectConfigAndBypass(t *testing.T) {
	ctx := context.Background()

	agyPayload := func(cwd string) string {
		return fmt.Sprintf(`{"hookEventName":"PreToolUse","cwd":%q,"toolCall":{"id":"tc-cfg","name":"run_command","args":{"CommandLine":"go test ./..."}}}`, cwd)
	}
	codexPayload := func(cwd string) string {
		return fmt.Sprintf(`{"tool_name":"Bash","tool_input":{"command":"go test ./..."},"cwd":%q}`, cwd)
	}

	t.Run("multi-stack .aidd.json blocks protected tests and allows production files", func(t *testing.T) {
		t.Setenv("AIDD_ALLOW_TEST_EDIT", "")

		dir := initMultiStackGitRepo(t, map[string]string{
			ProjectConfigFilename: `{"protected_tests": ["test_*.py", "*.test.ts", "src/**/*.spec.ts"]}`,
			"tests/test_auth.py":  "def test_ok():\n    assert True\n",
			"web/util.test.ts":    "test('ok', () => {});\n",
			"src/app/calc.spec.ts": "describe('calc', () => {});\n",
			"src/app/calc.ts":     "export const add = (a: number, b: number) => a + b;\n",
		})

		// Editing production file is allowed by both CheckProtectedFileEdit and CheckGoldenRule.
		if err := os.WriteFile(filepath.Join(dir, "src", "app", "calc.ts"), []byte("export const add = (a: number, b: number) => a + b + 0;\n"), 0o644); err != nil {
			t.Fatalf("edit calc.ts: %v", err)
		}
		resEdit, err := CheckProtectedFileEdit(ctx, dir, "src/app/calc.ts", nil, 10*time.Second)
		if err != nil || !resEdit.Allowed {
			t.Fatalf("expected src/app/calc.ts edit allowed, got res=%+v err=%v", resEdit, err)
		}
		resDiff, err := CheckGoldenRule(ctx, dir, "main", nil, 10*time.Second)
		if err != nil || !resDiff.Allowed {
			t.Fatalf("expected CheckGoldenRule to allow calc.ts edit, got res=%+v err=%v", resDiff, err)
		}

		// Modifying tracked tests/test_auth.py is blocked by both checks.
		resEdit, err = CheckProtectedFileEdit(ctx, dir, "tests/test_auth.py", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resEdit.Allowed || len(resEdit.Violations) != 1 || resEdit.Violations[0] != "tests/test_auth.py" {
			t.Fatalf("expected tests/test_auth.py blocked by CheckProtectedFileEdit, got %+v", resEdit)
		}

		// Modifying tracked src/app/calc.spec.ts is blocked by CheckProtectedFileEdit.
		resEdit, err = CheckProtectedFileEdit(ctx, dir, "src/app/calc.spec.ts", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resEdit.Allowed || len(resEdit.Violations) != 1 || resEdit.Violations[0] != "src/app/calc.spec.ts" {
			t.Fatalf("expected src/app/calc.spec.ts blocked by CheckProtectedFileEdit, got %+v", resEdit)
		}

		// Modifying tracked web/util.test.ts is blocked by CheckProtectedFileEdit.
		resEdit, err = CheckProtectedFileEdit(ctx, dir, "web/util.test.ts", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resEdit.Allowed || len(resEdit.Violations) != 1 || resEdit.Violations[0] != "web/util.test.ts" {
			t.Fatalf("expected web/util.test.ts blocked by CheckProtectedFileEdit, got %+v", resEdit)
		}

		// Tampering with both tests/test_auth.py and src/app/calc.spec.ts on disk is blocked by CheckGoldenRule.
		if err := os.WriteFile(filepath.Join(dir, "tests", "test_auth.py"), []byte("# tampered\n"), 0o644); err != nil {
			t.Fatalf("tamper test_auth.py: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "src", "app", "calc.spec.ts"), []byte("// tampered\n"), 0o644); err != nil {
			t.Fatalf("tamper calc.spec.ts: %v", err)
		}
		resDiff, err = CheckGoldenRule(ctx, dir, "main", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantViolations := []string{"src/app/calc.spec.ts", "tests/test_auth.py"}
		if resDiff.Allowed || !slices.Equal(resDiff.Violations, wantViolations) {
			t.Fatalf("expected violations %v, got %+v", wantViolations, resDiff)
		}
	})

	t.Run("multi-stack glob patterns in protected_tests cover nested and prefix forms", func(t *testing.T) {
		cases := []struct {
			file    string
			pattern string
			want    bool
		}{
			{file: "src/app/unit/calc.spec.ts", pattern: "src/**/unit/*.spec.ts", want: true},
			{file: "src/app/calc.ts", pattern: "src/**/unit/*.spec.ts", want: false},
			{file: "tests/test_auth.py", pattern: "tests/test_*.py", want: true},
			{file: "tests/e2e/login.spec.ts", pattern: "*e2e/login.spec.ts", want: true},
			{file: "tests/golden/case1.json", pattern: "tests/golden/", want: true},
			{file: "src/main.go", pattern: "tests/golden/", want: false},
		}
		for _, tc := range cases {
			if got := matchesProtected(tc.file, tc.pattern); got != tc.want {
				t.Fatalf("matchesProtected(%q, %q)=%v, want %v", tc.file, tc.pattern, got, tc.want)
			}
		}
	})

	t.Run("explicit --protected overrides .aidd.json protected_tests", func(t *testing.T) {
		t.Setenv("AIDD_ALLOW_TEST_EDIT", "")

		dir := initMultiStackGitRepo(t, map[string]string{
			ProjectConfigFilename: `{"protected_tests": ["test_*.py"]}`,
			"tests/test_auth.py":  "def test_ok():\n    assert True\n",
			"specs/custom.spec":   "spec v1\n",
		})

		if err := os.WriteFile(filepath.Join(dir, "tests", "test_auth.py"), []byte("# edited\n"), 0o644); err != nil {
			t.Fatalf("edit test_auth.py: %v", err)
		}

		// With explicit override targeting only *.spec, test_auth.py is allowed.
		res, err := CheckGoldenRule(ctx, dir, "main", []string{"*.spec"}, 10*time.Second)
		if err != nil || !res.Allowed {
			t.Fatalf("expected explicit --protected override to allow test_auth.py, got res=%+v err=%v", res, err)
		}
		resEdit, err := CheckProtectedFileEdit(ctx, dir, "specs/custom.spec", []string{"*.spec"}, 10*time.Second)
		if err != nil || resEdit.Allowed {
			t.Fatalf("expected explicit --protected override to block specs/custom.spec, got res=%+v err=%v", resEdit, err)
		}

		// Via RunCLI --protected flag, specs/custom.spec tampering fails while test_auth.py alone passes.
		var stdout, stderr bytes.Buffer
		code := RunCLI(ctx, []string{"--golden-rule", "--repo", dir, "--base", "main", "--protected", "*.spec"}, nil, &stdout, &stderr)
		if code != ExitCodeOK {
			t.Fatalf("expected ExitCodeOK with explicit --protected *.spec, got %d (stderr=%q)", code, stderr.String())
		}

		if err := os.WriteFile(filepath.Join(dir, "specs", "custom.spec"), []byte("spec v2\n"), 0o644); err != nil {
			t.Fatalf("edit custom.spec: %v", err)
		}
		stdout.Reset()
		stderr.Reset()
		code = RunCLI(ctx, []string{"--golden-rule", "--repo", dir, "--base", "main", "--protected", "*.spec"}, nil, &stdout, &stderr)
		if code != ExitCodeGoldenRule {
			t.Fatalf("expected ExitCodeGoldenRule for tampered specs/custom.spec, got %d (stderr=%q)", code, stderr.String())
		}
	})

	t.Run("disable_golden_rule true in .aidd.json allows tampered tests with warning", func(t *testing.T) {
		t.Setenv("AIDD_ALLOW_TEST_EDIT", "")

		dir := initMultiStackGitRepo(t, map[string]string{
			ProjectConfigFilename: `{"disable_golden_rule": true}`,
			"sample_test.go":      "package sample\n",
		})
		if err := os.WriteFile(filepath.Join(dir, "sample_test.go"), []byte("package sample\n// tampered\n"), 0o644); err != nil {
			t.Fatalf("tamper sample_test.go: %v", err)
		}

		resDiff, err := CheckGoldenRule(ctx, dir, "main", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !resDiff.Allowed || !strings.Contains(resDiff.Reason, "disabled by .aidd.json") {
			t.Fatalf("expected allowed with 'disabled by .aidd.json' reason, got %+v", resDiff)
		}

		resEdit, err := CheckProtectedFileEdit(ctx, dir, "sample_test.go", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !resEdit.Allowed || !strings.Contains(resEdit.Reason, "disabled by .aidd.json") {
			t.Fatalf("expected CheckProtectedFileEdit allowed with 'disabled by .aidd.json' reason, got %+v", resEdit)
		}

		// Runtime: agy
		var stdout, stderr bytes.Buffer
		code := RunCLI(ctx, []string{"--golden-rule", "--runtime", "agy"}, strings.NewReader(agyPayload(dir)), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("agy: expected exit 0, got %d (stderr=%q)", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "WARN [guard/golden-rule]") || !strings.Contains(stderr.String(), "disabled by .aidd.json") {
			t.Fatalf("agy: expected warning on stderr, got %q", stderr.String())
		}
		var agyResp map[string]string
		if err := json.Unmarshal(stdout.Bytes(), &agyResp); err != nil {
			t.Fatalf("agy: invalid JSON stdout %q: %v", stdout.String(), err)
		}
		if agyResp["decision"] != "allow" {
			t.Fatalf("agy: expected decision=allow, got %+v", agyResp)
		}

		// Runtime: codex
		stdout.Reset()
		stderr.Reset()
		code = RunCLI(ctx, []string{"--golden-rule", "--runtime", "codex"}, strings.NewReader(codexPayload(dir)), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("codex: expected exit 0, got %d (stderr=%q)", code, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Fatalf("codex: expected empty stdout on allow, got %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "WARN [guard/golden-rule]") || !strings.Contains(stderr.String(), "disabled by .aidd.json") {
			t.Fatalf("codex: expected warning on stderr, got %q", stderr.String())
		}
	})

	t.Run("AIDD_ALLOW_TEST_EDIT=1 bypasses golden rule with warning", func(t *testing.T) {
		t.Setenv("AIDD_ALLOW_TEST_EDIT", "1")

		dir := initMultiStackGitRepo(t, map[string]string{
			"sample_test.go": "package sample\n",
		})
		if err := os.WriteFile(filepath.Join(dir, "sample_test.go"), []byte("package sample\n// tampered\n"), 0o644); err != nil {
			t.Fatalf("tamper sample_test.go: %v", err)
		}

		resDiff, err := CheckGoldenRule(ctx, dir, "main", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !resDiff.Allowed || !strings.Contains(resDiff.Reason, "AIDD_ALLOW_TEST_EDIT") {
			t.Fatalf("expected allowed with AIDD_ALLOW_TEST_EDIT reason, got %+v", resDiff)
		}

		resEdit, err := CheckProtectedFileEdit(ctx, dir, "sample_test.go", nil, 10*time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !resEdit.Allowed || !strings.Contains(resEdit.Reason, "AIDD_ALLOW_TEST_EDIT") {
			t.Fatalf("expected CheckProtectedFileEdit allowed with AIDD_ALLOW_TEST_EDIT reason, got %+v", resEdit)
		}

		// Runtime: agy
		var stdout, stderr bytes.Buffer
		code := RunCLI(ctx, []string{"--golden-rule", "--runtime", "agy"}, strings.NewReader(agyPayload(dir)), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("agy: expected exit 0, got %d (stderr=%q)", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "WARN [guard/golden-rule]") || !strings.Contains(stderr.String(), "AIDD_ALLOW_TEST_EDIT") {
			t.Fatalf("agy: expected bypass warning on stderr, got %q", stderr.String())
		}
		var agyResp map[string]string
		if err := json.Unmarshal(stdout.Bytes(), &agyResp); err != nil {
			t.Fatalf("agy: invalid JSON stdout %q: %v", stdout.String(), err)
		}
		if agyResp["decision"] != "allow" {
			t.Fatalf("agy: expected decision=allow, got %+v", agyResp)
		}

		// Runtime: codex
		stdout.Reset()
		stderr.Reset()
		code = RunCLI(ctx, []string{"--golden-rule", "--runtime", "codex"}, strings.NewReader(codexPayload(dir)), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("codex: expected exit 0, got %d (stderr=%q)", code, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Fatalf("codex: expected empty stdout on allow, got %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "WARN [guard/golden-rule]") || !strings.Contains(stderr.String(), "AIDD_ALLOW_TEST_EDIT") {
			t.Fatalf("codex: expected bypass warning on stderr, got %q", stderr.String())
		}
	})

	t.Run("malformed .aidd.json fails closed across direct calls and runtimes", func(t *testing.T) {
		t.Setenv("AIDD_ALLOW_TEST_EDIT", "")

		dir := initMultiStackGitRepo(t, map[string]string{
			ProjectConfigFilename: `{invalid-json`,
			"sample_test.go":      "package sample\n",
		})

		if _, err := CheckGoldenRule(ctx, dir, "main", nil, 10*time.Second); err == nil {
			t.Fatal("expected CheckGoldenRule to return error on malformed .aidd.json")
		}
		if _, err := CheckProtectedFileEdit(ctx, dir, "sample_test.go", nil, 10*time.Second); err == nil {
			t.Fatal("expected CheckProtectedFileEdit to return error on malformed .aidd.json")
		}

		// Runtime: agy -> {"decision":"deny"}, exit 0, stderr diagnostic
		var stdout, stderr bytes.Buffer
		code := RunCLI(ctx, []string{"--golden-rule", "--runtime", "agy"}, strings.NewReader(agyPayload(dir)), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("agy: expected exit 0 for deny, got %d", code)
		}
		if !strings.Contains(stderr.String(), "FAIL [guard/golden-rule]") {
			t.Fatalf("agy: expected FAIL [guard/golden-rule] on stderr, got %q", stderr.String())
		}
		var agyResp map[string]string
		if err := json.Unmarshal(stdout.Bytes(), &agyResp); err != nil {
			t.Fatalf("agy: invalid JSON stdout %q: %v", stdout.String(), err)
		}
		if agyResp["decision"] != "deny" {
			t.Fatalf("agy: expected decision=deny, got %+v", agyResp)
		}

		// Runtime: codex -> {"decision":"block"}, exit 2, stderr diagnostic
		stdout.Reset()
		stderr.Reset()
		code = RunCLI(ctx, []string{"--golden-rule", "--runtime", "codex"}, strings.NewReader(codexPayload(dir)), &stdout, &stderr)
		if code != 2 {
			t.Fatalf("codex: expected exit 2 for block, got %d", code)
		}
		if !strings.Contains(stderr.String(), "FAIL [guard/golden-rule]") {
			t.Fatalf("codex: expected FAIL [guard/golden-rule] on stderr, got %q", stderr.String())
		}
		var codexResp map[string]string
		if err := json.Unmarshal(stdout.Bytes(), &codexResp); err != nil {
			t.Fatalf("codex: invalid JSON stdout %q: %v", stdout.String(), err)
		}
		if codexResp["decision"] != "block" {
			t.Fatalf("codex: expected decision=block, got %+v", codexResp)
		}
	})
}
