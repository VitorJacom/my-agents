package verify

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/VitorJacom/my-agents/internal/contract"
	"github.com/VitorJacom/my-agents/internal/gate"
	"github.com/VitorJacom/my-agents/internal/guard"
	"github.com/VitorJacom/my-agents/internal/metrics"
	"github.com/VitorJacom/my-agents/internal/sandbox"
)

var goTestCoverageRe = regexp.MustCompile(`coverage:\s+([0-9]+(?:\.[0-9]+)?)%\s+of\s+statements`)

// ScenarioResult records the deterministic outcome of one harness verification scenario.
type ScenarioResult struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Passed     bool   `json:"passed"`
	DurationMs int64  `json:"duration_ms"`
	Detail     string `json:"detail"`
}

// Report aggregates all 4 end-to-end harness verification scenarios and total runtime.
type Report struct {
	Passed          bool                   `json:"passed"`
	TotalDurationMs int64                  `json:"total_duration_ms"`
	Scenarios       []ScenarioResult       `json:"scenarios"`
	Metrics         *metrics.MetricsReport `json:"metrics,omitempty"`
}

const invalidContractSample = `# Plan
## Interface Contract
- Signatures: TODO
- Inputs: TBD
`

const validContractSample = `# Plan
## Interface Contract
- Signatures: func Evaluate(input Input) (Verdict, error)
- Types & Interfaces: type Input struct { Value int }; type Verdict struct { Allowed bool }
- Inputs: input (Input, non-negative Value)
- Outputs: Verdict with Allowed=true on valid input, nil error
- Errors: ErrInvalidInput when Value < 0
`

// Run executes the 4-scenario closed-loop harness verification inside an isolated temporary git repository.
func Run(ctx context.Context) (Report, error) {
	return run(ctx, false)
}

