package guard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/adapter"
	"github.com/VitorJacom/my-agents/internal/workflow"
)

func initMultiWorkflowRepo(t *testing.T) (string, *workflow.Engine) {
	t.Helper()
	root := t.TempDir()
	git(t, root, "init", "-q")
	git(t, root, "config", "user.email", "guard-test@example.invalid")
	git(t, root, "config", "user.name", "Guard Test")
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "a.ts"), []byte("export const a = 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "c.go"), []byte("package src\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, root, "add", "go.mod", "src/a.ts", "src/c.go")
	git(t, root, "commit", "-qm", "initial")
	engine, err := workflow.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, engine
}

func startImplementWorkflow(t *testing.T, root string, engine *workflow.Engine, intent, boltID, sandboxRel string, targets []string) workflow.WorkflowState {
	t.Helper()
	state, _, err := engine.Start(workflow.StartRequest{Intent: intent, Scope: workflow.ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageInitialize, Outcome: workflow.ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}
	bolt := workflow.Bolt{
		ID:                 boltID,
		Goal:               intent,
		AcceptanceCriteria: []string{"works"},
		EdgeCases:          []string{"empty"},
		TargetFiles:        targets,
		TestEvidence:       []string{"go test ./..."},
		DefinitionOfDone:   []string{"verified"},
	}
	keys := []string{"requirements", "edge_cases", "architecture", "test_plan", "bolt_plan"}
	artifacts := make([]workflow.Artifact, 0, len(keys))
	for _, key := range keys {
		relative := filepath.Join(".mya", "workflows", state.ID, "artifacts", key+".md")
		absolute := filepath.Join(root, relative)
		if err := os.MkdirAll(filepath.Dir(absolute), 0o700); err != nil {
			t.Fatal(err)
		}
		contents := []byte(key + " " + intent + "\n")
		if err := os.WriteFile(absolute, contents, 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(contents)
		artifacts = append(artifacts, workflow.Artifact{Key: key, Path: filepath.ToSlash(relative), Fingerprint: hex.EncodeToString(sum[:])})
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageSpecify, Outcome: workflow.ResultComplete, Artifacts: artifacts, Bolts: []workflow.Bolt{bolt}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	approveCurrent(t, engine, state.ID)
	approveCurrent(t, engine, state.ID)
	sandbox := filepath.Join(root, filepath.FromSlash(sandboxRel))
	if err := os.MkdirAll(filepath.Dir(sandbox), 0o700); err != nil {
		t.Fatal(err)
	}
	git(t, root, "worktree", "add", "--detach", sandbox, "HEAD")
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StagePrepareSandbox, Outcome: workflow.ResultComplete, SandboxPath: sandboxRel}, time.Now()); err != nil {
		t.Fatal(err)
	}
	state, err = engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func startIdeatingWorkflow(t *testing.T, root string, engine *workflow.Engine, intent string) workflow.WorkflowState {
	t.Helper()
	state, _, err := engine.Start(workflow.StartRequest{Intent: intent, Scope: workflow.ScopeQuick, RunIdeation: true}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageInitialize, Outcome: workflow.ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}
	relative := filepath.Join(".mya", "workflows", state.ID, "artifacts", "ideation.md")
	absolute := filepath.Join(root, relative)
	if err := os.MkdirAll(filepath.Dir(absolute), 0o700); err != nil {
		t.Fatal(err)
	}
	contents := []byte("ideation\n")
	if err := os.WriteFile(absolute, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(contents)
	artifact := workflow.Artifact{Key: "ideation", Path: filepath.ToSlash(relative), Fingerprint: hex.EncodeToString(sum[:])}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageIdeate, Outcome: workflow.ResultComplete, Artifacts: []workflow.Artifact{artifact}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	state, err = engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestMultiWorkflowWriteRoutingAndIsolation(t *testing.T) {
	root, engine := initMultiWorkflowRepo(t)
	// Reproduce mels-game scenario: WF A in construction/implement + WF B in ideation/awaiting_approval.
	wfA := startImplementWorkflow(t, root, engine, "earth horizon", "bolt-horizon", ".worktrees/earth-horizon", []string{"src/a.ts"})
	_ = startIdeatingWorkflow(t, root, engine, "other ideation")

	// Codex apply_patch from repoRoot targeting WF A's approved sandbox must be ALLOWED.
	patchAllowed := adapter.PreToolUseInput{
		ToolName: "apply_patch",
		CWD:      root,
		Command:  "*** Begin Patch\n*** Update File: .worktrees/earth-horizon/src/a.ts\n@@\n+ok\n*** End Patch\n",
	}
	if res := checkWorkflowPreToolUse(context.Background(), patchAllowed, time.Second); !res.Allowed {
		t.Fatalf("expected Codex apply_patch into active Bolt sandbox to be allowed with second awaiting workflow, got denied: %s", res.Reason)
	}

	// Write to repoRoot/src/a.ts must remain BLOCKED.
	patchRoot := adapter.PreToolUseInput{
		ToolName: "apply_patch",
		CWD:      root,
		Command:  "*** Begin Patch\n*** Update File: src/a.ts\n@@\n+nope\n*** End Patch\n",
	}
	if res := checkWorkflowPreToolUse(context.Background(), patchRoot, time.Second); res.Allowed {
		t.Fatalf("expected write to repo root to be blocked while workflows are active")
	}

	// Two concurrent construction/implement workflows.
	wfC := startImplementWorkflow(t, root, engine, "bolt c work", "bolt-c", ".worktrees/bolt-c", []string{"src/c.go"})

	// AGY write_file from repoRoot routes to owning Bolt.
	agyWriteC := adapter.PreToolUseInput{
		ToolName:   "write_file",
		CWD:        root,
		TargetPath: filepath.Join(root, ".worktrees/bolt-c/src/c.go"),
	}
	if res := checkWorkflowPreToolUse(context.Background(), agyWriteC, time.Second); !res.Allowed {
		t.Fatalf("expected AGY write_file into bolt-c from repoRoot to be allowed, got denied: %s", res.Reason)
	}

	// Worker already inside .worktrees/earth-horizon MUST NOT write into .worktrees/bolt-c.
	crossWrite := adapter.PreToolUseInput{
		ToolName:   "write_file",
		CWD:        filepath.Join(root, ".worktrees/earth-horizon"),
		TargetPath: filepath.Join(root, ".worktrees/bolt-c/src/c.go"),
	}
	if res := checkWorkflowPreToolUse(context.Background(), crossWrite, time.Second); res.Allowed {
		t.Fatalf("expected cross-sandbox write from earth-horizon to bolt-c to be blocked")
	}

	// Multi-workflow audit attribution resolves owning workflow when >1 active.
	wfID, stage, boltID := attributeActiveWorkflow(root, root, filepath.Join(root, ".worktrees/earth-horizon/src/a.ts"), []workflow.WorkflowState{wfA, wfC})
	if wfID != wfA.ID || stage != string(workflow.StageImplement) || boltID != "bolt-horizon" {
		t.Fatalf("unexpected attribution: wfID=%q stage=%q boltID=%q (want %q/%q/%q)", wfID, stage, boltID, wfA.ID, workflow.StageImplement, "bolt-horizon")
	}
}

func TestMultiWorkflowQANewTestWriteFromRepoRoot(t *testing.T) {
	root, engine := initMultiWorkflowRepo(t)
	wfV := startImplementWorkflow(t, root, engine, "verify work", "bolt-v", ".worktrees/bolt-v", []string{"internal/x/x.go"})
	_ = startImplementWorkflow(t, root, engine, "other work", "bolt-o", ".worktrees/bolt-o", []string{"src/c.go"})

	if _, err := engine.Report(wfV.ID, workflow.StageResult{
		Stage:     workflow.StageImplement,
		Outcome:   workflow.ResultComplete,
		ContextID: "impl-v",
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	testDir := filepath.Join(root, ".worktrees/bolt-v/internal/x")
	if err := os.MkdirAll(testDir, 0o755); err != nil {
		t.Fatal(err)
	}
	newTestPath := filepath.Join(testDir, "x_test.go")

	states, err := engine.ListActive()
	if err != nil {
		t.Fatal(err)
	}
	if !authorizeVerificationTestWrite(newTestPath, root, root, activeWorkflows(states)) {
		t.Fatalf("expected QA new protected test file write from repoRoot to be allowed even with second active workflow")
	}
}

func TestMultiWorkflowCommands(t *testing.T) {
	root, engine := initMultiWorkflowRepo(t)
	wfA := startImplementWorkflow(t, root, engine, "workflow a", "bolt-a", ".worktrees/bolt-a", []string{"src/a.ts"})
	wfApproved := startImplementWorkflow(t, root, engine, "workflow approved", "approved-bolt", ".worktrees/approved-bolt", []string{"src/c.go"})
	// Simulate bolt-0 already approved (BoltIndex == 1).
	wfApproved.BoltIndex = 1
	active := []workflow.WorkflowState{wfA, wfApproved}

	// cd into approved sandbox with 2 active workflows.
	if _, ok := resolveAllowedCDTarget([]string{"cd", ".worktrees/approved-bolt"}, root, root, active); !ok {
		t.Fatalf("expected cd to approved-bolt to be allowed with 2 active workflows")
	}

	// git add/commit in approved sandbox with 2 active workflows.
	if !isApprovedSandboxGitCommitCommand([]string{"git", "-C", ".worktrees/approved-bolt", "add", "-A"}, root, root, active) {
		t.Fatalf("expected git add -A in approved-bolt to be allowed with 2 active workflows")
	}
	if !isApprovedSandboxGitCommitCommand([]string{"git", "-C", ".worktrees/approved-bolt", "commit", "-m", "feat: done"}, root, root, active) {
		t.Fatalf("expected git commit in approved-bolt to be allowed with 2 active workflows")
	}

	// mya sandbox integrate --base main and clean --delete-branch.
	if !isApprovedSandboxLifecycleCommand([]string{"mya", "sandbox", "integrate", "--repo", root, "--target", "wf-a-int", "--base", "main", "approved-bolt"}, root, active) {
		t.Fatalf("expected mya sandbox integrate --base main to be allowed")
	}
	if isApprovedSandboxLifecycleCommand([]string{"mya", "sandbox", "integrate", "--repo", root, "--target", "wf-a-int", "--base", "main..bad", "approved-bolt"}, root, active) {
		t.Fatalf("expected mya sandbox integrate with invalid --base to be blocked")
	}
	if !isApprovedSandboxLifecycleCommand([]string{"mya", "sandbox", "clean", "--repo", root, "--delete-branch", "approved-bolt"}, root, active) {
		t.Fatalf("expected mya sandbox clean --delete-branch to be allowed")
	}
	if isApprovedSandboxLifecycleCommand([]string{"mya", "sandbox", "integrate", "--repo", root, "--delete-branch", "approved-bolt"}, root, active) {
		t.Fatalf("expected --delete-branch on integrate to be blocked")
	}

	// go test -C .worktrees/bolt-a ./... with 2 active workflows.
	if !approvedBoltSandboxForCommand(engine, root, root, active, ".worktrees/bolt-a") {
		t.Fatalf("expected go test -C .worktrees/bolt-a to be allowed with 2 active workflows")
	}

	// gofmt -w .worktrees/bolt-a/src/a.ts with 2 active workflows.
	if !verificationWritesAllowed(engine, root, root, active, []string{"gofmt", "-w", ".worktrees/bolt-a/src/a.ts"}) {
		t.Fatalf("expected gofmt -w on bolt-a target to be allowed with 2 active workflows")
	}
}

func TestAllowCmdInterpreterHardening(t *testing.T) {
	root, engine := initMultiWorkflowRepo(t)
	if err := os.WriteFile(filepath.Join(root, ".mya.json"), []byte(`{"approval_mode":"chat"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	wf := startImplementWorkflow(t, root, engine, "chat allow-cmd", "bolt-1", ".worktrees/bolt-1", []string{"src/a.ts"})
	active := []workflow.WorkflowState{wf}

	for _, bin := range []string{"python3", "node", "ruby", "perl", "python3.12", "awk"} {
		res := authorizeWorkflowCommand(engine, "mya allow-cmd "+bin, root, root, active)
		if res.Allowed {
			t.Errorf("expected 'mya allow-cmd %s' to be blocked even in chat mode", bin)
		}
	}
	for _, bin := range []string{"godot", "protoc", "ruff"} {
		res := authorizeWorkflowCommand(engine, "mya allow-cmd "+bin, root, root, active)
		if !res.Allowed {
			t.Errorf("expected 'mya allow-cmd %s' to be allowed in chat mode, got: %s", bin, res.Reason)
		}
	}
	for _, cmd := range []string{"mya allow-cmd -repo . python3", "mya allow-cmd -repo=. python3"} {
		if res := authorizeWorkflowCommand(engine, cmd, root, root, active); res.Allowed {
			t.Errorf("expected '%s' to be blocked in chat mode", cmd)
		}
	}
	if res := authorizeWorkflowCommand(engine, "mya allow-cmd -repo . godot", root, root, active); !res.Allowed {
		t.Errorf("expected 'mya allow-cmd -repo . godot' to be allowed in chat mode, got: %s", res.Reason)
	}
}

func TestInlineEvalFileWriteGuard(t *testing.T) {
	root, engine := initMultiWorkflowRepo(t)
	if err := os.WriteFile(filepath.Join(root, ".mya.json"), []byte(`{"allowed_commands":["python3","node","perl","curl"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	wf := startImplementWorkflow(t, root, engine, "inline eval", "bolt-1", ".worktrees/bolt-1", []string{"src/a.ts"})
	active := []workflow.WorkflowState{wf}
	sandbox := filepath.Join(root, ".worktrees/bolt-1")

	blocked := []string{
		`python3 -c "from pathlib import Path; Path('x.ts').write_text('hack')"`,
		`node -e "fs.writeFileSync('x.ts', 'hack')"`,
		`node -pe "fs.writeFileSync('x.ts', 'hack')"`,
		`node -ep "fs.writeFileSync('x.ts', 'hack')"`,
		`python3 -c "open('x.ts', 'w').write('hack')"`,
		`python3 -uc "open('f.txt','w').write('x')"`,
		`perl -pe "open(FH, '>f.txt')"`,
	}
	for _, cmd := range blocked {
		res := authorizeWorkflowCommand(engine, cmd, sandbox, root, active)
		if res.Allowed {
			t.Errorf("expected inline-eval write to be blocked: %s", cmd)
		}
	}

	allowed := []string{
		`python3 -c "print('ok')"`,
		`python3 -uc "print('ok')"`,
		`node -e "console.log('ok')"`,
		`node -pe "1 + 2"`,
	}
	for _, cmd := range allowed {
		res := authorizeWorkflowCommand(engine, cmd, sandbox, root, active)
		if !res.Allowed {
			t.Errorf("expected read-only inline eval to be allowed (%s), got: %s", cmd, res.Reason)
		}
	}
}

func TestCurlOutputAndReadOnlyNegation(t *testing.T) {
	root, engine := initMultiWorkflowRepo(t)
	if err := os.WriteFile(filepath.Join(root, ".mya.json"), []byte(`{"allowed_commands":["curl"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	wf := startImplementWorkflow(t, root, engine, "curl test", "bolt-1", ".worktrees/bolt-1", []string{"assets/out.zip"})
	active := []workflow.WorkflowState{wf}

	if res := authorizeWorkflowCommand(engine, "curl -sL https://example.com -o .worktrees/bolt-1/assets/out.zip", root, root, active); !res.Allowed {
		t.Fatalf("expected curl -o into approved sandbox to be allowed, got: %s", res.Reason)
	}
	if res := authorizeWorkflowCommand(engine, "curl -sL https://example.com -o outside.zip", root, root, active); res.Allowed {
		t.Fatalf("expected curl -o outside sandbox to be blocked")
	}
	for _, cmd := range []string{
		"curl -o .worktrees/bolt-1/assets/out.zip -O https://example.com/a",
		"curl -sLO https://example.com/a -o .worktrees/bolt-1/assets/out.zip",
	} {
		if res := authorizeWorkflowCommand(engine, cmd, root, root, active); res.Allowed {
			t.Fatalf("expected '%s' to be blocked from repoRoot", cmd)
		}
	}
	if res := authorizeWorkflowCommand(engine, "! rg -n foo dist", root, root, active); !res.Allowed {
		t.Fatalf("expected '! rg -n foo dist' to be allowed, got: %s", res.Reason)
	}
	if res := authorizeWorkflowCommand(engine, "! rm -rf .", root, root, active); res.Allowed {
		t.Fatalf("expected '! rm -rf .' to be blocked")
	}
	if res := authorizeWorkflowCommand(engine, "!", root, root, active); res.Allowed {
		t.Fatalf("expected bare '!' to be blocked")
	}
}
