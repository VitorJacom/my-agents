package main

import (
	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/verify"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "verify",
		Summary: "Run the 4-scenario closed-loop harness verification (sandbox, guard, contract, gate)",
		Usage:   "aidd verify [--json]",
		Run:     verify.RunCLI,
	})
}