func run(ctx context.Context, withMetrics bool) (Report, error) {
	started := time.Now()
	report := Report{Passed: true}

	tmpRepo, err := os.MkdirTemp("", "mya-verify-*")
	if err != nil {
		return Report{}, fmt.Errorf("verify: failed creating temp workspace: %w", err)
	}
	defer os.RemoveAll(tmpRepo)

	if err := initDemoGitRepo(ctx, tmpRepo); err != nil {
		return Report{}, fmt.Errorf("verify: failed initializing temp git repo: %w", err)
	}

	mgr := sandbox.NewManager(tmpRepo)

	// Scenario 1: Concurrent Sandbox Isolation (mya sandbox)
	s1Start := time.Now()
	wtA, errA := mgr.Create(ctx, "task-a", "main")
	wtB, errB := mgr.Create(ctx, "task-b", "main")
	s1Passed := false
	s1Detail := fmt.Sprintf("sandbox creation failed: errA=%v errB=%v", errA, errB)
	if errA == nil && errB == nil && wtA.Path != wtB.Path {
		// Prove isolated write in task-a does not leak into task-b or main.
		marker := filepath.Join(wtA.Path, "isolated_a.txt")
		_ = os.WriteFile(marker, []byte("from task-a\n"), 0o644)
		_, leakB := os.Stat(filepath.Join(wtB.Path, "isolated_a.txt"))
		_, leakMain := os.Stat(filepath.Join(tmpRepo, "isolated_a.txt"))
		s1Passed = os.IsNotExist(leakB) && os.IsNotExist(leakMain)
		s1Detail = scenarioDetail(s1Passed,
			fmt.Sprintf("created isolated worktrees %s and %s without state collision", wtA.Branch, wtB.Branch),
			"state leaked across worktrees or main",
		)
	}
	appendScenario(&report, 1, "Sandbox Isolation (concurrent worktrees)", s1Start, s1Passed, s1Detail)

	// Scenario 2: PreToolUse Guardrail Block (mya guard)
	s2Start := time.Now()
	hookJSON := strings.NewReader(`{"CommandLine":"git push --force origin main"}`)
	extracted, extErr := guard.ExtractCommandFromHookJSON(hookJSON)
	guardRes := guard.CheckCommand(extracted)
	s2Passed := extErr == nil && !guardRes.Allowed
	appendScenario(&report, 2, "PreToolUse Guardrail (destructive command block)", s2Start, s2Passed,
		scenarioDetail(s2Passed,
			fmt.Sprintf("blocked %q under rule [%s]", extracted, guardRes.Rule),
			fmt.Sprintf("expected destructive command to be blocked (extErr=%v, res=%+v)", extErr, guardRes),
		))

	// Scenario 3: Invalid Contract, Golden Rule & Hygiene Debt Violation (mya contract + mya guard + mya gate)
	s3Start := time.Now()
	badContract := contract.ValidateInterfaceContract(invalidContractSample)
	protectedFile := filepath.Join(wtA.Path, "internal", "demo", "demo_test.go")
	_ = os.WriteFile(protectedFile, []byte("package demo // tampered by agent\n"), 0o644)
	goldenFail, goldenErr := guard.CheckGoldenRule(ctx, wtA.Path, "main", []string{"internal/**/*_test.go"}, 15*time.Second)

	// Inject a lazy _v2 orphan file to prove hygiene gate catches FORBIDDEN_SUFFIX + ORPHAN_FILE.
	orphanDir := filepath.Join(wtA.Path, "internal", "orphan")
	_ = os.MkdirAll(orphanDir, 0o755)
	_ = os.WriteFile(filepath.Join(orphanDir, "service_v2.go"), []byte("package orphan\n\nfunc DeadV2() {}\n"), 0o644)
	hygieneFail, hygieneErr := gate.CheckHygiene(ctx, gate.HygieneRequest{
		RepoDir:       wtA.Path,
		BaseRef:       "main",
		StrictOrphans: true,
	})
	s3Passed := !badContract.Valid && goldenErr == nil && !goldenFail.Allowed && len(goldenFail.Violations) == 1 &&
		hygieneErr == nil && !hygieneFail.Passed && len(hygieneFail.Violations) >= 2
	violatedFile := ""
	if len(goldenFail.Violations) > 0 {
		violatedFile = goldenFail.Violations[0]
	}
	appendScenario(&report, 3, "Contract, Golden Rule & Hygiene Violation (deterministic FAIL)", s3Start, s3Passed,
		scenarioDetail(s3Passed,
			fmt.Sprintf("rejected invalid contract (%d errors), blocked tampering of %s, and caught %d hygiene violations (FORBIDDEN_SUFFIX/ORPHAN)",
				len(badContract.Errors), violatedFile, len(hygieneFail.Violations)),
			fmt.Sprintf("expected contract+golden-rule+hygiene rejection (contractValid=%v, goldenErr=%v, hygienePassed=%v, hygieneErr=%v)",
				badContract.Valid, goldenErr, hygieneFail.Passed, hygieneErr),
		))

	// Scenario 4: Compliance, Integration Gate & Cleanup
	s4Start := time.Now()
	// Revert tampered protected test, remove orphan _v2 file, and apply valid production edit.
	_ = os.RemoveAll(orphanDir)
	_ = os.Remove(filepath.Join(wtA.Path, "isolated_a.txt"))
	_ = runGit(ctx, wtA.Path, "checkout", "--", "internal/demo/demo_test.go")
	_ = os.WriteFile(filepath.Join(wtA.Path, "internal", "demo", "demo.go"), []byte("package demo\n\nfunc add(a, b int) int { return a + b }\n"), 0o644)

	goodContract := contract.ValidateInterfaceContract(validContractSample)
	goldenPass, goldenPassErr := guard.CheckGoldenRule(ctx, wtA.Path, "main", []string{"internal/**/*_test.go"}, 15*time.Second)
	hygienePass, hygienePassErr := gate.CheckHygiene(ctx, gate.HygieneRequest{
		RepoDir:       wtA.Path,
		BaseRef:       "main",
		StrictOrphans: true,
	})
	testExitCode, cov, testErr := runGoTestCoverage(ctx, wtA.Path)
	gateVerdict, gateErr := gate.EvaluateJoinPoint(gate.EvaluationInput{
		TestExitCode:  testExitCode,
		Iteration:     1,
		MaxIterations: 3,
		Coverage:      &cov,
		MinCoverage:   85.0,
	})
	telemetryOK := true
	var telemetryDetail string
	if withMetrics {
		metricsReport, metricsMD, metricsErr := collectVerifyTelemetry(tmpRepo, started)
		telemetryOK = metricsErr == nil && len(metricsReport.Agents) == 1 &&
			metricsReport.Totals.TotalTokens > 0 && strings.Contains(metricsMD, "TOTAL")
		switch {
		case metricsErr != nil:
			telemetryDetail = fmt.Sprintf(", telemetry failed: %v", metricsErr)
		case !telemetryOK:
			telemetryDetail = ", invalid synthetic metrics"
		default:
			report.Metrics = &metricsReport
			telemetryDetail = fmt.Sprintf(", telemetry=%d tokens", metricsReport.Totals.TotalTokens)
		}
	}
	cleanA := mgr.CleanWithOptions(ctx, "task-a", sandbox.CleanOptions{DeleteBranch: true, Force: true})
	cleanB := mgr.Clean(ctx, "task-b", true)
	remaining, _ := mgr.List(ctx)

	s4Passed := goodContract.Valid && goldenPassErr == nil && goldenPass.Allowed &&
		hygienePassErr == nil && hygienePass.Passed &&
		testErr == nil && gateErr == nil && gateVerdict.Status == gate.StatusApproved &&
		telemetryOK &&
		cleanA == nil && cleanB == nil && len(remaining) == 0
	appendScenario(&report, 4, "Compliance, Integration Gate & Sandbox Cleanup", s4Start, s4Passed,
		scenarioDetail(s4Passed,
			fmt.Sprintf("contract valid, golden-rule clean, hygiene clean, gate=%s (real cov=%.1f%%)%s, 2 worktrees cleaned",
				gateVerdict.Status, cov, telemetryDetail),
			fmt.Sprintf("compliance check failed (contract=%v, golden=%v/%v, hygiene=%v/%v, test=%d/%v, gate=%s/%v%s, clean=%v/%v, rem=%d)",
				goodContract.Valid, goldenPass.Allowed, goldenPassErr, hygienePass.Passed, hygienePassErr, testExitCode, testErr, gateVerdict.Status, gateErr, telemetryDetail, cleanA, cleanB, len(remaining)),
		))

	report.TotalDurationMs = time.Since(started).Milliseconds()
	return report, nil
}

