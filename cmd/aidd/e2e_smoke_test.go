//go:build e2e

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestE2E_RealRuntimeBinaries(t *testing.T) {
	aiddBin := buildAiddBinary(t)
	root := repoRoot(t)
	strict := os.Getenv("AIDD_E2E_STRICT") == "1"

	for _, rt := range []string{"agy", "codex"} {
		rt := rt
		t.Run(rt, func(t *testing.T) {
			binPath, err := exec.LookPath(rt)
			if err != nil {
				if strict {
					t.Fatalf("AIDD_E2E_STRICT=1: runtime binary %q not found on PATH: %v", rt, err)
				}
				t.Skipf("runtime binary %q not installed on PATH; skipping", rt)
			}

			verCmd := exec.Command(binPath, "--version")
			var verOut, verErr bytes.Buffer
			verCmd.Stdout = &verOut
			verCmd.Stderr = &verErr
			if err := verCmd.Run(); err != nil {
				t.Fatalf("%s --version failed: %v\nstdout: %s\nstderr: %s", rt, err, verOut.String(), verErr.String())
			}
			t.Logf("%s --version: %s", rt, strings.TrimSpace(verOut.String()))

			targetDir := filepath.Join(t.TempDir(), rt)
			installCmd := exec.Command(
				aiddBin,
				"install",
				"--runtime", rt,
				"--source", root,
				"--target", targetDir,
				"--dry-run",
				"--json",
			)
			installCmd.Dir = root
			var instOut, instErr bytes.Buffer
			installCmd.Stdout = &instOut
			installCmd.Stderr = &instErr
			if err := installCmd.Run(); err != nil {
				t.Fatalf("aidd install --runtime %s --dry-run --json failed: %v\nstdout: %s\nstderr: %s", rt, err, instOut.String(), instErr.String())
			}

			var report struct {
				Runtime      string   `json:"runtime"`
				TargetDir    string   `json:"target_dir"`
				UpdatedFiles []string `json:"updated_files"`
			}
			if err := json.Unmarshal(instOut.Bytes(), &report); err != nil {
				t.Fatalf("unmarshal dry-run install report %q: %v", instOut.String(), err)
			}
			if report.Runtime != rt {
				t.Fatalf("expected report.runtime=%q, got %q", rt, report.Runtime)
			}
			if len(report.UpdatedFiles) == 0 {
				t.Fatalf("expected non-empty updated_files in dry-run report, got %+v", report)
			}
		})
	}
}
