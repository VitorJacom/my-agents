package guard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/adapter"
	"github.com/VitorJacom/my-agents/internal/workflow"
)

func authorizeWorkflowCommand(engine *workflow.Engine, command, workDir, repoRoot string, active []workflow.WorkflowState) Result {
	return authorizeWorkflowCommandWithSession(engine, command, workDir, repoRoot, active, "")
}

func TestWorkflowWritePolicyAllowsArtifactAndDeniesSourceBeforeApproval(t *testing.T) {
	root, engine, state := workflowFixture(t, false)
	artifact := filepath.Join(root, ".mya", "workflows", state.ID, "artifacts", "requirements.md")
	if err := engine.AuthorizeWrite(artifact); err != nil {
		t.Fatalf("artifact write should be allowed: %v", err)
	}
	if err := engine.AuthorizeWrite(filepath.Join(root, "main.go")); err == nil {
		t.Fatal("source write should be denied before approval")
	}
}

func TestWorkflowArtifactDirectorySymlinkCannotEscapeRepository(t *testing.T) {
	root, engine, state := workflowFixture(t, false)
	artifactDir := filepath.Join(root, ".mya", "workflows", state.ID, "artifacts")
	outside := filepath.Join(t.TempDir(), "outside-artifacts")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, artifactDir); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	if err := engine.AuthorizeWrite(filepath.Join(artifactDir, "requirements.md")); err == nil {
		t.Fatal("artifact directory symlink must not redirect writes outside workflow storage")
	}
}

