package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestRunCLIWorkflowBindingIncludesSnapshotAndRejectsStaleSnapshot(t *testing.T) {
	repo, sandbox, engine, state := workflowGateFixture(t, false)
	args := []string{"--workflow-id", state.ID, "--workflow-repo", repo, "--repo", sandbox, "--go-test-packages", "./...", "--min-coverage", "0", "--json"}
	var stdout, stderr bytes.Buffer
	if code := RunCLI(context.Background(), args, &stdout, &stderr); code != 0 {
		t.Fatalf("gate exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}
	var result JoinPointResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode gate result: %v\n%s", err, stdout.String())
	}
	if result.Status != StatusApproved || result.WorkflowID != state.ID || result.BoltID != "bolt-1" || result.Commit == "" || result.Fingerprint == "" {
		t.Fatalf("gate result is not bound to the workflow snapshot: %+v", result)
	}
	stored, err := engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Evidence) == 0 || stored.Evidence[len(stored.Evidence)-1].Gate != "contract-integration" || stored.Evidence[len(stored.Evidence)-1].VerificationStatus != "verified" {
		t.Fatalf("verified gate result was not persisted: %+v", stored.Evidence)
	}
	if stored.Evidence[len(stored.Evidence)-1].Coverage == nil {
		t.Fatalf("automatically measured gate coverage was not persisted: %+v", stored.Evidence[len(stored.Evidence)-1])
	}
	if err := os.WriteFile(filepath.Join(sandbox, "main.go"), []byte("package main\nfunc main() { println(1) }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(context.Background(), args, &stdout, &stderr); code == 0 {
		t.Fatalf("gate accepted stale snapshot: stdout=%s stderr=%s", stdout.String(), stderr.String())
	}
}

func TestRunCLIWorkflowBindingPersistsFailAndReturnsToImplementation(t *testing.T) {
	repo, sandbox, engine, state := workflowGateFixture(t, true)
	args := []string{"--workflow-id", state.ID, "--workflow-repo", repo, "--repo", sandbox, "--go-test-packages", "./...", "--min-coverage", "0", "--json"}
	var stdout, stderr bytes.Buffer
	if code := RunCLI(context.Background(), args, &stdout, &stderr); code != 1 {
		t.Fatalf("gate exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}
	stored, err := engine.State(state.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Stage != workflow.StageImplement || len(stored.Evidence) == 0 {
		t.Fatalf("failed gate did not return workflow for implementation: stage=%s evidence=%+v", stored.Stage, stored.Evidence)
	}
	last := stored.Evidence[len(stored.Evidence)-1]
	if last.Gate != "contract-integration" || last.Verdict != "FAIL" || last.VerificationStatus != "verified" {
		t.Fatalf("failed gate evidence = %+v", last)
	}
}

func workflowGateFixture(t *testing.T, failingTest bool) (string, string, *workflow.Engine, workflow.WorkflowState) {
	t.Helper()
	repo := t.TempDir()
	gitGateTest(t, repo, "init", "-q", "-b", "main")
	gitGateTest(t, repo, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-qm", "initial")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\nfunc main() { println(\"run\") }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.test/workflow-gate\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	testSource := "package main\nimport \"testing\"\nfunc TestMainFunction(t *testing.T) { main() }\n"
	if failingTest {
		testSource = "package main\nimport \"testing\"\nfunc TestMainFunction(t *testing.T) { main(); t.Fatal(\"fixture failure\") }\n"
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
	state, _, err := engine.Start(workflow.StartRequest{Intent: "bind gate to snapshot", Scope: workflow.ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageInitialize, Outcome: workflow.ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}
	artifactDir := filepath.Join(repo, ".aidd", "workflows", state.ID, "artifacts")
	if err := os.MkdirAll(artifactDir, 0o700); err != nil {
		t.Fatal(err)
	}
	artifacts := make([]workflow.Artifact, 0, 5)
	for _, item := range []struct{ key, file string }{
		{"requirements", "requirements.md"}, {"edge_cases", "edge-cases.md"}, {"architecture", "architecture.md"}, {"test_plan", "test-plan.md"}, {"bolt_plan", "bolt-plan.md"},
	} {
		path := filepath.Join(artifactDir, item.file)
		if err := os.WriteFile(path, []byte(item.key+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		artifacts = append(artifacts, workflow.Artifact{Key: item.key, Path: filepath.ToSlash(filepath.Join(".aidd", "workflows", state.ID, "artifacts", item.file))})
	}
	bolt := workflow.Bolt{ID: "bolt-1", Goal: "bind one slice", AcceptanceCriteria: []string{"result is bound"}, EdgeCases: []string{"stale result is rejected"}, TargetFiles: []string{"main.go"}, TestEvidence: []string{"integration gate"}, DefinitionOfDone: []string{"gate passes"}}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageSpecify, Outcome: workflow.ResultComplete, Artifacts: artifacts, Bolts: []workflow.Bolt{bolt}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	approveGateTest(t, engine, state.ID)
	approveGateTest(t, engine, state.ID)
	sandbox := filepath.Join(repo, ".worktrees", "bolt")
	if err := os.MkdirAll(filepath.Dir(sandbox), 0o755); err != nil {
		t.Fatal(err)
	}
	gitGateTest(t, repo, "worktree", "add", "-b", "gate-bolt", sandbox, "HEAD")
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StagePrepareSandbox, Outcome: workflow.ResultComplete, SandboxPath: ".worktrees/bolt"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{Stage: workflow.StageImplement, Outcome: workflow.ResultComplete, ContextID: "implementer"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage: workflow.StageVerify, Outcome: workflow.ResultComplete, ContextID: "quality-engineer",
		Evidence: []workflow.Evidence{{Gate: "unit-tests", Verdict: "PASS", Checks: []workflow.EvidenceCheck{{Command: "true", ExitCode: 0}}}},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return repo, sandbox, engine, state
}

func approveGateTest(t *testing.T, engine *workflow.Engine, id string) {
	t.Helper()
	state, err := engine.State(id)
	if err != nil {
		t.Fatal(err)
	}
	pending := state.PendingApproval
	if pending == nil {
		t.Fatalf("workflow %s has no pending approval", id)
	}
	if _, err := engine.Approve(id, workflow.HumanDecision{Kind: workflow.DecisionApprove, Gate: pending.Gate, EventID: pending.EventID, Fingerprint: pending.Fingerprint}, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func gitGateTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}
