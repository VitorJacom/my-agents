package workflow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestWorkflowLockBlocksConcurrentHolder(t *testing.T) {
	dir := t.TempDir()
	first, err := acquireWorkflowLockWithTimeout(dir, time.Second)
	if err != nil {
		t.Fatalf("acquire first lock: %v", err)
	}

	type result struct {
		lock *workflowLock
		err  error
	}
	resultCh := make(chan result, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		lock, err := acquireWorkflowLockWithTimeout(dir, time.Second)
		resultCh <- result{lock: lock, err: err}
	}()
	<-started

	select {
	case got := <-resultCh:
		if got.lock != nil {
			got.lock.Release()
		}
		t.Fatalf("second lock returned before first release: %v", got.err)
	case <-time.After(50 * time.Millisecond):
	}

	first.Release()
	select {
	case got := <-resultCh:
		if got.err != nil {
			t.Fatalf("second lock after release: %v", got.err)
		}
		got.lock.Release()
	case <-time.After(time.Second):
		t.Fatal("second lock did not acquire after first release")
	}
}

func TestConcurrentLoadSnapshotRecoveryRace(t *testing.T) {
	repo := t.TempDir()
	engine, err := Open(repo)
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	want, _, err := engine.Start(StartRequest{Intent: "recover a missing snapshot", Scope: ScopeQuick}, time.Now())
	if err != nil {
		t.Fatalf("start workflow: %v", err)
	}
	statePath := filepath.Join(engine.store.root, want.ID, stateFileName)
	if err := os.Remove(statePath); err != nil {
		t.Fatalf("remove state snapshot: %v", err)
	}

	const callers = 8
	states := make(chan WorkflowState, callers)
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := 0; i < callers; i++ {
		go func() {
			defer wg.Done()
			store, err := NewStore(repo)
			if err != nil {
				errs <- err
				return
			}
			state, err := store.Load(want.ID)
			if err != nil {
				errs <- err
				return
			}
			states <- state
		}()
	}
	wg.Wait()
	close(states)
	close(errs)

	for err := range errs {
		t.Errorf("load workflow state: %v", err)
	}
	count := 0
	for got := range states {
		count++
		if got.ID != want.ID || got.Sequence != want.Sequence || got.Intent != want.Intent {
			t.Errorf("loaded state = %#v, want ID %q sequence %d", got, want.ID, want.Sequence)
		}
	}
	if count != callers {
		t.Fatalf("got %d successful states, want %d", count, callers)
	}

	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read recovered state snapshot: %v", err)
	}
	var recovered WorkflowState
	if err := json.Unmarshal(data, &recovered); err != nil {
		t.Fatalf("decode recovered state snapshot: %v", err)
	}
	if recovered.ID != want.ID || recovered.Sequence != want.Sequence || recovered.Intent != want.Intent {
		t.Fatalf("recovered state = %#v, want ID %q sequence %d", recovered, want.ID, want.Sequence)
	}
}
