package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/VitorJacom/my-agents/internal/cli"
)

func TestCompositionRoot_RegisteredCommands(t *testing.T) {
	wantNames := []string{
		"context",
		"contract",
		"contract-integration-gate",
		"doctor",
		"gate",
		"guard",
		"init",
		"install",
		"lock",
		"metrics",
		"metrics-collector",
		"sandbox",
		"trace",
		"validate-interface-contract",
		"verify",
		"version",
	}

	cmds := cli.List()
	if len(cmds) != len(wantNames) {
		gotNames := make([]string, len(cmds))
		for i, c := range cmds {
			gotNames[i] = c.Name
		}
		t.Fatalf("cli.List() returned %d commands %v, want %d commands %v", len(cmds), gotNames, len(wantNames), wantNames)
	}

	byName := make(map[string]cli.Command, len(cmds))
	for _, cmd := range cmds {
		byName[cmd.Name] = cmd
	}

	for _, name := range wantNames {
		cmd, ok := byName[name]
		if !ok {
			t.Errorf("expected command %q to be registered", name)
			continue
		}
		if strings.TrimSpace(cmd.Summary) == "" {
			t.Errorf("command %q has empty Summary", name)
		}
		if strings.TrimSpace(cmd.Usage) == "" {
			t.Errorf("command %q has empty Usage", name)
		}
		if cmd.Run == nil {
			t.Errorf("command %q has nil Run handler", name)
		}
	}
}

func TestCompositionRoot_DispatchSmoke(t *testing.T) {
	ctx := context.Background()

	t.Run("help_returns_zero_and_lists_key_commands", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := cli.Dispatch(ctx, []string{"--help"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("expected exit 0 for --help, got %d; stderr: %s", rc, stderr.String())
		}
		out := stdout.String()
		for _, keyCmd := range []string{"guard", "metrics-collector", "validate-interface-contract", "contract-integration-gate", "sandbox", "context", "version"} {
			if !strings.Contains(out, keyCmd) {
				t.Errorf("--help output missing command %q:\n%s", keyCmd, out)
			}
		}
	})

	t.Run("version_returns_zero_and_outputs_prefix", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := cli.Dispatch(ctx, []string{"version"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("expected exit 0 for version, got %d; stderr: %s", rc, stderr.String())
		}
		if !strings.HasPrefix(stdout.String(), "mya ") {
			t.Errorf("expected version output to start with %q, got %q", "mya ", stdout.String())
		}
	})

	t.Run("unknown_command_returns_one", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := cli.Dispatch(ctx, []string{"unknown-cmd"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 1 {
			t.Fatalf("expected exit 1 for unknown-cmd, got %d", rc)
		}
		if !strings.Contains(stderr.String(), "unknown command") {
			t.Errorf("expected unknown command message on stderr, got %q", stderr.String())
		}
	})
}
