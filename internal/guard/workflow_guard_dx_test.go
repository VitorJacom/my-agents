package guard

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestWorkflowIntegrationGateGoModeAndRepoRootCWD(t *testing.T) {
	root, engine, state := workflowReviewFixture(t)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	active, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}
	base := "mya contract-integration-gate --workflow-id " + state.ID + " --workflow-repo " + root

	for _, tc := range []struct {
		name    string
		command string
		cwd     string
		allowed bool
	}{
		{"sandbox cwd with repo", base + " --repo=" + sandbox + " --go-test-packages=./... --go-cover-packages './internal/...' --min-coverage 85 --json --test-timeout=60", sandbox, true},
		{"sandbox cwd default repo", base + " --go-test-packages './...' --json", sandbox, true},
		{"root cwd explicit sandbox repo", base + " --repo " + sandbox + " --go-test-packages './...' --go-cover-packages=./internal/... --json", root, true},
		{"root cwd missing repo", base + " --go-test-packages './...' --json", root, false},
		{"root cwd repo is root", base + " --repo " + root + " --go-test-packages './...' --json", root, false},
		{"root cwd repo is outside", base + " --repo " + t.TempDir() + " --go-test-packages './...' --json", root, false},
		{"manual coverage bypass", base + " --repo " + sandbox + " --go-test-packages './...' --coverage 100", sandbox, false},
		{"hygiene bypass", base + " --repo " + sandbox + " --go-test-packages './...' --skip-hygiene", sandbox, false},
		{"false-valued hygiene bypass flag", base + " --repo " + sandbox + " --go-test-packages './...' --skip-hygiene=false", sandbox, false},
		{"hygiene only bypass", base + " --repo " + sandbox + " --go-test-packages './...' --hygiene-only", sandbox, false},
		{"bad package pattern", base + " --repo " + sandbox + " --go-test-packages './...,../outside'", sandbox, false},
		{"bad coverage package pattern", base + " --repo " + sandbox + " --go-test-packages './...' --go-cover-packages './...,../outside'", sandbox, false},
		{"unknown flag", base + " --repo " + sandbox + " --go-test-packages './...' --unknown", sandbox, false},
		{"test exit simulation", base + " --repo " + sandbox + " --go-test-packages './...' --test-exit-code=0", sandbox, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := authorizeWorkflowCommand(engine, tc.command, tc.cwd, root, active)
			if result.Allowed != tc.allowed {
				t.Fatalf("allowed=%v, want %v; reason=%q", result.Allowed, tc.allowed, result.Reason)
			}
		})
	}

	preReviewRoot, preReviewEngine, preReviewState := workflowFixture(t, true)
	preReviewSandbox := filepath.Join(preReviewRoot, ".worktrees", "bolt")
	preReviewActive, err := preReviewEngine.List()
	if err != nil {
		t.Fatal(err)
	}
	preReviewCommand := "mya contract-integration-gate --workflow-id " + preReviewState.ID + " --workflow-repo " + preReviewRoot + " --repo " + preReviewSandbox + " --go-test-packages './...'"
	if result := authorizeWorkflowCommand(preReviewEngine, preReviewCommand, preReviewSandbox, preReviewRoot, preReviewActive); result.Allowed {
		t.Fatal("Go integration gate must be blocked before Review")
	}
}

