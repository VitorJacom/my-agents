package ctxloader

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunCLI_RuntimeAdapter_AGY(t *testing.T) {
	dir := t.TempDir()
	wantBody := "# AGY Project Context\nArchitecture details here."
	if err := os.WriteFile(filepath.Join(dir, DefaultContextFile), []byte(wantBody), 0o644); err != nil {
		t.Fatalf("write %s: %v", DefaultContextFile, err)
	}

	payload := fmt.Sprintf(`{"hookEventName":"SessionStart","workspacePaths":[%q],"source":"startup"}`, dir)
	var stdout, stderr bytes.Buffer
	code := RunCLI(context.Background(), []string{"--runtime", "agy"}, strings.NewReader(payload), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
	}

	var resp struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		t.Fatalf("invalid AGY JSON output %q: %v", stdout.String(), err)
	}
	if len(resp.InjectSteps) != 1 {
		t.Fatalf("expected 1 injectStep, got %d", len(resp.InjectSteps))
	}
	msg := resp.InjectSteps[0].SystemMessage.SystemMessage
	if !strings.Contains(msg, wantBody) {
		t.Fatalf("expected injected message to contain %q, got %q", wantBody, msg)
	}
	if !strings.Contains(msg, "## Live Git State") {
		t.Fatalf("expected injected message to contain Live Git State, got %q", msg)
	}
}

func TestRunCLI_RuntimeAdapter_Codex(t *testing.T) {
	dir := t.TempDir()
	wantBody := "# Codex Project Context\nDeterministic harness rules."
	if err := os.WriteFile(filepath.Join(dir, DefaultContextFile), []byte(wantBody), 0o644); err != nil {
		t.Fatalf("write %s: %v", DefaultContextFile, err)
	}

	payload := fmt.Sprintf(`{"source":"startup","cwd":%q,"hook_event_name":"SessionStart"}`, dir)
	var stdout, stderr bytes.Buffer
	code := RunCLI(context.Background(), []string{"--runtime", "codex"}, strings.NewReader(payload), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
	}

	var resp struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		t.Fatalf("invalid Codex JSON output %q: %v", stdout.String(), err)
	}
	if resp.HookSpecificOutput.HookEventName != "SessionStart" {
		t.Fatalf("expected hookEventName=SessionStart, got %q", resp.HookSpecificOutput.HookEventName)
	}
	if !strings.Contains(resp.HookSpecificOutput.AdditionalContext, wantBody) {
		t.Fatalf("expected additionalContext to contain %q, got %q", wantBody, resp.HookSpecificOutput.AdditionalContext)
	}
	if !strings.Contains(resp.HookSpecificOutput.AdditionalContext, "## Live Git State") {
		t.Fatalf("expected additionalContext to contain Live Git State, got %q", resp.HookSpecificOutput.AdditionalContext)
	}
}

func TestRunCLI_RuntimeAdapter_ExplicitRepoOverridesCWD(t *testing.T) {
	repoDir := t.TempDir()
	otherDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, DefaultContextFile), []byte("# Explicit Repo Context"), 0o644); err != nil {
		t.Fatalf("write explicit repo context: %v", err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, DefaultContextFile), []byte("# Other CWD Context"), 0o644); err != nil {
		t.Fatalf("write other dir context: %v", err)
	}

	payload := fmt.Sprintf(`{"source":"startup","cwd":%q}`, otherDir)
	var stdout, stderr bytes.Buffer
	code := RunCLI(context.Background(), []string{"--runtime", "codex", "--repo", repoDir}, strings.NewReader(payload), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Explicit Repo Context") {
		t.Fatalf("expected explicit --repo context, got %q", stdout.String())
	}
}

func TestRunCLI_RuntimeAdapter_Errors(t *testing.T) {
	t.Run("invalid_json_agy", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--runtime", "agy"}, strings.NewReader("{bad-json"), &stdout, &stderr)
		if code != 1 {
			t.Fatalf("expected exit 1, got %d", code)
		}
		if !strings.Contains(stderr.String(), "FAIL [context/hook-input]") {
			t.Fatalf("expected hook-input error on stderr, got %q", stderr.String())
		}
	})

	t.Run("empty_stdin_codex", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--runtime", "codex"}, strings.NewReader(""), &stdout, &stderr)
		if code != 1 {
			t.Fatalf("expected exit 1, got %d", code)
		}
		if !strings.Contains(stderr.String(), "FAIL [context/hook-input]") {
			t.Fatalf("expected hook-input error on stderr, got %q", stderr.String())
		}
	})

	t.Run("unsupported_runtime", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--runtime", "unknown"}, strings.NewReader(`{}`), &stdout, &stderr)
		if code != 1 {
			t.Fatalf("expected exit 1, got %d", code)
		}
		if !strings.Contains(stderr.String(), "unsupported runtime") {
			t.Fatalf("expected unsupported runtime error on stderr, got %q", stderr.String())
		}
	})
}
