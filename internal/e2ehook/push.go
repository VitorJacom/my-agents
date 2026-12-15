package e2ehook

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

var ErrInvalidPushInput = errors.New("e2e hook: invalid pre-push input")

type RefUpdate struct {
	LocalRef  string
	LocalSHA  string
	RemoteRef string
	RemoteSHA string
}

// ParseRefUpdates parses the four fields Git sends to a pre-push hook.
func ParseRefUpdates(input io.Reader) ([]RefUpdate, error) {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	var updates []RefUpdate
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 4 {
			return nil, fmt.Errorf("%w: expected 4 fields per ref update", ErrInvalidPushInput)
		}
		updates = append(updates, RefUpdate{LocalRef: fields[0], LocalSHA: fields[1], RemoteRef: fields[2], RemoteSHA: fields[3]})
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%w: read stdin: %v", ErrInvalidPushInput, err)
	}
	return updates, nil
}

// CheckPush evaluates all refs in one push and requires the exact local
// evidence for the union of their affected profiles. It never invokes clients.
func CheckPush(ctx context.Context, repoRoot, remote string, updates []RefUpdate, checkEvidence func(string) error) error {
	if checkEvidence == nil {
		return fmt.Errorf("e2e hook: evidence checker is required")
	}
	git := func(args ...string) (string, error) { return runGit(ctx, repoRoot, args...) }
	head, err := git("rev-parse", "HEAD")
	if err != nil {
		return err
	}
	headTree, err := git("rev-parse", "HEAD^{tree}")
	if err != nil {
		return err
	}
	defaultBase := ""
	profiles := make(map[string]struct{})
	for _, update := range updates {
		if isZeroSHA(update.LocalSHA) {
			continue // deleted refs do not add source to the remote
		}
		if !strings.HasPrefix(update.RemoteRef, "refs/heads/") && !strings.HasPrefix(update.RemoteRef, "refs/tags/") {
			continue // notes and other auxiliary refs do not contain source revisions
		}
		target, err := git("rev-parse", "--verify", update.LocalSHA+"^{commit}")
		if err != nil {
			return fmt.Errorf("e2e hook: cannot resolve pushed ref %q to a commit: %w", update.RemoteRef, err)
		}
		base := ""
		if strings.HasPrefix(update.RemoteRef, "refs/heads/") && !isZeroSHA(update.RemoteSHA) {
			base, err = git("rev-parse", "--verify", update.RemoteSHA+"^{commit}")
			if err != nil {
				return fmt.Errorf("e2e hook: cannot resolve previous commit for %q: %w", update.RemoteRef, err)
			}
		} else {
			if defaultBase == "" {
				defaultBase, err = resolveDefaultBase(ctx, repoRoot, remote)
				if err != nil {
					return err
				}
			}
			base, err = git("merge-base", defaultBase, target)
			if err != nil {
				return fmt.Errorf("e2e hook: no merge base for %q and %s; fetch the remote default branch and retry: %w", update.RemoteRef, defaultBase, err)
			}
		}
		paths, err := changedPaths(ctx, repoRoot, base, target)
		if err != nil {
			return fmt.Errorf("e2e hook: determine paths changed by %q: %w", update.RemoteRef, err)
		}
		required := RequiredProfiles(paths)
		if err := ValidateSupported(required); err != nil {
			return fmt.Errorf("e2e hook: push blocked for %s: %w", update.RemoteRef, err)
		}
		if len(required) == 0 {
			continue
		}
		targetTree, err := git("rev-parse", "--verify", target+"^{tree}")
		if err != nil {
			return err
		}
		if target != head || targetTree != headTree {
			return fmt.Errorf("e2e hook: %q requires %v, but its target is not current HEAD; live evidence is bound to one exact commit/tree. Check out the pushed commit, run `make e2e-live`, then push that exact commit", update.RemoteRef, required)
		}
		for _, profile := range required {
			profiles[profile] = struct{}{}
		}
	}
	ordered := make([]string, 0, len(profiles))
	for profile := range profiles {
		ordered = append(ordered, profile)
	}
	// Keep output and checker order deterministic.
	for i := 0; i < len(ordered); i++ {
		for j := i + 1; j < len(ordered); j++ {
			if ordered[j] < ordered[i] {
				ordered[i], ordered[j] = ordered[j], ordered[i]
			}
		}
	}
	for _, profile := range ordered {
		if err := checkEvidence(profile); err != nil {
			return fmt.Errorf("e2e hook: required profile %q has no fresh evidence: %w; run `make e2e-live PROFILE=%s` on this exact clean commit and retry the push", profile, err, profile)
		}
	}
	return nil
}

func changedPaths(ctx context.Context, repoRoot, base, target string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "diff", "--no-renames", "--name-only", "-z", base, target, "--")
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git diff failed: %w", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	parts := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	return parts, nil
}

func resolveDefaultBase(ctx context.Context, repoRoot, remote string) (string, error) {
	var candidates []string
	if remote != "" {
		candidates = append(candidates, "refs/remotes/"+remote+"/HEAD", "refs/remotes/"+remote+"/main", "refs/remotes/"+remote+"/master")
	}
	for _, candidate := range candidates {
		resolved, err := runGit(ctx, repoRoot, "rev-parse", "--verify", candidate+"^{commit}")
		if err == nil {
			return resolved, nil
		}
	}
	if remote == "" {
		return "", fmt.Errorf("e2e hook: remote name is missing; Git must provide a remote to verify a new branch or tag")
	}
	return "", fmt.Errorf("e2e hook: cannot identify a fetched default branch for remote %q; run `git fetch %s` and, if needed, `git remote set-head %s --auto`, then retry", remote, remote, remote)
}

func runGit(ctx context.Context, repoRoot string, args ...string) (string, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "git", args...)
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s failed: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func isZeroSHA(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, r := range value {
		if r != '0' {
			return false
		}
	}
	return true
}
