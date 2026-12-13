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
		Usage:   "aidd metrics-collector --agents '<json>' [--issue <num>] [--markdown] [--brain-dir <path>]",
		Run:     runMetricsCollector,
	})
	cli.MustRegister(cli.Command{
		Name:    "metrics",
		Summary: "Alias for metrics-collector",
		Usage:   "aidd metrics --agents '<json>' [--issue <num>] [--markdown] [--brain-dir <path>]",
		Run:     runMetricsCollector,
	})
}

func runMetricsCollector(_ context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	return metrics.RunCLI(args, stdout, stderr)
}
