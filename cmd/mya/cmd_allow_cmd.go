package main

import (
	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/guard"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "allow-cmd",
		Summary: "Add a validated executable to .mya.json allowed_commands",
		Usage:   "mya allow-cmd [--repo <dir>] [--json] <binary>",
		Run:     guard.RunAllowCmdCLI,
		Hidden:  true,
	})
}
