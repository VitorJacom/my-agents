package main

import (
	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/ctxloader"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "context",
		Summary: "Load PROJECT_CONTEXT.md and live volatile git state (SessionStart hook)",
		Usage:   "aidd context [--repo <dir>] [--json]",
		Run:     ctxloader.RunCLI,
	})
}
