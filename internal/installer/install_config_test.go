package installer

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestInstallConfigPath(t *testing.T) {
	t.Run("uses_xdg_config_home_when_set", func(t *testing.T) {
		xdg := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", xdg)
		got, err := InstallConfigPath()
		if err != nil {
			t.Fatalf("InstallConfigPath() error = %v", err)
		}
		want := filepath.Join(xdg, "mya", "install.json")
		if got != want {
			t.Fatalf("InstallConfigPath() = %q, want %q", got, want)
		}
	})

	t.Run("falls_back_to_home_dot_config", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Setenv("HOME", home)
		got, err := InstallConfigPath()
		if err != nil {
			t.Fatalf("InstallConfigPath() error = %v", err)
		}
		want := filepath.Join(home, ".config", "mya", "install.json")
		if got != want {
			t.Fatalf("InstallConfigPath() = %q, want %q", got, want)
		}
	})
}

func TestLoadAndSaveInstallConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "mya", "install.json")

	if _, ok := LoadInstallConfig(cfgPath); ok {
		t.Fatal("LoadInstallConfig() expected ok=false for missing file")
	}

	if err := SaveInstallConfig(cfgPath, []string{" CODEX ", "unknown", "codex"}); err != nil {
		t.Fatalf("SaveInstallConfig() error = %v", err)
	}

	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat %q: %v", cfgPath, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("config file perm = %o, want 0600", perm)
	}

	cfg, ok := LoadInstallConfig(cfgPath)
	if !ok {
		t.Fatal("LoadInstallConfig() expected ok=true")
	}
	if !reflect.DeepEqual(cfg.Runtimes, []string{"codex"}) {
		t.Fatalf("LoadInstallConfig().Runtimes = %v, want [codex]", cfg.Runtimes)
	}

	// Merge with existing config and sort deterministically.
	if err := SaveInstallConfig(cfgPath, []string{"AGY", "codex"}); err != nil {
		t.Fatalf("SaveInstallConfig(merge) error = %v", err)
	}
	cfg, ok = LoadInstallConfig(cfgPath)
	if !ok {
		t.Fatal("LoadInstallConfig(after merge) expected ok=true")
	}
	if !reflect.DeepEqual(cfg.Runtimes, []string{"agy", "codex"}) {
		t.Fatalf("merged runtimes = %v, want [agy codex]", cfg.Runtimes)
	}

	// Corrupt JSON must return (InstallConfig{}, false) without panicking.
	if err := os.WriteFile(cfgPath, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("write corrupt config: %v", err)
	}
	if got, ok := LoadInstallConfig(cfgPath); ok || len(got.Runtimes) != 0 {
		t.Fatalf("LoadInstallConfig(corrupt) = (%+v, %v), want empty/false", got, ok)
	}
}

func TestDetectInstalledRuntimes(t *testing.T) {
	t.Run("neither", func(t *testing.T) {
		home := t.TempDir()
		if got := DetectInstalledRuntimes(home); len(got) != 0 {
			t.Fatalf("DetectInstalledRuntimes() = %v, want empty", got)
		}
	})

	t.Run("agy_only", func(t *testing.T) {
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, ".gemini"), 0o755); err != nil {
			t.Fatal(err)
		}
		got := DetectInstalledRuntimes(home)
		if !reflect.DeepEqual(got, []string{"agy"}) {
			t.Fatalf("DetectInstalledRuntimes() = %v, want [agy]", got)
		}
	})

	t.Run("codex_only", func(t *testing.T) {
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
			t.Fatal(err)
		}
		got := DetectInstalledRuntimes(home)
		if !reflect.DeepEqual(got, []string{"codex"}) {
			t.Fatalf("DetectInstalledRuntimes() = %v, want [codex]", got)
		}
	})

	t.Run("both", func(t *testing.T) {
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, ".gemini"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
			t.Fatal(err)
		}
		got := DetectInstalledRuntimes(home)
		if !reflect.DeepEqual(got, []string{"agy", "codex"}) {
			t.Fatalf("DetectInstalledRuntimes() = %v, want [agy codex]", got)
		}
	})
}

func setupIsolatedInstallEnv(t *testing.T) (home, xdg, fakeBin string) {
	t.Helper()
	home = t.TempDir()
	xdg = filepath.Join(home, "xdg-config")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("PATH", filepath.Join(home, ".local", "bin"))

	fakeBin = filepath.Join(t.TempDir(), "mya")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\necho mya\n"), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}

	prevFS := defaultSourceFS
	SetDefaultSourceFS(createFixtureMapFS())
	t.Cleanup(func() {
		SetDefaultSourceFS(prevFS)
	})
	return home, xdg, fakeBin
}

