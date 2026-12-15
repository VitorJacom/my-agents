package main

import (
	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/workflow"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "workflow",
		Summary: "Manage local AI-DLC workflow state and approvals",
		Usage:   "aidd workflow <start|next|report|approve|status|list> [flags] [id]",
		Run:     workflow.RunCLI,
		Hidden:  true,
	})
}
