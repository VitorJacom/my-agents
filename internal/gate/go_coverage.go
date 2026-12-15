package gate

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var goCoverageLocation = regexp.MustCompile(`^.+:\d+\.\d+,\d+\.\d+$`)

// CoverageSummary is the statement coverage measured from a Go coverprofile.
type CoverageSummary struct {
	CoveredStatements int
	TotalStatements   int
	Percent           float64
}

type coverageBlock struct {
	statements int
	executions uint64
}

// ParseGoCoverageProfile aggregates statement coverage across every package in a Go profile.
func ParseGoCoverageProfile(r io.Reader) (CoverageSummary, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	blocks := make(map[string]coverageBlock)
	lineNumber := 0
	modeFound := false
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if !modeFound {
			mode := strings.TrimSpace(strings.TrimPrefix(line, "mode: "))
			if !strings.HasPrefix(line, "mode: ") || (mode != "set" && mode != "count" && mode != "atomic") {
				return CoverageSummary{}, fmt.Errorf("invalid Go coverage profile: expected mode header on line %d", lineNumber)
			}
			modeFound = true
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 3 || !goCoverageLocation.MatchString(fields[0]) {
			return CoverageSummary{}, fmt.Errorf("invalid Go coverage profile: malformed block on line %d", lineNumber)
		}
		statements, err := strconv.Atoi(fields[1])
		if err != nil || statements < 0 {
			return CoverageSummary{}, fmt.Errorf("invalid Go coverage profile: invalid statement count on line %d", lineNumber)
		}
		count, err := strconv.ParseUint(fields[2], 10, 64)
		if err != nil {
			return CoverageSummary{}, fmt.Errorf("invalid Go coverage profile: invalid execution count on line %d", lineNumber)
		}
		if statements == 0 {
			continue
		}
		key := fields[0]
		block, exists := blocks[key]
		if exists && block.statements != statements {
			return CoverageSummary{}, fmt.Errorf("invalid Go coverage profile: conflicting statement counts on line %d", lineNumber)
		}
		block.statements = statements
		block.executions += count
		blocks[key] = block
	}
	if err := scanner.Err(); err != nil {
		return CoverageSummary{}, fmt.Errorf("read Go coverage profile: %w", err)
	}
	if !modeFound || len(blocks) == 0 {
		return CoverageSummary{}, errors.New("invalid Go coverage profile: no statement blocks found")
	}
	var summary CoverageSummary
	for _, block := range blocks {
		summary.TotalStatements += block.statements
		if block.executions > 0 {
			summary.CoveredStatements += block.statements
		}
	}
	if summary.TotalStatements == 0 {
		return CoverageSummary{}, errors.New("invalid Go coverage profile: no statement blocks found")
	}
	summary.Percent = 100 * float64(summary.CoveredStatements) / float64(summary.TotalStatements)
	return summary, nil
}

// RunGoTestWithCoverage runs Go tests with race detection and measures coverage
// from a temporary profile outside the repository so the report cannot affect its diff.
func RunGoTestWithCoverage(ctx context.Context, repoDir string, packages, coverPackages []string, timeout time.Duration) (int, float64, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(packages) == 0 {
		packages = []string{"./..."}
	}
	profile, err := os.CreateTemp("", "aidd-go-coverage-*.out")
	if err != nil {
		return 127, 0, "", fmt.Errorf("create temporary Go coverage profile: %w", err)
	}
	profilePath := profile.Name()
	if err := profile.Close(); err != nil {
		_ = os.Remove(profilePath)
		return 127, 0, "", fmt.Errorf("close temporary Go coverage profile: %w", err)
	}
	defer os.Remove(profilePath)

	args := []string{"test", "-race", "-coverprofile=" + profilePath}
	if len(coverPackages) > 0 {
		args = append(args, "-coverpkg="+strings.Join(coverPackages, ","))
	}
	args = append(args, packages...)
	runCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(runCtx, "go", args...)
	cmd.Dir = repoDir
	output, runErr := cmd.CombinedOutput()
	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return 127, 0, string(output), fmt.Errorf("start go test: %w", runErr)
		}
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		exitCode = 124
		output = append(output, []byte("\nTIMEOUT: Go test exceeded the configured timeout.")...)
	}

	f, err := os.Open(filepath.Clean(profilePath))
	if err != nil {
		if exitCode != 0 {
			return exitCode, 0, string(output) + "\nCoverage unavailable: Go test did not produce a profile.", nil
		}
		return exitCode, 0, string(output), fmt.Errorf("Go test did not produce a coverage profile: %w", err)
	}
	summary, parseErr := ParseGoCoverageProfile(f)
	closeErr := f.Close()
	if parseErr != nil {
		if exitCode != 0 {
			return exitCode, 0, string(output) + "\nCoverage unavailable: " + parseErr.Error(), nil
		}
		return exitCode, 0, string(output), parseErr
	}
	if closeErr != nil {
		return exitCode, 0, string(output), fmt.Errorf("close Go coverage profile: %w", closeErr)
	}
	return exitCode, summary.Percent, string(output), nil
}
