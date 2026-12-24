package installer

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallRejectsInvalidBinaryBeforeMutation(t *testing.T) {
	home, xdg, _ := setupIsolatedInstallEnv(t)
	codex := filepath.Join(home, "codex home")
	t.Setenv("CODEX_HOME", codex)
	agy, err := DefaultTargetDir("agy")
	if err != nil {
		t.Fatal(err)
	}
	hooks := filepath.Join(codex, "hooks.json")
	writeFixtureFile(t, hooks, sampleCodexHooks)
	duplicate := filepath.Join(home, "other", "mya")
	writeFixtureFile(t, duplicate, "duplicate")
	if err := os.Chmod(duplicate, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(duplicate))
	nonExecutable := filepath.Join(home, "non executable")
	writeFixtureFile(t, nonExecutable, "data")

	for name, path := range map[string]string{
		"empty": "",
		"whitespace": "  ",
		"missing": filepath.Join(home, "missing"),
		"directory": home,
		"non-executable": nonExecutable,
	} {
		t.Run(name, func(t *testing.T) {
			for _, flags := range [][]string{
				{"--runtime", "codex", "--target", codex, "--dry-run"},
				{"--runtime", "agy"},
				{"--dry-run"},
				{"--clean-duplicates"},
			} {
				var stderr bytes.Buffer
				args := append([]string{"--binary", path}, flags...)
				if code := RunCLI(context.Background(), args, nil, io.Discard, &stderr); code == 0 || !strings.Contains(stderr.String(), "--binary") {
					t.Fatalf("install %q returned %d, stderr %q", args, code, stderr.String())
				}
			}
			if got := readFileString(t, hooks); got != sampleCodexHooks {
				t.Fatal("invalid binary changed existing hooks")
			}
			if got := readFileString(t, duplicate); got != "duplicate" {
				t.Fatal("invalid binary changed duplicate executable")
			}
			for _, path := range []string{agy, filepath.Join(codex, "AGENTS.md"), filepath.Join(home, ".local"), xdg} {
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Fatalf("unexpected destination %q: %v", path, err)
				}
			}
		})
	}
}

func TestInstallAGYRejectsDirectoryAtBinaryDestination(t *testing.T) {
	target := t.TempDir()
	destination := filepath.Join(target, "bin", "mya")
	if err := os.MkdirAll(destination, 0o755); err != nil {
		t.Fatal(err)
	}
	opts := InstallOptions{
		Runtime: "agy", SourceFS: createFixtureMapFS(), TargetDir: target,
		BinaryPath: fixtureBinary(t), DryRun: true,
	}
	for _, dryRun := range []bool{true, false} {
		opts.DryRun = dryRun
		if _, err := Install(opts); err == nil {
			t.Fatalf("accepted directory at binary destination with dry-run=%v", dryRun)
		}
		entries, err := os.ReadDir(target)
		if err != nil || len(entries) != 1 || entries[0].Name() != "bin" {
			t.Fatalf("unexpected target contents with dry-run=%v: %v, %v", dryRun, entries, err)
		}
		if info, err := os.Stat(destination); err != nil || !info.IsDir() {
			t.Fatalf("changed binary directory with dry-run=%v: %v", dryRun, err)
		}
	}
}

func TestGlobalInstallPreflightsOverrideBeforeBinaryChanges(t *testing.T) {
	home, _, binary := setupIsolatedInstallEnv(t)
	codex := filepath.Join(home, ".codex")
	t.Setenv("CODEX_HOME", codex)
	writeFixtureFile(t, filepath.Join(codex, "AGENTS.override.md"), "Personal rules\n")
	config, err := InstallConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveInstallConfig(config, []string{"agy", "codex"}); err != nil {
		t.Fatal(err)
	}
	canonical := filepath.Join(home, ".local", "bin", "mya")
	duplicate := filepath.Join(home, "other", "mya")
	t.Setenv("PATH", strings.Join([]string{filepath.Dir(canonical), filepath.Dir(duplicate)}, string(os.PathListSeparator)))
	executables := map[string]string{canonical: "old canonical", duplicate: "duplicate"}
	for path, original := range executables {
		writeFixtureFile(t, path, original)
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	var stderr bytes.Buffer
	args := []string{"--binary", binary, "--clean-duplicates"}
	if code := RunCLI(context.Background(), args, nil, io.Discard, &stderr); code == 0 || !strings.Contains(stderr.String(), "AGENTS.override.md") {
		t.Fatalf("install returned %d, stderr %q", code, stderr.String())
	}
	for path, original := range executables {
		if got := readFileString(t, path); got != original {
			t.Fatalf("changed executable %q to %q", path, got)
		}
	}
	agy, err := DefaultTargetDir("agy")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(agy); !os.IsNotExist(err) {
		t.Fatalf("unexpected AGY destination: %v", err)
	}
}

func TestInstallAcceptsExecutableSymlinkWithSpaces(t *testing.T) {
	home, _, executable := setupIsolatedInstallEnv(t)
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex home"))
	link := filepath.Join(home, "linked mya")
	if err := os.Symlink(executable, link); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := RunCLI(context.Background(), []string{"--runtime", "codex", "--binary", link}, nil, io.Discard, &stderr); code != 0 {
		t.Fatalf("install returned %d, stderr %q", code, stderr.String())
	}
	canonical := filepath.Join(home, ".local", "bin", "mya")
	if got := readFileString(t, canonical); got != readFileString(t, executable) {
		t.Fatal("canonical binary differs from symlink target")
	}
}
