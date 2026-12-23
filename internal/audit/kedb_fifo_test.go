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
	if len(entries[0].Fingerprint) != 12 {
		t.Fatalf("expected 12-char stamped fingerprint, got %q", entries[0].Fingerprint)
	}
	if entries[1].MYAVersion != "v0.0.1+legacy" || entries[1].Fingerprint != "001122334455" {
		t.Fatalf("expected explicit fields preserved, got %+v", entries[1])
	}

	// Legacy JSONL entry without version/fingerprint should load cleanly.
	legacyLine := `{"timestamp":"2026-01-01T00:00:00Z","event":"guard","decision":"allow","rule":"legacy"}` + "\n"
	if err := os.WriteFile(logPath, []byte(legacyLine), 0o600); err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	legacy, err := ReadEntries(logPath)
	if err != nil || len(legacy) != 1 {
		t.Fatalf("expected 1 legacy entry, err=%v len=%d", err, len(legacy))
	}
	if legacy[0].MYAVersion != "" || legacy[0].Fingerprint != "" {
		t.Fatalf("expected empty version/fingerprint on legacy entry, got %+v", legacy[0])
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

func TestCLICurrentVersionFlag(t *testing.T) {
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
		{Timestamp: now, Event: "guard", Runtime: "agy", Decision: "block", Rule: "workflow-command", Target: ".mya.json", Reason: "uncommitted changes", MYAVersion: "v0.0.9+old"},
		{Timestamp: now, Event: "guard", Runtime: "agy", Decision: "block", Rule: "workflow-command", Target: "contract-integration-gate --test-cmd x", Reason: "outside the active workflow", MYAVersion: "v0.1.0+23f9ea6"},
		{Timestamp: now, Event: "guard", Runtime: "agy", Decision: "allow", Rule: "ok", Target: "ls", MYAVersion: "v0.0.1+ancient"},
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

	var out, errBuf bytes.Buffer
	if code := RunCLI(context.Background(), []string{"summary", "--repo", repo, "--json"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("summary failed (%d): %s", code, errBuf.String())
	}
	var sum Summary
	if err := json.Unmarshal(out.Bytes(), &sum); err != nil {
		t.Fatalf("decode summary: %v (%s)", err, out.String())
	}
	if sum.Total != 3 || sum.Blocked != 2 {
		t.Fatalf("expected 3 entries (2 blocked), got total=%d blocked=%d", sum.Total, sum.Blocked)
	}

	out.Reset()
	if code := RunCLI(context.Background(), []string{"summary", "--repo", repo, "--current-version", "--json"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("summary --current-version failed (%d): %s", code, errBuf.String())
	}
	sum = Summary{}
	if err := json.Unmarshal(out.Bytes(), &sum); err != nil {
		t.Fatalf("decode summary current: %v", err)
	}
	if sum.Total != 1 {
		t.Fatalf("expected 1 current-version entry, got %+v", sum)
	}

	out.Reset()
	if code := RunCLI(context.Background(), []string{"tail", "--repo", repo, "--json"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("tail failed (%d): %s", code, errBuf.String())
	}
	var tailAll []Entry
	if err := json.Unmarshal(out.Bytes(), &tailAll); err != nil {
		t.Fatalf("decode tail: %v", err)
	}
	if len(tailAll) != 3 {
		t.Fatalf("expected 3 tail entries, got %d", len(tailAll))
	}
}
