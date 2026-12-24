package main

import (
	"context"
	"io"

	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/verify"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "verify",
		Summary: "Run the 4-scenario closed-loop harness verification (sandbox, guard, contract, gate)",
		Usage:   "mya verify [--json] [--metrics] | mya verify e2e-evidence <run|check|pre-push|hook-install|hook-remove> [flags]",
		Run:     runVerifyCLI,
	})
}

func runVerifyCLI(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "e2e-evidence" {
		return runE2EEvidenceCLI(ctx, args[1:], stdin, stdout, stderr)
	}
	return verify.RunCLI(ctx, args, stdin, stdout, stderr)
}
