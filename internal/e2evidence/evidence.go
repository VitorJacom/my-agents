// Package e2evidence records sanitized local results from developer-run live
// runtime checks. The evidence is a convenience freshness check, not a
// cryptographic attestation.
package e2evidence

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	SchemaVersion = 1
	RuntimeHooks  = "runtime-hooks"
	AgentWorkflow = "agent-workflow"
	recordPath    = ".aidd/e2e/evidence.json"
	maxVersionLen = 120
)

var (
	ErrDirtyTree       = errors.New("e2e evidence: repository working tree is not clean")
	ErrMissingEvidence = errors.New("e2e evidence: no passing evidence record")
	ErrStaleEvidence   = errors.New("e2e evidence: record does not match the current repository tree")
	ErrUnsafePath      = errors.New("e2e evidence: evidence path contains a symlink or escapes the repository")
)

// Record intentionally contains only non-sensitive run metadata. Do not add
// prompts, model output, traces, environment variables, or auth material.
type Record struct {
	SchemaVersion int               `json:"schema_version"`
	RepositoryID  string            `json:"repository_id"`
	Commit        string            `json:"commit"`
	Tree          string            `json:"tree"`
	Profile       string            `json:"profile"`
	Result        string            `json:"result"`
	RecordedAt    time.Time         `json:"recorded_at"`
	Clients       map[string]string `json:"clients"`
}

// ValidateProfile rejects profiles that this live E2E currently does not test.
func ValidateProfile(profile string) error {
	return validateProfile(profile)
}

// Run builds the project and executes the supplied live check, recording PASS
// only if both succeed against the same clean repository identity.
func Run(ctx context.Context, repoRoot, profile string, clients map[string]string, now time.Time, build, execute func() error) (Record, error) {
	if err := validateProfile(profile); err != nil {
		return Record{}, err
	}
	if err := validateClients(clients); err != nil {
		return Record{}, err
	}
	if build == nil || execute == nil {
		return Record{}, fmt.Errorf("e2e evidence: build and live check runners are required")
	}
	before, err := currentIdentity(ctx, repoRoot)
	if err != nil {
		return Record{}, err
	}
	if !before.clean {
		return Record{}, ErrDirtyTree
	}
	if err := build(); err != nil {
		return Record{}, fmt.Errorf("e2e evidence: build current source failed: %w", err)
	}
	afterBuild, err := currentIdentity(ctx, repoRoot)
	if err != nil {
		return Record{}, err
	}
	if !afterBuild.clean {
		return Record{}, ErrDirtyTree
	}
	if before.repositoryID != afterBuild.repositoryID || before.commit != afterBuild.commit || before.tree != afterBuild.tree {
		return Record{}, ErrStaleEvidence
	}
	if err := execute(); err != nil {
		return Record{}, fmt.Errorf("e2e evidence: live E2E failed: %w", err)
	}
	after, err := currentIdentity(ctx, repoRoot)
	if err != nil {
		return Record{}, err
	}
	if !after.clean {
		return Record{}, ErrDirtyTree
	}
	if before.repositoryID != after.repositoryID || before.commit != after.commit || before.tree != after.tree {
		return Record{}, ErrStaleEvidence
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	item := Record{
		SchemaVersion: SchemaVersion,
		RepositoryID:  before.repositoryID,
		Commit:        before.commit,
		Tree:          before.tree,
		Profile:       profile,
		Result:        "PASS",
		RecordedAt:    now.UTC(),
		Clients:       copyClients(clients),
	}
	if err := writeRecord(repoRoot, item); err != nil {
		return Record{}, err
	}
	return item, nil
}

// Check requires a clean checkout and a record matching its repository,
// commit, exact tree, and requested profile.
func Check(ctx context.Context, repoRoot, profile string) (Record, error) {
	if err := validateProfile(profile); err != nil {
		return Record{}, err
	}
	identity, err := currentIdentity(ctx, repoRoot)
	if err != nil {
		return Record{}, err
	}
	if !identity.clean {
		return Record{}, ErrDirtyTree
	}
	_, _, _, evidenceFile, err := evidencePaths(repoRoot, false, profile)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Record{}, ErrMissingEvidence
		}
		return Record{}, err
	}
	if err := validateEvidenceFile(evidenceFile); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Record{}, ErrMissingEvidence
		}
		return Record{}, err
	}
	data, err := os.ReadFile(evidenceFile)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Record{}, ErrMissingEvidence
		}
		return Record{}, fmt.Errorf("e2e evidence: read local record: %w", err)
	}
	var item Record
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&item); err != nil {
		return Record{}, fmt.Errorf("e2e evidence: malformed local record: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return Record{}, fmt.Errorf("e2e evidence: malformed local record: trailing data")
	}
	if item.SchemaVersion != SchemaVersion || item.Profile != profile || item.Result != "PASS" ||
		item.RepositoryID != identity.repositoryID || item.Commit != identity.commit || item.Tree != identity.tree {
		return Record{}, ErrStaleEvidence
	}
	if item.RecordedAt.IsZero() || validateClients(item.Clients) != nil {
		return Record{}, fmt.Errorf("e2e evidence: malformed local record")
	}
	if item.RecordedAt.Location() != time.UTC {
		return Record{}, fmt.Errorf("e2e evidence: malformed local record timestamp")
	}
	return item, nil
}

