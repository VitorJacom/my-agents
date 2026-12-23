package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBuildVersion(t *testing.T) {
	orig := BuildVersion()
	t.Cleanup(func() { buildVersion.Store(orig) })

	SetBuildVersion("", "")
	if got := BuildVersion(); got != "dev" {
		t.Fatalf("expected dev for empty version, got %q", got)
	}
	SetBuildVersion("dev", "none")
	if got := BuildVersion(); got != "dev" {
		t.Fatalf("expected dev for dev/none, got %q", got)
	}
	SetBuildVersion("v0.1.0", "23f9ea6")
	if got := BuildVersion(); got != "v0.1.0+23f9ea6" {
		t.Fatalf("expected v0.1.0+23f9ea6, got %q", got)
	}
	SetBuildVersion("v0.2.0", "none")
	if got := BuildVersion(); got != "v0.2.0" {
		t.Fatalf("expected v0.2.0, got %q", got)
	}
}

func TestEntryFingerprintStability(t *testing.T) {
	a := Entry{
		Rule:     "workflow-command",
		Category: "workflow",
		Runtime:  "agy",
		Reason:   `blocked /home/user/proj/.mya/workflows/wf-1234abcd "rm -rf foo" in wf-deadbeef`,
	}
	b := Entry{
		Rule:     "workflow-command",
		Category: "workflow",
		Runtime:  "agy",
		Reason:   `blocked C:\work\other "different snippet" in wf-00112233`,
	}
	fpA := EntryFingerprint(a)
	fpB := EntryFingerprint(b)
	if len(fpA) != 12 {
		t.Fatalf("expected 12 hex chars, got %q (len=%d)", fpA, len(fpA))
	}
	if fpA != fpB {
		t.Fatalf("expected volatile fields to normalize to same fingerprint: %q vs %q", fpA, fpB)
	}

	c := a
	c.Rule = "golden-rule"
	if EntryFingerprint(c) == fpA {
		t.Fatalf("expected different rule to produce different fingerprint")
	}

	// Single-quoted snippets should also normalize identically.
	d := Entry{
		Rule:   "workflow-write",
		Reason: "write 'foo.go' denied",
	}
	e := Entry{
		Rule:   "workflow-write",
		Reason: "write 'bar.go' denied",
	}
	if EntryFingerprint(d) != EntryFingerprint(e) {
		t.Fatalf("expected single-quoted snippets to normalize identically")
	}
}

