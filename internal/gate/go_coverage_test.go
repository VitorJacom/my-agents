package gate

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

func TestParseGoCoverageProfileAggregatesStatementBlocks(t *testing.T) {
	profile := "mode: atomic\n" +
		"example/a.go:1.1,3.2 2 1\n" +
		"example/a.go:1.1,3.2 2 0\n" +
		"example/a.go:3.3,3.3 0 1\n" +
		"example/b.go:4.1,6.2 3 0\n"
	summary, err := ParseGoCoverageProfile(strings.NewReader(profile))
	if err != nil {
		t.Fatalf("ParseGoCoverageProfile() error = %v", err)
	}
	if summary.CoveredStatements != 2 || summary.TotalStatements != 5 || summary.Percent != 40 {
		t.Fatalf("summary = %+v, want 2/5 statements and 40%%", summary)
	}
}

func TestParseGoCoverageProfileRejectsMalformedOrEmptyInput(t *testing.T) {
	for _, profile := range []string{"", "mode: set\n", "mode: set\nfile.go:1 1 1\n", "mode: set\nfile.go:1.1,2.1 -1 1\n", "mode: set\nfile.go:1.1,2.1 nope 1\n"} {
		if _, err := ParseGoCoverageProfile(strings.NewReader(profile)); err == nil {
			t.Errorf("ParseGoCoverageProfile(%q) expected an error", profile)
		}
	}
}

func TestRunGoTestWithCoverageAndRunCLI(t *testing.T) {
	repo := t.TempDir()
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(value), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	write("go.mod", "module example.test/coverage\n\ngo 1.22\n")
	write("sample.go", "package sample\nfunc Add(a, b int) int { return a + b }\nfunc Subtract(a, b int) int { return a - b }\n")
	write("sample_test.go", "package sample\nimport \"testing\"\nfunc TestAdd(t *testing.T) { if Add(2, 3) != 5 { t.Fatal(\"wrong sum\") } }\n")

	code, coverage, output, err := RunGoTestWithCoverage(context.Background(), repo, []string{"./..."}, nil, 30*time.Second)
	if err != nil {
		t.Fatalf("RunGoTestWithCoverage() error = %v\n%s", err, output)
	}
	if code != 0 || coverage <= 0 {
		t.Fatalf("RunGoTestWithCoverage() = (%d, %v), want passing tests and non-zero coverage\n%s", code, coverage, output)
	}

	var stdout, stderr bytes.Buffer
	rc := RunCLI(context.Background(), []string{"--repo", repo, "--go-test-packages", "./...", "--go-cover-packages", "./...", "--min-coverage", "100", "--json"}, &stdout, &stderr)
	if rc != 1 {
		t.Fatalf("RunCLI() rc = %d, want low-coverage reconcile (stderr=%q stdout=%q)", rc, stderr.String(), stdout.String())
	}
	var result JoinPointResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode gate result: %v\n%s", err, stdout.String())
	}
	if result.Status != StatusReconcileRequired || result.Coverage == nil || float64(*result.Coverage) != coverage || coverage >= 100 {
		t.Fatalf("gate result = %+v; want measured coverage %.2f below 100%% and reconcile", result, coverage)
	}
	if _, err := os.Stat(filepath.Join(repo, "coverage.out")); !os.IsNotExist(err) {
		t.Fatalf("temporary profile leaked into repo: stat err = %v", err)
	}
}

func TestRunCLIRejectsManualCoverageWithGoCoverage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rc := RunCLI(context.Background(), []string{"--go-test-packages", "./...", "--coverage", "100"}, &stdout, &stderr)
	if rc != 1 || !strings.Contains(stderr.String(), "não pode ser combinado") {
		t.Fatalf("RunCLI() = %d, stderr=%q; want manual coverage rejected", rc, stderr.String())
	}
}
