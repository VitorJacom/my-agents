package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

const genericGateFailPlaceholder = "contract integration gate failed; inspect the deterministic gate report"

func TestRunCLIWorkflowGatePersistsHygieneFindings(t *testing.T) {
	repo, sandbox, engine, state := workflowGateFixtureWithOptions(t, false, false, true)
	args := []string{
		"--workflow-id", state.ID,
		"--workflow-repo", repo,
		"--repo", sandbox,
		"--go-test-packages", "./...",
		"--min-coverage", "0",
		"--json",
	}
	var stdout, stderr bytes.Buffer
	if code := RunCLI(context.Background(), args, &stdout, &stderr); code != 1 {
		t.Fatalf("hygiene fail exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}

	stored, err := engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Stage != workflow.StageImplement {
		t.Fatalf("expected StageImplement after hygiene failure, got %s", stored.Stage)
	}
	if len(stored.Findings) == 0 {
		t.Fatalf("expected concise hygiene findings, got empty slice")
	}
	for _, f := range stored.Findings {
		if f == genericGateFailPlaceholder {
			t.Fatalf("unexpected generic placeholder finding: %q", f)
		}
	}
	joined := strings.Join(stored.Findings, "\n")
	if !strings.Contains(joined, "[OUT_OF_SCOPE_FILE] extra.txt ->") {
		t.Fatalf("expected formatted OUT_OF_SCOPE_FILE finding for extra.txt, got: %v", stored.Findings)
	}
}

func TestRunCLIWorkflowGatePersistsConfinementFindings(t *testing.T) {
	repo, sandbox, engine, state := workflowGateFixtureWithOptions(t, false, false, false)
	args := []string{
		"--workflow-id", state.ID,
		"--workflow-repo", repo,
		"--repo", sandbox,
		"--go-test-packages", "./...",
		"--min-coverage", "0",
		"--qa-files", "src/app.go",
		"--json",
	}
	var stdout, stderr bytes.Buffer
	if code := RunCLI(context.Background(), args, &stdout, &stderr); code != 3 {
		t.Fatalf("confinement fail exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}

	stored, err := engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Stage != workflow.StageImplement {
		t.Fatalf("expected StageImplement after confinement failure, got %s", stored.Stage)
	}
	if len(stored.Findings) == 0 {
		t.Fatalf("expected confinement findings, got empty slice")
	}
	if stored.Findings[0] == genericGateFailPlaceholder {
		t.Fatalf("unexpected generic placeholder finding: %q", stored.Findings[0])
	}
	if !strings.Contains(stored.Findings[0], "qa-engineer") || !strings.Contains(stored.Findings[0], "src/app.go") {
		t.Fatalf("expected confinement message in findings, got: %v", stored.Findings)
	}
}

func TestRunCLIWorkflowGatePersistsTestFailureAndSpilledLogFindings(t *testing.T) {
	repo, sandbox, engine, state := workflowGateFixtureWithOptions(t, true, true, false)
	args := []string{
		"--workflow-id", state.ID,
		"--workflow-repo", repo,
		"--repo", sandbox,
		"--go-test-packages", "./...",
		"--min-coverage", "0",
		"--json",
	}
	var stdout, stderr bytes.Buffer
	if code := RunCLI(context.Background(), args, &stdout, &stderr); code != 1 {
		t.Fatalf("test fail exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}

	var result JoinPointResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode gate result: %v\n%s", err, stdout.String())
	}
	if result.RawLogPath == "" {
		t.Fatalf("expected spilled raw log path for verbose failing test output, got empty RawLogPath")
	}
	if _, err := os.Stat(result.RawLogPath); err != nil {
		t.Fatalf("expected raw log file %q to exist: %v", result.RawLogPath, err)
	}
	absRepo, err := filepath.Abs(repo)
	if err != nil {
		t.Fatal(err)
	}
	absSandbox, err := filepath.Abs(sandbox)
	if err != nil {
		t.Fatal(err)
	}
	absRawLog, err := filepath.Abs(result.RawLogPath)
	if err != nil {
		t.Fatal(err)
	}
	relToRepo, err := filepath.Rel(absRepo, absRawLog)
	if err != nil || relToRepo == ".." || strings.HasPrefix(relToRepo, ".."+string(filepath.Separator)) {
		t.Fatalf("expected raw log %q under repo %q (rel=%q, err=%v)", absRawLog, absRepo, relToRepo, err)
	}
	relToSandbox, err := filepath.Rel(absSandbox, absRawLog)
	if err == nil && relToSandbox != ".." && !strings.HasPrefix(relToSandbox, ".."+string(filepath.Separator)) {
		t.Fatalf("expected raw log %q outside sandbox %q (rel=%q)", absRawLog, absSandbox, relToSandbox)
	}

	stored, err := engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Stage != workflow.StageImplement {
		t.Fatalf("expected StageImplement after test failure, got %s", stored.Stage)
	}
	if len(stored.Findings) < 2 {
		t.Fatalf("expected result message + raw_log finding, got: %v", stored.Findings)
	}
	for _, f := range stored.Findings {
		if f == genericGateFailPlaceholder {
			t.Fatalf("unexpected generic placeholder finding: %q", f)
		}
	}
	if !strings.Contains(stored.Findings[0], result.Message) {
		t.Fatalf("expected first finding to contain result message %q, got %q", result.Message, stored.Findings[0])
	}
	wantRawFinding := "raw_log: " + result.RawLogPath
	if stored.Findings[1] != wantRawFinding {
		t.Fatalf("expected second finding %q, got %q", wantRawFinding, stored.Findings[1])
	}
}

func TestRunCLIWorkflowGatePersistsCoverageFailureFindings(t *testing.T) {
	repo, sandbox, engine, state := workflowGateFixtureWithOptions(t, false, false, false)
	args := []string{
		"--workflow-id", state.ID,
		"--workflow-repo", repo,
		"--repo", sandbox,
		"--go-test-packages", "./...",
		"--min-coverage", "100",
		"--json",
	}
	var stdout, stderr bytes.Buffer
	if code := RunCLI(context.Background(), args, &stdout, &stderr); code != 1 {
		t.Fatalf("coverage fail exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}

	stored, err := engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Findings) == 0 {
		t.Fatalf("expected coverage failure finding, got empty slice")
	}
	if stored.Findings[0] == genericGateFailPlaceholder {
		t.Fatalf("unexpected generic placeholder finding: %q", stored.Findings[0])
	}
	if !strings.Contains(stored.Findings[0], "cobertura") {
		t.Fatalf("expected coverage reason in finding, got: %v", stored.Findings)
	}
}

func workflowGateFixtureWithOptions(t *testing.T, failingTest, verboseOutput, addOutOfScopeFile bool) (string, string, *workflow.Engine, workflow.WorkflowState) {
	t.Helper()
	repo := t.TempDir()
	gitGateTest(t, repo, "init", "-q", "-b", "main")
	gitGateTest(t, repo, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-qm", "initial")

	mainSource := "package main\nfunc helper(x int) int {\n\tif x > 0 {\n\t\treturn x\n\t}\n\treturn -x\n}\nfunc main() { _ = helper(1) }\n"
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte(mainSource), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.test/workflow-gate-findings\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var testSource string
	switch {
	case failingTest && verboseOutput:
		var b strings.Builder
		b.WriteString("package main\nimport \"testing\"\nfunc TestMainFunction(t *testing.T) {\n")
		for i := 0; i < DefaultMaxLines+15; i++ {
			fmt.Fprintf(&b, "\tt.Logf(\"verbose failure diagnostic line %02d\")\n", i)
		}
		b.WriteString("\tt.Fatal(\"verbose fixture failure\")\n}\n")
		testSource = b.String()
	case failingTest:
		testSource = "package main\nimport \"testing\"\nfunc TestMainFunction(t *testing.T) { main(); t.Fatal(\"fixture failure\") }\n"
	default:
		testSource = "package main\nimport \"testing\"\nfunc TestMainFunction(t *testing.T) { main() }\n"
	}
	if err := os.WriteFile(filepath.Join(repo, "main_test.go"), []byte(testSource), 0o600); err != nil {
		t.Fatal(err)
	}
	gitGateTest(t, repo, "add", ".")
	gitGateTest(t, repo, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", "add main")

	engine, err := workflow.Open(repo)
	if err != nil {
		t.Fatal(err)
	}
	state, _, err := engine.Start(workflow.StartRequest{Intent: "persist concise gate findings", Scope: workflow.ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageInitialize, Outcome: workflow.ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}
	artifactDir := filepath.Join(repo, ".mya", "workflows", state.ID, "artifacts")
	if err := os.MkdirAll(artifactDir, 0o700); err != nil {
		t.Fatal(err)
	}
	artifacts := make([]workflow.Artifact, 0, 5)
	for _, item := range []struct{ key, file string }{
		{"requirements", "requirements.md"},
		{"edge_cases", "edge-cases.md"},
		{"architecture", "architecture.md"},
		{"test_plan", "test-plan.md"},
		{"bolt_plan", "bolt-plan.md"},
	} {
		p := filepath.Join(artifactDir, item.file)
		if err := os.WriteFile(p, []byte(item.key+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		artifacts = append(artifacts, workflow.Artifact{Key: item.key, Path: filepath.ToSlash(filepath.Join(".mya", "workflows", state.ID, "artifacts", item.file))})
	}
	bolt := workflow.Bolt{
		ID:                 "bolt-1",
		Goal:               "persist concise findings",
		AcceptanceCriteria: []string{"findings recorded"},
		EdgeCases:          []string{"hygiene, confinement, coverage, spilled log"},
		TargetFiles:        []string{"main.go"},
		TestEvidence:       []string{"integration gate"},
		DefinitionOfDone:   []string{"gate passes"},
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageSpecify, Outcome: workflow.ResultComplete, Artifacts: artifacts, Bolts: []workflow.Bolt{bolt}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	approveGateTest(t, engine, state.ID)
	approveGateTest(t, engine, state.ID)

	sandbox := filepath.Join(repo, ".worktrees", "bolt")
	if err := os.MkdirAll(filepath.Dir(sandbox), 0o755); err != nil {
		t.Fatal(err)
	}
	gitGateTest(t, repo, "worktree", "add", "-b", "gate-findings-bolt", sandbox, "HEAD")
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StagePrepareSandbox, Outcome: workflow.ResultComplete, SandboxPath: ".worktrees/bolt"}, time.Now()); err != nil {
		t.Fatal(err)
	}

	if addOutOfScopeFile {
		if err := os.WriteFile(filepath.Join(sandbox, "extra.txt"), []byte("out of scope change\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitGateTest(t, sandbox, "add", "extra.txt")
		gitGateTest(t, sandbox, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", "touch out of scope file")
	}

	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageImplement, Outcome: workflow.ResultComplete, ContextID: "implementer"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage:     workflow.StageVerify,
		Outcome:   workflow.ResultComplete,
		ContextID: "quality-engineer",
		Evidence:  []workflow.Evidence{{Gate: "unit-tests", Verdict: "PASS", Checks: []workflow.EvidenceCheck{{Command: "true", ExitCode: 0}}}},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return repo, sandbox, engine, state
}
