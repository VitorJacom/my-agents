package main

import (
	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/doctor"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "doctor",
		Summary: "Inspect project health and AGY and Codex configuration without running hooks",
		Usage:   "mya doctor [--repo <dir>] [--json] [--quiet]",
		Run:     doctor.RunCLI,
	})
}
