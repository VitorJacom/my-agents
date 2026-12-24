package audit

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAuditOptInAndHistory(t *testing.T) {
	repo, cfg := t.TempDir(), t.TempDir()
	t.Setenv("MYA_CONFIG_DIR", cfg)
	t.Setenv("MYA_AUDIT", "")
	paths := []string{filepath.Join(repo, ".mya", DefaultLogFilename), filepath.Join(cfg, DefaultLogFilename)}
	entry := Entry{Event: "guard", Runtime: "agy", Decision: "allow"}
	Record(repo, nil, entry)
	for _, path := range paths {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected default audit log %s: %v", path, err)
		}
	}

	if err := os.WriteFile(filepath.Join(cfg, "config.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if st := ResolveStatus(repo, nil, nil); st.Enabled || st.Source != "default" {
		t.Fatalf("invalid config enabled audit: %+v", st)
	}
	if err := os.WriteFile(filepath.Join(cfg, "config.json"), []byte(`{"audit_enabled":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	Record(repo, nil, entry)
	entry.Runtime = "codex"
	Record(repo, boolPtr(false), entry)
	t.Setenv("MYA_AUDIT", "1")
	Record(repo, boolPtr(false), entry)
	t.Setenv("MYA_AUDIT", "0")
	Record(repo, boolPtr(true), entry)
	for _, path := range paths {
		entries, err := ReadEntries(path)
		if err != nil || len(entries) != 2 || entries[0].Runtime != "agy" || entries[1].Runtime != "codex" {
			t.Fatalf("unexpected audit history in %s: %+v, %v", path, entries, err)
		}
	}
}
