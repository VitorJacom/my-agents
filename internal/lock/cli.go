package lock

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"
)

// RunCLI executes the `mya lock` command family.
func RunCLI(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		printUsage(stderr)
		if len(args) == 0 {
			return 1
		}
		return 0
	}

	sub := args[0]
	rest := args[1:]

	switch sub {
	case "run":
		return runSubcommand(ctx, rest, stdin, stdout, stderr)
	case "wait":
		return waitSubcommand(ctx, rest, stdout, stderr)
	case "list":
		return listSubcommand(ctx, rest, stdout, stderr)
	case "clean":
		return cleanSubcommand(ctx, rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lock: unknown subcommand %q\n", sub)
		printUsage(stderr)
		return 1
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: mya lock <run|wait|list|clean> [flags]")
	fmt.Fprintln(w, "  run   [--repo <dir>] [--wait] [--timeout <dur>] [--cmd-timeout <dur>] [--owner <id>] [--json] <name> -- <cmd...>")
	fmt.Fprintln(w, "  wait  [--repo <dir>] [--timeout <dur>] [--json] <name>")
	fmt.Fprintln(w, "  list  [--repo <dir>] [--json]")
	fmt.Fprintln(w, "  clean [--repo <dir>] [--json]")
}

func runSubcommand(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lock run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", ".", "Repository directory")
	wait := fs.Bool("wait", false, "Wait for lock instead of failing fast")
	timeout := fs.Duration("timeout", DefaultRunTimeout, "Max wait duration when --wait is set")
	cmdTimeout := fs.Duration("cmd-timeout", 0, "Optional timeout for the wrapped command")
	owner := fs.String("owner", "", "Optional owner identifier stored in lock metadata")
	asJSON := fs.Bool("json", false, "Emit JSON output on error")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	pos := fs.Args()
	if len(pos) < 2 {
		fmt.Fprintln(stderr, "lock run: expected <name> -- <cmd...>")
		return 1
	}
	name := pos[0]
	cmdArgs := pos[1:]
	if cmdArgs[0] == "--" {
		cmdArgs = cmdArgs[1:]
	}
	if len(cmdArgs) == 0 {
		fmt.Fprintln(stderr, "lock run: command is required after --")
		return 1
	}

	mgr, err := NewManager(*repo)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}

	code, holder, err := mgr.Run(ctx, name, cmdArgs, RunOptions{
		Wait:       *wait,
		Timeout:    *timeout,
		CmdTimeout: *cmdTimeout,
		Owner:      *owner,
		Stdin:      stdin,
		Stdout:     stdout,
		Stderr:     stderr,
	})
	if err != nil {
		if *asJSON {
			payload := map[string]any{
				"error": err.Error(),
				"code":  code,
			}
			if holder != nil {
				payload["holder"] = holder
			}
			_ = json.NewEncoder(stdout).Encode(payload)
		} else {
			fmt.Fprintf(stderr, "%v\n", err)
			if holder != nil {
				fmt.Fprintf(stderr, "  held by pid=%d started_at=%s owner=%q cmd=%q\n",
					holder.PID, holder.StartedAt, holder.Owner, holder.Cmd)
			}
		}
		return code
	}
	return code
}

func waitSubcommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lock wait", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", ".", "Repository directory")
	timeout := fs.Duration("timeout", DefaultWaitTimeout, "Max wait duration")
	asJSON := fs.Bool("json", false, "Emit JSON output")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	pos := fs.Args()
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "lock wait: expected <name>")
		return 1
	}
	name := pos[0]

	mgr, err := NewManager(*repo)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}

	start := time.Now()
	err = mgr.Wait(ctx, name, WaitOptions{Timeout: *timeout})
	if err != nil {
		isTimeout := errors.Is(err, ErrLockTimeout) || errors.Is(err, ErrLockBusy)
		status := "error"
		exitCode := 1
		if isTimeout {
			status = "timeout"
			exitCode = ExitCodeBusy
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(map[string]any{
				"name":   name,
				"status": status,
				"error":  err.Error(),
			})
		} else {
			fmt.Fprintf(stderr, "%v\n", err)
		}
		return exitCode
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"name":      name,
			"status":    "free",
			"waited_ms": time.Since(start).Milliseconds(),
		})
	}
	return 0
}

func listSubcommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lock list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", ".", "Repository directory")
	asJSON := fs.Bool("json", false, "Emit JSON output")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	mgr, err := NewManager(*repo)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}

	entries, err := mgr.List(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(entries)
		return 0
	}
	if len(entries) == 0 {
		fmt.Fprintln(stdout, "No locks found.")
		return 0
	}
	for _, e := range entries {
		if e.Holder != nil {
			fmt.Fprintf(stdout, "%-10s %-16s %-6s pid=%d owner=%q cmd=%q\n",
				e.Scope, e.Name, e.Status, e.Holder.PID, e.Holder.Owner, e.Holder.Cmd)
		} else {
			fmt.Fprintf(stdout, "%-10s %-16s %-6s %s\n", e.Scope, e.Name, e.Status, e.Path)
		}
	}
	return 0
}

func cleanSubcommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lock clean", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", ".", "Repository directory")
	asJSON := fs.Bool("json", false, "Emit JSON output")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	mgr, err := NewManager(*repo)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}

	result, err := mgr.Clean(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(result)
		return 0
	}
	fmt.Fprintf(stdout, "Removed: %d, Skipped: %d\n", len(result.Removed), len(result.Skipped))
	return 0
}

func isInvalidName(err error) (error, bool) {
	if err == nil {
		return nil, false
	}
	for e := err; e != nil; {
		if e == ErrInvalidLockName {
			return e, true
		}
		u, ok := e.(interface{ Unwrap() error })
		if !ok {
			break
		}
		e = u.Unwrap()
	}
	return nil, false
}
