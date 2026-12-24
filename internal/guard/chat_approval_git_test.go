package guard

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestChatApprovalSafeGitIntegrationCommands(t *testing.T) {
	chatRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(chatRoot, ProjectConfigFilename), []byte(`{"approval_mode":"chat"}`), 0o644); err != nil {
		t.Fatalf("write .mya.json: %v", err)
	}
	active := []workflow.WorkflowState{
		{ID: "wf-1", Stage: workflow.StageOperationSummary, Status: workflow.StatusActive},
	}

	for _, cmd := range []string{
		"git merge --ff-only sandbox/main",
		"git merge --ff-only 318f239",
		"git switch main",
	} {
		res := authorizeWorkflowCommand(nil, cmd, chatRoot, chatRoot, active)
		if !res.Allowed {
			t.Errorf("expected %q to be allowed under approval_mode=chat, got: %+v", cmd, res)
		}
	}

	for _, cmd := range []string{
		"git merge sandbox/main",
		"git checkout main",
		"git checkout README.md",
		"git checkout -- .",
		"git checkout -f main",
		"git switch -C main",
	} {
		res := authorizeWorkflowCommand(nil, cmd, chatRoot, chatRoot, active)
		if res.Allowed {
			t.Errorf("expected unsafe %q to be blocked even under approval_mode=chat", cmd)
		}
	}

	subDir := filepath.Join(chatRoot, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	for _, cmd := range []string{
		"git merge --ff-only sandbox/main",
		"git switch main",
	} {
		res := authorizeWorkflowCommand(nil, cmd, subDir, chatRoot, active)
		if res.Allowed {
			t.Errorf("expected %q outside repoRoot to be blocked under approval_mode=chat", cmd)
		}
	}

	strictRoot := t.TempDir()
	res := authorizeWorkflowCommand(nil, "git merge --ff-only sandbox/main", strictRoot, strictRoot, active)
	if res.Allowed {
		t.Fatalf("expected git merge --ff-only to remain blocked under default terminal approval_mode, got: %+v", res)
	}
}
