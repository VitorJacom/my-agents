package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

func floatPtr(v float64) *float64 {
	return &v
}

// =============================================================================
// Happy Path Tests
// =============================================================================

func TestJSONFloatMarshalJSON(t *testing.T) {
	tests := []struct {
		name string
		val  JSONFloat
		want string
	}{
		{name: "whole number preserves .0", val: JSONFloat(88.0), want: "88.0"},
		{name: "min coverage 85.0", val: JSONFloat(85.0), want: "85.0"},
		{name: "zero preserves .0", val: JSONFloat(0.0), want: "0.0"},
		{name: "negative zero normalizes to 0.0", val: JSONFloat(math.Copysign(0, -1)), want: "0.0"},
		{name: "hundred preserves .0", val: JSONFloat(100.0), want: "100.0"},
		{name: "decimal preserved", val: JSONFloat(92.5), want: "92.5"},
		{name: "two decimal places preserved", val: JSONFloat(78.55), want: "78.55"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.val.MarshalJSON()
			if err != nil {
				t.Fatalf("MarshalJSON() unexpected error: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("MarshalJSON() = %q, want %q", string(got), tc.want)
			}
		})
	}
}

func TestEvaluateJoinPointHappyPath(t *testing.T) {
	t.Run("approved with coverage above threshold", func(t *testing.T) {
		res, err := EvaluateJoinPoint(EvaluationInput{
			TestExitCode:  0,
			Iteration:     1,
			MaxIterations: 2,
			Coverage:      floatPtr(92.5),
			MinCoverage:   85.0,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Status != StatusApproved {
			t.Fatalf("status = %q, want %q", res.Status, StatusApproved)
		}
		if res.Coverage == nil || float64(*res.Coverage) != 92.5 {
			t.Fatalf("coverage = %v, want 92.5", res.Coverage)
		}
		if !strings.Contains(res.Message, "92.5% >= 85.0%") {
			t.Fatalf("message = %q, expected coverage summary", res.Message)
		}
	})

	t.Run("approved without coverage provided", func(t *testing.T) {
		res, err := EvaluateJoinPoint(EvaluationInput{
			TestExitCode:  0,
			Iteration:     1,
			MaxIterations: 2,
			Coverage:      nil,
			MinCoverage:   85.0,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Status != StatusApproved {
			t.Fatalf("status = %q, want %q", res.Status, StatusApproved)
		}
		if res.Coverage != nil {
			t.Fatalf("expected nil coverage, got %v", res.Coverage)
		}
	})

	t.Run("approved at exact minimum coverage boundary", func(t *testing.T) {
		res, err := EvaluateJoinPoint(EvaluationInput{
			TestExitCode:  0,
			Iteration:     1,
			MaxIterations: 2,
			Coverage:      floatPtr(85.0),
			MinCoverage:   85.0,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Status != StatusApproved {
			t.Fatalf("status = %q, want %q", res.Status, StatusApproved)
		}
	})
}

func TestNormalizeCanonicalPath(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"src/core/auth.py", "src/core/auth.py"},
		{"./src/core/auth.py", "src/core/auth.py"},
		{" /workspace/my-agents/src/core/auth.py ", "src/core/auth.py"},
		{"/workspace/my-agents/tests/features/test_feature.sh", "tests/features/test_feature.sh"},
		{"tests/core/test_base.sh", "tests/core/test_base.sh"},
		{"./docs/README.md", "docs/README.md"},
		{"/README.md", "README.md"},
	}

	for _, tc := range tests {
		if got := NormalizeCanonicalPath(tc.in); got != tc.want {
			t.Errorf("NormalizeCanonicalPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestVerifyPersonaConfinementHappyPath(t *testing.T) {
	ok, msg := VerifyPersonaConfinement(
		[]string{"tests/features/pipeline/test_foo.sh"},
		[]string{"src/pipeline/foo.go"},
	)
	if !ok {
		t.Fatalf("expected confinement OK, got violation: %s", msg)
	}
	if !strings.Contains(msg, "zero violação anti-fraude") {
		t.Fatalf("unexpected message: %q", msg)
	}
}

func TestRunTestCommandHappyPath(t *testing.T) {
	code, out := RunTestCommand(context.Background(), "echo hello-gate", 5*time.Second)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (out=%q)", code, out)
	}
	if !strings.Contains(out, "hello-gate") {
		t.Fatalf("output = %q, want substring 'hello-gate'", out)
	}

	// Nil context is safely defaulted to context.Background()
	code, _ = RunTestCommand(nil, "true", 5*time.Second)
	if code != 0 {
		t.Fatalf("exit code with nil ctx = %d, want 0", code)
	}
}

func TestRunCLIHappyPath(t *testing.T) {
	t.Run("help flag prints to stdout with --test-timeout and 60", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(context.Background(), []string{"--help"}, &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("rc = %d, want 0", rc)
		}
		if !strings.Contains(stdout.String(), "--test-timeout") || !strings.Contains(stdout.String(), "60") {
			t.Fatalf("help output missing --test-timeout/60: %q", stdout.String())
		}
	})

	t.Run("approved text output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(context.Background(), []string{"--test-exit-code", "0", "--coverage", "92.5"}, &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("rc = %d, want 0 (stderr=%q)", rc, stderr.String())
		}
		if !strings.Contains(stdout.String(), "[JOIN_POINT: APPROVED]") {
			t.Fatalf("stdout = %q, want [JOIN_POINT: APPROVED]", stdout.String())
		}
	})

	t.Run("approved JSON output preserves 88.0", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(context.Background(), []string{"--test-exit-code", "0", "--coverage", "88.0", "--json"}, &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("rc = %d, want 0", rc)
		}
		raw := stdout.String()
		if !strings.Contains(raw, `"status": "APPROVED"`) {
			t.Fatalf("JSON missing APPROVED: %s", raw)
		}
		if !strings.Contains(raw, `"iteration": 1`) {
			t.Fatalf("JSON missing iteration 1: %s", raw)
		}
		if !strings.Contains(raw, `"coverage": 88.0`) {
			t.Fatalf("JSON did not preserve 88.0: %s", raw)
		}
		if !strings.Contains(raw, `"min_coverage": 85.0`) {
			t.Fatalf("JSON did not preserve 85.0: %s", raw)
		}
		// Must be valid JSON
		var parsed map[string]any
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			t.Fatalf("invalid JSON output: %v\n%s", err, raw)
		}
	})

	t.Run("test-cmd execution with coverage and log in JSON", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(context.Background(), []string{"--test-cmd", "echo suite-ok", "--coverage", "85.0", "--json"}, &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("rc = %d, want 0 (stdout=%q stderr=%q)", rc, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), `"log": "suite-ok\n"`) {
			t.Fatalf("expected log field in JSON, got: %s", stdout.String())
		}
	})
}

