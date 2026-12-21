package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/VitorJacom/my-agents/internal/adapter"
	"github.com/VitorJacom/my-agents/internal/audit"
)

func TestDetectManifestCommandsAndEffectiveAllowlist(t *testing.T) {
	t.Run("detects multiple ecosystems and sorts deduplicated", func(t *testing.T) {
		root := t.TempDir()
		for _, f := range []string{"project.godot", "package.json", "pyproject.toml", "Cargo.toml", "pom.xml", "app.csproj", "go.mod"} {
			if err := os.WriteFile(filepath.Join(root, f), []byte("x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		got := detectManifestCommands(root)
		for _, want := range []string{"godot", "godot4", "npm", "pytest", "cargo", "mvn", "dotnet", "go", "gofmt"} {
			found := false
			for _, cmd := range got {
				if cmd == want {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("detectManifestCommands() missing %q in %v", want, got)
			}
		}
		// Ensure effective list excludes forbidden commands and merges allowed_commands.
		if err := os.WriteFile(filepath.Join(root, ProjectConfigFilename), []byte(`{"allowed_commands":["customtool","sh","bad/path","git"]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		eff := effectiveAllowedCommands(root)
		for _, forbidden := range []string{"sh", "git", "bad/path"} {
			for _, cmd := range eff {
				if cmd == forbidden {
					t.Errorf("effectiveAllowedCommands() leaked forbidden command %q", forbidden)
				}
			}
		}
		if !containsString(eff, "customtool") || !containsString(eff, "pytest") {
			t.Errorf("effectiveAllowedCommands() = %v, want customtool and pytest", eff)
		}
	})

	t.Run("auto_detect_commands false disables manifest detection", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ProjectConfigFilename), []byte(`{"auto_detect_commands":false,"allowed_commands":["onlyme"]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		got := effectiveAllowedCommands(root)
		want := []string{"onlyme"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("effectiveAllowedCommands() = %v, want %v", got, want)
		}
	})
}

func TestRunAllowCmdCLI(t *testing.T) {
	origLookPath := lookPath
	defer func() { lookPath = origLookPath }()
	lookPath = func(file string) (string, error) {
		if file == "pytest" || file == "cargo" {
			return "/usr/bin/" + file, nil
		}
		return "", errors.New("not found")
	}

	t.Run("adds valid binary idempotently and supports json", func(t *testing.T) {
		repo := t.TempDir()
		var stdout, stderr bytes.Buffer
		if rc := RunAllowCmdCLI(context.Background(), []string{"--repo", repo, "--json", "pytest"}, nil, &stdout, &stderr); rc != 0 {
			t.Fatalf("exit=%d stderr=%s stdout=%s", rc, stderr.String(), stdout.String())
		}
		var out1 allowCmdOutput
		if err := json.Unmarshal(stdout.Bytes(), &out1); err != nil {
			t.Fatal(err)
		}
		if !out1.Allowed || !out1.Added || !reflect.DeepEqual(out1.Commands, []string{"pytest"}) {
			t.Fatalf("unexpected first output: %+v", out1)
		}

		stdout.Reset()
		stderr.Reset()
		if rc := RunAllowCmdCLI(context.Background(), []string{"--repo", repo, "--json", "pytest"}, nil, &stdout, &stderr); rc != 0 {
			t.Fatalf("second exit=%d stderr=%s", rc, stderr.String())
		}
		var out2 allowCmdOutput
		if err := json.Unmarshal(stdout.Bytes(), &out2); err != nil {
			t.Fatal(err)
		}
		if !out2.Allowed || out2.Added || !reflect.DeepEqual(out2.Commands, []string{"pytest"}) {
			t.Fatalf("unexpected second output: %+v", out2)
		}
	})

	t.Run("rejects forbidden, path separator, and missing binary", func(t *testing.T) {
		repo := t.TempDir()
		for _, bad := range []string{"sh", "git", "mya", "../bin/pytest", "doesnotexist"} {
			var stdout, stderr bytes.Buffer
			if rc := RunAllowCmdCLI(context.Background(), []string{"--repo", repo, bad}, nil, &stdout, &stderr); rc == 0 {
				t.Errorf("expected allow-cmd %q to fail", bad)
			}
		}
	})
}

func TestIsReadOnlyShellForGoldenRule(t *testing.T) {
	readOnly := []string{
		"ls -la",
		"git status",
		"git diff --stat",
		"rg foo internal/ | head -n 20",
		"cat README.md && pwd",
	}
	for _, cmd := range readOnly {
		if !isReadOnlyShellForGoldenRule(cmd) {
			t.Errorf("isReadOnlyShellForGoldenRule(%q) = false, want true", cmd)
		}
	}

	notReadOnly := []string{
		"go test ./...",
		"cd .worktrees/bolt && ls",
		"ls; rm -rf tmp",
		"echo hi > out.txt",
		"python3 -c 'print(1)'",
		"git status && rm foo",
	}
	for _, cmd := range notReadOnly {
		if isReadOnlyShellForGoldenRule(cmd) {
			t.Errorf("isReadOnlyShellForGoldenRule(%q) = true, want false", cmd)
		}
	}
}

func TestMCPPassThroughAndAudit(t *testing.T) {
	t.Run("adapter decodes MCP payloads and rejects empty shell/write", func(t *testing.T) {
		codex := &adapter.CodexAdapter{}
		f, err := os.Open(filepath.Join("..", "adapter", "testdata", "codex_pre_tool_use_mcp.json"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		in, err := codex.DecodePreToolUse(f)
		if err != nil {
			t.Fatalf("codex DecodePreToolUse MCP: %v", err)
		}
		if in.ToolName != "mcp__godot__inspect_scene" {
			t.Fatalf("unexpected ToolName: %q", in.ToolName)
		}

		agy := &adapter.AGYAdapter{}
		f2, err := os.Open(filepath.Join("..", "adapter", "testdata", "agy_pre_tool_use_mcp.json"))
		if err != nil {
			t.Fatal(err)
		}
		defer f2.Close()
		in2, err := agy.DecodePreToolUse(f2)
		if err != nil {
			t.Fatalf("agy DecodePreToolUse MCP: %v", err)
		}
		if in2.ToolName != "mcp__playwright__browser_snapshot" {
			t.Fatalf("unexpected ToolName: %q", in2.ToolName)
		}
	})

	t.Run("guard passes MCP tool through with pass-through audit entry", func(t *testing.T) {
		repo := t.TempDir()
		t.Setenv("MYA_AUDIT", "1")
		payload := `{"hookEventName":"PreToolUse","cwd":` + quoteJSON(repo) + `,"toolCall":{"id":"1","name":"mcp__playwright__browser_snapshot","args":{}}}`
		var stdout, stderr bytes.Buffer
		rc := RunCLI(context.Background(), []string{"--runtime", "agy", "--workflow", "--golden-rule"}, strings.NewReader(payload), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("expected exit 0, got %d; stderr=%s stdout=%s", rc, stderr.String(), stdout.String())
		}
		if !strings.Contains(stdout.String(), `"decision":"allow"`) {
			t.Fatalf("expected allow decision, got %s", stdout.String())
		}
		raw, err := os.ReadFile(filepath.Join(repo, ".mya", audit.DefaultLogFilename))
		if err != nil {
			t.Fatalf("expected audit log: %v", err)
		}
		content := string(raw)
		if !strings.Contains(content, `"decision":"pass-through"`) || !strings.Contains(content, `"category":"mcp"`) || !strings.Contains(content, `"rule":"mcp-passthrough"`) {
			t.Fatalf("unexpected audit entry: %s", content)
		}
	})

	t.Run("unified guard mode enforces command safety when no workflow is active", func(t *testing.T) {
		repo := t.TempDir()
		payload := `{"hookEventName":"PreToolUse","cwd":` + quoteJSON(repo) + `,"toolCall":{"id":"2","name":"run_command","args":{"CommandLine":"git push --force origin main"}}}`
		var stdout, stderr bytes.Buffer
		rc := RunCLI(context.Background(), []string{"--runtime", "agy", "--workflow", "--golden-rule"}, strings.NewReader(payload), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("expected AGY exit 0, got %d", rc)
		}
		if !strings.Contains(stdout.String(), `"decision":"deny"`) {
			t.Fatalf("expected unified guard to deny force push, got %s", stdout.String())
		}
	})
}

func TestWorkflowDeniedHintAndAllowCmdBoundary(t *testing.T) {
	hint := workflowDeniedHint([]string{"ruff", "check", "."})
	if !strings.Contains(hint, "mya allow-cmd ruff") {
		t.Fatalf("unexpected hint: %q", hint)
	}
	if !isMYAAllowCmdCommand([]string{"mya", "allow-cmd", "ruff"}) {
		t.Fatal("expected isMYAAllowCmdCommand to recognize mya allow-cmd")
	}
	if isMYAAllowCmdCommand([]string{"mya", "workflow", "status"}) {
		t.Fatal("did not expect workflow status to match isMYAAllowCmdCommand")
	}

	t.Run("authorizeWorkflowCommand enforces approval_mode for allow-cmd", func(t *testing.T) {
		repo := t.TempDir()

		if err := os.WriteFile(filepath.Join(repo, ProjectConfigFilename), []byte(`{"approval_mode":"terminal"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		resTerm := authorizeWorkflowCommand(nil, "mya allow-cmd protoc", repo, repo, nil)
		if resTerm.Allowed {
			t.Fatalf("expected mya allow-cmd protoc to be denied under terminal approval_mode, got %+v", resTerm)
		}
		if !strings.Contains(resTerm.Reason, "allow-cmd requires terminal execution") {
			t.Fatalf("unexpected deny reason: %q", resTerm.Reason)
		}

		if err := os.WriteFile(filepath.Join(repo, ProjectConfigFilename), []byte(`{"approval_mode":"chat"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		resChat := authorizeWorkflowCommand(nil, "mya allow-cmd protoc", repo, repo, nil)
		if !resChat.Allowed {
			t.Fatalf("expected mya allow-cmd protoc to be allowed under chat approval_mode, got %+v", resChat)
		}
	})
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}
