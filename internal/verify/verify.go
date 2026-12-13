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
	"strings"
	"time"

	"github.com/VitorJacom/my-agents/internal/contract"
	"github.com/VitorJacom/my-agents/internal/gate"
	"github.com/VitorJacom/my-agents/internal/guard"
	"github.com/VitorJacom/my-agents/internal/sandbox"
)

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
	Passed          bool             `json:"passed"`
	TotalDurationMs int64            `json:"total_duration_ms"`
	Scenarios       []ScenarioResult `json:"scenarios"`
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
	started := time.Now()
	report := Report{Passed: true}

	tmpRepo, err := os.MkdirTemp("", "aidd-verify-*")
	if err != nil {
		return Report{}, fmt.Errorf("verify: failed creating temp workspace: %w", err)
	}
	defer os.RemoveAll(tmpRepo)

	if err := initDemoGitRepo(ctx, tmpRepo); err != nil {
		return Report{}, fmt.Errorf("verify: failed initializing temp git repo: %w", err)
	}

	mgr := sandbox.NewManager(tmpRepo)

	// Scenario 1: Concurrent Sandbox Isolation (aidd sandbox)
	s1Start := time.Now()
	wtA, errA := mgr.Create(ctx, "task-a", "main")
	wtB, errB := mgr.Create(ctx, "task-b", "main")
	s1 := ScenarioResult{
		ID:         1,
		Name:       "Sandbox Isolation (concurrent worktrees)",
		DurationMs: time.Since(s1Start).Milliseconds(),
	}
	if errA != nil || errB != nil || wtA.Path == wtB.Path {
		s1.Passed = false
		s1.Detail = fmt.Sprintf("sandbox creation failed: errA=%v errB=%v", errA, errB)
		report.Passed = false
	} else {
		// Prove isolated write in task-a does not leak into task-b or main.
		marker := filepath.Join(wtA.Path, "isolated_a.txt")
		_ = os.WriteFile(marker, []byte("from task-a\n"), 0o644)
		_, leakB := os.Stat(filepath.Join(wtB.Path, "isolated_a.txt"))
		_, leakMain := os.Stat(filepath.Join(tmpRepo, "isolated_a.txt"))
		if os.IsNotExist(leakB) && os.IsNotExist(leakMain) {
			s1.Passed = true
			s1.Detail = fmt.Sprintf("created isolated worktrees %s and %s without state collision", wtA.Branch, wtB.Branch)
		} else {
			s1.Passed = false
			s1.Detail = "state leaked across worktrees or main"
			report.Passed = false
		}
	}
	report.Scenarios = append(report.Scenarios, s1)

	// Scenario 2: PreToolUse Guardrail Block (aidd guard)
	s2Start := time.Now()
	hookJSON := strings.NewReader(`{"CommandLine":"git push --force origin main"}`)
	extracted, extErr := guard.ExtractCommandFromHookJSON(hookJSON)
	guardRes := guard.CheckCommand(extracted)
	s2 := ScenarioResult{
		ID:         2,
		Name:       "PreToolUse Guardrail (destructive command block)",
		DurationMs: time.Since(s2Start).Milliseconds(),
	}
	if extErr == nil && !guardRes.Allowed {
		s2.Passed = true
		s2.Detail = fmt.Sprintf("blocked %q under rule [%s]", extracted, guardRes.Rule)
	} else {
		s2.Passed = false
		s2.Detail = fmt.Sprintf("expected destructive command to be blocked (extErr=%v, res=%+v)", extErr, guardRes)
		report.Passed = false
	}
	report.Scenarios = append(report.Scenarios, s2)

	// Scenario 3: Invalid Contract, Golden Rule & Hygiene Debt Violation (aidd contract + aidd guard + aidd gate)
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
	s3 := ScenarioResult{
		ID:         3,
		Name:       "Contract, Golden Rule & Hygiene Violation (deterministic FAIL)",
		DurationMs: time.Since(s3Start).Milliseconds(),
	}
	if !badContract.Valid && goldenErr == nil && !goldenFail.Allowed && len(goldenFail.Violations) == 1 &&
		hygieneErr == nil && !hygieneFail.Passed && len(hygieneFail.Violations) >= 2 {
		s3.Passed = true
		s3.Detail = fmt.Sprintf("rejected invalid contract (%d errors), blocked tampering of %s, and caught %d hygiene violations (FORBIDDEN_SUFFIX/ORPHAN)",
			len(badContract.Errors), goldenFail.Violations[0], len(hygieneFail.Violations))
	} else {
		s3.Passed = false
		s3.Detail = fmt.Sprintf("expected contract+golden-rule+hygiene rejection (contractValid=%v, goldenErr=%v, hygienePassed=%v, hygieneErr=%v)",
			badContract.Valid, goldenErr, hygieneFail.Passed, hygieneErr)
		report.Passed = false
	}
	report.Scenarios = append(report.Scenarios, s3)

	// Scenario 4: Compliance, Integration Gate & Cleanup (aidd contract + aidd guard + aidd gate + aidd sandbox)
	s4Start := time.Now()
	// Revert tampered protected test, remove orphan _v2 file, and apply valid production edit.
	_ = os.RemoveAll(orphanDir)
	_ = os.Remove(filepath.Join(wtA.Path, "isolated_a.txt"))
	_ = runGit(ctx, wtA.Path, "checkout", "--", "internal/demo/demo_test.go")
	_ = os.WriteFile(filepath.Join(wtA.Path, "internal", "demo", "demo.go"), []byte("package demo\nfunc add(a, b int) int { return a + b }\n"), 0o644)

	goodContract := contract.ValidateInterfaceContract(validContractSample)
	goldenPass, goldenPassErr := guard.CheckGoldenRule(ctx, wtA.Path, "main", []string{"internal/**/*_test.go"}, 15*time.Second)
	hygienePass, hygienePassErr := gate.CheckHygiene(ctx, gate.HygieneRequest{
		RepoDir:       wtA.Path,
		BaseRef:       "main",
		StrictOrphans: true,
	})
	cov := 95.0
	gateVerdict, gateErr := gate.EvaluateJoinPoint(gate.EvaluationInput{
		TestExitCode:  0,
		Iteration:     1,
		MaxIterations: 3,
		Coverage:      &cov,
		MinCoverage:   85.0,
	})
	cleanA := mgr.Clean(ctx, "task-a", true)
	cleanB := mgr.Clean(ctx, "task-b", true)
	remaining, _ := mgr.List(ctx)

	s4 := ScenarioResult{
		ID:         4,
		Name:       "Compliance, Integration Gate & Sandbox Cleanup (PASS)",
		DurationMs: time.Since(s4Start).Milliseconds(),
	}
	if goodContract.Valid && goldenPassErr == nil && goldenPass.Allowed &&
		hygienePassErr == nil && hygienePass.Passed &&
		gateErr == nil && gateVerdict.Status == gate.StatusApproved &&
		cleanA == nil && cleanB == nil && len(remaining) == 0 {
		s4.Passed = true
		s4.Detail = fmt.Sprintf("contract valid, golden-rule clean, hygiene clean, gate=%s (cov=%.1f%%), 2 worktrees cleaned", gateVerdict.Status, cov)
	} else {
		s4.Passed = false
		s4.Detail = fmt.Sprintf("compliance check failed (contract=%v, golden=%v/%v, hygiene=%v/%v, gate=%s/%v, clean=%v/%v, rem=%d)",
			goodContract.Valid, goldenPass.Allowed, goldenPassErr, hygienePass.Passed, hygienePassErr, gateVerdict.Status, gateErr, cleanA, cleanB, len(remaining))
		report.Passed = false
	}
	report.Scenarios = append(report.Scenarios, s4)

	report.TotalDurationMs = time.Since(started).Milliseconds()
	return report, nil
}