// =============================================================================
// Edge Cases & Failure Modes Tests
// =============================================================================

func TestJSONFloatMarshalJSONInvalid(t *testing.T) {
	if _, err := JSONFloat(math.NaN()).MarshalJSON(); err == nil {
		t.Fatal("expected error for NaN")
	}
	if _, err := JSONFloat(math.Inf(1)).MarshalJSON(); err == nil {
		t.Fatal("expected error for +Inf")
	}
}

func TestEvaluateJoinPointEdgeCasesAndErrors(t *testing.T) {
	t.Run("invalid inputs return ErrInvalidEvaluationInput", func(t *testing.T) {
		invalidCases := []struct {
			name  string
			input EvaluationInput
		}{
			{name: "iteration < 1", input: EvaluationInput{TestExitCode: 0, Iteration: 0, MaxIterations: 2, MinCoverage: 85}},
			{name: "max_iterations < 1", input: EvaluationInput{TestExitCode: 0, Iteration: 1, MaxIterations: 0, MinCoverage: 85}},
			{name: "coverage < 0", input: EvaluationInput{TestExitCode: 0, Iteration: 1, MaxIterations: 2, Coverage: floatPtr(-1), MinCoverage: 85}},
			{name: "coverage > 100", input: EvaluationInput{TestExitCode: 0, Iteration: 1, MaxIterations: 2, Coverage: floatPtr(115), MinCoverage: 85}},
			{name: "min_coverage < 0", input: EvaluationInput{TestExitCode: 0, Iteration: 1, MaxIterations: 2, MinCoverage: -5}},
			{name: "min_coverage > 100", input: EvaluationInput{TestExitCode: 0, Iteration: 1, MaxIterations: 2, MinCoverage: 101}},
		}

		for _, tc := range invalidCases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := EvaluateJoinPoint(tc.input)
				if !errors.Is(err, ErrInvalidEvaluationInput) {
					t.Fatalf("err = %v, want ErrInvalidEvaluationInput", err)
				}
			})
		}
	})

	t.Run("reconcile required on iteration 1 and 2", func(t *testing.T) {
		for _, iter := range []int{1, 2} {
			res, err := EvaluateJoinPoint(EvaluationInput{
				TestExitCode:  1,
				Iteration:     iter,
				MaxIterations: 2,
				MinCoverage:   85.0,
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Status != StatusReconcileRequired {
				t.Fatalf("iter %d: status = %q, want %q", iter, res.Status, StatusReconcileRequired)
			}
		}
	})

	t.Run("circuit breaker on iteration 3", func(t *testing.T) {
		res, err := EvaluateJoinPoint(EvaluationInput{
			TestExitCode:  1,
			Iteration:     3,
			MaxIterations: 2,
			MinCoverage:   85.0,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Status != StatusFailedContractIntegration {
			t.Fatalf("status = %q, want %q", res.Status, StatusFailedContractIntegration)
		}
		if !strings.Contains(res.Message, "limite de 2 iterações esgotado") {
			t.Fatalf("unexpected message: %q", res.Message)
		}
	})

	t.Run("both test failure and low coverage", func(t *testing.T) {
		res, err := EvaluateJoinPoint(EvaluationInput{
			TestExitCode:  1,
			Iteration:     1,
			MaxIterations: 2,
			Coverage:      floatPtr(70.0),
			MinCoverage:   85.0,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Status != StatusReconcileRequired {
			t.Fatalf("status = %q, want %q", res.Status, StatusReconcileRequired)
		}
		if !strings.Contains(res.Message, "cobertura insuficiente (70.0% < 85.0%)") {
			t.Fatalf("unexpected message: %q", res.Message)
		}
	})

	t.Run("timeout exit code 124 produces timeout reason", func(t *testing.T) {
		res, err := EvaluateJoinPoint(EvaluationInput{
			TestExitCode:  124,
			Iteration:     1,
			MaxIterations: 2,
			MinCoverage:   85.0,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(res.Message, "timeout na execução da suíte de testes") {
			t.Fatalf("unexpected message: %q", res.Message)
		}
	})

	t.Run("passing tests with low coverage triggers reconcile", func(t *testing.T) {
		res, err := EvaluateJoinPoint(EvaluationInput{
			TestExitCode:  0,
			Iteration:     1,
			MaxIterations: 2,
			Coverage:      floatPtr(78.5),
			MinCoverage:   85.0,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Status != StatusReconcileRequired {
			t.Fatalf("status = %q, want %q", res.Status, StatusReconcileRequired)
		}
		if !strings.Contains(res.Message, "cobertura de código insuficiente") {
			t.Fatalf("unexpected message: %q", res.Message)
		}
	})
}

func TestVerifyPersonaConfinementViolations(t *testing.T) {
	t.Run("QA modifying src relative and absolute", func(t *testing.T) {
		ok, msg := VerifyPersonaConfinement([]string{"/workspace/my-agents/src/core/auth.py"}, nil)
		if ok {
			t.Fatal("expected violation")
		}
		if !strings.Contains(msg, "qa-engineer modificou arquivo de produção proibido: 'src/core/auth.py'") {
			t.Fatalf("unexpected msg: %q", msg)
		}
	})

	t.Run("QA modifying tests/core Golden Rule", func(t *testing.T) {
		ok, msg := VerifyPersonaConfinement([]string{"tests/core/test_base.sh"}, nil)
		if ok {
			t.Fatal("expected violation")
		}
		if !strings.Contains(msg, "violou a Golden Rule em tests/core/") {
			t.Fatalf("unexpected msg: %q", msg)
		}
	})

	t.Run("Coder modifying tests relative and absolute", func(t *testing.T) {
		ok, msg := VerifyPersonaConfinement(nil, []string{"/workspace/my-agents/tests/features/test_feature.sh"})
		if ok {
			t.Fatal("expected violation")
		}
		if !strings.Contains(msg, "coder violou a Trava Anti-Fraude ao modificar arquivo em tests/") {
			t.Fatalf("unexpected msg: %q", msg)
		}
	})

	t.Run("multiple violations joined with pipe", func(t *testing.T) {
		ok, msg := VerifyPersonaConfinement([]string{"src/a.go"}, []string{"tests/b_test.go"})
		if ok {
			t.Fatal("expected violation")
		}
		if !strings.Contains(msg, " | ") {
			t.Fatalf("expected joined violations, got: %q", msg)
		}
	})
}

func TestRunTestCommandFailureAndTimeout(t *testing.T) {
	t.Run("non-zero exit code captured", func(t *testing.T) {
		code, out := RunTestCommand(context.Background(), "echo fail-msg && exit 2", 5*time.Second)
		if code != 2 {
			t.Fatalf("code = %d, want 2", code)
		}
		if !strings.Contains(out, "fail-msg") {
			t.Fatalf("out = %q, want fail-msg", out)
		}
	})

	t.Run("timeout kills process group promptly and returns 124", func(t *testing.T) {
		start := time.Now()
		code, out := RunTestCommand(context.Background(), "echo before-sleep; sleep 5", 300*time.Millisecond)
		elapsed := time.Since(start)

		if code != 124 {
			t.Fatalf("code = %d, want 124 (out=%q)", code, out)
		}
		if elapsed >= 3*time.Second {
			t.Fatalf("timeout took too long (%v); process group was not killed promptly", elapsed)
		}
		if !strings.Contains(out, "TIMEOUT:") {
			t.Fatalf("expected TIMEOUT diagnostic, got: %q", out)
		}
	})
}

func TestRunCLIFailureModes(t *testing.T) {
	t.Run("unknown flag returns exit 1", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(context.Background(), []string{"--nonexistent-flag"}, &stdout, &stderr)
		if rc != 1 {
			t.Fatalf("rc = %d, want 1", rc)
		}
		if !strings.Contains(stderr.String(), "[JOIN_POINT: ERROR]") {
			t.Fatalf("stderr = %q", stderr.String())
		}
	})

	t.Run("invalid timeout <= 0 text and JSON", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(context.Background(), []string{"--test-cmd", "true", "--test-timeout", "0"}, &stdout, &stderr)
		if rc != 1 || !strings.Contains(stderr.String(), "maior que zero") {
			t.Fatalf("rc=%d stderr=%q", rc, stderr.String())
		}

		stdout.Reset()
		stderr.Reset()
		rc = RunCLI(context.Background(), []string{"--test-cmd", "true", "--test-timeout", "-1", "--json"}, &stdout, &stderr)
		if rc != 1 || !strings.Contains(stdout.String(), `"status": "ERROR"`) {
			t.Fatalf("rc=%d stdout=%q", rc, stdout.String())
		}
	})

	t.Run("missing --test-cmd and --test-exit-code fails fast (no silent fallback)", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(context.Background(), []string{"--iteration", "1"}, &stdout, &stderr)
		if rc != 1 || !strings.Contains(stderr.String(), "fallback") {
			t.Fatalf("rc=%d stderr=%q", rc, stderr.String())
		}

		stdout.Reset()
		stderr.Reset()
		rc = RunCLI(context.Background(), []string{"--iteration", "1", "--json"}, &stdout, &stderr)
		if rc != 1 || !strings.Contains(stdout.String(), `"status": "ERROR"`) {
			t.Fatalf("rc=%d stdout=%q", rc, stdout.String())
		}
	})

	t.Run("anti-fraud violation returns exit 3 in text and JSON", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(context.Background(), []string{"--test-exit-code", "0", "--qa-files", "src/a.go"}, &stdout, &stderr)
		if rc != 3 || !strings.Contains(stdout.String(), "[JOIN_POINT: ANTI_FRAUD_VIOLATION]") {
			t.Fatalf("rc=%d stdout=%q", rc, stdout.String())
		}

		stdout.Reset()
		stderr.Reset()
		rc = RunCLI(context.Background(), []string{"--test-exit-code", "0", "--coverage", "90.0", "--coder-files", "tests/a_test.go", "--json"}, &stdout, &stderr)
		if rc != 3 || !strings.Contains(stdout.String(), `"status": "ANTI_FRAUD_VIOLATION"`) || !strings.Contains(stdout.String(), `"coverage": 90.0`) {
			t.Fatalf("rc=%d stdout=%q", rc, stdout.String())
		}
	})

	t.Run("invalid iteration returns exit 1", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(context.Background(), []string{"--iteration", "0", "--test-exit-code", "0"}, &stdout, &stderr)
		if rc != 1 || !strings.Contains(stderr.String(), "Parâmetro inválido") {
			t.Fatalf("rc=%d stderr=%q", rc, stderr.String())
		}
	})

	t.Run("reconcile and circuit breaker exit codes and timeout stderr", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := RunCLI(context.Background(), []string{"--test-cmd", "sleep 5", "--test-timeout", "0.2", "--iteration", "1"}, &stdout, &stderr)
		if rc != 1 {
			t.Fatalf("rc = %d, want 1", rc)
		}
		if !strings.Contains(stdout.String(), "[JOIN_POINT: RECONCILE_REQUIRED]") {
			t.Fatalf("stdout = %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "[JOIN_POINT: TIMEOUT]") {
			t.Fatalf("stderr = %q", stderr.String())
		}

		stdout.Reset()
		stderr.Reset()
		rc = RunCLI(context.Background(), []string{"--test-cmd", "sleep 5", "--test-timeout", "0.2", "--iteration", "3"}, &stdout, &stderr)
		if rc != 2 {
			t.Fatalf("rc = %d, want 2", rc)
		}
		if !strings.Contains(stdout.String(), "[JOIN_POINT: FAILED_CONTRACT_INTEGRATION]") {
			t.Fatalf("stdout = %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "[JOIN_POINT: TIMEOUT]") {
			t.Fatalf("stderr = %q", stderr.String())
		}
	})

	t.Run("nil writers do not panic", func(t *testing.T) {
		rc := RunCLI(context.Background(), []string{"--test-exit-code", "0"}, nil, nil)
		if rc != 0 {
			t.Fatalf("rc = %d, want 0", rc)
		}
	})
}
