package ctxloader

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestCollectAndRenderIncludesCompactActiveWorkflow(t *testing.T) {
	repo := t.TempDir()
	engine, err := workflow.Open(repo)
	if err != nil {
		t.Fatal(err)
	}
	state, _, err := engine.Start(workflow.StartRequest{Intent: "Add active workflow context", Scope: workflow.ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	snapshot, err := Collect(context.Background(), repo, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.ActiveWorkflows) != 1 {
		t.Fatalf("active workflows = %+v", snapshot.ActiveWorkflows)
	}
	item := snapshot.ActiveWorkflows[0]
	if item.ID != state.ID || item.Stage != string(workflow.StageInitialize) || item.NextAction != string(workflow.StageInitialize) {
		t.Fatalf("workflow summary = %+v", item)
	}
	rendered := Render(snapshot)
	for _, want := range []string{"## Active AIDD Workflows", state.ID, "Add active workflow context", "next: initialize"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered context missing %q:\n%s", want, rendered)
		}
	}
}

func TestRenderOmitsWorkflowSectionWhenNoActiveWorkflow(t *testing.T) {
	rendered := Render(Snapshot{Branch: "main", LastCommit: "abc", GitStatus: "clean"})
	if strings.Contains(rendered, "Active AIDD Workflows") {
		t.Fatalf("empty workflow section rendered:\n%s", rendered)
	}
}

func TestCollectFailsOnCorruptWorkflowInsteadOfHidingIt(t *testing.T) {
	repo := t.TempDir()
	engine, err := workflow.Open(repo)
	if err != nil {
		t.Fatal(err)
	}
	state, _, err := engine.Start(workflow.StartRequest{Intent: "recover persisted context", Scope: workflow.ScopeQuick}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(repo, ".aidd", "workflows", state.ID, "state.json")
	if err := os.WriteFile(statePath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Collect(context.Background(), repo, time.Second); err == nil {
		t.Fatal("corrupt active workflow was silently hidden")
	}
}

func TestSummarizeIntentBoundsContextWithoutBreakingUnicode(t *testing.T) {
	got := summarizeIntent(strings.Repeat("á", 250))
	if len([]rune(got)) > 180 || !strings.HasSuffix(got, "…") {
		t.Fatalf("intent summary is not bounded: rune count=%d value=%q", len([]rune(got)), got)
	}
}