func appendScenario(report *Report, id int, name string, started time.Time, passed bool, detail string) {
	if !passed {
		report.Passed = false
	}
	report.Scenarios = append(report.Scenarios, ScenarioResult{
		ID:         id,
		Name:       name,
		Passed:     passed,
		DurationMs: time.Since(started).Milliseconds(),
		Detail:     detail,
	})
}

func scenarioDetail(passed bool, passDetail, failDetail string) string {
	if passed {
		return passDetail
	}
	return failDetail
}

func initDemoGitRepo(ctx context.Context, dir string) error {
	if err := runGit(ctx, dir, "init", "-b", "main"); err != nil {
		return err
	}
	seedFiles := []struct {
		rel     string
		content string
	}{
		{
			rel:     "go.mod",
			content: "module demo\n\ngo 1.22\n",
		},
		{
			rel:     filepath.Join("internal", "demo", "demo.go"),
			content: "package demo\n\nfunc add(a, b int) int { return 0 }\n",
		},
		{
			rel:     filepath.Join("internal", "demo", "demo_test.go"),
			content: "package demo\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif got := add(2, 3); got != 5 {\n\t\tt.Fatalf(\"add(2, 3) = %d, want 5\", got)\n\t}\n}\n",
		},
	}
	for _, f := range seedFiles {
		full := filepath.Join(dir, f.rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(f.content), 0o644); err != nil {
			return err
		}
	}
	if err := runGit(ctx, dir, "add", "."); err != nil {
		return err
	}
	return runGit(ctx, dir, "commit", "-m", "chore: seed verify workspace")
}