func TestRunCLI_InstallConfigAndAutoDetect(t *testing.T) {
	t.Run("persists_runtime_on_explicit_install_and_reuses_it", func(t *testing.T) {
		home, xdg, fakeBin := setupIsolatedInstallEnv(t)

		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--runtime", "codex", "--binary", fakeBin}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("RunCLI(--runtime codex) code = %d, stderr = %s", code, stderr.String())
		}

		cfgPath := filepath.Join(xdg, "mya", "install.json")
		cfg, ok := LoadInstallConfig(cfgPath)
		if !ok || !reflect.DeepEqual(cfg.Runtimes, []string{"codex"}) {
			t.Fatalf("persisted config = (%+v, %v), want [codex]", cfg, ok)
		}

		// Now run without --runtime; should update codex from persisted config.
		stdout.Reset()
		stderr.Reset()
		code = RunCLI(context.Background(), []string{"--binary", fakeBin}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("RunCLI(auto) code = %d, stderr = %s", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "PASS [install/codex]") {
			t.Fatalf("stdout = %q, want PASS [install/codex]", stdout.String())
		}
		if _, err := os.Stat(filepath.Join(home, ".codex", "hooks.json")); err != nil {
			t.Fatalf("expected codex hooks.json: %v", err)
		}
	})

	t.Run("dry_run_does_not_write_install_config", func(t *testing.T) {
		_, xdg, fakeBin := setupIsolatedInstallEnv(t)

		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--runtime", "codex", "--binary", fakeBin, "--dry-run"}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("RunCLI(--dry-run) code = %d, stderr = %s", code, stderr.String())
		}

		cfgPath := filepath.Join(xdg, "mya", "install.json")
		if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
			t.Fatalf("expected %q not to exist on --dry-run, stat err = %v", cfgPath, err)
		}
	})

	t.Run("auto_detect_agy_only", func(t *testing.T) {
		home, _, fakeBin := setupIsolatedInstallEnv(t)
		if err := os.MkdirAll(filepath.Join(home, ".gemini"), 0o755); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--binary", fakeBin}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("RunCLI(auto agy) code = %d, stderr = %s", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "PASS [install/agy]") {
			t.Fatalf("stdout = %q, want PASS [install/agy]", stdout.String())
		}
		if _, err := os.Stat(filepath.Join(home, ".gemini", "config", "plugins", "my-agents", "hooks.json")); err != nil {
			t.Fatalf("expected agy hooks.json: %v", err)
		}
	})

	t.Run("auto_detect_codex_only", func(t *testing.T) {
		home, _, fakeBin := setupIsolatedInstallEnv(t)
		if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--binary", fakeBin, "--json"}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("RunCLI(auto codex --json) code = %d, stderr = %s", code, stderr.String())
		}
		var rep InstallReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("unmarshal single InstallReport: %v (output=%q)", err, stdout.String())
		}
		if rep.Runtime != "codex" {
			t.Fatalf("report.Runtime = %q, want codex", rep.Runtime)
		}
	})

	t.Run("auto_detect_both_runtimes_json", func(t *testing.T) {
		home, _, fakeBin := setupIsolatedInstallEnv(t)
		if err := os.MkdirAll(filepath.Join(home, ".gemini"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--binary", fakeBin, "--json"}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("RunCLI(auto both --json) code = %d, stderr = %s", code, stderr.String())
		}
		var multi multiInstallReport
		if err := json.Unmarshal(stdout.Bytes(), &multi); err != nil {
			t.Fatalf("unmarshal multiInstallReport: %v (output=%q)", err, stdout.String())
		}
		if len(multi.Reports) != 2 {
			t.Fatalf("len(reports) = %d, want 2", len(multi.Reports))
		}
		if multi.Reports[0].Runtime != "agy" || multi.Reports[1].Runtime != "codex" {
			t.Fatalf("runtimes = [%s, %s], want [agy, codex]", multi.Reports[0].Runtime, multi.Reports[1].Runtime)
		}
	})

	t.Run("auto_detect_neither_exits_0_with_hint", func(t *testing.T) {
		home, _, fakeBin := setupIsolatedInstallEnv(t)

		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--binary", fakeBin}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("RunCLI(auto neither) code = %d, stderr = %s", code, stderr.String())
		}
		out := stdout.String()
		if !strings.Contains(out, "PASS [install]") || !strings.Contains(out, "mya install --runtime agy") || !strings.Contains(out, "mya install --runtime codex") {
			t.Fatalf("stdout = %q, want PASS [install] with runtime hints", out)
		}
		if _, err := os.Stat(filepath.Join(home, ".local", "bin", "mya")); err != nil {
			t.Fatalf("expected canonical binary to be installed: %v", err)
		}

		// Also verify --json with 0 runtimes.
		stdout.Reset()
		stderr.Reset()
		code = RunCLI(context.Background(), []string{"--binary", fakeBin, "--json"}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("RunCLI(auto neither --json) code = %d, stderr = %s", code, stderr.String())
		}
		var multi multiInstallReport
		if err := json.Unmarshal(stdout.Bytes(), &multi); err != nil {
			t.Fatalf("unmarshal zero-runtime json: %v (output=%q)", err, stdout.String())
		}
		if len(multi.Reports) != 0 {
			t.Fatalf("len(reports) = %d, want 0", len(multi.Reports))
		}
	})

	t.Run("corrupt_install_json_falls_back_to_auto_detect", func(t *testing.T) {
		home, xdg, fakeBin := setupIsolatedInstallEnv(t)
		cfgDir := filepath.Join(xdg, "mya")
		if err := os.MkdirAll(cfgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cfgDir, "install.json"), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--binary", fakeBin}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("RunCLI(corrupt fallback) code = %d, stderr = %s", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "PASS [install/codex]") {
			t.Fatalf("stdout = %q, want PASS [install/codex]", stdout.String())
		}
	})

	t.Run("custom_target_without_runtime_still_fails", func(t *testing.T) {
		_, _, fakeBin := setupIsolatedInstallEnv(t)

		var stdout, stderr bytes.Buffer
		code := RunCLI(context.Background(), []string{"--target", t.TempDir(), "--binary", fakeBin}, nil, &stdout, &stderr)
		if code == 0 {
			t.Fatal("RunCLI(--target without --runtime) expected non-zero exit code")
		}
		if !strings.Contains(stderr.String(), "FAIL [install]") {
			t.Fatalf("stderr = %q, want FAIL [install]", stderr.String())
		}
	})
}
