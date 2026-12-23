package main

import (
	"context"
	"fmt"
	"io"

	"github.com/VitorJacom/my-agents/internal/audit"
	"github.com/VitorJacom/my-agents/internal/cli"
)

// Version and Commit are injected at build time via -ldflags.
var (
	Version = "dev"
	Commit  = "none"
)

func init() {
	audit.SetBuildVersion(Version, Commit)
	cli.MustRegister(cli.Command{
		Name:    "version",
		Summary: "Print the mya CLI version and commit",
		Usage:   "mya version",
		Run:     runVersion,
	})
}

func runVersion(_ context.Context, _ []string, _ io.Reader, stdout, _ io.Writer) int {
	fmt.Fprintf(stdout, "mya %s (%s)\n", Version, Commit)
	return 0
}
