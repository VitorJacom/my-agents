package guard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/adapter"
	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestArtifactDirCreationCommandStageAndPathBoundaries(t *testing.T) {
	root := t.TempDir()
	artifactDir := filepath.Join(root, ".mya", "workflows", "wf-123", "artifacts")
	if err := os.MkdirAll(artifactDir, 0o700); err != nil {
		t.Fatal(err)
	}
	active := workflow.WorkflowState{ID: "wf-123", Status: workflow.StatusActive, Stage: workflow.StageSpecify}
	command := []string{"mkdir", "-p", filepath.Join(artifactDir, "nested")}
	if !isArtifactDirCreationCommand(command, root, root, []workflow.WorkflowState{active}) {
		t.Fatal("artifact directory creation should be allowed during specification")
	}
	for _, state := range []workflow.WorkflowState{
		{ID: "wf-123", Status: workflow.StatusActive, Stage: workflow.StageImplement},
		{ID: "wf-123", Status: workflow.StatusActive, Stage: workflow.StageVerify},
		{ID: "wf-123", Status: workflow.StatusAwaitingApproval, Stage: workflow.StageSpecify},
	} {
		if isArtifactDirCreationCommand(command, root, root, []workflow.WorkflowState{state}) {
			t.Errorf("artifact directory creation allowed for status=%q stage=%q", state.Status, state.Stage)
		}
	}

	rootAlias := filepath.Join(t.TempDir(), "workspace-link")
	if err := os.Symlink(root, rootAlias); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	aliasedTarget := filepath.Join(rootAlias, ".mya", "workflows", "wf-123", "artifacts", "nested")
	if !isArtifactDirCreationCommand([]string{"mkdir", "-p", aliasedTarget}, rootAlias, rootAlias, []workflow.WorkflowState{active}) {
		t.Fatal("workspace root reached through a symlink should be accepted")
	}
	if isArtifactDirCreationCommand([]string{"mkdir", "-p", filepath.Join(artifactDir, "..", "..", "..", "..", "outside")}, root, root, []workflow.WorkflowState{active}) {
		t.Fatal("path escaping artifact directory should be denied")
	}

	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(artifactDir, "escape")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	if isArtifactDirCreationCommand([]string{"mkdir", "-p", filepath.Join(escapeLink, "child")}, root, root, []workflow.WorkflowState{active}) {
		t.Fatal("symlink escape below artifact directory should be denied")
	}

	if err := os.Remove(escapeLink); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(artifactDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, artifactDir); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	if isArtifactDirCreationCommand([]string{"mkdir", "-p", filepath.Join(artifactDir, "child")}, root, root, []workflow.WorkflowState{active}) {
		t.Fatal("artifact directory that resolves through a symlink should be denied")
	}
}

func TestReadOnlyWorkflowCommandHardening(t *testing.T) {
	for _, name := range []string{"NotebookEdit", "MultiEdit"} {
		if !isWorkflowWriteTool(name) {
			t.Errorf("write tool %q was not classified", name)
		}
	}
	allowed := [][]string{
		{"which", "pytest"},
		{"command", "-v", "pytest"},
		{"command", "-V", "pytest", "npm"},
		{"git", "worktree", "list"},
		{"git", "worktree", "list", "--porcelain"},
		{"git", "branch", "--show-current"},
		{"git", "branch", "--list"},
		{"git", "branch", "-a"},
		{"git", "config", "--show-origin", "--get", "core.hooksPath"},
		{"git", "config", "--list"},
	}
	for _, args := range allowed {
		if !isReadOnlyWorkflowCommand(args) {
			t.Errorf("read-only command %q was denied", args)
		}
	}
	denied := [][]string{
		{"command", "rm"},
		{"command", "-v", "-p", "ls"},
		{"command", "-p", "ls"},
		{"git", "worktree", "remove", "foo"},
		{"git", "branch", "-D", "main", "--list"},
		{"git", "branch", "-f", "main", "HEAD", "-l"},
		{"git", "branch", "new-branch"},
		{"git", "config", "--unset", "core.hooksPath"},
		{"git", "config", "--file", "/etc/passwd", "--list"},
		{"git", "config", "--get", "key", "newval"},
		{"git", "config", "--get", "key", "--list"},
	}
	for _, args := range denied {
		if isReadOnlyWorkflowCommand(args) {
			t.Errorf("mutating or ambiguous command %q was allowed", args)
		}
	}
}

