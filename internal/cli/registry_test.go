package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestRegisterAndDispatchHappyPath(t *testing.T) {
	ResetRegistryForTest()
	t.Cleanup(ResetRegistryForTest)

	var gotArgs []string
	err := Register(Command{
		Name:    "echo",
		Summary: "Echoes arguments",
		Usage:   "aidd echo [args...]",
		Run: func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
			gotArgs = append([]string(nil), args...)
			input, _ := io.ReadAll(stdin)
			fmt.Fprintf(stdout, "args=%s stdin=%s", strings.Join(args, ","), strings.TrimSpace(string(input)))
			return 0
		},
	})
	if err != nil {
		t.Fatalf("Register() unexpected error: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := Dispatch(context.Background(), []string{"echo", "hello", "world"}, strings.NewReader("from-stdin\n"), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("Dispatch() = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if len(gotArgs) != 2 || gotArgs[0] != "hello" || gotArgs[1] != "world" {
		t.Fatalf("subcommand args = %v, want [hello world]", gotArgs)
	}
	if stdout.String() != "args=hello,world stdin=from-stdin" {
		t.Fatalf("stdout = %q, want %q", stdout.String(), "args=hello,world stdin=from-stdin")
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
}

func TestListReturnsSortedCommands(t *testing.T) {
	ResetRegistryForTest()
	t.Cleanup(ResetRegistryForTest)

	noop := func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int { return 0 }
	MustRegister(Command{Name: "zebra", Summary: "Z command", Run: noop})
	MustRegister(Command{Name: "alpha", Summary: "A command", Run: noop})
	MustRegister(Command{Name: "middle", Run: noop})

	cmds := List()
	if len(cmds) != 3 {
		t.Fatalf("len(List()) = %d, want 3", len(cmds))
	}
	wantOrder := []string{"alpha", "middle", "zebra"}
	for i, want := range wantOrder {
		if cmds[i].Name != want {
			t.Fatalf("List()[%d].Name = %q, want %q", i, cmds[i].Name, want)
		}
	}
}

func TestDispatchHelpFlags(t *testing.T) {
	ResetRegistryForTest()
	t.Cleanup(ResetRegistryForTest)

	noop := func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int { return 0 }
	MustRegister(Command{Name: "version", Summary: "Print version", Run: noop})
	MustRegister(Command{Name: "bare", Run: noop})

	for _, flag := range []string{"--help", "-h", "help"} {
		t.Run(flag, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Dispatch(context.Background(), []string{flag}, nil, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("Dispatch(%q) = %d, want 0", flag, code)
			}
			out := stdout.String()
			if !strings.Contains(out, "Usage: aidd <command>") || !strings.Contains(out, "version") || !strings.Contains(out, "Print version") || !strings.Contains(out, "bare") {
				t.Fatalf("unexpected help output: %q", out)
			}
			if stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty", stderr.String())
			}
		})
	}
}

func TestDispatchHelpEmptyRegistry(t *testing.T) {
	ResetRegistryForTest()
	t.Cleanup(ResetRegistryForTest)

	var stdout, stderr bytes.Buffer
	code := Dispatch(context.Background(), []string{"--help"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("Dispatch(--help) = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "(none)") {
		t.Fatalf("expected (none) in help output, got %q", stdout.String())
	}
}

func TestRegisterEdgeCasesAndSentinelErrors(t *testing.T) {
	ResetRegistryForTest()
	t.Cleanup(ResetRegistryForTest)

	noop := func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int { return 0 }

	if err := Register(Command{Name: "", Run: noop}); !errors.Is(err, ErrEmptyCommandName) {
		t.Fatalf("Register(empty name) = %v, want ErrEmptyCommandName", err)
	}
	if err := Register(Command{Name: "   \t ", Run: noop}); !errors.Is(err, ErrEmptyCommandName) {
		t.Fatalf("Register(whitespace name) = %v, want ErrEmptyCommandName", err)
	}
	if err := Register(Command{Name: "valid", Run: nil}); !errors.Is(err, ErrNilCommandFunc) {
		t.Fatalf("Register(nil Run) = %v, want ErrNilCommandFunc", err)
	}
	if err := Register(Command{Name: "dup", Run: noop}); err != nil {
		t.Fatalf("first Register(dup) unexpected error: %v", err)
	}
	if err := Register(Command{Name: "dup", Run: noop}); !errors.Is(err, ErrDuplicateCommand) {
		t.Fatalf("second Register(dup) = %v, want ErrDuplicateCommand", err)
	}
}

func TestMustRegisterPanicsOnError(t *testing.T) {
	ResetRegistryForTest()
	t.Cleanup(ResetRegistryForTest)

	defer func() {
		if r := recover(); r == nil {
			t.Fatalf("MustRegister() did not panic on invalid command")
		}
	}()

	MustRegister(Command{Name: "", Run: nil})
}

func TestDispatchEdgeCasesAndFailureModes(t *testing.T) {
	ResetRegistryForTest()
	t.Cleanup(ResetRegistryForTest)

	t.Run("missing args returns 1", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Dispatch(context.Background(), nil, nil, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("Dispatch(nil) = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "missing subcommand") {
			t.Fatalf("stderr = %q, want diagnostic containing 'missing subcommand'", stderr.String())
		}
	})

	t.Run("unknown command returns 1", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Dispatch(context.Background(), []string{"unknown-cmd"}, nil, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("Dispatch(unknown-cmd) = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "unknown command") || !strings.Contains(stderr.String(), "unknown-cmd") {
			t.Fatalf("stderr = %q, want diagnostic for unknown command", stderr.String())
		}
	})

	t.Run("nil writers do not panic", func(t *testing.T) {
		if code := Dispatch(context.Background(), []string{}, nil, nil, nil); code != 1 {
			t.Fatalf("Dispatch(empty, nil writers) = %d, want 1", code)
		}
	})

	t.Run("propagates non-zero exit code and canceled context", func(t *testing.T) {
		MustRegister(Command{
			Name: "fail",
			Run: func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
				if ctx.Err() == nil {
					return 99
				}
				fmt.Fprintln(stderr, "context canceled")
				return 2
			},
		})

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		var stdout, stderr bytes.Buffer
		code := Dispatch(ctx, []string{"fail"}, nil, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("Dispatch(fail) = %d, want 2", code)
		}
		if !strings.Contains(stderr.String(), "context canceled") {
			t.Fatalf("stderr = %q, want 'context canceled'", stderr.String())
		}
	})
}
