package e2ehook

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	hooksPathKey = "core.hooksPath"
	ownerKey     = "aidd.e2eEvidenceHook"
	ownedValue   = "managed-v1"
	projectHooks = ".githooks"
)

// Install opts this repository into the project's pre-push hook. It refuses
// to shadow any effective custom core.hooksPath and only changes local config.
func Install(ctx context.Context, repoRoot string) error {
	root, err := canonicalRepoRoot(ctx, repoRoot)
	if err != nil {
		return err
	}
	hookDir := filepath.Join(root, filepath.FromSlash(projectHooks))
	dirInfo, err := os.Lstat(hookDir)
	if err != nil {
		return fmt.Errorf("e2e hook: project hook directory is missing at %s", hookDir)
	}
	if !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("e2e hook: project hook directory is not a regular directory: %s", hookDir)
	}
	hook := filepath.Join(hookDir, "pre-push")
	info, err := os.Lstat(hook)
	if err != nil {
		return fmt.Errorf("e2e hook: project pre-push hook is missing at %s", hook)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("e2e hook: project pre-push hook is not an executable regular file: %s", hook)
	}
	resolvedHook, err := filepath.EvalSymlinks(hook)
	if err != nil || !withinPath(root, resolvedHook) {
		return fmt.Errorf("e2e hook: project pre-push hook resolves outside the repository")
	}
	localPath, hasLocalPath, err := gitConfig(ctx, root, "--local", "--get", hooksPathKey)
	if err != nil {
		return err
	}
	effectivePath, hasEffectivePath, err := gitConfig(ctx, root, "--get", hooksPathKey)
	if err != nil {
		return err
	}
	owner, hasOwner, err := gitConfig(ctx, root, "--local", "--get", ownerKey)
	if err != nil {
		return err
	}
	if hasOwner && owner == ownedValue {
		if hasLocalPath && localPath == projectHooks {
			return nil
		}
		return fmt.Errorf("e2e hook: ownership marker exists but local %s no longer points to %s", hooksPathKey, projectHooks)
	}
	if hasEffectivePath {
		if hasLocalPath && localPath == projectHooks {
			return fmt.Errorf("e2e hook: %s is already %s but was not installed by this command; leaving it unchanged", hooksPathKey, projectHooks)
		}
		return fmt.Errorf("e2e hook: refusing to replace existing %s=%q; compose hooks manually or remove that setting first", hooksPathKey, effectivePath)
	}
	if err := runGitConfig(ctx, root, "--local", "--replace-all", hooksPathKey, projectHooks); err != nil {
		return err
	}
	if err := runGitConfig(ctx, root, "--local", "--replace-all", ownerKey, ownedValue); err != nil {
		_ = runGitConfig(ctx, root, "--local", "--unset-all", hooksPathKey)
		return err
	}
	return nil
}

// Remove removes only clone-local settings previously written by Install.
func Remove(ctx context.Context, repoRoot string) error {
	root, err := canonicalRepoRoot(ctx, repoRoot)
	if err != nil {
		return err
	}
	owner, hasOwner, err := gitConfig(ctx, root, "--local", "--get", ownerKey)
	if err != nil {
		return err
	}
	if !hasOwner {
		return nil
	}
	if owner != ownedValue {
		return fmt.Errorf("e2e hook: unexpected local ownership marker %q; leaving Git config unchanged", owner)
	}
	localPath, hasLocalPath, err := gitConfig(ctx, root, "--local", "--get", hooksPathKey)
	if err != nil {
		return err
	}
	if !hasLocalPath || localPath != projectHooks {
		return fmt.Errorf("e2e hook: ownership marker exists but local %s is %q; leaving Git config unchanged", hooksPathKey, localPath)
	}
	if err := runGitConfig(ctx, root, "--local", "--unset-all", hooksPathKey); err != nil {
		return err
	}
	if err := runGitConfig(ctx, root, "--local", "--unset-all", ownerKey); err != nil {
		// Restore our hook path if marker cleanup failed, preserving a retry path.
		_ = runGitConfig(ctx, root, "--local", "--replace-all", hooksPathKey, projectHooks)
		return err
	}
	return nil
}

func canonicalRepoRoot(ctx context.Context, repoRoot string) (string, error) {
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		return "", fmt.Errorf("e2e hook: resolve repository root: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("e2e hook: resolve repository root: %w", err)
	}
	gitRoot, err := runGitConfigOutput(ctx, root, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	gitRoot, err = filepath.EvalSymlinks(gitRoot)
	if err != nil {
		return "", fmt.Errorf("e2e hook: resolve Git root: %w", err)
	}
	if filepath.Clean(root) != filepath.Clean(gitRoot) {
		return "", fmt.Errorf("e2e hook: repository root must be the Git top-level directory")
	}
	return root, nil
}

func gitConfig(ctx context.Context, repoRoot string, args ...string) (string, bool, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	commandArgs := append([]string{"config", "--null"}, args...)
	cmd := exec.CommandContext(cmdCtx, "git", commandArgs...)
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err == nil {
		return strings.TrimSuffix(string(out), "\x00"), true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", false, nil
	}
	return "", false, fmt.Errorf("e2e hook: git config %s failed: %w", strings.Join(args, " "), err)
}

func runGitConfig(ctx context.Context, repoRoot string, args ...string) error {
	cmdCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "git", append([]string{"config"}, args...)...)
	cmd.Dir = repoRoot
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("e2e hook: git config %s failed: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return nil
}

const commandTimeout = 10 * time.Second

func withinPath(root, candidate string) bool {
	relative, err := filepath.Rel(root, candidate)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative)
}

func runGitConfigOutput(ctx context.Context, repoRoot string, args ...string) (string, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "git", args...)
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("e2e hook: git %s failed: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}
