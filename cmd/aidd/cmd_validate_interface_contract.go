package main

import (
	"context"
	"io"

	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/contract"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "validate-interface-contract",
		Summary: "Validate the standardized Interface Contract section in plans and issues",
		Usage:   "aidd validate-interface-contract [file|-]",
		Run:     runValidateInterfaceContract,
	})
	cli.MustRegister(cli.Command{
		Name:    "contract",
		Summary: "Alias for validate-interface-contract",
		Usage:   "aidd contract [file|-]",
		Run:     runValidateInterfaceContract,
	})
}

func runValidateInterfaceContract(_ context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return contract.RunCLI(args, stdin, stdout, stderr)
}