func TestProjectAllowedCommandsRequireActiveSandbox(t *testing.T) {
	root, engine, state := workflowFixture(t, true)
	config := `{"allowed_commands":["pytest","mya","sh","bash","git","rm"]}`
	if err := os.WriteFile(filepath.Join(root, ProjectConfigFilename), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	active, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	result := authorizeWorkflowCommand(engine, "pytest -q", sandbox, root, active)
	if !result.Allowed {
		t.Fatalf("configured project command should be allowed in active sandbox: %+v", result)
	}
	result = authorizeWorkflowCommand(engine, "pytest -q", root, root, active)
	if result.Allowed {
		t.Fatal("configured project command should be denied outside active sandbox")
	}
	for _, name := range []string{"mya", "sh", "bash", "git", "rm"} {
		if isProjectAllowedCommand(root, []string{name, "anything"}) {
			t.Errorf("forbidden executable %q was accepted from project configuration", name)
		}
	}
	result = authorizeWorkflowCommand(engine, "mya approve "+state.ID, sandbox, root, active)
	if result.Allowed || result.Reason != "workflow approval requires terminal execution unless approval_mode is chat" {
		t.Fatalf("terminal approval should be denied before project allowlist: %+v", result)
	}
}

func TestWorkflowWriteCWDRequiresSoloBoltForRepositoryRoot(t *testing.T) {
	t.Run("single active Bolt permits repository-root cwd for its target only", func(t *testing.T) {
		root, _, _ := workflowFixture(t, true)
		target := filepath.Join(root, ".worktrees", "bolt", "main.go")
		result := checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{
			ToolName: "Edit", TargetPath: target, CWD: root,
		}, time.Second)
		if !result.Allowed {
			t.Fatalf("approved Bolt target from repository-root cwd denied: %+v", result)
		}
		result = checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{
			ToolName: "Edit", TargetPath: filepath.Join(root, "main.go"), CWD: root,
		}, time.Second)
		if result.Allowed {
			t.Fatal("repository-root source target should be denied")
		}
	})

	t.Run("parallel wave requires each worker to use its own sandbox", func(t *testing.T) {
		root, engine, _ := multiBoltWorkflowFixture(t)
		sandboxOne := filepath.Join(root, ".worktrees", "bolt-one")
		sandboxTwo := filepath.Join(root, ".worktrees", "bolt-two")
		targetOne := filepath.Join(sandboxOne, "main.go")
		targetTwo := filepath.Join(sandboxTwo, "second.go")
		if result := checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{ToolName: "Edit", TargetPath: targetOne, CWD: root}, time.Second); result.Allowed {
			t.Fatal("parallel Bolt target from repository-root cwd should be denied")
		}
		if result := checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{ToolName: "Edit", TargetPath: targetOne, CWD: sandboxOne}, time.Second); !result.Allowed {
			t.Fatalf("own parallel Bolt target should be allowed from its sandbox: %+v", result)
		}
		if result := checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{ToolName: "Edit", TargetPath: targetTwo, CWD: sandboxOne}, time.Second); result.Allowed {
			t.Fatal("other parallel Bolt target should be denied from this sandbox")
		}
		states, err := engine.List()
		if err != nil {
			t.Fatal(err)
		}
		if singleActiveSoloBolt(states) {
			t.Fatal("two Bolts in the active wave must not be classified as solo")
		}
	})
}

func TestInitProjectConfigReportsLegacyFilesWithoutFailure(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".aidd"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".aidd.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := InitProjectConfig(InitOptions{RepoDir: root})
	if err != nil {
		t.Fatalf("legacy files should not prevent initialization: %v", err)
	}
	if len(result.LegacyWarnings) != 2 {
		t.Fatalf("legacy warnings = %q, want one warning per file", result.LegacyWarnings)
	}
	for _, warning := range result.LegacyWarnings {
		if !strings.Contains(warning, "no longer used by mya") || !strings.Contains(warning, "safely removed") {
			t.Errorf("legacy warning lacks removal guidance: %q", warning)
		}
	}
}

func multiBoltWorkflowFixture(t *testing.T) (string, *workflow.Engine, workflow.WorkflowState) {
	t.Helper()
	root := t.TempDir()
	git(t, root, "init", "-q")
	git(t, root, "config", "user.email", "guard-test@example.invalid")
	git(t, root, "config", "user.name", "Guard Test")
	for name, content := range map[string]string{"main.go": "package p\n", "second.go": "package p\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git(t, root, "add", ".")
	git(t, root, "commit", "-qm", "initial")
	engine, err := workflow.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	state, _, err := engine.Start(workflow.StartRequest{Intent: "parallel guard policy", Scope: workflow.ScopeFeature}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageInitialize, Outcome: workflow.ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}
	artifactKeys := []string{"requirements", "edge_cases", "architecture", "test_plan", "bolt_plan"}
	artifacts := make([]workflow.Artifact, 0, len(artifactKeys))
	for _, key := range artifactKeys {
		relative := filepath.Join(".mya", "workflows", state.ID, "artifacts", key+".md")
		contents := []byte(key + "\n")
		path := filepath.Join(root, relative)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, contents, 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(contents)
		artifacts = append(artifacts, workflow.Artifact{Key: key, Path: filepath.ToSlash(relative), Fingerprint: hex.EncodeToString(sum[:])})
	}
	bolts := []workflow.Bolt{
		{ID: "bolt-one", Goal: "update first source", AcceptanceCriteria: []string{"works"}, EdgeCases: []string{"empty"}, TargetFiles: []string{"main.go"}, TestEvidence: []string{"go test ./..."}, DefinitionOfDone: []string{"verified"}},
		{ID: "bolt-two", Goal: "update second source", AcceptanceCriteria: []string{"works"}, EdgeCases: []string{"empty"}, TargetFiles: []string{"second.go"}, TestEvidence: []string{"go test ./..."}, DefinitionOfDone: []string{"verified"}},
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageSpecify, Outcome: workflow.ResultComplete, Artifacts: artifacts, Bolts: bolts}, time.Now()); err != nil {
		t.Fatal(err)
	}
	approveCurrent(t, engine, state.ID)
	approveCurrent(t, engine, state.ID)
	for _, name := range []string{"bolt-one", "bolt-two"} {
		sandbox := filepath.Join(root, ".worktrees", name)
		if err := os.MkdirAll(filepath.Dir(sandbox), 0o700); err != nil {
			t.Fatal(err)
		}
		git(t, root, "worktree", "add", "--detach", sandbox, "HEAD")
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage: workflow.StagePrepareSandbox, Outcome: workflow.ResultComplete,
		SandboxPaths: map[string]string{"bolt-one": ".worktrees/bolt-one", "bolt-two": ".worktrees/bolt-two"},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	state, err = engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.ExecutionWaves) == 0 || len(state.ExecutionWaves[0]) != 2 {
		t.Fatalf("fixture wave = %v, want two disjoint Bolts", state.ExecutionWaves)
	}
	return root, engine, state
}
