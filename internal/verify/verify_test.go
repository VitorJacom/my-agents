package verify

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunEndToEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	report, err := run(ctx, true)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if !report.Passed {
		t.Fatalf("expected full verification report to pass: %+v", report)
	}
	if len(report.Scenarios) != 4 {
		t.Fatalf("expected 4 scenarios, got %d", len(report.Scenarios))
	}
	for _, s := range report.Scenarios {
		if !s.Passed {
			t.Errorf("scenario %d (%s) failed: %s", s.ID, s.Name, s.Detail)
		}
	}
	if report.Metrics == nil {
		t.Fatal("expected synthetic metrics in report, got nil")
	}
	if len(report.Metrics.Agents) != 1 || report.Metrics.Totals.TotalTokens == 0 {
		t.Fatalf("unexpected metrics report: %+v", report.Metrics)
	}
	if !strings.Contains(report.Scenarios[3].Detail, "real cov=100.0%") {
		t.Fatalf("expected real coverage in scenario 4 detail, got %q", report.Scenarios[3].Detail)
	}
	if !strings.Contains(report.Scenarios[3].Detail, "telemetry=") {
		t.Fatalf("expected telemetry summary in scenario 4 detail, got %q", report.Scenarios[3].Detail)
	}
}

func TestRunCancelledContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := Run(ctx); err == nil {
		t.Fatal("expected error when running with cancelled context")
	}
}

func TestParseGoTestCoverage(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		output  string
		want    float64
		wantErr bool
	}{
		{
			name:   "100 percent coverage",
			output: "ok  \tdemo/internal/demo\t0.002s\tcoverage: 100.0% of statements\n",
			want:   100.0,
		},
		{
			name:   "fractional coverage",
			output: "ok  \tdemo/internal/demo\t0.010s\tcoverage: 87.5% of statements\n",
			want:   87.5,
		},
		{
			name:   "zero coverage",
			output: "ok  \tdemo/internal/demo\t0.001s\tcoverage: 0.0% of statements\n",
			want:   0.0,
		},
		{
			name:    "missing coverage line",
			output:  "PASS\nok  \tdemo/internal/demo\t0.001s\n",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseGoTestCoverage(tc.output)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %.1f", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("parseGoTestCoverage() = %.1f, want %.1f", got, tc.want)
			}
		})
	}
}

func TestRunGoTestCoverage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("failing test returns non-zero exit code with parsed coverage", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := initDemoGitRepo(ctx, dir); err != nil {
			t.Fatalf("initDemoGitRepo failed: %v", err)
		}
		exitCode, cov, err := runGoTestCoverage(ctx, dir)
		if err != nil {
			t.Fatalf("expected parsed coverage even on test failure, got err=%v", err)
		}
		if exitCode == 0 {
			t.Fatalf("expected non-zero exit code for seeded failing test, got 0")
		}
		if cov != 100.0 {
			t.Fatalf("expected 100.0%% statement coverage, got %.1f%%", cov)
		}
	})

	t.Run("missing go module returns error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if _, _, err := runGoTestCoverage(ctx, dir); err == nil {
			t.Fatal("expected error in directory without go.mod")
		}
	})

	t.Run("cancelled context returns error", func(t *testing.T) {
		t.Parallel()
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		if _, _, err := runGoTestCoverage(cctx, t.TempDir()); err == nil {
			t.Fatal("expected error with cancelled context")
		}
	})
}