type identity struct {
	repositoryID string
	commit       string
	tree         string
	clean        bool
}

func currentIdentity(ctx context.Context, repoRoot string) (identity, error) {
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		return identity{}, fmt.Errorf("e2e evidence: resolve repository path: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return identity{}, fmt.Errorf("e2e evidence: resolve repository path: %w", err)
	}
	git := func(args ...string) (string, error) {
		cmdCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cmdCtx, "git", args...)
		cmd.Dir = root
		out, runErr := cmd.Output()
		if runErr != nil {
			return "", fmt.Errorf("e2e evidence: git %s failed: %w", strings.Join(args, " "), runErr)
		}
		return strings.TrimSpace(string(out)), nil
	}
	gitRoot, err := git("rev-parse", "--show-toplevel")
	if err != nil {
		return identity{}, err
	}
	gitRoot, err = filepath.EvalSymlinks(gitRoot)
	if err != nil {
		return identity{}, fmt.Errorf("e2e evidence: resolve git root: %w", err)
	}
	if filepath.Clean(gitRoot) != filepath.Clean(root) {
		return identity{}, fmt.Errorf("e2e evidence: repository root %q does not match current directory %q", gitRoot, root)
	}
	commit, err := git("rev-parse", "HEAD")
	if err != nil {
		return identity{}, err
	}
	tree, err := git("rev-parse", "HEAD^{tree}")
	if err != nil {
		return identity{}, err
	}
	status, err := git("status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return identity{}, err
	}
	pathHash := sha256.Sum256([]byte(filepath.Clean(gitRoot)))
	return identity{
		repositoryID: hex.EncodeToString(pathHash[:]),
		commit:       commit,
		tree:         tree,
		clean:        status == "",
	}, nil
}

