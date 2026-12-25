package main

import (
	"github.com/VitorJacom/my-agents/internal/cli"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "trace",
		Summary: "Inspect or clear deterministic Dev Mode wiretap trace logs",
		Usage:   "mya trace [--tail <N>] [--blocks-only] [--clear] [--log-path <path>]",
		Run:     cli.RunTraceCLI,
		Hidden:  true,
	})
}
