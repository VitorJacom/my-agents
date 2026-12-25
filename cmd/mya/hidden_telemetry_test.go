package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/VitorJacom/my-agents/internal/cli"
)

func TestHiddenTelemetryCommands(t *testing.T) {
	hiddenNames := []string{"trace", "metrics", "metrics-collector", "audit"}

	t.Run("omitted_from_cli_list", func(t *testing.T) {
		listed := make(map[string]bool)
		for _, cmd := range cli.List() {
			listed[cmd.Name] = true
		}
		for _, name := range hiddenNames {
			if listed[name] {
				t.Errorf("cli.List() should omit hidden command %q", name)
			}
		}
	})

	t.Run("omitted_from_root_help", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := cli.Dispatch(context.Background(), []string{"--help"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("mya --help exited %d, want 0; stderr=%s", rc, stderr.String())
		}
		helpOut := stdout.String()
		for _, name := range hiddenNames {
			for _, line := range strings.Split(helpOut, "\n") {
				fields := strings.Fields(line)
				if len(fields) > 0 && fields[0] == name {
					t.Errorf("mya --help output should omit hidden command %q (line: %q)", name, line)
				}
			}
		}
	})

	t.Run("direct_dispatch_help_exits_zero", func(t *testing.T) {
		for _, name := range []string{"trace", "metrics", "metrics-collector"} {
			t.Run(name, func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				rc := cli.Dispatch(context.Background(), []string{name, "--help"}, strings.NewReader(""), &stdout, &stderr)
				if rc != 0 {
					t.Fatalf("mya %s --help exited %d, want 0; stdout=%s stderr=%s", name, rc, stdout.String(), stderr.String())
				}
			})
		}
	})
}