func writeRecord(repoRoot string, item Record) error {
	_, aiddDir, dir, evidenceFile, err := evidencePaths(repoRoot, true, item.Profile)
	if err != nil {
		return err
	}
	if err := validateEvidenceFile(evidenceFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Chmod(aiddDir, 0o700); err != nil {
		return fmt.Errorf("e2e evidence: restrict local state permissions: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("e2e evidence: restrict evidence directory permissions: %w", err)
	}
	data, err := json.MarshalIndent(item, "", "  ")
	if err != nil {
		return fmt.Errorf("e2e evidence: encode local record: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".evidence-*.tmp")
	if err != nil {
		return fmt.Errorf("e2e evidence: create temporary record: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("e2e evidence: restrict temporary record permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("e2e evidence: write local record: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("e2e evidence: sync local record: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("e2e evidence: close local record: %w", err)
	}
	if _, _, currentDir, currentFile, err := evidencePaths(repoRoot, false, item.Profile); err != nil {
		return err
	} else if currentDir != dir || currentFile != evidenceFile {
		return ErrUnsafePath
	}
	if err := validateEvidenceFile(evidenceFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(tmpName, evidenceFile); err != nil {
		return fmt.Errorf("e2e evidence: replace local record: %w", err)
	}
	return nil
}

// evidencePaths checks every local-state path with Lstat before any operation
// that could follow it. Created directories are resolved and constrained to
// the repository root.
func evidencePaths(repoRoot string, create bool, profile string) (root, aiddDir, e2eDir, evidenceFile string, err error) {
	filename, err := evidenceFilename(profile)
	if err != nil {
		return "", "", "", "", err
	}
	root, err = filepath.Abs(repoRoot)
	if err != nil {
		return "", "", "", "", fmt.Errorf("e2e evidence: resolve repository path: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", "", "", fmt.Errorf("e2e evidence: resolve repository path: %w", err)
	}
	current := root
	for _, component := range []string{".aidd", "e2e"} {
		current = filepath.Join(current, component)
		info, statErr := os.Lstat(current)
		if errors.Is(statErr, fs.ErrNotExist) && create {
			if mkdirErr := os.Mkdir(current, 0o700); mkdirErr != nil && !errors.Is(mkdirErr, fs.ErrExist) {
				return "", "", "", "", fmt.Errorf("e2e evidence: create local directory: %w", mkdirErr)
			}
			info, statErr = os.Lstat(current)
		}
		if statErr != nil {
			return "", "", "", "", statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", "", "", "", ErrUnsafePath
		}
		resolved, resolveErr := filepath.EvalSymlinks(current)
		if resolveErr != nil {
			return "", "", "", "", fmt.Errorf("e2e evidence: resolve local directory: %w", resolveErr)
		}
		if !withinPath(root, resolved) {
			return "", "", "", "", ErrUnsafePath
		}
		current = resolved
		if component == ".aidd" {
			aiddDir = current
		}
	}
	e2eDir = current
	evidenceFile = filepath.Join(e2eDir, filename)
	return root, aiddDir, e2eDir, evidenceFile, nil
}

func validateEvidenceFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ErrUnsafePath
	}
	return nil
}

func withinPath(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func validateProfile(profile string) error {
	if profile != RuntimeHooks && profile != AgentWorkflow {
		return fmt.Errorf("e2e evidence: unsupported profile %q", profile)
	}
	return nil
}

func evidenceFilename(profile string) (string, error) {
	switch profile {
	case RuntimeHooks:
		return "evidence.json", nil
	case AgentWorkflow:
		return "agent-workflow.json", nil
	default:
		return "", fmt.Errorf("e2e evidence: unsupported profile %q", profile)
	}
}

func validateClients(clients map[string]string) error {
	for _, name := range []string{"codex", "agy"} {
		version := strings.TrimSpace(clients[name])
		if version == "" || len(version) > maxVersionLen || !safeVersion(version) {
			return fmt.Errorf("e2e evidence: missing or invalid %s version", name)
		}
	}
	return nil
}

func safeVersion(value string) bool {
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(" ._+/-", r)) {
			return false
		}
	}
	return true
}

func copyClients(src map[string]string) map[string]string {
	return map[string]string{"codex": strings.TrimSpace(src["codex"]), "agy": strings.TrimSpace(src["agy"])}
}

func Path(repoRoot string) string { return filepath.Join(repoRoot, filepath.FromSlash(recordPath)) }

// PathForProfile returns the local evidence record path for a supported profile.
// It returns an empty path for unsupported profiles.
func PathForProfile(repoRoot, profile string) string {
	filename, err := evidenceFilename(profile)
	if err != nil {
		return ""
	}
	return filepath.Join(repoRoot, ".aidd", "e2e", filename)
}
