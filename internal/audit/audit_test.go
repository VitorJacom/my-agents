package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func boolPtr(v bool) *bool { return &v }

func TestResolveConfigDirPrecedence(t *testing.T) {
	t.Run("MYA_CONFIG_DIR wins", func(t *testing.T) {
		env := map[string]string{
			"MYA_CONFIG_DIR":  "/custom/mya",
			"XDG_CONFIG_HOME": "/xdg",
		}
		got := ResolveConfigDir(func(k string) string { return env[k] })
		if got != filepath.Clean("/custom/mya") {
			t.Fatalf("got %q, want /custom/mya", got)
		}
	})

	t.Run("XDG_CONFIG_HOME fallback", func(t *testing.T) {
		env := map[string]string{"XDG_CONFIG_HOME": "/xdg"}
		got := ResolveConfigDir(func(k string) string { return env[k] })
		want := filepath.Join("/xdg", "mya")
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("home fallback", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		got := ResolveConfigDir(func(string) string { return "" })
		want := filepath.Join(home, ".config", "mya")
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
}

func TestResolveStatusPrecedence(t *testing.T) {
	cfgDir := t.TempDir()
	repoDir := t.TempDir()
	envBase := func(k string) string {
		if k == "MYA_CONFIG_DIR" {
			return cfgDir
		}
		return ""
	}

	// 4. Default false
	st := ResolveStatus(repoDir, nil, envBase)
	if st.Enabled || st.Source != "default" {
		t.Fatalf("default: got enabled=%t source=%q, want false/default", st.Enabled, st.Source)
	}

	// 3. Global config.json overrides default
	if _, err := SetGlobalEnabled(false, envBase); err != nil {
		t.Fatalf("SetGlobalEnabled(false): %v", err)
	}
	st = ResolveStatus(repoDir, nil, envBase)
	if st.Enabled || st.Source != "global:config.json" {
		t.Fatalf("global: got enabled=%t source=%q, want false/global:config.json", st.Enabled, st.Source)
	}

	// 2. Repo .mya.json overrides global
	st = ResolveStatus(repoDir, boolPtr(true), envBase)
	if !st.Enabled || st.Source != "repo:.mya.json" {
		t.Fatalf("repo: got enabled=%t source=%q, want true/repo:.mya.json", st.Enabled, st.Source)
	}

	// 1. Env MYA_AUDIT overrides repo & global
	envOff := func(k string) string {
		if k == "MYA_CONFIG_DIR" {
			return cfgDir
		}
		if k == "MYA_AUDIT" {
			return "0"
		}
		return ""
	}
	st = ResolveStatus(repoDir, boolPtr(true), envOff)
	if st.Enabled || st.Source != "env:MYA_AUDIT" {
		t.Fatalf("env off: got enabled=%t source=%q, want false/env:MYA_AUDIT", st.Enabled, st.Source)
	}

	envOn := func(k string) string {
		if k == "MYA_CONFIG_DIR" {
			return cfgDir
		}
		if k == "MYA_AUDIT" {
			return "true"
		}
		return ""
	}
	st = ResolveStatus(repoDir, boolPtr(false), envOn)
	if !st.Enabled || st.Source != "env:MYA_AUDIT" {
		t.Fatalf("env on: got enabled=%t source=%q, want true/env:MYA_AUDIT", st.Enabled, st.Source)
	}
}

func TestLoadRepoAuditLog(t *testing.T) {
	if got := LoadRepoAuditLog(""); got != nil {
		t.Fatalf("empty root: got %v, want nil", got)
	}
	repo := t.TempDir()
	if got := LoadRepoAuditLog(repo); got != nil {
		t.Fatalf("missing .mya.json: got %v, want nil", got)
	}
	if err := os.WriteFile(filepath.Join(repo, ".mya.json"), []byte(`{bad`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := LoadRepoAuditLog(repo); got != nil {
		t.Fatalf("invalid json: got %v, want nil", got)
	}
	if err := os.WriteFile(filepath.Join(repo, ".mya.json"), []byte(`{"audit_log": false}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got := LoadRepoAuditLog(repo)
	if got == nil || *got {
		t.Fatalf("expected pointer to false, got %v", got)
	}
}

func TestRedactSecretsAndCapBytes(t *testing.T) {
	input := strings.Join([]string{
		"Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.abc.def",
		"aws=AKIAIOSFODNN7EXAMPLE",
		"gh=ghp_1234567890abcdefghijklmnop",
		"openai=sk-1234567890abcdefghijklmnop",
		"gcp=AIzaSyD1234567890abcdefghijklmnop",
		`{"api_key":"supersecretvalue","token":"tok123"}`,
		`password="supersecret"`,
		`TOKEN='abc123'`,
		`export API_KEY="my secret with spaces"`,
		"secret=xyz",
		"password=myplainpass",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA\n-----END RSA PRIVATE KEY-----",
	}, " ")

	redacted := RedactSecrets(input)
	for _, secret := range []string{
		"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
		"AKIAIOSFODNN7EXAMPLE",
		"ghp_1234567890abcdefghijklmnop",
		"sk-1234567890abcdefghijklmnop",
		"AIzaSyD1234567890abcdefghijklmnop",
		"supersecretvalue",
		"tok123",
		"supersecret",
		"abc123",
		"my secret with spaces",
		"xyz",
		"myplainpass",
		"MIIEpAIBAAKCAQEA",
	} {
		if strings.Contains(redacted, secret) {
			t.Errorf("secret %q leaked in redacted output: %s", secret, redacted)
		}
	}

	if got := CapBytes("short", 100); got != "short" {
		t.Fatalf("CapBytes short: got %q", got)
	}
	long := strings.Repeat("x", MaxFieldBytes+500)
	capped := CapBytes(long, MaxFieldBytes)
	if len(capped) != MaxFieldBytes || !strings.HasSuffix(capped, truncationSuffix) {
		t.Fatalf("CapBytes long: len=%d want=%d suffix=%q", len(capped), MaxFieldBytes, capped[len(capped)-14:])
	}
	tiny := CapBytes("abcdefghij", 5)
	if len(tiny) != 5 {
		t.Fatalf("CapBytes tiny: got %q", tiny)
	}

	// Multi-byte UTF-8 truncation must never split a rune mid-sequence.
	accented := "ação-é-ã-" + strings.Repeat("ç", 20)
	limit := len(truncationSuffix) + 3 // lands inside a 2-byte UTF-8 rune ("ç" at bytes 2..3)
	utf8Capped := CapBytes(accented, limit)
	if len(utf8Capped) > limit {
		t.Fatalf("CapBytes utf8 exceeded limit: len=%d limit=%d", len(utf8Capped), limit)
	}
	if !utf8.ValidString(utf8Capped) {
		t.Fatalf("CapBytes utf8 produced invalid UTF-8: %q", utf8Capped)
	}
	if !strings.HasSuffix(utf8Capped, truncationSuffix) {
		t.Fatalf("CapBytes utf8 missing suffix: %q", utf8Capped)
	}
	tinyUTF8 := CapBytes("çãé", 3)
	if len(tinyUTF8) > 3 || !utf8.ValidString(tinyUTF8) {
		t.Fatalf("CapBytes tiny utf8 invalid: %q (len=%d)", tinyUTF8, len(tinyUTF8))
	}
}

func TestRecordWritesBothLogsRedactsAndRotates(t *testing.T) {
	cfgDir := t.TempDir()
	repoDir := t.TempDir()
	t.Setenv("MYA_CONFIG_DIR", cfgDir)
	t.Setenv("MYA_AUDIT", "1")

	origMax := maxLogBytes
	maxLogBytes = DefaultMaxLogBytes
	defer func() { maxLogBytes = origMax }()

	Record(repoDir, nil, Entry{
		Event:      "guard",
		Runtime:    "codex",
		ToolName:   "Bash",
		Target:     "curl -H 'Authorization: Bearer secret12345' https://example.com",
		Decision:   "block",
		Category:   "safety",
		Rule:       "secret-exposure",
		Reason:     "api_key=abcdef123456",
		DurationMS: -5,
	})

	repoLog := filepath.Join(repoDir, ".mya", DefaultLogFilename)
	globalLog := filepath.Join(cfgDir, DefaultLogFilename)
	info, err := os.Stat(repoLog)
	if err != nil {
		t.Fatalf("stat repo log after first entry: %v", err)
	}
	// Set threshold just above entry #1 so entry #2 appends without rotating,
	// and entry #3 triggers rotation leaving both entry #1 and entry #2 in .jsonl.1.
	maxLogBytes = info.Size() + 1

	Record(repoDir, nil, Entry{
		Event:      "guard",
		Runtime:    "codex",
		ToolName:   "Bash",
		Target:     strings.Repeat("a", 500),
		Decision:   "allow",
		Category:   "safety",
		Rule:       "command-safety",
		DurationMS: 12,
	})
	// Third write triggers rotation because entry #1 + entry #2 exceed maxLogBytes.
	Record(repoDir, nil, Entry{
		Event:      "guard",
		Runtime:    "agy",
		ToolName:   "run_command",
		Target:     "go test ./...",
		Decision:   "allow",
		Category:   "safety",
		Rule:       "command-safety",
		DurationMS: 8,
	})

	for _, p := range []string{repoLog, globalLog} {
		if _, err := os.Stat(p + ".1"); err != nil {
			t.Fatalf("expected rotated log %s.1 to exist: %v", p, err)
		}
		entries, err := ReadEntries(p)
		if err != nil {
			t.Fatalf("ReadEntries(%s): %v", p, err)
		}
		if len(entries) != 1 || entries[0].Runtime != "agy" {
			t.Fatalf("expected 1 post-rotation entry in %s, got %+v", p, entries)
		}
		rotated, err := ReadEntries(p + ".1")
		if err != nil {
			t.Fatalf("ReadEntries(%s.1): %v", p, err)
		}
		if len(rotated) != 2 {
			t.Fatalf("expected 2 rotated entries in %s.1, got %d", p, len(rotated))
		}
		if strings.Contains(rotated[0].Target, "secret12345") || strings.Contains(rotated[0].Reason, "abcdef123456") {
			t.Fatalf("secrets leaked in log %s.1: %+v", p, rotated[0])
		}
		if rotated[0].DurationMS != 0 {
			t.Fatalf("expected negative duration clamped to 0, got %d", rotated[0].DurationMS)
		}
	}
}

func TestRecordFailSafeWhenDisabledOrBlocked(t *testing.T) {
	cfgDir := t.TempDir()
	repoDir := t.TempDir()
	t.Setenv("MYA_CONFIG_DIR", cfgDir)
	t.Setenv("MYA_AUDIT", "0")

	Record(repoDir, boolPtr(true), Entry{Event: "guard", Decision: "block", Rule: "x"})
	if _, err := os.Stat(filepath.Join(repoDir, ".mya", DefaultLogFilename)); err == nil {
		t.Fatal("expected no repo log write when MYA_AUDIT=0")
	}

	// Block log dir with a regular file; Record must silently swallow the error.
	t.Setenv("MYA_AUDIT", "1")
	blockingCfg := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockingCfg, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MYA_CONFIG_DIR", blockingCfg)
	Record(blockingCfg, nil, Entry{Event: "guard", Decision: "allow", Rule: "command-safety"})
}

func TestSummarizeAndHotspots(t *testing.T) {
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	// Empty
	empty := Summarize(nil, FilterOptions{})
	if empty.Total != 0 || empty.P50DurationMS != 0 || empty.P95DurationMS != 0 {
		t.Fatalf("unexpected empty summary: %+v", empty)
	}

	// Single entry
	single := Summarize([]Entry{{
		Timestamp:  base.Format(time.RFC3339Nano),
		Event:      "guard",
		Decision:   "allow",
		DurationMS: 42,
	}}, FilterOptions{})
	if single.Total != 1 || single.Allowed != 1 || single.P50DurationMS != 42 || single.P95DurationMS != 42 {
		t.Fatalf("unexpected single summary: %+v", single)
	}

	entries := []Entry{
		// Session/turn hotspot (2x workflow-command in same session/turn)
		{Timestamp: base.Format(time.RFC3339Nano), Event: "guard", Runtime: "codex", ToolName: "Bash", Decision: "block", Category: "workflow", Rule: "workflow-command", Reason: "disallowed", SessionID: "s1", TurnID: "t1", WorkflowID: "wf-1", Stage: "implement", DurationMS: 10},
		{Timestamp: base.Add(10 * time.Second).Format(time.RFC3339Nano), Event: "guard", Runtime: "codex", ToolName: "Bash", Decision: "block", Category: "workflow", Rule: "workflow-command", Reason: "disallowed", SessionID: "s1", TurnID: "t1", WorkflowID: "wf-1", Stage: "implement", DurationMS: 20},
		// 5-minute window hotspot (no session/turn)
		{Timestamp: base.Add(20 * time.Second).Format(time.RFC3339Nano), Event: "guard", Runtime: "agy", ToolName: "edit_file", Decision: "block", Category: "golden-rule", Rule: "golden-rule", Reason: "tampered", WorkflowID: "wf-1", Stage: "implement", DurationMS: 30},
		{Timestamp: base.Add(40 * time.Second).Format(time.RFC3339Nano), Event: "guard", Runtime: "agy", ToolName: "edit_file", Decision: "block", Category: "golden-rule", Rule: "golden-rule", Reason: "tampered", WorkflowID: "wf-1", Stage: "implement", DurationMS: 40},
		{Timestamp: base.Add(60 * time.Second).Format(time.RFC3339Nano), Event: "guard", Runtime: "agy", ToolName: "run_command", Decision: "allow", Category: "safety", Rule: "command-safety", WorkflowID: "wf-1", Stage: "verify", DurationMS: 50},
		{Timestamp: base.Add(70 * time.Second).Format(time.RFC3339Nano), Event: "gate", Runtime: "cli", Decision: "pass", Category: "gate", Rule: "contract-integration-gate", WorkflowID: "wf-1", Stage: "review", DurationMS: 100},
		{Timestamp: base.Add(80 * time.Second).Format(time.RFC3339Nano), Event: "workflow", Runtime: "cli", Decision: "fail", Category: "workflow", Rule: "workflow-approve", WorkflowID: "wf-2", Stage: "approve", DurationMS: 200},
		{Timestamp: base.Add(90 * time.Second).Format(time.RFC3339Nano), Event: "guard", Runtime: "codex", Decision: "pass-through", Category: "safety", Rule: "command-safety", WorkflowID: "wf-1", DurationMS: 5},
	}

	sum := Summarize(entries, FilterOptions{Now: base.Add(2 * time.Minute), Since: 5 * time.Minute})
	if sum.Total != 8 || sum.Allowed != 1 || sum.Blocked != 4 || sum.PassThrough != 1 || sum.Passed != 1 || sum.Failed != 1 {
		t.Fatalf("unexpected counts: %+v", sum)
	}
	if sum.BlockRate != 62.5 {
		t.Fatalf("BlockRate = %.1f, want 62.5", sum.BlockRate)
	}
	if sum.P50DurationMS != 30 || sum.P95DurationMS != 200 {
		t.Fatalf("unexpected percentiles: p50=%d p95=%d", sum.P50DurationMS, sum.P95DurationMS)
	}
	if len(sum.Hotspots) != 2 {
		t.Fatalf("expected 2 hotspots, got %+v", sum.Hotspots)
	}

	filtered := FilterEntries(entries, FilterOptions{Rule: "golden-rule", WorkflowID: "wf-1", Runtime: "agy", BlockedOnly: true})
	if len(filtered) != 2 {
		t.Fatalf("expected 2 filtered entries, got %d", len(filtered))
	}
}

func TestRunCLISubcommands(t *testing.T) {
	cfgDir := t.TempDir()
	repoDir := t.TempDir()
	t.Setenv("MYA_CONFIG_DIR", cfgDir)
	t.Setenv("MYA_AUDIT", "")
	ctx := context.Background()

	run := func(args ...string) (int, string, string) {
		t.Helper()
		var out, errBuf bytes.Buffer
		rc := RunCLI(ctx, args, nil, &out, &errBuf)
		return rc, out.String(), errBuf.String()
	}

	if rc, _, _ := run(); rc != 1 {
		t.Fatalf("missing subcommand: rc=%d, want 1", rc)
	}
	if rc, _, _ := run("unknown"); rc != 1 {
		t.Fatalf("unknown subcommand: rc=%d, want 1", rc)
	}

	if rc, out, errOut := run("off"); rc != 0 || !strings.Contains(out, "disabled") {
		t.Fatalf("off failed: rc=%d out=%q err=%q", rc, out, errOut)
	}
	if rc, out, errOut := run("status", "--repo", repoDir, "--json"); rc != 0 {
		t.Fatalf("status --json failed: rc=%d err=%q", rc, errOut)
	} else {
		var st Status
		if err := json.Unmarshal([]byte(out), &st); err != nil {
			t.Fatalf("invalid status json: %v", err)
		}
		if st.Enabled || st.Source != "global:config.json" {
			t.Fatalf("unexpected status: %+v", st)
		}
	}

	if rc, out, errOut := run("on"); rc != 0 || !strings.Contains(out, "enabled") {
		t.Fatalf("on failed: rc=%d out=%q err=%q", rc, out, errOut)
	}
	if rc, out, _ := run("status", "--repo", repoDir); rc != 0 || !strings.Contains(out, "Enabled: true") {
		t.Fatalf("status text failed: rc=%d out=%q", rc, out)
	}

	now := time.Now().UTC()
	Record(repoDir, nil, Entry{Timestamp: now.Add(-2 * time.Minute).Format(time.RFC3339Nano), Event: "guard", Runtime: "codex", ToolName: "Bash", Target: "git push --force", Decision: "block", Category: "safety", Rule: "git-force-push", Reason: "forbidden", SessionID: "s1", DurationMS: 7})
	Record(repoDir, nil, Entry{Timestamp: now.Add(-1 * time.Minute).Format(time.RFC3339Nano), Event: "guard", Runtime: "codex", ToolName: "Bash", Target: "git push --force", Decision: "block", Category: "safety", Rule: "git-force-push", Reason: "forbidden", SessionID: "s1", DurationMS: 9})
	Record(repoDir, nil, Entry{Timestamp: now.Format(time.RFC3339Nano), Event: "guard", Runtime: "agy", ToolName: "run_command", Target: "go test ./...", Decision: "allow", Category: "safety", Rule: "command-safety", DurationMS: 4})

	if rc, out, errOut := run("summary", "--repo", repoDir, "--since", "1h"); rc != 0 || !strings.Contains(out, "Friction Hotspots") {
		t.Fatalf("summary failed: rc=%d out=%q err=%q", rc, out, errOut)
	}
	if rc, out, _ := run("summary", "--repo", repoDir, "--json"); rc != 0 || !strings.Contains(out, `"block_rate"`) {
		t.Fatalf("summary --json failed: rc=%d out=%q", rc, out)
	}
	if rc, _, _ := run("summary", "--since", "bad"); rc != 1 {
		t.Fatalf("summary bad --since: rc=%d, want 1", rc)
	}

	if rc, out, _ := run("tail", "--repo", repoDir, "--n", "2", "--blocked"); rc != 0 || !strings.Contains(out, "git-force-push") {
		t.Fatalf("tail failed: rc=%d out=%q", rc, out)
	}
	if rc, out, _ := run("tail", "--repo", repoDir, "--n", "1", "--json"); rc != 0 || !strings.Contains(out, "command-safety") {
		t.Fatalf("tail --json failed: rc=%d out=%q", rc, out)
	}
	if rc, _, _ := run("tail", "--n", "0"); rc != 1 {
		t.Fatalf("tail --n 0: rc=%d, want 1", rc)
	}

	if rc, out, _ := run("export", "--repo", repoDir, "--format", "md", "--since", "1h"); rc != 0 || !strings.Contains(out, "# MYA Audit Report") {
		t.Fatalf("export md failed: rc=%d out=%q", rc, out)
	}
	if rc, out, _ := run("export", "--repo", repoDir, "--format", "json", "--blocked"); rc != 0 || !strings.Contains(out, "git-force-push") {
		t.Fatalf("export json failed: rc=%d out=%q", rc, out)
	}
	if rc, _, _ := run("export", "--repo", repoDir, "--format", "xml"); rc != 1 {
		t.Fatalf("export xml: rc=%d, want 1", rc)
	}
	if rc, _, _ := run("export", "--since", "bad"); rc != 1 {
		t.Fatalf("export bad --since: rc=%d, want 1", rc)
	}

	if rc, out, _ := run("clear", "--repo", repoDir); rc != 0 || !strings.Contains(out, "Cleared audit log") {
		t.Fatalf("clear failed: rc=%d out=%q", rc, out)
	}
	if entries, err := ReadEntries(filepath.Join(repoDir, ".mya", DefaultLogFilename)); err != nil || len(entries) != 0 {
		t.Fatalf("expected empty repo log after clear, got entries=%d err=%v", len(entries), err)
	}
}