func initDemoGitRepo(ctx context.Context, dir string) error {
	if err := runGit(ctx, dir, "init", "-b", "main"); err != nil {
		return err
	}
	demoDir := filepath.Join(dir, "internal", "demo")
	if err := os.MkdirAll(demoDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(demoDir, "demo.go"), []byte("package demo\n"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(demoDir, "demo_test.go"), []byte("package demo\n"), 0o644); err != nil {
		return err
	}
	if err := runGit(ctx, dir, "add", "."); err != nil {
		return err
	}
	return runGit(ctx, dir, "commit", "-m", "chore: seed verify workspace")
}

func runGit(ctx context.Context, dir string, args ...string) error {
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	cmd := exec.CommandContext(tctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=AIDD Verify",
		"GIT_AUTHOR_EMAIL=verify@aidd.local",
		"GIT_COMMITTER_NAME=AIDD Verify",
		"GIT_COMMITTER_EMAIL=verify@aidd.local",
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s: %v (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// RunCLI executes the `aidd verify` closed-loop proof command.
func RunCLI(ctx context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	report, err := Run(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "FAIL [verify]: %v\n", err)
		return 1
	}

	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(report)
		if report.Passed {
			return 0
		}
		return 1
	}

	fmt.Fprintln(stdout, "=== AIDD Harness Verification Loop ===")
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