func TestWorkflowWritePolicyRestrictsApprovedSandboxTargets(t *testing.T) {
	root, engine, state := workflowFixture(t, true)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	if err := engine.AuthorizeWrite(filepath.Join(sandbox, "main.go")); err != nil {
		t.Fatalf("approved Bolt target should be allowed: %v", err)
	}
	if err := engine.AuthorizeWrite(filepath.Join(sandbox, "other.go")); err == nil {
		t.Fatal("out-of-target write should be denied")
	}
	outside := filepath.Join(root, "outside.go")
	if err := os.WriteFile(outside, []byte("package p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(sandbox, "main.go")
	if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := engine.AuthorizeWrite(link); err == nil {
		t.Fatal("symlink escape should be denied")
	}
	if state.Stage != workflow.StageImplement {
		t.Fatalf("fixture stage = %q, want implement", state.Stage)
	}
}

func TestWorkflowVerifyAllowsOnlyNewProtectedTestFiles(t *testing.T) {
	root, engine, state := workflowFixture(t, true)
	_, err := engine.Report(state.ID, workflow.StageResult{
		Stage: workflow.StageImplement, Outcome: workflow.ResultComplete, ContextID: "implementation-context",
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	state, err = engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.AuthorizeWrite(filepath.Join(root, ".worktrees", "bolt", "main.go")); !errors.Is(err, workflow.ErrWorkflowVerificationWriteBlocked) {
		t.Fatalf("implementation target should be rejected with role-specific error, got %v", err)
	}
	newTest := filepath.Join(root, ".worktrees", "bolt", "internal", "new_test.go")
	if err := os.MkdirAll(filepath.Dir(newTest), 0o700); err != nil {
		t.Fatal(err)
	}
	result := checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{
		ToolName: "write_file", TargetPath: newTest, CWD: filepath.Join(root, ".worktrees", "bolt"),
	}, time.Second)
	if !result.Allowed {
		t.Fatalf("new protected test should be allowed during verification: %+v", result)
	}
	if err := os.WriteFile(newTest, []byte("package p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result = checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{
		ToolName: "write_file", TargetPath: newTest, CWD: filepath.Join(root, ".worktrees", "bolt"),
	}, time.Second)
	if result.Allowed {
		t.Fatal("verification must not overwrite an existing protected test file")
	}
	if state.Stage != workflow.StageVerify {
		t.Fatalf("fixture stage = %q, want verify", state.Stage)
	}
}

func TestWorkflowPolicyDeniesSourceWriteThroughRuntimeAdapters(t *testing.T) {
	root, _, _ := workflowFixture(t, false)
	for _, tc := range []struct {
		name    string
		adapter adapter.RuntimeAdapter
		payload string
	}{
		{"agy", &adapter.AGYAdapter{}, `{"hookEventName":"PreToolUse","cwd":` + quoteJSON(root) + `,"toolCall":{"name":"write_file","args":{"Path":"main.go"}}}`},
		{"codex", &adapter.CodexAdapter{}, `{"tool_name":"apply_patch","cwd":` + quoteJSON(root) + `,"tool_input":{"command":"*** Begin Patch\n*** Update File: main.go\n@@\n+package p\n*** End Patch"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input, err := tc.adapter.DecodePreToolUse(strings.NewReader(tc.payload))
			if err != nil {
				t.Fatalf("decode hook payload: %v", err)
			}
			result := checkWorkflowPreToolUse(context.Background(), input, time.Second)
			if result.Allowed {
				t.Fatal("source write should be denied while workflow is active")
			}
		})
	}
}

func TestWorkflowRepositoryRootResolvesGitAndLocalDirectories(t *testing.T) {
	root, _, _ := workflowFixture(t, false)
	got, err := workflowRepositoryRoot(context.Background(), root, time.Second)
	if err != nil || got != root {
		t.Fatalf("Git repository root = %q, %v; want %q", got, err, root)
	}
	local := t.TempDir()
	got, err = workflowRepositoryRoot(context.Background(), local, time.Second)
	if err != nil || got != local {
		t.Fatalf("local directory root = %q, %v; want %q", got, err, local)
	}
}

func TestWorkflowPolicyChecksEveryApplyPatchTargetIncludingMoveTo(t *testing.T) {
	root, _, _ := workflowFixture(t, true)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	payload := `{"tool_name":"apply_patch","cwd":` + quoteJSON(sandbox) + `,"tool_input":{"command":"*** Begin Patch\n*** Update File: main.go\n*** Move to: renamed.go\n@@\n+package p\n*** Update File: other.go\n@@\n+package p\n*** End Patch"}}`
	input, err := (&adapter.CodexAdapter{}).DecodePreToolUse(strings.NewReader(payload))
	if err != nil {
		t.Fatalf("decode multi-file apply_patch payload: %v", err)
	}
	paths := targetPaths(input.TargetPaths)
	if len(paths) != 3 || paths[0] != "main.go" || paths[1] != "renamed.go" || paths[2] != "other.go" {
		t.Fatalf("decoded targets = %q, want source, move destination, and second file", paths)
	}
	input.CWD = sandbox
	result := checkWorkflowPreToolUse(context.Background(), input, time.Second)
	if result.Allowed {
		t.Fatal("patch containing targets outside the approved Bolt must be denied")
	}
}

func TestWorkflowPolicyKeepsApprovalOutsideAgentToolCalls(t *testing.T) {
	root, engine, state := workflowFixture(t, false)
	active, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{
		"mya workflow approve " + state.ID,
		"printf '{}' | mya workflow approve " + state.ID,
	} {
		result := authorizeWorkflowCommandWithSession(engine, command, root, root, active, "")
		if result.Allowed {
			t.Fatalf("agent command %q must not approve a human gate", command)
		}
	}
	result := authorizeWorkflowCommandWithSession(engine, "mya workflow status --json "+state.ID, root, root, active, "")
	if !result.Allowed {
		t.Fatalf("read-only workflow status should remain available: %+v", result)
	}
}

func TestWorkflowShellAllowlistRejectsCommandExecutionAndMakeTargets(t *testing.T) {
	unsafe := [][]string{
		{"go", "test", "-exec=sh -c true", "./..."},
		{"go", "build", "-toolexec=sh -c true", "./..."},
		{"go", "build", "./cmd/mya"},
		{"go", "vet", "-vettool=./tool", "./..."},
		{"make", "test"},
		{"find", ".", "-fls", "output.txt"},
		{"find", ".", "-okdir", "touch", "{}", ";"},
	}
	for _, args := range unsafe {
		if isBuildOrVerificationCommand(args) || isReadOnlyWorkflowCommand(args) {
			t.Errorf("command should not be allowlisted: %q", args)
		}
	}
	for _, args := range [][]string{{"go", "test", "-race", "-cover", "./..."}, {"go", "vet", "./..."}} {
		if !isBuildOrVerificationCommand(args) {
			t.Errorf("safe command should be allowlisted: %q", args)
		}
	}
}

func TestWorkflowCommandParserAndToolClassification(t *testing.T) {
	if paths := extractPatchPaths("*** Begin Patch\n*** Update File: a.go\n*** Move to: b.go\n*** Add File: c.go\n*** End Patch"); !equalPaths(paths, []string{"a.go", "b.go", "c.go"}) {
		t.Fatalf("patch paths = %q", paths)
	}
	for _, command := range []string{"", "echo ok; rm -rf .", "echo $(pwd)", "printf 'unterminated", "ls\ncat file"} {
		if _, err := tokenizeWorkflowCommand(command); err == nil {
			t.Errorf("ambiguous shell command %q should be rejected", command)
		}
	}
	segments, err := tokenizeWorkflowCommand("printf '{}' | mya workflow report wf-123")
	if err != nil || !pipelineFeedsWorkflowWithRoot(segments, "") {
		t.Fatalf("safe report pipeline rejected: segments=%q err=%v", segments, err)
	}
	for _, name := range []string{"write_file", "Edit", "apply_patch", "Write"} {
		if !isWorkflowWriteTool(name) {
			t.Errorf("write tool %q was not classified", name)
		}
	}
	for _, name := range []string{"bash", "run_command"} {
		if !isWorkflowShellTool(name) {
			t.Errorf("shell tool %q was not classified", name)
		}
	}
	if isWorkflowShellTool("read_file") || isWorkflowWriteTool("read_file") {
		t.Fatal("read tools must not be misclassified as shell or write tools")
	}
}

func TestWorkflowReadOnlyAndVerificationCommandBoundaries(t *testing.T) {
	for _, args := range [][]string{{"ls", "-la"}, {"find", ".", "-type", "f"}, {"git", "status", "--short"}, {"go", "list", "./..."}, {"go", "version"}} {
		if !isReadOnlyWorkflowCommand(args) {
			t.Errorf("read-only command %q was rejected", args)
		}
	}
	for _, args := range [][]string{{"git", "branch"}, {"git", "status", "--output=x"}, {"find", ".", "-delete"}} {
		if isReadOnlyWorkflowCommand(args) {
			t.Errorf("mutating or output-capable command %q was allowed", args)
		}
	}
	for _, arg := range []string{"./...", "./internal/workflow", "github.com/example/project"} {
		if !safePackageArgument(arg) {
			t.Errorf("safe package argument %q was rejected", arg)
		}
	}
	for _, arg := range []string{"/tmp/pkg", "../outside", "./internal/../outside", "bad;command"} {
		if safePackageArgument(arg) {
			t.Errorf("unsafe package argument %q was allowed", arg)
		}
	}
}

func TestWorkflowCommandAuthorizationAcrossStages(t *testing.T) {
	root, engine, state := workflowFixture(t, true)
	states, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		command string
		allowed bool
	}{
		{"mya workflow status " + state.ID, true},
		{"ls -la", true},
		{"git branch", false},
		{"go test -race -cover ./...", false}, // Not in the approved Bolt sandbox.
		{"mya sandbox create unexpected", false},
	} {
		result := authorizeWorkflowCommandWithSession(engine, tc.command, root, root, states, "")
		if result.Allowed != tc.allowed {
			t.Errorf("command %q allowed=%v reason=%q, want %v", tc.command, result.Allowed, result.Reason, tc.allowed)
		}
	}
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage: workflow.StageImplement, Outcome: workflow.ResultComplete, ContextID: "guard-implementer",
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	states, err = engine.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		command string
		allowed bool
	}{
		{"go test -race -cover ./...", true},
		{"go test -exec=sh ./...", false},
		{"gofmt -w main.go", false}, // Verification may not format implementation files.
	} {
		result := authorizeWorkflowCommandWithSession(engine, tc.command, sandbox, root, states, "")
		if result.Allowed != tc.allowed {
			t.Errorf("sandbox command %q allowed=%v reason=%q, want %v", tc.command, result.Allowed, result.Reason, tc.allowed)
		}
	}
}

func TestWorkflowIntegrationGateCommandIsAllowedOnlyForBoundReviewStage(t *testing.T) {
	root, engine, state := workflowFixture(t, true)
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageImplement, Outcome: workflow.ResultComplete, ContextID: "integration-implementer"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage: workflow.StageVerify, Outcome: workflow.ResultComplete, ContextID: "integration-quality",
		Evidence: []workflow.Evidence{{Gate: "tests", Verdict: "PASS", Checks: []workflow.EvidenceCheck{{Command: "go test ./...", ExitCode: 0}}}},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	states, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	command := "mya contract-integration-gate --workflow-id " + state.ID + " --workflow-repo " + root + " --repo " + sandbox + " --test-cmd 'go test ./...' --coverage 90 --json"
	if result := authorizeWorkflowCommandWithSession(engine, command, sandbox, root, states, ""); !result.Allowed {
		t.Fatalf("bound integration gate was denied: %+v", result)
	}
	command += " --test-exit-code 0"
	if result := authorizeWorkflowCommandWithSession(engine, command, sandbox, root, states, ""); result.Allowed {
		t.Fatal("simulated test exit code should not be allowed in a workflow gate")
	}
	command = "mya contract-integration-gate --workflow-id " + state.ID + " --workflow-repo " + root + " --repo " + sandbox + " --test-cmd 'rm -rf .' --coverage 90 --json"
	if result := authorizeWorkflowCommandWithSession(engine, command, sandbox, root, states, ""); result.Allowed {
		t.Fatal("arbitrary shell command should not be accepted as a workflow gate test")
	}
}

func TestWorkflowPrepareSandboxCommandIsOnlyAllowedAtSandboxStage(t *testing.T) {
	root, engine, state := workflowFixture(t, false)
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageInitialize, Outcome: workflow.ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}
	keys := []string{"requirements", "edge_cases", "architecture", "test_plan", "bolt_plan"}
	artifacts := make([]workflow.Artifact, 0, len(keys))
	for _, key := range keys {
		relative := filepath.Join(".mya", "workflows", state.ID, "artifacts", key+".md")
		contents := []byte(key + "\n")
		absolute := filepath.Join(root, relative)
		if err := os.MkdirAll(filepath.Dir(absolute), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(absolute, contents, 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(contents)
		artifacts = append(artifacts, workflow.Artifact{Key: key, Path: filepath.ToSlash(relative), Fingerprint: hex.EncodeToString(sum[:])})
	}
	bolt := workflow.Bolt{ID: "one", Goal: "one", AcceptanceCriteria: []string{"works"}, EdgeCases: []string{"empty"}, TargetFiles: []string{"main.go"}, TestEvidence: []string{"go test ./..."}, DefinitionOfDone: []string{"passes"}}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageSpecify, Outcome: workflow.ResultComplete, Artifacts: artifacts, Bolts: []workflow.Bolt{bolt}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	approveCurrent(t, engine, state.ID)
	approveCurrent(t, engine, state.ID)
	states, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}
	result := authorizeWorkflowCommandWithSession(engine, "mya sandbox create aidlc-bolt", root, root, states, "")
	if !result.Allowed {
		t.Fatalf("sandbox creation at prepare stage denied: %+v", result)
	}
}

func equalPaths(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func workflowFixture(t *testing.T, approved bool) (string, *workflow.Engine, workflow.WorkflowState) {
	t.Helper()
	root := t.TempDir()
	git(t, root, "init", "-q")
	git(t, root, "config", "user.email", "guard-test@example.invalid")
	git(t, root, "config", "user.name", "Guard Test")
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, root, "add", "main.go")
	git(t, root, "commit", "-qm", "initial")
	engine, err := workflow.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	state, _, err := engine.Start(workflow.StartRequest{Intent: "guard policy", Scope: workflow.ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !approved {
		return root, engine, state
	}

	_, err = engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageInitialize, Outcome: workflow.ResultComplete}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	bolt := workflow.Bolt{
		ID: "bolt-1", Goal: "update main", AcceptanceCriteria: []string{"works"}, EdgeCases: []string{"empty"},
		TargetFiles: []string{"main.go"}, TestEvidence: []string{"go test ./..."}, DefinitionOfDone: []string{"verified"},
	}
	keys := []string{"requirements", "edge_cases", "architecture", "test_plan", "bolt_plan"}
	artifacts := make([]workflow.Artifact, 0, len(keys))
	for _, key := range keys {
		relative := filepath.Join(".mya", "workflows", state.ID, "artifacts", key+".md")
		absolute := filepath.Join(root, relative)
		if err := os.MkdirAll(filepath.Dir(absolute), 0o700); err != nil {
			t.Fatal(err)
		}
		contents := []byte(key + "\n")
		if err := os.WriteFile(absolute, contents, 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(contents)
		artifacts = append(artifacts, workflow.Artifact{Key: key, Path: filepath.ToSlash(relative), Fingerprint: hex.EncodeToString(sum[:])})
	}
	_, err = engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageSpecify, Outcome: workflow.ResultComplete, Artifacts: artifacts, Bolts: []workflow.Bolt{bolt}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	approveCurrent(t, engine, state.ID)
	approveCurrent(t, engine, state.ID)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	if err := os.MkdirAll(filepath.Dir(sandbox), 0o700); err != nil {
		t.Fatal(err)
	}
	git(t, root, "worktree", "add", "--detach", sandbox, "HEAD")
	_, err = engine.Report(state.ID, workflow.StageResult{Stage: workflow.StagePrepareSandbox, Outcome: workflow.ResultComplete, SandboxPath: ".worktrees/bolt"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	state, err = engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	return root, engine, state
}

func approveCurrent(t *testing.T, engine *workflow.Engine, id string) {
	t.Helper()
	state, err := engine.State(id)
	if err != nil {
		t.Fatal(err)
	}
	pending := state.PendingApproval
	if pending == nil {
		t.Fatalf("expected pending approval at %q", state.Stage)
	}
	_, err = engine.Approve(id, workflow.HumanDecision{Kind: workflow.DecisionApprove, Gate: pending.Gate, EventID: pending.EventID, Fingerprint: pending.Fingerprint}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, output)
	}
}

func quoteJSON(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}