func runGoTestCoverage(ctx context.Context, dir string) (int, float64, error) {
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(tctx, "go", "test", "-cover", "./internal/demo")
	cmd.Dir = dir
	out, runErr := cmd.CombinedOutput()
	exitCode := 0
	if runErr != nil {
		var ee *exec.ExitError
		if asErr, ok := runErr.(*exec.ExitError); ok {
			ee = asErr
			exitCode = ee.ExitCode()
		} else {
			return 1, 0, fmt.Errorf("go test failed: %w", runErr)
		}
	}
	cov, parseErr := parseGoTestCoverage(string(out))
	if parseErr != nil {
		return exitCode, 0, parseErr
	}
	return exitCode, cov, nil
}

func parseGoTestCoverage(output string) (float64, error) {
	m := goTestCoverageRe.FindStringSubmatch(output)
	if len(m) < 2 {
		return 0, fmt.Errorf("coverage percentage not found in go test output: %s", strings.TrimSpace(output))
	}
	return strconv.ParseFloat(m[1], 64)
}

func collectVerifyTelemetry(tmpRepo string, started time.Time) (metrics.MetricsReport, string, error) {
	brainDir := filepath.Join(tmpRepo, ".mya-brain")
	logDir := filepath.Join(brainDir, "verify-run", ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return metrics.MetricsReport{}, "", err
	}

	ended := time.Now()
	if !ended.After(started) {
		ended = started.Add(10 * time.Millisecond)
	}
	transcript := fmt.Sprintf(
		"{\"created_at\":%q,\"input_tokens\":120,\"output_tokens\":45,\"cache_read_tokens\":30}\n{\"created_at\":%q,\"input_tokens\":80,\"output_tokens\":35,\"cache_read_tokens\":20}\n",
		started.UTC().Format(time.RFC3339Nano),
		ended.UTC().Format(time.RFC3339Nano),
	)
	if err := os.WriteFile(filepath.Join(logDir, "transcript.jsonl"), []byte(transcript), 0o644); err != nil {
		return metrics.MetricsReport{}, "", err
	}

	entries, err := metrics.ParseAgentsJSON(`{"Verify":"verify-run"}`)
	if err != nil {
		return metrics.MetricsReport{}, "", err
	}
	report := metrics.CollectMetrics(entries, brainDir, "verify")
	md := metrics.RenderMarkdown(report)
	return report, md, nil
}

func runGit(ctx context.Context, dir string, args ...string) error {
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	cmd := exec.CommandContext(tctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=MYA Verify",
		"GIT_AUTHOR_EMAIL=verify@mya.local",
		"GIT_COMMITTER_NAME=MYA Verify",
		"GIT_COMMITTER_EMAIL=verify@mya.local",
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s: %v (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// RunCLI executes the `mya verify` closed-loop proof command.
func RunCLI(ctx context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON report")
	withMetrics := fs.Bool("metrics", false, "Collect metrics from a synthetic transcript in the temporary workspace")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	report, err := run(ctx, *withMetrics)
	if err != nil {
		fmt.Fprintf(stderr, "FAIL [verify]: %v\n", err)
		return 1
	}

	return formatReport(stdout, report, *asJSON)
}

func formatReport(stdout io.Writer, report Report, asJSON bool) int {
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(report)
		if report.Passed {
			return 0
		}
		return 1
	}

	fmt.Fprintln(stdout, "=== MYA Harness Verification Loop ===")
	for _, s := range report.Scenarios {
		tag := "PASS"
		if !s.Passed {
			tag = "FAIL"
		}
		fmt.Fprintf(stdout, "[%s] %d. %s (%dms)\n    %s\n", tag, s.ID, s.Name, s.DurationMs, s.Detail)
	}
	verdict := "PASS"
	code := 0
	if !report.Passed {
		verdict = "FAIL"
		code = 1
	}
	fmt.Fprintf(stdout, "=== Verdict: %s (total: %dms) ===\n", verdict, report.TotalDurationMs)
	return code
}
