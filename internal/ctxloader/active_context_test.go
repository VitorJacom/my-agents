package ctxloader

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func newContextRepo(t *testing.T) string {
	t.Helper()
	// Clear repository overrides from Git hooks before initializing the fixture.
	for _, key := range []string{
		"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR",
		"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
		"GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
		"GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE", "GIT_NO_REPLACE_OBJECTS",
		"GIT_REPLACE_REF_BASE", "GIT_PREFIX", "GIT_SHALLOW_FILE",
	} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	return initTempRepo(t)
}

func startContextWorkflow(t *testing.T, engine *workflow.Engine, intent string) workflow.WorkflowState {
	t.Helper()
	state, _, err := engine.Start(workflow.StartRequest{Intent: intent, Scope: workflow.ScopeDeep}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func sessionContext(t *testing.T, repo, runtime string) string {
	t.Helper()
	var out, stderr bytes.Buffer
	code := RunCLI(context.Background(), []string{"--runtime", runtime, "--repo", repo}, strings.NewReader(`{"cwd":"."}`), &out, &stderr)
	if code != 0 || !json.Valid(out.Bytes()) {
		t.Fatalf("%s SessionStart exit %d: %s %s", runtime, code, out.String(), stderr.String())
	}
	return out.String()
}

func TestSessionContextMixedHistory(t *testing.T) {
	repo := newContextRepo(t)
	engine, err := workflow.Open(repo)
	if err != nil {
		t.Fatal(err)
	}
	store, err := workflow.NewStore(repo)
	if err != nil {
		t.Fatal(err)
	}
	active := startContextWorkflow(t, engine, "Active work")
	waiting := startContextWorkflow(t, engine, "Waiting for approval")
	if _, err := engine.Report(waiting.ID, workflow.StageResult{Stage: workflow.StageInitialize, Outcome: workflow.ResultComplete}, time.Now()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(".mya", "workflows", waiting.ID, "artifacts", "intent.md")
	if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, path)), 0o700); err != nil {
		t.Fatal(err)
	}
	data := []byte("Choose a direction")
	if err := os.WriteFile(filepath.Join(repo, path), data, 0o600); err != nil {
		t.Fatal(err)
	}
	artifact := workflow.Artifact{Key: "intent", Path: filepath.ToSlash(path), Fingerprint: fmt.Sprintf("%x", sha256.Sum256(data))}
	if _, err := engine.Report(waiting.ID, workflow.StageResult{Stage: workflow.StageIdeate, Outcome: workflow.ResultComplete, Artifacts: []workflow.Artifact{artifact}}, time.Now()); err != nil {
		t.Fatal(err)
	}

	canceled := startContextWorkflow(t, engine, "Canceled work")
	if _, err := engine.Cancel(canceled.ID, "Stop", time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, status := range []workflow.WorkflowStatus{workflow.StatusComplete, workflow.StatusRejected, workflow.StatusBlocked} {
		state := startContextWorkflow(t, engine, string(status)+" work")
		state.Status = status
		if err := store.Commit(state, "fixture", time.Now()); err != nil {
			t.Fatal(err)
		}
	}

	for _, runtime := range []string{"agy", "codex"} {
		got := sessionContext(t, repo, runtime)
		for _, want := range []string{active.ID, waiting.ID, "blocked work", "human approval: ideation-direction", "Approve the selected direction"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s missing %q: %s", runtime, want, got)
			}
		}
		for _, hidden := range []string{canceled.ID, "complete work", "rejected work"} {
			if strings.Contains(got, hidden) {
				t.Errorf("%s exposed %q: %s", runtime, hidden, got)
			}
		}
	}
	history, err := engine.List()
	if err != nil || len(history) != 6 {
		t.Fatalf("workflow history: %v, %v", history, err)
	}
}

func TestSessionContextCanceledOnly(t *testing.T) {
	repo := newContextRepo(t)
	engine, err := workflow.Open(repo)
	if err != nil {
		t.Fatal(err)
	}
	state := startContextWorkflow(t, engine, "Canceled work")
	dir := filepath.Join(repo, ".mya", "workflows", state.ID)
	snapshot := filepath.Join(dir, "state.json")
	before, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Cancel(state.ID, "Stop", time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, runtime := range []string{"agy", "codex"} {
		// Simulate a crash between appending the cancel event and replacing the snapshot.
		if err := os.WriteFile(snapshot, before, 0o600); err != nil {
			t.Fatal(err)
		}
		got := sessionContext(t, repo, runtime)
		if strings.Contains(got, state.ID) || strings.Contains(got, "Active MYA Workflows") {
			t.Errorf("%s exposed a canceled workflow: %s", runtime, got)
		}
	}

	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte("corrupt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Collect(context.Background(), repo, DefaultTimeout); !errors.Is(err, workflow.ErrCorruptState) {
		t.Fatalf("expected corrupt event log error, got %v", err)
	}
	for _, runtime := range []string{"agy", "codex"} {
		var out, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--runtime", runtime, "--repo", repo}, strings.NewReader(`{"cwd":"."}`), &out, &stderr)
		if code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), workflow.ErrCorruptState.Error()) {
			t.Errorf("%s SessionStart exit %d: %s %s", runtime, code, out.String(), stderr.String())
		}
	}
}
