package installer

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCanonicalBinaryInstallSymlinkAndDuplicates(t *testing.T) {
	tmp := t.TempDir()
	srcBin := filepath.Join(tmp, "build", "mya")
	canonicalBin := filepath.Join(tmp, "home", ".local", "bin", "mya")
	runtimeLink := filepath.Join(tmp, "home", ".gemini", "config", "plugins", "my-agents", "bin", "mya")
	legacyGoBin := filepath.Join(tmp, "home", "go", "bin", "aidd")

	if err := os.MkdirAll(filepath.Dir(srcBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcBin, []byte("#!/bin/sh\necho mya\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(legacyGoBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyGoBin, []byte("#!/bin/sh\necho old\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	installed, err := InstallCanonicalBinary(srcBin, canonicalBin, false)
	if err != nil || !installed {
		t.Fatalf("InstallCanonicalBinary failed: installed=%v err=%v", installed, err)
	}

	// Idempotent when source == canonical
	installedAgain, err := InstallCanonicalBinary(canonicalBin, canonicalBin, false)
	if err != nil || installedAgain {
		t.Fatalf("expected no-op for same file, installed=%v err=%v", installedAgain, err)
	}

	// Runtime symlink points to canonical binary
	linked, err := EnsureRuntimeBinarySymlink(runtimeLink, canonicalBin, false)
	if err != nil || !linked {
		t.Fatalf("EnsureRuntimeBinarySymlink failed: linked=%v err=%v", linked, err)
	}
	target, err := os.Readlink(runtimeLink)
	if err != nil || target != canonicalBin {
		t.Fatalf("expected symlink to %q, got %q (err=%v)", canonicalBin, target, err)
	}

	// Duplicate detection ignores canonical binary and symlink to it, flags legacy ~/go/bin/aidd
	pathEnv := filepath.Dir(canonicalBin) + string(os.PathListSeparator) + filepath.Dir(runtimeLink)
	dups := FindDuplicateBinaries(canonicalBin, pathEnv, []string{filepath.Dir(legacyGoBin)})
	if len(dups) != 1 || dups[0] != legacyGoBin {
		t.Fatalf("expected [%s], got %v", legacyGoBin, dups)
	}

	removed := CleanDuplicateBinaries(dups, false)
	if len(removed) != 1 || removed[0] != legacyGoBin {
		t.Fatalf("expected removed [%s], got %v", legacyGoBin, removed)
	}
	if _, err := os.Stat(legacyGoBin); !os.IsNotExist(err) {
		t.Fatalf("expected legacy duplicate to be removed, err=%v", err)
	}
}

func TestIsEphemeralGoRunBinary(t *testing.T) {
	if !IsEphemeralGoRunBinary("/tmp/go-build12345/b001/exe/mya") {
		t.Fatal("expected go-build path to be ephemeral")
	}
	if IsEphemeralGoRunBinary("/home/vitor/.local/bin/mya") {
		t.Fatal("expected canonical path not to be ephemeral")
	}
}