func TestWorkflowIntegrationGateLegacyModeRemainsBoundAndFailClosed(t *testing.T) {
	root, engine, state := workflowReviewFixture(t)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	active, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}
	base := "mya gate --workflow-id " + state.ID + " --workflow-repo " + root + " --repo " + sandbox
	for _, tc := range []struct {
		name    string
		flags   string
		allowed bool
	}{
		{"valid legacy command", "--test-cmd 'go test ./...' --coverage 90 --json", true},
		{"flag equals values", "--test-cmd='go vet ./...' --coverage=90 --json=true", true},
		{"simulated exit", "--test-cmd 'go test ./...' --coverage 90 --test-exit-code=0", false},
		{"skip hygiene", "--test-cmd 'go test ./...' --coverage 90 --skip-hygiene", false},
		{"hygiene only", "--test-cmd 'go test ./...' --coverage 90 --hygiene-only", false},
		{"Go mode mixed in", "--test-cmd 'go test ./...' --coverage 90 --go-test-packages './...'", false},
		{"Go coverage mode mixed in", "--test-cmd 'go test ./...' --coverage 90 --go-cover-packages './...'", false},
		{"unsafe test command", "--test-cmd 'go test -exec=sh ./...' --coverage 90", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := authorizeWorkflowCommand(engine, base+" "+tc.flags, sandbox, root, active)
			if result.Allowed != tc.allowed {
				t.Fatalf("allowed=%v, want %v; reason=%q", result.Allowed, tc.allowed, result.Reason)
			}
		})
	}

	implementRoot, implementEngine, implementState := workflowFixture(t, true)
	implementSandbox := filepath.Join(implementRoot, ".worktrees", "bolt")
	implementActive, err := implementEngine.List()
	if err != nil {
		t.Fatal(err)
	}
	command := "mya gate --workflow-id " + implementState.ID + " --workflow-repo " + implementRoot + " --repo " + implementSandbox + " --test-cmd 'go test ./...' --coverage 90"
	if result := authorizeWorkflowCommand(implementEngine, command, implementSandbox, implementRoot, implementActive); result.Allowed {
		t.Fatal("integration gate must be blocked before Review")
	}
}

func TestReadOnlyWorkflowGitCWDAndMYACommands(t *testing.T) {
	root, _, _ := workflowFixture(t, true)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	for _, args := range [][]string{
		{"git", "-C", sandbox, "status", "--short"},
		{"git", "-C" + sandbox, "diff", "--stat"},
		{"git", "-C", sandbox, "check-ignore", "coverage.out"},
		{"mya", "validate-interface-contract", filepath.Join(root, "plan.md")},
		{"mya", "version"},
		{"mya", "trace", "--tail", "10"},
		{"mya", "sandbox", "list", "--repo", root, "--json"},
	} {
		if !isReadOnlyWorkflowCommand(args) {
			t.Errorf("read-only command %q was denied", args)
		}
	}
	for _, args := range [][]string{
		{"git", "-C", sandbox, "diff", "--output=/tmp/x"},
		{"git", "-C", sandbox, "diff", "-o", "/tmp/x"},
		{"git", "-C", sandbox, "diff", "--ext-diff"},
		{"git", "-C", sandbox, "checkout", "main"},
		{"git", "-C", sandbox, "check-ignore", "--stdin"},
		{"mya", "validate-interface-contract", "--json", "plan.md"},
		{"mya", "guard"},
		{"mya", "trace", "--clear"},
		{"mya", "sandbox", "clean", "bolt"},
		{"mya", "sandbox", "integrate", "--target", "integration", "bolt"},
	} {
		if isReadOnlyWorkflowCommand(args) {
			t.Errorf("mutating or unsupported command %q was allowlisted", args)
		}
	}

	active, err := workflowFixtureActive(t, root)
	if err != nil {
		t.Fatal(err)
	}
	state := active[0]
	engine, err := workflow.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"mya guard", "mya workflow approve " + state.ID, "mya sandbox integrate --target integration bolt", "mya sandbox clean bolt"} {
		if result := authorizeWorkflowCommand(engine, command, sandbox, root, active); result.Allowed {
			t.Errorf("active workflow command %q should remain blocked", command)
		}
	}
}