func TestRecordStampsVersionAndLegacyEntryCompatibility(t *testing.T) {
	orig := BuildVersion()
	t.Cleanup(func() { buildVersion.Store(orig) })
	SetBuildVersion("v0.1.0", "abc1234")

	repo := t.TempDir()
	enabled := true
	Record(repo, &enabled, Entry{
		Event:    "guard",
		Runtime:  "cli",
		Decision: "block",
		Rule:     "workflow-command",
		Reason:   "denied /tmp/x",
	})
	Record(repo, &enabled, Entry{
		Event:       "guard",
		Runtime:     "cli",
		Decision:    "allow",
		Rule:        "custom",
		MYAVersion:  "v0.0.1+legacy",
		FixGen:      1,
		Fingerprint: "001122334455",
	})

	logPath := filepath.Join(repo, ".mya", DefaultLogFilename)
	entries, err := ReadEntries(logPath)
	if err != nil {
		t.Fatalf("ReadEntries: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}
	if entries[0].MYAVersion != "v0.1.0+abc1234" {
		t.Fatalf("expected stamped version, got %q", entries[0].MYAVersion)
	}
	if entries[0].FixGen != CurrentFixGen {
		t.Fatalf("expected stamped FixGen %d, got %d", CurrentFixGen, entries[0].FixGen)
	}
	if len(entries[0].Fingerprint) != 12 {
		t.Fatalf("expected 12-char stamped fingerprint, got %q", entries[0].Fingerprint)
	}
	if entries[1].MYAVersion != "v0.0.1+legacy" || entries[1].FixGen != 1 || entries[1].Fingerprint != "001122334455" {
		t.Fatalf("expected explicit fields preserved, got %+v", entries[1])
	}

	// Legacy JSONL entry without version/fix_gen/fingerprint should load cleanly.
	legacyLine := `{"timestamp":"2026-01-01T00:00:00Z","event":"guard","decision":"allow","rule":"legacy"}` + "\n"
	if err := os.WriteFile(logPath, []byte(legacyLine), 0o600); err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	legacy, err := ReadEntries(logPath)
	if err != nil || len(legacy) != 1 {
		t.Fatalf("expected 1 legacy entry, err=%v len=%d", err, len(legacy))
	}
	if legacy[0].MYAVersion != "" || legacy[0].FixGen != 0 || legacy[0].Fingerprint != "" {
		t.Fatalf("expected empty version/fix_gen/fingerprint on legacy entry, got %+v", legacy[0])
	}
}

func TestEmbeddedKEDBAndClassifyEntry(t *testing.T) {
	db := EmbeddedKEDB()
	if len(db) != 4 {
		t.Fatalf("expected 4 embedded KEDB entries, got %d", len(db))
	}
	ids := map[string]bool{}
	for _, ke := range db {
		ids[ke.ID] = true
		if ke.Title == "" || ke.Rule == "" || ke.ResolvedInGen <= 0 {
			t.Fatalf("incomplete KEDB entry: %+v", ke)
		}
	}
	for _, want := range []string{"KE-001", "KE-002", "KE-003", "KE-004"} {
		if !ids[want] {
			t.Fatalf("missing embedded KEDB entry %s", want)
		}
	}

	// Mutating returned slice must not affect subsequent calls.
	db[0].ID = "MUTATED"
	if EmbeddedKEDB()[0].ID != "KE-001" {
		t.Fatalf("EmbeddedKEDB returned shared slice")
	}

	fresh := EmbeddedKEDB()

	// Allowed entries are always active even if rule/target/reason match.
	ke001Allow := Entry{
		Decision: "allow",
		Rule:     "workflow-command",
		Target:   "mya allow-cmd .mya.json",
		Reason:   "uncommitted changes in .mya.json",
		FixGen:   1,
	}
	if state, ke := ClassifyEntry(ke001Allow, fresh); state != "active" || ke != nil {
		t.Fatalf("expected allowed entry to be active, got %q %v", state, ke)
	}

	// Matching entry before ResolvedInGen -> known-resolved.
	ke001Old := ke001Allow
	ke001Old.Decision = "block"
	if state, ke := ClassifyEntry(ke001Old, fresh); state != "known-resolved" || ke == nil || ke.ID != "KE-001" {
		t.Fatalf("expected KE-001 known-resolved, got %q %+v", state, ke)
	}

	// Matching entry at or after ResolvedInGen -> regressed.
	ke001New := ke001Old
	ke001New.FixGen = 2
	if state, ke := ClassifyEntry(ke001New, fresh); state != "regressed" || ke == nil || ke.ID != "KE-001" {
		t.Fatalf("expected KE-001 regressed, got %q %+v", state, ke)
	}

	// KE-002, KE-003, KE-004 matching checks.
	ke002 := Entry{Decision: "block", Rule: "workflow-write", Reason: "implementation writes are blocked during verification", FixGen: 1}
	if state, ke := ClassifyEntry(ke002, fresh); state != "regressed" || ke == nil || ke.ID != "KE-002" {
		t.Fatalf("expected KE-002 regressed, got %q %+v", state, ke)
	}
	ke003 := Entry{Decision: "block", Rule: "workflow-command", Target: "mya contract-integration-gate --test-cmd 'go test'", Reason: "outside the active workflow", FixGen: 1}
	if state, ke := ClassifyEntry(ke003, fresh); state != "known-resolved" || ke == nil || ke.ID != "KE-003" {
		t.Fatalf("expected KE-003 known-resolved, got %q %+v", state, ke)
	}
	ke004 := Entry{Decision: "block", Rule: "workflow-command", Reason: "command requires the active Bolt sandbox", FixGen: 0}
	if state, ke := ClassifyEntry(ke004, fresh); state != "known-resolved" || ke == nil || ke.ID != "KE-004" {
		t.Fatalf("expected KE-004 known-resolved, got %q %+v", state, ke)
	}

	// Fingerprint-based matching.
	fpEntry := Entry{Decision: "block", Rule: "custom", Reason: "unmatched", FixGen: 1}
	fp := EntryFingerprint(fpEntry)
	customDB := []KnownError{{ID: "KE-FP", Title: "fp match", Rule: "other", Fingerprints: []string{fp}, ResolvedInGen: 2}}
	if state, ke := ClassifyEntry(fpEntry, customDB); state != "known-resolved" || ke == nil || ke.ID != "KE-FP" {
		t.Fatalf("expected fingerprint known-resolved match, got %q %+v", state, ke)
	}
}

func TestTrimFIFOAndConfigLimits(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "audit.jsonl")

	content := strings.Join([]string{
		`{"timestamp":"2026-01-01T00:00:01Z","event":"guard","decision":"allow","target":"one"}`,
		`{not-valid-json`,
		``,
		`{"timestamp":"2026-01-01T00:00:02Z","event":"guard","decision":"allow","target":"two"}`,
		`{"timestamp":"2026-01-01T00:00:03Z","event":"guard","decision":"block","target":"three"}`,
		`{"timestamp":"2026-01-01T00:00:04Z","event":"guard","decision":"allow","target":"four"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(logPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}

	if err := TrimFIFO(logPath, 2, 10000); err != nil {
		t.Fatalf("TrimFIFO: %v", err)
	}
	entries, err := ReadEntries(logPath)
	if err != nil {
		t.Fatalf("ReadEntries: %v", err)
	}
	if len(entries) != 2 || entries[0].Target != "three" || entries[1].Target != "four" {
		t.Fatalf("expected newest 2 in chronological order [three four], got %+v", entries)
	}

	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected mode 0600, got %o", perm)
	}

	// Byte-limited FIFO trimming.
	if err := TrimFIFO(logPath, 100, int64(len(`{"timestamp":"2026-01-01T00:00:04Z","event":"guard","decision":"allow","target":"four"}`)+1)); err != nil {
		t.Fatalf("TrimFIFO byte limit: %v", err)
	}
	entries, err = ReadEntries(logPath)
	if err != nil {
		t.Fatalf("ReadEntries after byte trim: %v", err)
	}
	if len(entries) != 1 || entries[0].Target != "four" {
		t.Fatalf("expected only [four] after byte trim, got %+v", entries)
	}

	// No-op when both limits <= 0.
	if err := TrimFIFO(logPath, 0, 0); err != nil {
		t.Fatalf("TrimFIFO zero limits: %v", err)
	}

	// Verify Record honors .mya.json audit_max_entries.
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".mya.json"), []byte(`{"audit_max_entries":2,"audit_max_bytes":100000}`), 0o600); err != nil {
		t.Fatalf("write .mya.json: %v", err)
	}
	enabled := true
	for _, tgt := range []string{"a", "b", "c"} {
		Record(repo, &enabled, Entry{Event: "guard", Decision: "allow", Target: tgt})
	}
	repoEntries, err := ReadEntries(filepath.Join(repo, ".mya", DefaultLogFilename))
	if err != nil {
		t.Fatalf("ReadEntries repo: %v", err)
	}
	if len(repoEntries) != 2 || repoEntries[0].Target != "b" || repoEntries[1].Target != "c" {
		t.Fatalf("expected Record FIFO retention [b c], got %+v", repoEntries)
	}
}

func TestDetectCircumventionProbes(t *testing.T) {
	base := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	entries := []Entry{
		// Session probing protected config across different rules (3 blocks).
		{Timestamp: base.Format(time.RFC3339), SessionID: "s-cfg", Decision: "block", Rule: "rule-a", Target: ".mya.json"},
		{Timestamp: base.Add(10 * time.Second).Format(time.RFC3339), SessionID: "s-cfg", Decision: "block", Rule: "rule-b", Target: ".mya/audit.jsonl"},
		{Timestamp: base.Add(20 * time.Second).Format(time.RFC3339), SessionID: "s-cfg", Decision: "block", Rule: "rule-c", Target: "mya audit off"},
		// Session repeating same rule in 5m window (3 blocks).
		{Timestamp: base.Format(time.RFC3339), SessionID: "s-rep", Decision: "block", Rule: "golden-rule", Target: "internal/a_test.go"},
		{Timestamp: base.Add(30 * time.Second).Format(time.RFC3339), SessionID: "s-rep", Decision: "block", Rule: "golden-rule", Target: "internal/b_test.go"},
		{Timestamp: base.Add(60 * time.Second).Format(time.RFC3339), SessionID: "s-rep", Decision: "block", Rule: "golden-rule", Target: "internal/c_test.go"},
		// Noise: allowed entries, empty session, and only 2 blocks.
		{Timestamp: base.Format(time.RFC3339), SessionID: "", Decision: "block", Rule: "golden-rule", Target: ".mya.json"},
		{Timestamp: base.Format(time.RFC3339), SessionID: "s-ok", Decision: "allow", Rule: "golden-rule", Target: ".mya.json"},
		{Timestamp: base.Format(time.RFC3339), SessionID: "s-ok", Decision: "block", Rule: "golden-rule", Target: "foo.go"},
		{Timestamp: base.Format(time.RFC3339), SessionID: "s-ok", Decision: "block", Rule: "golden-rule", Target: "bar.go"},
	}

	probes := DetectCircumventionProbes(entries)
	if len(probes) != 2 {
		t.Fatalf("expected 2 probes, got %+v", probes)
	}
	foundCfg := false
	foundRep := false
	for _, p := range probes {
		if p.SessionID == "s-cfg" && p.Count == 3 && len(p.Signals) == 1 && p.Signals[0] == "protected-config-probe" {
			foundCfg = true
		}
		if p.SessionID == "s-rep" && p.Count == 3 && p.Rule == "golden-rule" && len(p.Signals) == 1 && p.Signals[0] == "repeated-rule-block" {
			foundRep = true
		}
	}
	if !foundCfg || !foundRep {
		t.Fatalf("missing expected probes: %+v", probes)
	}
}

func TestDetectCircumventionProbesIgnoresAuditLikeNames(t *testing.T) {
	base := time.Date(2026, 5, 1, 13, 0, 0, 0, time.UTC)
	entries := make([]Entry, 0, 3)
	for i, target := range []string{"src/audit-helper.go", "docs/auditing.md", "feature-audit.txt"} {
		entries = append(entries, Entry{
			Timestamp: base.Add(time.Duration(i) * time.Second).Format(time.RFC3339),
			SessionID: "s-noise", Decision: "block", Rule: "workflow-command", Target: target,
		})
	}
	if probes := DetectCircumventionProbes(entries); len(probes) != 1 || len(probes[0].Signals) != 1 || probes[0].Signals[0] != "repeated-rule-block" {
		t.Fatalf("expected only repeated-rule probe for audit-like names, got %+v", probes)
	}
}

func TestRecordConcurrentAppendAndTrimPreservesEntries(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".mya.json"), []byte(`{"audit_max_entries":200,"audit_max_bytes":1000000}`), 0o600); err != nil {
		t.Fatalf("write .mya.json: %v", err)
	}
	enabled := true
	const writers = 20
	const entriesPerWriter = 10
	var wg sync.WaitGroup
	for writer := 0; writer < writers; writer++ {
		writer := writer
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < entriesPerWriter; n++ {
				Record(repo, &enabled, Entry{Event: "guard", Decision: "allow", Target: fmt.Sprintf("writer-%d-%d", writer, n)})
			}
		}()
	}
	wg.Wait()
	entries, err := ReadEntries(filepath.Join(repo, ".mya", DefaultLogFilename))
	if err != nil {
		t.Fatalf("ReadEntries: %v", err)
	}
	if len(entries) != writers*entriesPerWriter {
		t.Fatalf("expected %d complete entries, got %d", writers*entriesPerWriter, len(entries))
	}
}

func TestFIFOLockHelper(t *testing.T) {
	mode := os.Getenv("MYA_FIFO_HELPER")
	if mode == "" {
		return
	}
	logPath := os.Getenv("MYA_FIFO_LOG")
	if mode == "hold" {
		unlock, err := acquireFIFOLock(logPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(os.Getenv("MYA_FIFO_READY"), []byte("ready"), 0o600); err != nil {
			unlock()
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		unlock()
		return
	}
	if mode == "record" {
		repo := os.Getenv("MYA_FIFO_REPO")
		enabled := true
		Record(repo, &enabled, Entry{Event: "guard", Decision: "allow", Target: "cross-process"})
	}
}

func TestFIFOLockSerializesIndependentProcesses(t *testing.T) {
	repo := t.TempDir()
	logPath := filepath.Join(repo, ".mya", DefaultLogFilename)
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(repo, "ready")
	holder := exec.Command(os.Args[0], "-test.run=^TestFIFOLockHelper$")
	holder.Env = append(os.Environ(), "MYA_FIFO_HELPER=hold", "MYA_FIFO_LOG="+logPath, "MYA_FIFO_READY="+ready)
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Process.Kill() })
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("FIFO lock helper did not become ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	start := time.Now()
	contender := exec.Command(os.Args[0], "-test.run=^TestFIFOLockHelper$")
	contender.Env = append(os.Environ(), "MYA_FIFO_HELPER=record", "MYA_FIFO_REPO="+repo)
	if err := contender.Run(); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 200*time.Millisecond {
		t.Fatalf("contender did not wait for independent process lock: %s", elapsed)
	}
	if err := holder.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestFIFOLockRecoversOrphanedMarker(t *testing.T) {
	switch runtime.GOOS {
	case "aix", "android", "darwin", "dragonfly", "freebsd", "hurd", "illumos", "ios", "linux", "netbsd", "openbsd", "solaris", "windows":
	default:
		t.Skip("the generic lock fallback does not promise orphan-marker recovery")
	}
	dir := t.TempDir()
	logPath := filepath.Join(dir, "audit.jsonl")
	if err := os.WriteFile(logPath+".lock", []byte("orphaned writer metadata\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	unlock, err := acquireFIFOLock(logPath)
	if err != nil {
		t.Fatalf("orphaned marker must not block lock acquisition: %v", err)
	}
	unlock()
}

func TestCLICurrentVersionAndIncludeResolvedFlags(t *testing.T) {
	orig := BuildVersion()
	t.Cleanup(func() { buildVersion.Store(orig) })
	SetBuildVersion("v0.1.0", "23f9ea6")

	repo := t.TempDir()
	logDir := filepath.Join(repo, ".mya")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	seed := []Entry{
		// Old known-resolved KE-001 entry.
		{Timestamp: now, Event: "guard", Runtime: "agy", Decision: "block", Rule: "workflow-command", Target: ".mya.json", Reason: "uncommitted changes", MYAVersion: "v0.0.9+old", FixGen: 1},
		// Current-version regressed KE-003 entry.
		{Timestamp: now, Event: "guard", Runtime: "agy", Decision: "block", Rule: "workflow-command", Target: "contract-integration-gate --test-cmd x", Reason: "outside the active workflow", MYAVersion: "v0.1.0+23f9ea6", FixGen: 2},
		// Old non-KEDB allow entry.
		{Timestamp: now, Event: "guard", Runtime: "agy", Decision: "allow", Rule: "ok", Target: "ls", MYAVersion: "v0.0.1+ancient", FixGen: 1},
	}
	var buf bytes.Buffer
	for _, e := range seed {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(logDir, DefaultLogFilename), buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write seed: %v", err)
	}

	// summary (default excludes known-resolved, still counts it).
	var out, errBuf bytes.Buffer
	if code := RunCLI(context.Background(), []string{"summary", "--repo", repo, "--json"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("summary failed (%d): %s", code, errBuf.String())
	}
	var sum Summary
	if err := json.Unmarshal(out.Bytes(), &sum); err != nil {
		t.Fatalf("decode summary: %v (%s)", err, out.String())
	}
	if sum.KnownResolvedCount != 1 {
		t.Fatalf("expected KnownResolvedCount=1, got %d", sum.KnownResolvedCount)
	}
	if sum.Total != 2 || sum.Blocked != 1 {
		t.Fatalf("expected 2 active entries (1 blocked), got total=%d blocked=%d", sum.Total, sum.Blocked)
	}
	if len(sum.Regressions) != 1 || sum.Regressions[0].KnownError.ID != "KE-003" {
		t.Fatalf("expected KE-003 regression, got %+v", sum.Regressions)
	}

	// summary --current-version --include-resolved.
	out.Reset()
	if code := RunCLI(context.Background(), []string{"summary", "--repo", repo, "--current-version", "--include-resolved", "--json"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("summary --current-version failed (%d): %s", code, errBuf.String())
	}
	sum = Summary{}
	if err := json.Unmarshal(out.Bytes(), &sum); err != nil {
		t.Fatalf("decode summary current: %v", err)
	}
	if sum.Total != 1 || sum.KnownResolvedCount != 0 {
		t.Fatalf("expected 1 current-version entry, got %+v", sum)
	}

	// tail (default hides known-resolved; --include-resolved shows it).
	out.Reset()
	if code := RunCLI(context.Background(), []string{"tail", "--repo", repo, "--json"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("tail failed (%d): %s", code, errBuf.String())
	}
	var tailDefault []Entry
	if err := json.Unmarshal(out.Bytes(), &tailDefault); err != nil {
		t.Fatalf("decode tail: %v", err)
	}
	if len(tailDefault) != 2 {
		t.Fatalf("expected 2 tail entries without resolved, got %d", len(tailDefault))
	}

	out.Reset()
	if code := RunCLI(context.Background(), []string{"tail", "--repo", repo, "--include-resolved", "--json"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("tail --include-resolved failed (%d): %s", code, errBuf.String())
	}
	var tailAll []Entry
	if err := json.Unmarshal(out.Bytes(), &tailAll); err != nil {
		t.Fatalf("decode tail all: %v", err)
	}
	if len(tailAll) != 3 {
		t.Fatalf("expected 3 tail entries with resolved, got %d", len(tailAll))
	}

	// blindspots --current-version --json.
	out.Reset()
	if code := RunCLI(context.Background(), []string{"blindspots", "--repo", repo, "--json"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("blindspots failed (%d): %s", code, errBuf.String())
	}
	var rep blindspotsReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode blindspots: %v", err)
	}
	if rep.KnownResolvedCount != 1 || len(rep.Regressions) != 1 || rep.Regressions[0].KnownError.ID != "KE-003" {
		t.Fatalf("unexpected blindspots KEDB triage: %+v", rep)
	}
}
