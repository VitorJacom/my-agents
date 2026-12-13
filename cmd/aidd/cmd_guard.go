package main

import (
	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/guard"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "guard",
		Summary: "Enforce PreToolUse command safety and Golden Rule (protected test immutability)",
		Usage:   "aidd guard [--command <cmd>] [--golden-rule --repo <dir> --base <ref>] [--json]",
		Run:     guard.RunCLI,
	})
}
