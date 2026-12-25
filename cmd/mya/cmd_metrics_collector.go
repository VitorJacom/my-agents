package main

import (
	"context"
	"io"

	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/metrics"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "metrics-collector",
		Summary: "Collect and render subagent telemetry metrics from transcripts",
		Usage:   "mya metrics-collector --agents '<json>' --brain-dir <path> [--task <id>] [--markdown] (or set MYA_BRAIN_DIR)",
		Run:     runMetricsCollector,
		Hidden:  true,
	})
	cli.MustRegister(cli.Command{
		Name:    "metrics",
		Summary: "Report local workflow efficiency or collect agent transcript metrics",
		Usage:   "mya metrics --workflow ID [--repo DIR] [--json] [--audit FILE --labels FILE] [--token-map FILE] | mya metrics --agents '<json>' --brain-dir <path> [--task <id>] [--markdown] (or set MYA_BRAIN_DIR)",
		Run:     runMetricsCollector,
		Hidden:  true,
	})
}

func runMetricsCollector(_ context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	return metrics.RunCLI(args, stdout, stderr)
}
