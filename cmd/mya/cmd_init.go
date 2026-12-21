package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/VitorJacom/my-agents/internal/cli"
	"github.com/VitorJacom/my-agents/internal/guard"
)

func init() {
	cli.MustRegister(cli.Command{
		Name:    "init",
		Summary: "Initialize .mya.json and .gitignore in a project repository",
		Usage:   "mya init [--repo <dir>] [--chat] [--force] [--no-gitignore]",
		Run:     runInit,
	})
}

func runInit(_ context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)

	repoDir := fs.String("repo", ".", "Target repository directory")
	chat := fs.Bool("chat", false, "Set approval_mode to \"chat\" instead of default \"terminal\"")
	force := fs.Bool("force", false, "Overwrite existing .mya.json")
	noGitignore := fs.Bool("no-gitignore", false, "Do not add .mya/ to .gitignore")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	res, err := guard.InitProjectConfig(guard.InitOptions{
		RepoDir:       *repoDir,
		ChatApproval:  *chat,
		Force:         *force,
		SkipGitignore: *noGitignore,
	})
	if err != nil {
		fmt.Fprintf(stderr, "FAIL [init]: %v\n", err)
		return 1
	}

	fmt.Fprintf(stdout, "PASS [init]: wrote %s (approval_mode=%s)\n", res.ConfigPath, res.ApprovalMode)
	if res.GitignoreUpdated {
		fmt.Fprintf(stdout, "PASS [init]: added .mya/ to .gitignore\n")
	}
	for _, warning := range res.LegacyWarnings {
		fmt.Fprintf(stderr, "WARN [init]: %s\n", warning)
	}
	return 0
}
