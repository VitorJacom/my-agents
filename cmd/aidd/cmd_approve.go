package main

import (
	"context"
	"io"

	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/workflow"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "approve",
		Summary: "Approve, revise, or reject the pending human workflow gate",
		Usage:   "aidd approve [--yes|--revise|--reject] [--comment <text>] [--repo <dir>] [--json] [workflow-id]",
		Hidden:  true,
		Run: func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
			return workflow.RunCLI(ctx, append([]string{"approve"}, args...), stdin, stdout, stderr)
		},
	})
}
