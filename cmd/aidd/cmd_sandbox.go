package main

import (
	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/sandbox"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "sandbox",
		Summary: "Manage isolated git worktrees (create, list, clean)",
		Usage:   "aidd sandbox <create|list|clean> [--repo <dir>] [--base <ref>] [--json] [name]",
		Run:     sandbox.RunCLI,
	})
}
