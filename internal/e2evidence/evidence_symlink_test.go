package e2evidence

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEvidenceRejectsSymlinkDirectories(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, repo, outside string)
	}{
		{
			name: ".aidd symlink",
			setup: func(t *testing.T, repo, outside string) {
				t.Helper()
				if err := os.Symlink(outside, filepath.Join(repo, ".aidd")); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			},
		},
		{
			name: "e2e symlink",
			setup: func(t *testing.T, repo, outside string) {
				t.Helper()
				if err := os.Mkdir(filepath.Join(repo, ".aidd"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(repo, ".aidd", "e2e")); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repo := newEvidenceRepo(t)
			outside := t.TempDir()
			test.setup(t, repo, outside)
			// A symlink replacing an ignored directory may not match the
			// directory-only .aidd/ ignore rule; keep it ignored like local state.
			writeFile(t, repo, filepath.Join(".git", "info", "exclude"), ".aidd\n")

			if _, err := Run(context.Background(), repo, RuntimeHooks, goodClients(), time.Now(), func() error { return nil }, func() error { return nil }); !errors.Is(err, ErrUnsafePath) {
				t.Fatalf("Run() error = %v, want ErrUnsafePath", err)
			}
			if _, err := Check(context.Background(), repo, RuntimeHooks); !errors.Is(err, ErrUnsafePath) {
				t.Fatalf("Check() error = %v, want ErrUnsafePath", err)
			}
			if _, err := os.Stat(filepath.Join(outside, "evidence.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("outside evidence file stat error = %v, want not exist", err)
			}
		})
	}
}

func TestEvidenceRejectsSymlinkRecordFile(t *testing.T) {
	repo := newEvidenceRepo(t)
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".aidd", "e2e"), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "sentinel.json")
	const sentinel = "outside evidence must stay unchanged\n"
	if err := os.WriteFile(target, []byte(sentinel), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, Path(repo)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if _, err := Run(context.Background(), repo, RuntimeHooks, goodClients(), time.Now(), func() error { return nil }, func() error { return nil }); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("Run() error = %v, want ErrUnsafePath", err)
	}
	if _, err := Check(context.Background(), repo, RuntimeHooks); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("Check() error = %v, want ErrUnsafePath", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != sentinel {
		t.Fatalf("outside target changed: got %q, want %q", got, sentinel)
	}
}
