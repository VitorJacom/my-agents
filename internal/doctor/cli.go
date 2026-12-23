package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

// RunCLI executes the `mya doctor` subcommand.
// Returns 0 when Report.OK is true, and 1 otherwise.
func RunCLI(ctx context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)

	repoDir := fs.String("repo", "", "Repository directory to inspect (defaults to current working directory)")
	jsonOut := fs.Bool("json", false, "Emit report as JSON")
	quiet := fs.Bool("quiet", false, "Suppress passing checks in human-readable output")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	report := Run(ctx, Options{RepoDir: *repoDir})

	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(stderr, "doctor: encode json: %v\n", err)
			return 1
		}
	} else {
		for _, c := range report.Checks {
			if *quiet && c.Status == StatusPass {
				continue
			}
			fmt.Fprintf(stdout, "[%s] %s: %s\n", strings.ToUpper(c.Status), c.Name, c.Message)
			if c.FixCmd != "" {
				fmt.Fprintf(stdout, "  fix: %s\n", c.FixCmd)
			}
		}
	}

	if !report.OK {
		return 1
	}
	return 0
}
