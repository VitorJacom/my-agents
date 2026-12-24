package installer

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsEphemeralGoRunBinaryHardening(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{path: "/tmp/go-build12345/b001/exe/mya", want: true},
		{path: "/opt/exe/mya", want: false},
		{path: "/home/user/.local/bin/mya", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := IsEphemeralGoRunBinary(tt.path); got != tt.want {
				t.Errorf("IsEphemeralGoRunBinary(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

func TestFindDuplicateBinariesHardening(t *testing.T) {
	root := t.TempDir()
	canonicalDir := filepath.Join(root, "canonical")
	nonExecutableDir := filepath.Join(root, "non-executable")
	duplicateDir := filepath.Join(root, "duplicates")
	canonicalLinkDir := filepath.Join(root, "links")
	if err := os.MkdirAll(canonicalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{nonExecutableDir, duplicateDir, canonicalLinkDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	canonical := filepath.Join(canonicalDir, "mya")
	if err := os.WriteFile(canonical, []byte("canonical"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"mya", "aidd"} {
		if err := os.WriteFile(filepath.Join(nonExecutableDir, name), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"mya", "aidd"} {
		if err := os.WriteFile(filepath.Join(duplicateDir, name), []byte("duplicate "+name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"mya", "aidd"} {
		if err := os.Symlink(canonical, filepath.Join(canonicalLinkDir, name)); err != nil {
			t.Fatal(err)
		}
	}

	got := FindDuplicateBinaries(canonical, strings.Join([]string{nonExecutableDir, duplicateDir}, string(os.PathListSeparator)), []string{canonicalLinkDir})
	want := map[string]bool{
		filepath.Join(duplicateDir, "mya"):  true,
		filepath.Join(duplicateDir, "aidd"): true,
	}
	if len(got) != len(want) {
		t.Fatalf("FindDuplicateBinaries() = %v, want exactly %v", got, want)
	}
	for _, path := range got {
		if !want[path] {
			t.Errorf("unexpected duplicate %q", path)
		}
	}
}

func TestCleanDuplicateBinariesWithErrors(t *testing.T) {
	root := t.TempDir()
	blockedDir := filepath.Join(root, "non-empty")
	if err := os.Mkdir(blockedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blockedDir, "child"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	removable := filepath.Join(root, "duplicate")
	if err := os.WriteFile(removable, []byte("remove"), 0o755); err != nil {
		t.Fatal(err)
	}

	removed, failures := CleanDuplicateBinariesWithErrors([]string{blockedDir, removable}, false)
	if len(removed) != 1 || removed[0] != removable {
		t.Fatalf("removed = %v, want [%s]", removed, removable)
	}
	if len(failures) != 1 || failures[0].Path != blockedDir || failures[0].Err == "" {
		t.Fatalf("failures = %+v, want one error for %s", failures, blockedDir)
	}
}

func TestInstallResolvesRelativeBinaryPath(t *testing.T) {
	source := createFixtureSource(t)
	target := t.TempDir()
	expected := fixtureBinary(t)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(wd, expected)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Install(InstallOptions{
		Runtime:    "agy",
		SourceDir:  source,
		TargetDir:  target,
		BinaryPath: relative,
	}); err != nil {
		t.Fatalf("Install() failed: %v", err)
	}

	hooks := readFileString(t, filepath.Join(target, "hooks.json"))
	if strings.Contains(hooks, "./bin/mya") {
		t.Fatalf("hooks.json contains relative binary path: %s", hooks)
	}
	if !strings.Contains(hooks, expected) {
		t.Fatalf("hooks.json does not contain resolved binary path %q: %s", expected, hooks)
	}
}

func TestRunCLIDoesNotScanGlobalPathForIsolatedInstall(t *testing.T) {
	source := createFixtureSource(t)
	pathDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(pathDir, "aidd"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", pathDir)

	var stdout, stderr bytes.Buffer
	rc := RunCLI(context.Background(), []string{
		"--runtime", "agy",
		"--source", source,
		"--target", t.TempDir(),
		"--json",
	}, strings.NewReader(""), &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("RunCLI() = %d, stderr: %s", rc, stderr.String())
	}
	var report InstallReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("decode report: %v; stdout: %s", err, stdout.String())
	}
	if len(report.DuplicateBinaries) != 0 {
		t.Errorf("DuplicateBinaries = %v, want empty for isolated install", report.DuplicateBinaries)
	}
}
