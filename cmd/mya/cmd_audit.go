package main

import (
	"github.com/VitorJacom/my-agents/internal/audit"
	"github.com/VitorJacom/my-agents/internal/cli"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "audit",
		Summary: "Configure, inspect, summarize, and export local/global MYA decision logs",
		Usage:   "mya audit <on|off|status|summary|tail|export|clear> [flags]",
		Run:     audit.RunCLI,
		Hidden:  true,
	})
}
