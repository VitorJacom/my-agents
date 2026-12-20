package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitProjectConfigDefaultsAndFlags(t *testing.T) {
	t.Run("default terminal mode and gitignore creation", func(t *testing.T) {
		dir := t.TempDir()
		res, err := InitProjectConfig(InitOptions{RepoDir: dir})
		if err != nil {
			t.Fatalf("InitProjectConfig failed: %v", err)
		}
		if res.ApprovalMode != "terminal" {
			t.Fatalf("expected approval_mode terminal, got %q", res.ApprovalMode)
		}
		if !res.GitignoreUpdated {
			t.Fatal("expected .gitignore to be updated")
		}

		cfg, found, err := LoadProjectConfig(dir)
		if err != nil || !found {
			t.Fatalf("expected valid .mya.json, found=%v err=%v", found, err)
		}
		if cfg.ApprovalMode != "terminal" {
			t.Fatalf("loaded approval_mode = %q, want terminal", cfg.ApprovalMode)
		}

		gi, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
		if err != nil {
			t.Fatalf("read .gitignore: %v", err)
		}
		if !strings.Contains(string(gi), ".mya/") {
			t.Fatalf(".gitignore missing .mya/: %q", string(gi))
		}
	})

	t.Run("fail-closed when config exists without force", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := InitProjectConfig(InitOptions{RepoDir: dir}); err != nil {
			t.Fatalf("initial init failed: %v", err)
		}
		if _, err := InitProjectConfig(InitOptions{RepoDir: dir}); err == nil {
			t.Fatal("expected error when .mya.json already exists without --force")
		}
	})

	t.Run("force overwrite with chat mode and idempotent gitignore", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := InitProjectConfig(InitOptions{RepoDir: dir}); err != nil {
			t.Fatalf("initial init failed: %v", err)
		}
		res, err := InitProjectConfig(InitOptions{RepoDir: dir, ChatApproval: true, Force: true})
		if err != nil {
			t.Fatalf("force init failed: %v", err)
		}
		if res.ApprovalMode != "chat" {
			t.Fatalf("expected approval_mode chat, got %q", res.ApprovalMode)
		}
		if res.GitignoreUpdated {
			t.Fatal("expected .gitignore not to be modified when .mya/ already present")
		}

		cfg, found, err := LoadProjectConfig(dir)
		if err != nil || !found || cfg.ApprovalMode != "chat" {
			t.Fatalf("unexpected loaded config: %+v found=%v err=%v", cfg, found, err)
		}
	})

	t.Run("skip gitignore flag", func(t *testing.T) {
		dir := t.TempDir()
		res, err := InitProjectConfig(InitOptions{RepoDir: dir, SkipGitignore: true})
		if err != nil {
			t.Fatalf("init with SkipGitignore failed: %v", err)
		}
		if res.GitignoreUpdated {
			t.Fatal("expected GitignoreUpdated=false")
		}
		if _, err := os.Stat(filepath.Join(dir, ".gitignore")); !os.IsNotExist(err) {
			t.Fatalf("expected .gitignore not to exist, err=%v", err)
		}
	})
}