func TestCollectVerifyTelemetry(t *testing.T) {
	t.Parallel()

	t.Run("collects metrics and renders markdown", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		// Pass a future timestamp to exercise the monotonic end-time guard.
		future := time.Now().Add(5 * time.Second)
		rep, md, err := collectVerifyTelemetry(dir, future)
		if err != nil {
			t.Fatalf("collectVerifyTelemetry failed: %v", err)
		}
		if len(rep.Agents) != 1 || rep.Totals.TotalTokens != 280 {
			t.Fatalf("unexpected telemetry report: %+v", rep)
		}
		if !strings.Contains(md, "TOTAL") {
			t.Fatalf("expected markdown table with TOTAL, got:\n%s", md)
		}
	})

	t.Run("unwritable parent path returns error", func(t *testing.T) {
		t.Parallel()
		blocker := filepath.Join(t.TempDir(), "blocker")
		if err := os.WriteFile(blocker, []byte("file"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := collectVerifyTelemetry(blocker, time.Now()); err == nil {
			t.Fatal("expected error when tmpRepo is a regular file")
		}
	})
}

func TestFormatReport(t *testing.T) {
	t.Parallel()

	failingReport := Report{
		Passed:          false,
		TotalDurationMs: 42,
		Scenarios: []ScenarioResult{
			{ID: 1, Name: "ok scenario", Passed: true, DurationMs: 10, Detail: "all good"},
			{ID: 2, Name: "bad scenario", Passed: false, DurationMs: 32, Detail: "boom"},
		},
	}

	t.Run("failing text report returns exit 1", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		code := formatReport(&out, failingReport, false)
		if code != 1 {
			t.Fatalf("expected exit 1, got %d", code)
		}
		text := out.String()
		if !strings.Contains(text, "[FAIL] 2. bad scenario") || !strings.Contains(text, "=== Verdict: FAIL") {
			t.Fatalf("unexpected failing text output:\n%s", text)
		}
	})

	t.Run("failing json report returns exit 1", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		code := formatReport(&out, failingReport, true)
		if code != 1 {
			t.Fatalf("expected exit 1, got %d", code)
		}
		var decoded Report
		if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
			t.Fatalf("invalid json: %v", err)
		}
		if decoded.Passed {
			t.Fatal("expected decoded report Passed=false")
		}
	})
}

func TestRunCLI(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("text output passes", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := RunCLI(ctx, nil, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%s)", code, errBuf.String())
		}
		if !strings.Contains(out.String(), "=== Verdict: PASS") {
			t.Fatalf("unexpected output:\n%s", out.String())
		}
	})

	t.Run("json output passes", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := RunCLI(ctx, []string{"--json", "--metrics"}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%s)", code, errBuf.String())
		}
		var rep Report
		if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
			t.Fatalf("invalid json output: %v (%s)", err, out.String())
		}
		if !rep.Passed || len(rep.Scenarios) != 4 || rep.Metrics == nil {
			t.Fatalf("unexpected json report: %+v", rep)
		}
	})

	t.Run("unknown flag fails", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		if code := RunCLI(ctx, []string{"--unknown"}, nil, &out, &errBuf); code != 1 {
			t.Fatalf("expected exit 1, got %d", code)
		}
	})

	t.Run("cancelled context fails cleanly", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		var out, errBuf bytes.Buffer
		if code := RunCLI(cctx, nil, nil, &out, &errBuf); code != 1 {
			t.Fatalf("expected exit 1, got %d", code)
		}
		if !strings.Contains(errBuf.String(), "FAIL [verify]:") {
			t.Fatalf("expected FAIL [verify] on stderr, got %q", errBuf.String())
		}
	})
}

func TestScenarioHelpers(t *testing.T) {
	t.Parallel()

	if got := scenarioDetail(true, "ok", "bad"); got != "ok" {
		t.Fatalf("scenarioDetail(true) = %q, want ok", got)
	}
	if got := scenarioDetail(false, "ok", "bad"); got != "bad" {
		t.Fatalf("scenarioDetail(false) = %q, want bad", got)
	}

	rep := Report{Passed: true}
	appendScenario(&rep, 1, "passing", time.Now(), true, "good")
	if !rep.Passed || len(rep.Scenarios) != 1 || rep.Scenarios[0].Detail != "good" {
		t.Fatalf("unexpected passing report: %+v", rep)
	}
	appendScenario(&rep, 2, "failing", time.Now(), false, "broken")
	if rep.Passed || len(rep.Scenarios) != 2 || rep.Scenarios[1].Detail != "broken" {
		t.Fatalf("unexpected failing report: %+v", rep)
	}
}
