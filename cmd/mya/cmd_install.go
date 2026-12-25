package main

import (
	myagents "github.com/VitorJacom/my-agents"
	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/installer"
)

func init() {
	installer.SetDefaultSourceFS(myagents.EmbeddedAssets)
	cli.MustRegister(cli.Command{
		Name:    "install",
		Summary: "Install and merge runtime adapter hooks, rules, and skills (agy or codex)",
		Usage:   "mya install --runtime <agy|codex> [--target <dir>] [--source <dir>] [--binary <path>] [--profile <standard|lean>] [--budget <economy|balanced|max>] [--dry-run] [--json]",
		Run:     installer.RunCLI,
	})
}
