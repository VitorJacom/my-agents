package guard

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/adapter"
	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestWorkflowGuardApprovalModeTerminalVsChat(t *testing.T) {
	root := t.TempDir()
	engine, err := workflow.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := engine.Start(workflow.StartRequest{Intent: "test approval mode", Scope: workflow.ScopeQuick}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	for _, cmd := range []string{"./bin/aidd approve --yes", "./bin/aidd workflow approve --yes"} {
		// Default (no .aidd.json): terminal mode blocks agent approval commands.
		res := checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{
			ToolName: "run_command",
			Command:  cmd,
			CWD:      root,
		}, 5*time.Second)
		if res.Allowed {
			t.Fatalf("default mode should block %q", cmd)
		}
	}

	// Explicit terminal mode also blocks.
	cfgPath := filepath.Join(root, ProjectConfigFilename)
	if err := os.WriteFile(cfgPath, []byte(`{"approval_mode":"terminal"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{
		ToolName: "run_command",
		Command:  "./bin/aidd approve --yes",
		CWD:      root,
	}, 5*time.Second); res.Allowed {
		t.Fatal("terminal mode should block aidd approve")
	}

	// Chat mode allows aidd approve / workflow approve while still blocking arbitrary writes.
	if err := os.WriteFile(cfgPath, []byte(`{"approval_mode":"chat"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"./bin/aidd approve --yes", "./bin/aidd workflow approve --yes"} {
		res := checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{
			ToolName: "run_command",
			Command:  cmd,
			CWD:      root,
		}, 5*time.Second)
		if !res.Allowed {
			t.Fatalf("chat mode should allow %q, got reason=%q", cmd, res.Reason)
		}
	}
	// Production file writes remain strictly blocked in chat mode.
	writeRes := checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{
		ToolName:   "write_file",
		TargetPath: filepath.Join(root, "main.go"),
		CWD:        root,
	}, 5*time.Second)
	if writeRes.Allowed {
		t.Fatal("chat approval mode must not weaken workflow write isolation")
	}
}
