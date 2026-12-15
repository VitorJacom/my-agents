package e2evidence

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestEvidenceProfilesAreStoredAndCheckedIndependently(t *testing.T) {
	repo := newEvidenceRepo(t)
	for _, profile := range []string{RuntimeHooks, AgentWorkflow} {
		if _, err := Run(context.Background(), repo, profile, goodClients(), time.Now().UTC(), func() error { return nil }, func() error { return nil }); err != nil {
			t.Fatalf("Run(%q): %v", profile, err)
		}
		if _, err := Check(context.Background(), repo, profile); err != nil {
			t.Fatalf("Check(%q): %v", profile, err)
		}
	}
	if PathForProfile(repo, RuntimeHooks) == PathForProfile(repo, AgentWorkflow) {
		t.Fatal("profiles share an evidence path")
	}
	if _, err := os.Stat(PathForProfile(repo, RuntimeHooks)); err != nil {
		t.Fatalf("runtime-hooks evidence missing: %v", err)
	}
	if _, err := os.Stat(PathForProfile(repo, AgentWorkflow)); err != nil {
		t.Fatalf("agent-workflow evidence missing: %v", err)
	}
	if _, err := Check(context.Background(), repo, "unknown"); err == nil {
		t.Fatal("unknown profile unexpectedly accepted")
	}
}

func TestAgentWorkflowEvidenceDoesNotSatisfyRuntimeHooks(t *testing.T) {
	repo := newEvidenceRepo(t)
	if _, err := Run(context.Background(), repo, AgentWorkflow, goodClients(), time.Now().UTC(), func() error { return nil }, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := Check(context.Background(), repo, RuntimeHooks); !errors.Is(err, ErrMissingEvidence) {
		t.Fatalf("Check(runtime-hooks) = %v, want missing independent evidence", err)
	}
}
