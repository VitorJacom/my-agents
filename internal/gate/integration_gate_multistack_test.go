package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestRunCLIWorkflowBindingNonGoTestCmd(t *testing.T) {
	t.Run("approves passing real test-cmd with null coverage", func(t *testing.T) {
		repo, sandbox, engine, state := workflowGateFixture(t, false)
		args := []string{"--workflow-id", state.ID, "--workflow-repo", repo, "--repo", sandbox, "--test-cmd", "true", "--json"}
		var stdout, stderr bytes.Buffer
		if code := RunCLI(context.Background(), args, &stdout, &stderr); code != 0 {
			t.Fatalf("gate exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
		}
		var result JoinPointResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("decode gate result: %v\n%s", err, stdout.String())
		}
		if result.Status != StatusApproved || result.Coverage != nil || result.TestExitCode != 0 {
			t.Fatalf("unexpected result: %+v", result)
		}
		stored, err := engine.State(state.ID)
		if err != nil {
			t.Fatal(err)
		}
		last := stored.Evidence[len(stored.Evidence)-1]
		if last.Verdict != "PASS" || last.Coverage != nil || last.VerificationStatus != "verified" {
			t.Fatalf("unexpected persisted evidence: %+v", last)
		}
	})

	t.Run("rejects manual coverage, simulated exit, skip-hygiene, and hygiene-only", func(t *testing.T) {
		repo, sandbox, _, state := workflowGateFixture(t, false)
		base := []string{"--workflow-id", state.ID, "--workflow-repo", repo, "--repo", sandbox, "--test-cmd", "true"}
		cases := [][]string{
			append(append([]string(nil), base...), "--coverage", "90"),
			append(append([]string(nil), base...), "--test-exit-code", "0"),
			append(append([]string(nil), base...), "--skip-hygiene"),
			append(append([]string(nil), base...), "--hygiene-only"),
			{"--workflow-id", state.ID, "--workflow-repo", repo, "--repo", sandbox},
		}
		for _, args := range cases {
			var stdout, stderr bytes.Buffer
			if code := RunCLI(context.Background(), args, &stdout, &stderr); code == 0 {
				t.Errorf("expected args %v to be rejected, stdout=%s", args, stdout.String())
			}
		}
	})

	t.Run("persists failure when real test-cmd exits non-zero", func(t *testing.T) {
		repo, sandbox, engine, state := workflowGateFixture(t, false)
		args := []string{"--workflow-id", state.ID, "--workflow-repo", repo, "--repo", sandbox, "--test-cmd", "false", "--json"}
		var stdout, stderr bytes.Buffer
		if code := RunCLI(context.Background(), args, &stdout, &stderr); code != 1 {
			t.Fatalf("gate exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
		}
		stored, err := engine.State(state.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.Stage != workflow.StageImplement {
			t.Fatalf("expected workflow to return to implement, got %s", stored.Stage)
		}
		last := stored.Evidence[len(stored.Evidence)-1]
		if last.Verdict != "FAIL" || last.Coverage != nil {
			t.Fatalf("unexpected failed evidence: %+v", last)
		}
	})
}
