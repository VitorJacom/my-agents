package metrics

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func tokenFixture(t *testing.T, repo, path, content string) {
	t.Helper()
	path = filepath.Join(repo, path)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestOpenSourceRejectsSymlinkedRepository(t *testing.T) {
	repo := t.TempDir()
	tokenFixture(t, repo, "map.json", "{}")
	linked := filepath.Join(t.TempDir(), "repo")
	if err := os.Symlink(repo, linked); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"map.json", filepath.Join(linked, "map.json"), "missing.json"} {
		file, err := OpenSource(linked, path)
		if file != nil {
			file.Close()
		}
		if file != nil || err != errSource {
			t.Fatalf("expected invalid source for %s, got %v, %v", path, file, err)
		}
	}
}

func TestWorkflowTokensMixedSources(t *testing.T) {
	repo := t.TempDir()
	contexts := []workflow.ExecutionContext{{ContextID: "a"}, {ContextID: "b"}, {ContextID: "unused"}}
	tokenFixture(t, repo, "inputs/map.json", `{"a":{"runtime":"agy","path":"logs/a.jsonl"},"b":{"runtime":"codex","path":"b.jsonl"}}`)
	tokenFixture(t, repo, "inputs/logs/a.jsonl", `{"conversation_id":"a","input_tokens":10,"output_tokens":5,"cache_read_tokens":4,"prompt":"private"}
{"input_tokens":20,"output_tokens":3,"cache_read_tokens":2}
{"text":"private"}`)
	tokenFixture(t, repo, "inputs/b.jsonl", `{"type":"session_meta","payload":{"id":"b"}}
{"type":"event_msg","payload":{"type":"token_count","info":null}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":40,"output_tokens":6,"cached_input_tokens":7,"total_tokens":46}}}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":70,"output_tokens":10,"cached_input_tokens":9,"total_tokens":80},"last_token_usage":{"input_tokens":30,"output_tokens":4}}}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":70,"output_tokens":10,"cached_input_tokens":9,"total_tokens":80}}}}`)
	for _, path := range []string{"inputs/map.json", filepath.Join(repo, "inputs/map.json")} {
		got, err := WorkflowTokens(repo, path, contexts)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(got)
		if err != nil || string(raw) != `{"input_tokens":100,"output_tokens":18,"cache_read_tokens":15,"total_tokens":118}` {
			t.Fatalf("unexpected aggregate %s, %v", raw, err)
		}
	}
}

func TestWorkflowTokensUnavailableAndZero(t *testing.T) {
	repo := t.TempDir()
	contexts := []workflow.ExecutionContext{{ContextID: "a"}, {ContextID: "b"}}
	tokenFixture(t, repo, "map.json", `{"a":{"runtime":"agy","path":"a.jsonl"},"b":{"runtime":"codex","path":"b.jsonl"}}`)
	tokenFixture(t, repo, "a.jsonl", `{"input_tokens":0,"output_tokens":0}`)
	for _, path := range []string{"", "missing.json", "map.json"} {
		got, err := WorkflowTokens(repo, path, contexts)
		if err != nil || got != nil {
			t.Fatalf("expected unavailable usage, got %+v, %v", got, err)
		}
	}
	tokenFixture(t, repo, "b.jsonl", `{"type":"event_msg","payload":{"type":"token_count","info":null}}`)
	got, err := WorkflowTokens(repo, "map.json", contexts)
	if err != nil || got != nil {
		t.Fatalf("expected unavailable usage, got %+v, %v", got, err)
	}
	tokenFixture(t, repo, "map.json", `{"a":{"runtime":"agy","path":"a.jsonl"}}`)
	got, err = WorkflowTokens(repo, "map.json", contexts)
	if err != nil || got == nil || got.Total != 0 || got.Cache != nil {
		t.Fatalf("expected measured zero and unavailable cache, got %+v, %v", got, err)
	}
}

func TestWorkflowTokensRejectsInvalidBindings(t *testing.T) {
	repo := t.TempDir()
	contexts := []workflow.ExecutionContext{{ContextID: "a"}, {ContextID: "b"}}
	tokenFixture(t, repo, "private.jsonl", `{"input_tokens":5,"output_tokens":2}`)
	if err := os.Symlink(repo, filepath.Join(repo, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(repo, "private.jsonl"), filepath.Join(repo, "alias.jsonl")); err != nil {
		t.Fatal(err)
	}
	for _, mapping := range []string{
		`{"foreign":{"runtime":"agy","path":"private.jsonl"}}`,
		`{"a":{"runtime":"unknown","path":"private.jsonl"}}`,
		`{"a":{"runtime":"agy","path":"../private.jsonl"}}`,
		`{"a":{"runtime":"agy","path":"logs/../private.jsonl"}}`,
		`{"a":{"runtime":"agy","path":"private.jsonl","unknown":true}}`,
		`{"a":{"runtime":"agy","path":"private\u0000.jsonl"}}`,
		`{"a":{"runtime":"agy","path":"/private.jsonl"}}`,
		`{"a":{"runtime":"agy","path":"linked/private.jsonl"}}`,
		`{"a":{"runtime":"agy","path":"."}}`,
		`{"a":{"runtime":"agy","path":"private.jsonl"},"a":{"runtime":"agy","path":"alias.jsonl"}}`,
		`{"a":{"runtime":"agy","path":"private.jsonl"},"b":{"runtime":"agy","path":"alias.jsonl"}}`,
		`{"a":{"runtime":"agy","path":"private.jsonl"},"b":{"runtime":"agy","path":"./private.jsonl"}}`,
		`{"a":{"runtime":"agy","path":"private.jsonl"}} {}`,
		`null`, `{"a":`,
	} {
		tokenFixture(t, repo, "map.json", mapping)
		got, err := WorkflowTokens(repo, "map.json", contexts)
		if err == nil || got != nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("unexpected response for %s: %+v, %v", mapping, got, err)
		}
	}
	for _, path := range []string{"linked/map.json", "../map.json", filepath.Join(t.TempDir(), "map.json")} {
		if _, err := WorkflowTokens(repo, path, contexts); err != errSource {
			t.Fatalf("unexpected error for %s: %v", path, err)
		}
	}
}

func TestWorkflowTokensRejectsInvalidUsage(t *testing.T) {
	for _, row := range []string{
		`{"conversation_id":"private","input_tokens":0,"output_tokens":0}`,
		`{"input_tokens":-1,"output_tokens":2}`,
		`{"input_tokens":1}`,
		`{"input_tokens":9223372036854775807,"output_tokens":1}`,
		`{"input_tokens":9223372036854775807,"output_tokens":0}
{"input_tokens":1,"output_tokens":0}`,
		`{"prompt":"private"`,
	} {
		if got, err := readTokens(strings.NewReader(row), "a", "agy"); got != nil || err != errTranscript {
			t.Fatalf("unexpected AGY result %+v, %v", got, err)
		}
	}
	for _, row := range []string{
		`{"type":"session_meta","payload":{"id":"private"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1,"output_tokens":2,"total_tokens":0}}}}`,
	} {
		if got, err := readTokens(strings.NewReader(row), "a", "codex"); got != nil || err != errTranscript {
			t.Fatalf("unexpected Codex result %+v, %v", got, err)
		}
	}
}
