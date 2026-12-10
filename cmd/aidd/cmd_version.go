package main

import (
	"context"
	"fmt"
	"io"

	"github.com/VitorJacom/my-agents/internal/cli"
)

// Version and Commit are injected at build time via -ldflags.
var (
	Version = "dev"
	Commit  = "none"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "version",
		Summary: "Print the aidd CLI version and commit",
		Usage:   "aidd version",
		Run:     runVersion,
	})
}

func runVersion(_ context.Context, _ []string, _ io.Reader, stdout, _ io.Writer) int {
	fmt.Fprintf(stdout, "aidd %s (%s)\n", Version, Commit)
	return 0
}
