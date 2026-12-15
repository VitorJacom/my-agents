package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/VitorJacom/my-agents/internal/e2ehook"
	"github.com/VitorJacom/my-agents/internal/e2evidence"
)

func runE2EEvidenceCLI(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || !validEvidenceAction(args[0]) {
		fmt.Fprintln(stderr, "Usage: aidd verify e2e-evidence <run|check|pre-push|hook-install|hook-remove> [--profile runtime-hooks|agent-workflow] [--repo <dir>]")
		return 1
	}
	action := args[0]
	fs := flag.NewFlagSet("e2e-evidence "+action, flag.ContinueOnError)
	fs.SetOutput(stderr)
	profile := fs.String("profile", "", "Required live E2E profile")
	repo := fs.String("repo", ".", "Repository root")
	remote := fs.String("remote", "", "Remote name supplied to the Git pre-push hook")
	if err := fs.Parse(args[1:]); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "FAIL [e2e-evidence]: positional arguments are not accepted")
		return 1
	}
	if action == "run" || action == "check" {
		if *profile == "" {
			fmt.Fprintf(stderr, "FAIL [e2e-evidence/%s]: --profile is required\n", action)
			return 1
		}
		if err := e2evidence.ValidateProfile(*profile); err != nil {
			fmt.Fprintf(stderr, "FAIL [e2e-evidence/%s]: %v\n", action, err)
			return 2
		}
	}
	switch action {
	case "run":
		clients, err := runtimeVersions(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "FAIL [e2e-evidence/run]: %v\n", err)
			return 2
		}
		record, err := e2evidence.Run(ctx, *repo, *profile, clients, time.Now().UTC(), func() error {
			cmd := exec.CommandContext(ctx, "make", "build")
			cmd.Dir = *repo
			cmd.Stdout = stdout
			cmd.Stderr = stderr
			return cmd.Run()
		}, func() error {
			testName := liveE2ETestName(*profile)
			cmd := exec.CommandContext(ctx, "go", "test", "-tags=e2e", "-v", "-timeout", "300s", "./cmd/aidd", "-run", testName)
			cmd.Dir = *repo
			cmd.Env = liveE2EEnvironmentForProfile(os.Environ(), *profile)
			cmd.Stdout = stdout
			cmd.Stderr = stderr
			return cmd.Run()
		})
		if err != nil {
			fmt.Fprintf(stderr, "FAIL [e2e-evidence/run]: %v\n", err)
			return 2
		}
		fmt.Fprintf(stdout, "PASS [e2e-evidence/run]: profile=%s commit=%s tree=%s clients=codex:%s,agy:%s\n", record.Profile, record.Commit, record.Tree, record.Clients["codex"], record.Clients["agy"])
		return 0
	case "check":
		record, err := e2evidence.Check(ctx, *repo, *profile)
		if err != nil {
			fmt.Fprintf(stderr, "FAIL [e2e-evidence/check]: %v\n", err)
			return 2
		}
		fmt.Fprintf(stdout, "PASS [e2e-evidence/check]: profile=%s commit=%s tree=%s\n", record.Profile, record.Commit, record.Tree)
		return 0
	case "pre-push":
		updates, err := e2ehook.ParseRefUpdates(stdin)
		if err != nil {
			fmt.Fprintf(stderr, "FAIL [e2e-evidence/pre-push]: %v\n", err)
			return 2
		}
		if err := e2ehook.CheckPush(ctx, *repo, *remote, updates, func(profile string) error {
			_, err := e2evidence.Check(ctx, *repo, profile)
			return err
		}); err != nil {
			fmt.Fprintf(stderr, "FAIL [e2e-evidence/pre-push]: %v\n", err)
			return 2
		}
		fmt.Fprintln(stdout, "PASS [e2e-evidence/pre-push]: pushed refs satisfy the local evidence policy")
		return 0
	case "hook-install":
		if err := e2ehook.Install(ctx, *repo); err != nil {
			fmt.Fprintf(stderr, "FAIL [e2e-evidence/hook-install]: %v\n", err)
			return 2
		}
		fmt.Fprintln(stdout, "PASS [e2e-evidence/hook-install]: clone-local pre-push hook enabled")
		return 0
	case "hook-remove":
		if err := e2ehook.Remove(ctx, *repo); err != nil {
			fmt.Fprintf(stderr, "FAIL [e2e-evidence/hook-remove]: %v\n", err)
			return 2
		}
		fmt.Fprintln(stdout, "PASS [e2e-evidence/hook-remove]: only the hook setting installed by aidd was removed")
		return 0
	}
	return 1
}

func validEvidenceAction(action string) bool {
	switch action {
	case "run", "check", "pre-push", "hook-install", "hook-remove":
		return true
	default:
		return false
	}
}

func liveE2EEnvironment(environment []string) []string {
	result := make([]string, 0, len(environment)+2)
	for _, entry := range environment {
		key, _, _ := strings.Cut(entry, "=")
		if key == "AIDD_E2E_LIVE" || key == "AIDD_E2E_STRICT" {
			continue
		}
		result = append(result, entry)
	}
	return append(result, "AIDD_E2E_LIVE=1", "AIDD_E2E_STRICT=1")
}

func liveE2EEnvironmentForProfile(environment []string, profile string) []string {
	base := liveE2EEnvironment(environment)
	result := make([]string, 0, len(base)+1)
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		if key == "AIDD_E2E_PROFILE" {
			continue
		}
		result = append(result, entry)
	}
	return append(result, "AIDD_E2E_PROFILE="+profile)
}

func liveE2ETestName(profile string) string {
	switch profile {
	case e2evidence.RuntimeHooks:
		return "TestE2E_LiveRuntimeIsolated"
	case e2evidence.AgentWorkflow:
		return "TestE2E_LiveAgentWorkflow"
	default:
		return ""
	}
}

func runtimeVersions(ctx context.Context) (map[string]string, error) {
	versions := make(map[string]string, 2)
	for _, name := range []string{"codex", "agy"} {
		path, err := exec.LookPath(name)
		if err != nil {
			return nil, fmt.Errorf("required live runtime %q is not on PATH: %w", name, err)
		}
		versionCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		cmd := exec.CommandContext(versionCtx, path, "--version")
		output, runErr := cmd.Output()
		cancel()
		if runErr != nil {
			return nil, fmt.Errorf("read %s version: %w", name, runErr)
		}
		version := strings.TrimSpace(strings.SplitN(string(output), "\n", 2)[0])
		versions[name] = version
	}
	return versions, nil
}
