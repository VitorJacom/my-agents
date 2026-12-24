package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestGateCLIRejectsInvalidCombinations(t *testing.T) {
	repo := t.TempDir()
	t.Setenv("MYA_AUDIT", "0")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "Nenhum comando de teste"},
		{[]string{"--workflow-id", "wf-invalid", "--test-exit-code", "0"}, "workflow-linked gates"},
		{[]string{"--workflow-id", "wf-invalid", "--test-cmd", "true", "--coverage", "100"}, "workflow-linked gates"},
		{[]string{"--go-test-packages", "./...", "--test-cmd", "true"}, "--go-test-packages"},
		{[]string{"--go-test-packages", "./...", "--test-exit-code", "0"}, "--go-test-packages"},
		{[]string{"--go-test-packages", "./...", "--coverage", "100"}, "--go-test-packages"},
		{[]string{"--workflow-id", "wf-invalid", "--test-cmd", "true", "--skip-hygiene"}, "workflow-linked gates"},
		{[]string{"--workflow-id", "wf-invalid", "--go-test-packages", "./...", "--hygiene-only"}, "workflow-linked gates"},
		{[]string{"--workflow-id", "wf-invalid", "--test-cmd", "true"}, "workflow evidence binding failed"},
		{[]string{"--hygiene-only", "--contract", filepath.Join(repo, "missing.json")}, "missing.json"},
		{[]string{"--test-cmd", "true", "--test-timeout", "NaN"}, "--test-timeout"},
	} {
		args := append([]string{"gate", "--repo", repo, "--workflow-repo", repo}, tc.args...)
		out, stderr := dispatchCoverageCLI(t, 1, args...)
		if out != "" || !strings.Contains(stderr, tc.want) {
			t.Errorf("%v: %s %s", args, out, stderr)
		}
		out, stderr = dispatchCoverageCLI(t, 1, append(args, "--json")...)
		var result struct {
			Status  string
			Message string
		}
		if err := json.Unmarshal([]byte(out), &result); err != nil || result.Status != "ERROR" || !strings.Contains(result.Message, tc.want) || stderr != "" {
			t.Errorf("%v: %s %s", args, out, stderr)
		}
	}
}

func TestGateCLIRejectsMalformedInputs(t *testing.T) {
	t.Setenv("MYA_AUDIT", "0")
	repo := t.TempDir()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--coverage", "high"}, `invalid value "high" for flag -coverage: strconv.ParseFloat: parsing "high": invalid syntax`},
		{[]string{"--test-exit-code", "passed"}, `invalid value "passed" for flag -test-exit-code: strconv.Atoi: parsing "passed": invalid syntax`},
		{[]string{"--test-exit-code", "0", "--iteration", "0"}, "iteração"},
		{[]string{"--test-exit-code", "0", "--max-iterations", "0"}, "iterações"},
		{[]string{"--test-exit-code", "0", "--coverage", "101"}, "cobertura"},
		{[]string{"--test-exit-code", "0", "--min-coverage", "-1"}, "cobertura mínima"},
	} {
		args := append([]string{"gate", "--repo", repo}, tc.args...)
		out, stderr := dispatchCoverageCLI(t, 1, args...)
		if out != "" || !strings.Contains(stderr, "JOIN_POINT: ERROR") || !strings.Contains(stderr, tc.want) {
			t.Errorf("%v: %s %s", args, out, stderr)
		}
	}
}

func TestGateCLIGoTestUnavailable(t *testing.T) {
	repo := t.TempDir()
	t.Setenv("MYA_AUDIT", "0")
	t.Setenv("PATH", repo)
	out, stderr := dispatchCoverageCLI(t, 1, "contract-integration-gate", "--repo", repo, "--workflow-repo", repo, "--go-test-packages", "./...")
	if out != "" || !strings.Contains(stderr, "start go test") {
		t.Fatalf("missing Go toolchain: %s %s", out, stderr)
	}
}
