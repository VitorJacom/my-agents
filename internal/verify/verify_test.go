package verify

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestRunEndToEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	report, err := Run(ctx)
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
		code := RunCLI(ctx, []string{"--json"}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%s)", code, errBuf.String())
		}
		var rep Report
		if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
			t.Fatalf("invalid json output: %v (%s)", err, out.String())
		}
		if !rep.Passed || len(rep.Scenarios) != 4 {
			t.Fatalf("unexpected json report: %+v", rep)
		}
	})

	t.Run("unknown flag fails", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		if code := RunCLI(ctx, []string{"--unknown"}, nil, &out, &errBuf); code != 1 {
			t.Fatalf("expected exit 1, got %d", code)
		}
	})
}
