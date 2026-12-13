package main

import (
	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/installer"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "install",
		Summary: "Install and merge runtime adapter hooks, rules, and skills (agy or codex)",
		Usage:   "aidd install --runtime <agy|codex> --target <dir> [--source <dir>] [--binary <path>] [--dry-run] [--json]",
		Run:     installer.RunCLI,
	})
}