func TestWorkflowGoAndMakeVerificationCommandsStayInApprovedSandbox(t *testing.T) {
	root, engine, _ := workflowFixture(t, true)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	active, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}
	allowed := []struct {
		command string
		cwd     string
	}{
		{"go test -C " + sandbox + " -race ./...", root},
		{"go vet -C " + sandbox + " ./...", root},
		{"make -C " + sandbox + " vet", root},
		{"make -C " + sandbox + " test", root},
		{"make -C " + sandbox + " demo", root},
		{"make vet", sandbox},
		{"make test", sandbox},
		{"make demo", sandbox},
		{"go test -race ./...", sandbox},
	}
	for _, tc := range allowed {
		if result := authorizeWorkflowCommand(engine, tc.command, tc.cwd, root, active); !result.Allowed {
			t.Errorf("safe verification command %q from %q denied: %s", tc.command, tc.cwd, result.Reason)
		}
	}
	blocked := []struct {
		command string
		cwd     string
	}{
		{"go test -C " + root + " -race ./...", root},
		{"go test -C " + t.TempDir() + " ./...", root},
		{"go test -C " + sandbox + " -coverprofile=coverage.out ./...", root},
		{"go test -C " + sandbox + " -exec=sh ./...", root},
		{"go test -C " + sandbox + " -o /tmp/test ./...", root},
		{"go vet -C " + root + " ./...", sandbox},
		{"make -C " + root + " vet", root},
		{"make -C " + sandbox + " -f Makefile vet", root},
		{"make -C " + sandbox + " -e vet", root},
		{"make -C " + sandbox + " VAR=1 test", root},
		{"make -C " + sandbox + " clean", root},
		{"make -C " + sandbox + " build", root},
		{"make clean", sandbox},
	}
	for _, tc := range blocked {
		if result := authorizeWorkflowCommand(engine, tc.command, tc.cwd, root, active); result.Allowed {
			t.Errorf("unsafe or misdirected command %q from %q was allowed", tc.command, tc.cwd)
		}
	}

	reviewRoot, reviewEngine, _ := workflowReviewFixture(t)
	reviewSandbox := filepath.Join(reviewRoot, ".worktrees", "bolt")
	reviewActive, err := reviewEngine.List()
	if err != nil {
		t.Fatal(err)
	}
	if result := authorizeWorkflowCommand(reviewEngine, "go vet -C "+reviewSandbox+" ./...", reviewRoot, reviewRoot, reviewActive); !result.Allowed {
		t.Fatalf("verification command against approved Review sandbox was denied: %+v", result)
	}

	verifyRoot, verifyEngine, verifyState := workflowFixture(t, true)
	if _, err := verifyEngine.Report(verifyState.ID, workflow.StageResult{Stage: workflow.StageImplement, Outcome: workflow.ResultComplete, ContextID: "dx-verify-implementer"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	verifyActive, err := verifyEngine.List()
	if err != nil {
		t.Fatal(err)
	}
	verifySandbox := filepath.Join(verifyRoot, ".worktrees", "bolt")
	for _, command := range []string{"go test -C " + verifySandbox + " -race ./...", "make -C " + verifySandbox + " vet"} {
		if result := authorizeWorkflowCommand(verifyEngine, command, verifyRoot, verifyRoot, verifyActive); !result.Allowed {
			t.Errorf("verification command %q was denied during Verify: %+v", command, result)
		}
	}
}

func workflowReviewFixture(t *testing.T) (string, *workflow.Engine, workflow.WorkflowState) {
	t.Helper()
	root, engine, state := workflowFixture(t, true)
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage: workflow.StageImplement, Outcome: workflow.ResultComplete, ContextID: "dx-implementer",
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage: workflow.StageVerify, Outcome: workflow.ResultComplete, ContextID: "dx-quality",
		Evidence: []workflow.Evidence{{Gate: "tests", Verdict: "PASS", Checks: []workflow.EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}}},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	state, err := engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Stage != workflow.StageReview {
		t.Fatalf("fixture stage = %q, want review", state.Stage)
	}
	if _, _, err := engine.VerifyImplementationFingerprint(state.ID); err != nil {
		t.Fatalf("fixture implementation fingerprint: %v", err)
	}
	return root, engine, state
}

func workflowFixtureActive(t *testing.T, root string) ([]workflow.WorkflowState, error) {
	t.Helper()
	engine, err := workflow.Open(root)
	if err != nil {
		return nil, err
	}
	return engine.List()
}
