package main

import (
	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/doctor"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "doctor",
		Summary: "Run read-only environment and harness health checks",
		Usage:   "mya doctor [--repo <dir>] [--json] [--quiet]",
		Run:     doctor.RunCLI,
	})
}
