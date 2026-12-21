package audit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecordSkipsGlobalLogUnderGoTestWithoutConfigDir(t *testing.T) {
	xdgDir := t.TempDir()
	repoDir := t.TempDir()
	t.Setenv("MYA_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", xdgDir)
	t.Setenv("MYA_AUDIT", "1")

	Record(repoDir, nil, Entry{
		Event:    "guard",
		Decision: "allow",
		Rule:     "isolation-test",
	})

	globalLog := filepath.Join(xdgDir, "mya", DefaultLogFilename)
	if _, err := os.Stat(globalLog); !os.IsNotExist(err) {
		t.Fatalf("expected global log %s NOT to be written under go test without MYA_CONFIG_DIR, err=%v", globalLog, err)
	}

	repoLog := filepath.Join(repoDir, ".mya", DefaultLogFilename)
	if _, err := os.Stat(repoLog); err != nil {
		t.Fatalf("expected repo log %s to still be written, err=%v", repoLog, err)
	}

	// When MYA_CONFIG_DIR is explicitly set, Record must write both logs.
	cfgDir := t.TempDir()
	t.Setenv("MYA_CONFIG_DIR", cfgDir)
	Record(repoDir, nil, Entry{
		Event:    "guard",
		Decision: "allow",
		Rule:     "explicit-cfg-dir",
	})
	explicitGlobal := filepath.Join(cfgDir, DefaultLogFilename)
	if _, err := os.Stat(explicitGlobal); err != nil {
		t.Fatalf("expected explicit global log %s to be written, err=%v", explicitGlobal, err)
	}
}

func TestRedactSecretsPrefixedEnvVars(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		secret string
	}{
		{"double quoted prefixed password", `DB_PASSWORD="super secret value"`, "super secret value"},
		{"single quoted prefixed token", `GITHUB_TOKEN='tok123456'`, "tok123456"},
		{"unquoted prefixed api key", `APP_API_KEY=xyz999secret`, "xyz999secret"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactSecrets(tc.input)
			if strings.Contains(got, tc.secret) {
				t.Fatalf("RedactSecrets(%q) leaked secret %q -> %q", tc.input, tc.secret, got)
			}
			if !strings.Contains(got, "[REDACTED]") {
				t.Fatalf("RedactSecrets(%q) missing [REDACTED] marker -> %q", tc.input, got)
			}
		})
	}
}
