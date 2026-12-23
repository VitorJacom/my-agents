package main

import (
	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/lock"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "lock",
		Summary: "Coordinate shared resources with OS-level advisory locks",
		Usage:   "mya lock <run|wait|list|clean> [--repo <dir>] [--wait] [--timeout <dur>] [--cmd-timeout <dur>] [--owner <id>] [--json] [name] [-- <cmd...>]",
		Run:     lock.RunCLI,
	})
}
