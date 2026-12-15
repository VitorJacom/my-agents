package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
)

// Sentinel errors returned by Register.
var (
	ErrEmptyCommandName = errors.New("cli: command name cannot be empty")
	ErrNilCommandFunc   = errors.New("cli: command Run function cannot be nil")
	ErrDuplicateCommand = errors.New("cli: command already registered")
)

// CommandFunc defines the execution signature for a CLI subcommand.
type CommandFunc func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int

// Command describes a registered CLI subcommand.
type Command struct {
	Name    string
	Summary string
	Usage   string
	Run     CommandFunc
	Hidden  bool
}

var (
	registryMu sync.RWMutex
	registry   = make(map[string]Command)
)

// Register adds a subcommand to the global CLI registry.
func Register(cmd Command) error {
	name := strings.TrimSpace(cmd.Name)
	if name == "" {
		return ErrEmptyCommandName
	}
	if cmd.Run == nil {
		return ErrNilCommandFunc
	}
	cmd.Name = name

	registryMu.Lock()
	defer registryMu.Unlock()

	if _, exists := registry[name]; exists {
		return fmt.Errorf("%w: %s", ErrDuplicateCommand, name)
	}
	registry[name] = cmd
	return nil
}

// MustRegister registers a subcommand and panics if registration fails.
func MustRegister(cmd Command) {
	if err := Register(cmd); err != nil {
		panic(err)
	}
}

// List returns all registered subcommands sorted lexicographically by Name.
func List() []Command {
	registryMu.RLock()
	defer registryMu.RUnlock()

	cmds := make([]Command, 0, len(registry))
	for _, cmd := range registry {
		if !cmd.Hidden {
			cmds = append(cmds, cmd)
		}
	}
	sort.Slice(cmds, func(i, j int) bool {
		return cmds[i].Name < cmds[j].Name
	})
	return cmds
}

// ResetRegistryForTest clears all registered subcommands. Intended for unit tests.
func ResetRegistryForTest() {
	registryMu.Lock()
	defer registryMu.Unlock()

	registry = make(map[string]Command)
}

// Dispatch resolves and executes the requested subcommand from args.
func Dispatch(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	enabled, logPath, cleanArgs := ResolveDevTraceConfig(args, os.Getenv)

	if len(cleanArgs) == 0 {
		fmt.Fprintln(stderr, "aidd: missing subcommand")
		printUsage(stderr)
		return 1
	}

	name := cleanArgs[0]
	if name == "--help" || name == "-h" || name == "help" {
		printUsage(stdout)
		return 0
	}

	registryMu.RLock()
	cmd, ok := registry[name]
	registryMu.RUnlock()

	if !ok {
		fmt.Fprintf(stderr, "aidd: unknown command %q\nRun 'aidd --help' for usage.\n", name)
		return 1
	}

	if enabled && name != "trace" {
		if tracer, err := NewDevTracer(DevTraceConfig{Enabled: true, LogPath: logPath}); err == nil {
			return tracer.WrapContext(ctx, name, cleanArgs[1:], stdin, stdout, stderr, cmd.Run)
		}
	}

	return cmd.Run(ctx, cleanArgs[1:], stdin, stdout, stderr)
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: aidd <command> [arguments]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Available commands:")
	cmds := List()
	if len(cmds) == 0 {
		fmt.Fprintln(w, "  (none)")
		return
	}
	for _, cmd := range cmds {
		if cmd.Summary != "" {
			fmt.Fprintf(w, "  %-16s %s\n", cmd.Name, cmd.Summary)
		} else {
			fmt.Fprintf(w, "  %s\n", cmd.Name)
		}
	}
}
