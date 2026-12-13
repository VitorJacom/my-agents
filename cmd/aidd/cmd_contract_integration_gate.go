package main

import (
	"context"
	"io"

	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/gate"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "contract-integration-gate",
		Summary: "Validate Join Point convergence, coverage, reconciliation loop, and persona confinement",
		Usage:   "aidd contract-integration-gate [flags]",
		Run:     runContractIntegrationGate,
	})
	cli.MustRegister(cli.Command{
		Name:    "gate",
		Summary: "Alias for contract-integration-gate",
		Usage:   "aidd gate [flags]",
		Run:     runContractIntegrationGate,
	})
}

func runContractIntegrationGate(ctx context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	return gate.RunCLI(ctx, args, stdout, stderr)
}
