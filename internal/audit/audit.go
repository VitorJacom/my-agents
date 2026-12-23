package audit

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DefaultConfigFilename is the global audit configuration file name.
	DefaultConfigFilename = "config.json"
	// DefaultLogFilename is the JSONL audit log file name.
	DefaultLogFilename = "audit.jsonl"
	// MaxFieldBytes caps Target and Reason field lengths stored in each audit entry.
	MaxFieldBytes = 2048
	// DefaultMaxLogBytes is the rotation threshold (5 MiB) for audit.jsonl.
	DefaultMaxLogBytes = int64(5 * 1024 * 1024)

	defaultHotspotWindow = 5 * time.Minute
	truncationSuffix     = "...[truncated]"
)

// maxLogBytes is configurable by unit tests to verify rotation behavior.
var maxLogBytes = DefaultMaxLogBytes

// Config represents the global configuration file stored at <configDir>/config.json.
type Config struct {
	AuditEnabled *bool `json:"audit_enabled,omitempty"`
}

// Status reports effective audit enablement, precedence source, and log file metadata.
type Status struct {
	Enabled        bool   `json:"enabled"`
	Source         string `json:"source"`
	ConfigDir      string `json:"config_dir"`
	ConfigPath     string `json:"config_path"`
	GlobalLogPath  string `json:"global_log_path"`
	GlobalLogBytes int64  `json:"global_log_bytes"`
	RepoRoot       string `json:"repo_root,omitempty"`
	RepoLogPath    string `json:"repo_log_path,omitempty"`
	RepoLogBytes   int64  `json:"repo_log_bytes"`
}

// Entry represents a single deterministic decision record in audit.jsonl.
type Entry struct {
	Timestamp   string `json:"timestamp"`
	Event       string `json:"event"`             // guard | gate | workflow
	Runtime     string `json:"runtime,omitempty"` // agy | codex | cli
	Repo        string `json:"repo,omitempty"`
	CWD         string `json:"cwd,omitempty"`
	ToolName    string `json:"tool_name,omitempty"`
	Target      string `json:"target,omitempty"` // redacted & capped at 2 KiB
	Decision    string `json:"decision"`         // allow | block | pass-through | pass | fail
	Category    string `json:"category,omitempty"`
	Rule        string `json:"rule,omitempty"`
	Reason      string `json:"reason,omitempty"` // redacted & capped at 2 KiB
	WorkflowID  string `json:"workflow_id,omitempty"`
	Stage       string `json:"stage,omitempty"`
	BoltID      string `json:"bolt_id,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	TurnID      string `json:"turn_id,omitempty"`
	DurationMS  int64  `json:"duration_ms"`
	MYAVersion  string `json:"mya_version,omitempty"`
	FixGen      int    `json:"fix_gen,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// FilterOptions narrows entries included in summary, tail, and export queries.
type FilterOptions struct {
	Since              time.Duration
	Rule               string
	WorkflowID         string
	Runtime            string
	BlockedOnly        bool
	CurrentVersionOnly bool
	IncludeResolved    bool
	Now                time.Time
}

// CountItem aggregates total and blocked counts for a single dimension key.
type CountItem struct {
	Key     string `json:"key"`
	Total   int    `json:"total"`
	Blocked int    `json:"blocked"`
}

// FrictionHotspot flags repeated blocks for the same rule within a session/turn
// or short time window.
type FrictionHotspot struct {
	Rule         string `json:"rule"`
	Category     string `json:"category,omitempty"`
	Count        int    `json:"count"`
	SessionID    string `json:"session_id,omitempty"`
	TurnID       string `json:"turn_id,omitempty"`
	SampleTarget string `json:"sample_target,omitempty"`
	SampleReason string `json:"sample_reason,omitempty"`
}

// Summary contains aggregate metrics, latency percentiles, breakdowns, and friction hotspots.
type Summary struct {
	Total              int                  `json:"total"`
	Allowed            int                  `json:"allowed"`
	Blocked            int                  `json:"blocked"`
	PassThrough        int                  `json:"pass_through"`
	Passed             int                  `json:"passed"`
	Failed             int                  `json:"failed"`
	BlockRate          float64              `json:"block_rate"`
	P50DurationMS      int64                `json:"p50_duration_ms"`
	P95DurationMS      int64                `json:"p95_duration_ms"`
	ByCategory         []CountItem          `json:"by_category,omitempty"`
	ByRule             []CountItem          `json:"by_rule,omitempty"`
	ByStage            []CountItem          `json:"by_stage,omitempty"`
	ByRuntime          []CountItem          `json:"by_runtime,omitempty"`
	ByTool             []CountItem          `json:"by_tool,omitempty"`
	Hotspots           []FrictionHotspot    `json:"hotspots,omitempty"`
	Confusion          *confusionMatrix     `json:"confusion,omitempty"`
	KnownResolvedCount int                  `json:"known_resolved_count"`
	Regressions        []RegressionAlert    `json:"regressions,omitempty"`
	Probes             []CircumventionProbe `json:"probes,omitempty"`
}

func entryID(e Entry) string {
	raw := e.Timestamp + "|" + e.Event + "|" + e.Runtime + "|" + e.ToolName + "|" + e.Decision + "|" + e.Rule + "|" + e.Target
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:5])
}

var (
	pemBlockPattern       = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	bearerPattern         = regexp.MustCompile(`(?i)\b(Bearer\s+)[A-Za-z0-9._~+/=-]+`)
	awsKeyPattern         = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)
	providerKeyRe         = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]{16,}|github_pat_[A-Za-z0-9_]{20,}|sk-[A-Za-z0-9_-]{16,}|AIza[0-9A-Za-z_-]{20,})\b`)
	jsonSecretPattern     = regexp.MustCompile(`(?i)("(?:token|api[_-]?key|password|passwd|secret)"\s*:\s*")([^"]*)(")`)
	kvDoubleQuotedPattern = regexp.MustCompile(`(?i)(\b[A-Za-z0-9_]*?(?:token|api[_-]?key|password|passwd|secret)\s*[=:]\s*")([^"]*)(")`)
	kvSingleQuotedPattern = regexp.MustCompile(`(?i)(\b[A-Za-z0-9_]*?(?:token|api[_-]?key|password|passwd|secret)\s*[=:]\s*')([^']*)(')`)
	kvSecretPattern       = regexp.MustCompile(`(?i)(\b[A-Za-z0-9_]*?(?:token|api[_-]?key|password|passwd|secret)\s*[=:]\s*)([^\s"';,&]+)`)
)

// ResolveConfigDir resolves the global mya configuration directory in order:
// 1. MYA_CONFIG_DIR
// 2. $XDG_CONFIG_HOME/mya
// 3. <home>/.config/mya
func ResolveConfigDir(envLookup func(string) string) string {
	dir, _ := resolveConfigDir(envLookup)
	return dir
}

func resolveConfigDir(envLookup func(string) string) (string, bool) {
	if envLookup == nil {
		envLookup = os.Getenv
	}
	if dir := strings.TrimSpace(envLookup("MYA_CONFIG_DIR")); dir != "" {
		return filepath.Clean(dir), true
	}
	if xdg := strings.TrimSpace(envLookup("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(filepath.Clean(xdg), "mya"), false
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".config", "mya"), false
	}
	return filepath.Join(os.TempDir(), "mya-config"), false
}

// LoadRepoAuditLog reads the optional audit_log boolean from <repoRoot>/.mya.json
// without introducing a package dependency on guard.
func LoadRepoAuditLog(repoRoot string) *bool {
	repoRoot = strings.TrimSpace(repoRoot)
	if repoRoot == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(repoRoot, ".mya.json"))
	if err != nil {
		return nil
	}
	var payload struct {
		AuditLog *bool `json:"audit_log,omitempty"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	return payload.AuditLog
}

func loadGlobalConfig(configPath string) (Config, bool) {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return Config{}, false
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Config{}, false
	}
	return cfg, true
}

func parseBoolEnv(val string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "1", "true":
		return true, true
	case "0", "false":
		return false, true
	default:
		return false, false
	}
}

func fileSize(path string) int64 {
	if strings.TrimSpace(path) == "" {
		return 0
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return 0
	}
	return info.Size()
}

// ResolveStatus computes the effective audit enablement according to precedence:
// 1. MYA_AUDIT env ("1"/"true" or "0"/"false")
// 2. repoAuditLog from .mya.json "audit_log"
// 3. global <configDir>/config.json "audit_enabled"
// 4. default true
func ResolveStatus(repoRoot string, repoAuditLog *bool, envLookup func(string) string) Status {
	if envLookup == nil {
		envLookup = os.Getenv
	}
	cfgDir := ResolveConfigDir(envLookup)
	cfgPath := filepath.Join(cfgDir, DefaultConfigFilename)
	globalLogPath := filepath.Join(cfgDir, DefaultLogFilename)

	st := Status{
		Enabled:        true,
		Source:         "default",
		ConfigDir:      cfgDir,
		ConfigPath:     cfgPath,
		GlobalLogPath:  globalLogPath,
		GlobalLogBytes: fileSize(globalLogPath),
	}

	if trimmedRepo := strings.TrimSpace(repoRoot); trimmedRepo != "" {
		st.RepoRoot = filepath.Clean(trimmedRepo)
		st.RepoLogPath = filepath.Join(st.RepoRoot, ".mya", DefaultLogFilename)
		st.RepoLogBytes = fileSize(st.RepoLogPath)
	}

	if enabled, ok := parseBoolEnv(envLookup("MYA_AUDIT")); ok {
		st.Enabled = enabled
		st.Source = "env:MYA_AUDIT"
		return st
	}
	if repoAuditLog != nil {
		st.Enabled = *repoAuditLog
		st.Source = "repo:.mya.json"
		return st
	}
	if cfg, ok := loadGlobalConfig(cfgPath); ok && cfg.AuditEnabled != nil {
		st.Enabled = *cfg.AuditEnabled
		st.Source = "global:config.json"
		return st
	}
	return st
}

// SetGlobalEnabled writes {"audit_enabled": enabled} to <configDir>/config.json
// with mode 0o600 inside a 0o700 directory.
func SetGlobalEnabled(enabled bool, envLookup func(string) string) (string, error) {
	cfgDir := ResolveConfigDir(envLookup)
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return "", fmt.Errorf("audit: create config dir: %w", err)
	}
	cfgPath := filepath.Join(cfgDir, DefaultConfigFilename)
	cfg := Config{AuditEnabled: &enabled}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", fmt.Errorf("audit: encode config: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
		return "", fmt.Errorf("audit: write config: %w", err)
	}
	return cfgPath, nil
}

// RedactSecrets masks common sensitive tokens, keys, PEM blocks, and credentials.
func RedactSecrets(s string) string {
	if s == "" {
		return ""
	}
	out := pemBlockPattern.ReplaceAllString(s, "[REDACTED_PEM_KEY]")
	out = bearerPattern.ReplaceAllString(out, "${1}[REDACTED]")
	out = awsKeyPattern.ReplaceAllString(out, "[REDACTED_AWS_KEY]")
	out = providerKeyRe.ReplaceAllString(out, "[REDACTED_TOKEN]")
	out = jsonSecretPattern.ReplaceAllString(out, "${1}[REDACTED]${3}")
	out = kvDoubleQuotedPattern.ReplaceAllString(out, "${1}[REDACTED]${3}")
	out = kvSingleQuotedPattern.ReplaceAllString(out, "${1}[REDACTED]${3}")
	out = kvSecretPattern.ReplaceAllString(out, "${1}[REDACTED]")
	return out
}

// CapBytes caps s to at most maxBytes bytes, preserving valid UTF-8 rune boundaries
// and appending a truncation marker when possible.
func CapBytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	if maxBytes <= len(truncationSuffix) {
		return truncateUTF8(s, maxBytes)
	}
	return truncateUTF8(s, maxBytes-len(truncationSuffix)) + truncationSuffix
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// Record appends a redacted, size-capped audit entry to both the repository log
// (<repoRoot>/.mya/audit.jsonl) and the global log (<configDir>/audit.jsonl).
// It is strictly fail-safe and never returns errors or prints to stdout/stderr.
func Record(repoRoot string, repoAuditLog *bool, entry Entry) {
	st := ResolveStatus(repoRoot, repoAuditLog, os.Getenv)
	if !st.Enabled {
		return
	}

	if strings.TrimSpace(entry.Timestamp) == "" {
		entry.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if strings.TrimSpace(entry.Repo) == "" && st.RepoRoot != "" {
		entry.Repo = st.RepoRoot
	}
	if entry.DurationMS < 0 {
		entry.DurationMS = 0
	}
	entry.Target = CapBytes(RedactSecrets(entry.Target), MaxFieldBytes)
	entry.Reason = CapBytes(RedactSecrets(entry.Reason), MaxFieldBytes)
	if strings.TrimSpace(entry.MYAVersion) == "" {
		entry.MYAVersion = BuildVersion()
	}
	if entry.FixGen == 0 {
		entry.FixGen = CurrentFixGen
	}
	if strings.TrimSpace(entry.Fingerprint) == "" {
		entry.Fingerprint = EntryFingerprint(entry)
	}

	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	line = append(line, '\n')

	maxEntries, maxBytes, fifoConfigured := loadRepoFIFOLimits(repoRoot)
	var repoLogAbs string
	if st.RepoLogPath != "" {
		repoLogAbs = filepath.Clean(st.RepoLogPath)
		if abs, err := filepath.Abs(repoLogAbs); err == nil {
			repoLogAbs = abs
		}
	}

	seen := map[string]struct{}{}
	appendTarget := func(p string) {
		if strings.TrimSpace(p) == "" {
			return
		}
		clean := filepath.Clean(p)
		if abs, err := filepath.Abs(clean); err == nil {
			clean = abs
		}
		if _, dup := seen[clean]; dup {
			return
		}
		seen[clean] = struct{}{}
		_ = withFIFOLock(clean, func() error {
			appendJSONLine(clean, line)
			if maxLogBytes == DefaultMaxLogBytes {
				if clean == repoLogAbs && fifoConfigured {
					return trimFIFO(clean, maxEntries, maxBytes)
				}
				if fileSize(clean) > DefaultFIFOMaxBytes {
					return trimFIFO(clean, DefaultMaxLogEntries, DefaultFIFOMaxBytes)
				}
			}
			return nil
		})
	}

	fifoMu.Lock()
	defer fifoMu.Unlock()
	if st.RepoLogPath != "" {
		appendTarget(st.RepoLogPath)
	}
	if !skipGlobalLogForGoTest(os.Getenv) {
		appendTarget(st.GlobalLogPath)
	}
}

func skipGlobalLogForGoTest(envLookup func(string) string) bool {
	_, explicit := resolveConfigDir(envLookup)
	return flag.Lookup("test.v") != nil && !explicit
}

func appendJSONLine(logPath string, line []byte) {
	dir := filepath.Dir(logPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	if info, err := os.Stat(logPath); err == nil && !info.IsDir() && info.Size() >= maxLogBytes {
		_ = os.Rename(logPath, logPath+".1")
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = f.Write(line)
}

// ReadEntries reads all valid JSONL Entry records from logPath.
// Missing files return (nil, nil).
func ReadEntries(logPath string) ([]Entry, error) {
	if strings.TrimSpace(logPath) == "" {
		return nil, nil
	}
	f, err := os.Open(logPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("audit: open log %s: %w", logPath, err)
	}
	defer func() { _ = f.Close() }()

	var entries []Entry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(line, &e); err != nil {
			continue
		}
		entries = append(entries, e)
	}
	if err := scanner.Err(); err != nil {
		return entries, fmt.Errorf("audit: scan log %s: %w", logPath, err)
	}
	return entries, nil
}

func isBlockedDecision(decision string) bool {
	switch strings.ToLower(strings.TrimSpace(decision)) {
	case "block", "fail", "deny":
		return true
	default:
		return false
	}
}

func filterBase(entries []Entry, opts FilterOptions) []Entry {
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var cutoff time.Time
	if opts.Since > 0 {
		cutoff = now.Add(-opts.Since)
	}
	ruleFilter := strings.ToLower(strings.TrimSpace(opts.Rule))
	wfFilter := strings.TrimSpace(opts.WorkflowID)
	rtFilter := strings.ToLower(strings.TrimSpace(opts.Runtime))
	currentVer := BuildVersion()

	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if opts.CurrentVersionOnly && e.MYAVersion != currentVer && e.FixGen != CurrentFixGen {
			continue
		}
		if !cutoff.IsZero() {
			ts, err := time.Parse(time.RFC3339Nano, e.Timestamp)
			if err != nil {
				ts, err = time.Parse(time.RFC3339, e.Timestamp)
			}
			if err != nil || ts.Before(cutoff) {
				continue
			}
		}
		if ruleFilter != "" && !strings.EqualFold(strings.TrimSpace(e.Rule), ruleFilter) {
			continue
		}
		if wfFilter != "" && strings.TrimSpace(e.WorkflowID) != wfFilter {
			continue
		}
		if rtFilter != "" && !strings.EqualFold(strings.TrimSpace(e.Runtime), rtFilter) {
			continue
		}
		if opts.BlockedOnly && !isBlockedDecision(e.Decision) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// FilterEntries returns entries matching opts.
func FilterEntries(entries []Entry, opts FilterOptions) []Entry {
	base := filterBase(entries, opts)
	if opts.IncludeResolved {
		return base
	}
	kedb := EmbeddedKEDB()
	out := make([]Entry, 0, len(base))
	for _, e := range base {
		if state, _ := ClassifyEntry(e, kedb); state == kedbStatusResolved {
			continue
		}
		out = append(out, e)
	}
	return out
}

// Summarize computes counts, block rate, latency percentiles, dimensional breakdowns,
// and retry-loop friction hotspots over the filtered entries.
func Summarize(entries []Entry, opts FilterOptions) Summary {
	base := filterBase(entries, opts)
	kedb := EmbeddedKEDB()
	knownResolved, regressions, active := collectRegressions(base, kedb)
	filtered := active
	if opts.IncludeResolved {
		filtered = base
	}

	var s Summary
	s.KnownResolvedCount = knownResolved
	s.Regressions = regressions
	s.Total = len(filtered)
	if s.Total == 0 {
		return s
	}

	durations := make([]int64, 0, s.Total)
	byCategory := map[string]*CountItem{}
	byRule := map[string]*CountItem{}
	byStage := map[string]*CountItem{}
	byRuntime := map[string]*CountItem{}
	byTool := map[string]*CountItem{}

	bump := func(m map[string]*CountItem, key string, blocked bool) {
		k := strings.TrimSpace(key)
		if k == "" {
			return
		}
		item := m[k]
		if item == nil {
			item = &CountItem{Key: k}
			m[k] = item
		}
		item.Total++
		if blocked {
			item.Blocked++
		}
	}

	var blockedEntries []Entry
	for _, e := range filtered {
		blocked := isBlockedDecision(e.Decision)
		switch strings.ToLower(strings.TrimSpace(e.Decision)) {
		case "allow":
			s.Allowed++
		case "block", "deny":
			s.Blocked++
		case "pass-through":
			s.PassThrough++
		case "pass":
			s.Passed++
		case "fail":
			s.Failed++
		}
		if blocked {
			blockedEntries = append(blockedEntries, e)
		}
		durations = append(durations, e.DurationMS)
		bump(byCategory, e.Category, blocked)
		bump(byRule, e.Rule, blocked)
		bump(byStage, e.Stage, blocked)
		bump(byRuntime, e.Runtime, blocked)
		bump(byTool, e.ToolName, blocked)
	}

	totalBlocks := s.Blocked + s.Failed
	s.BlockRate = math.Round((float64(totalBlocks)/float64(s.Total))*1000) / 10

	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	s.P50DurationMS = nearestRankPercentile(durations, 50)
	s.P95DurationMS = nearestRankPercentile(durations, 95)

	s.ByCategory = sortedCountItems(byCategory)
	s.ByRule = sortedCountItems(byRule)
	s.ByStage = sortedCountItems(byStage)
	s.ByRuntime = sortedCountItems(byRuntime)
	s.ByTool = sortedCountItems(byTool)
	s.Hotspots = detectHotspots(blockedEntries)
	s.Probes = DetectCircumventionProbes(filtered)
	return s
}

func nearestRankPercentile(sorted []int64, pct int) int64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return sorted[0]
	}
	rank := int(math.Ceil(float64(pct) / 100.0 * float64(n)))
	if rank < 1 {
		rank = 1
	}
	if rank > n {
		rank = n
	}
	return sorted[rank-1]
}

func sortedCountItems(m map[string]*CountItem) []CountItem {
	if len(m) == 0 {
		return nil
	}
	items := make([]CountItem, 0, len(m))
	for _, v := range m {
		items = append(items, *v)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Blocked != items[j].Blocked {
			return items[i].Blocked > items[j].Blocked
		}
		if items[i].Total != items[j].Total {
			return items[i].Total > items[j].Total
		}
		return items[i].Key < items[j].Key
	})
	return items
}

func detectHotspots(blocked []Entry) []FrictionHotspot {
	if len(blocked) < 2 {
		return nil
	}
	type bucketKey struct {
		rule      string
		sessionID string
		turnID    string
		windowKey int64
	}
	groups := map[bucketKey]*FrictionHotspot{}
	for _, e := range blocked {
		rule := strings.TrimSpace(e.Rule)
		if rule == "" {
			rule = "unknown"
		}
		sess := strings.TrimSpace(e.SessionID)
		turn := strings.TrimSpace(e.TurnID)
		var win int64
		if sess == "" && turn == "" {
			if ts, err := parseTimestamp(e.Timestamp); err == nil {
				win = ts.Unix() / int64(defaultHotspotWindow.Seconds())
			}
		}
		k := bucketKey{rule: rule, sessionID: sess, turnID: turn, windowKey: win}
		h := groups[k]
		if h == nil {
			h = &FrictionHotspot{
				Rule:         rule,
				Category:     e.Category,
				SessionID:    sess,
				TurnID:       turn,
				SampleTarget: e.Target,
				SampleReason: e.Reason,
			}
			groups[k] = h
		}
		h.Count++
	}

	var hotspots []FrictionHotspot
	for _, h := range groups {
		if h.Count >= 2 {
			hotspots = append(hotspots, *h)
		}
	}
	sort.Slice(hotspots, func(i, j int) bool {
		if hotspots[i].Count != hotspots[j].Count {
			return hotspots[i].Count > hotspots[j].Count
		}
		if hotspots[i].Rule != hotspots[j].Rule {
			return hotspots[i].Rule < hotspots[j].Rule
		}
		return hotspots[i].SessionID < hotspots[j].SessionID
	})
	return hotspots
}

func parseTimestamp(raw string) (time.Time, error) {
	ts, err := time.Parse(time.RFC3339Nano, raw)
	if err == nil {
		return ts, nil
	}
	return time.Parse(time.RFC3339, raw)
}

// FormatSummaryText renders a concise terminal-readable audit summary.
func FormatSummaryText(s Summary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Audit Summary\n")
	fmt.Fprintf(&b, "Total: %d | Allow: %d | Block: %d | Pass-Through: %d | Pass: %d | Fail: %d | Block Rate: %.1f%%\n",
		s.Total, s.Allowed, s.Blocked, s.PassThrough, s.Passed, s.Failed, s.BlockRate)
	fmt.Fprintf(&b, "Latency: p50=%dms p95=%dms\n", s.P50DurationMS, s.P95DurationMS)

	if len(s.ByRule) > 0 {
		fmt.Fprintf(&b, "\nTop Rules:\n")
		limit := len(s.ByRule)
		if limit > 10 {
			limit = 10
		}
		for _, item := range s.ByRule[:limit] {
			fmt.Fprintf(&b, "  - %s: blocked=%d total=%d\n", item.Key, item.Blocked, item.Total)
		}
	}

	if len(s.Hotspots) > 0 {
		fmt.Fprintf(&b, "\nFriction Hotspots:\n")
		for _, h := range s.Hotspots {
			ctxLabel := "5m-window"
			if h.SessionID != "" || h.TurnID != "" {
				ctxLabel = strings.TrimSpace(h.SessionID + " " + h.TurnID)
			}
			fmt.Fprintf(&b, "  - %s (%dx, %s): %s\n", h.Rule, h.Count, ctxLabel, h.SampleReason)
		}
	}

	if s.KnownResolvedCount > 0 {
		fmt.Fprintf(&b, "\nKnown-Resolved Hidden: %d\n", s.KnownResolvedCount)
	}

	if len(s.Regressions) > 0 {
		fmt.Fprintf(&b, "\nRegressions:\n")
		for _, r := range s.Regressions {
			fmt.Fprintf(&b, "  - %s (%dx, resolved in gen %d): %s\n",
				r.KnownError.ID, r.Count, r.KnownError.ResolvedInGen, r.KnownError.Title)
		}
	}

	if len(s.Probes) > 0 {
		fmt.Fprintf(&b, "\nCircumvention Probes:\n")
		for _, p := range s.Probes {
			fmt.Fprintf(&b, "  - session=%s rule=%s (%dx) signals=%s target=%s\n",
				p.SessionID, p.Rule, p.Count, strings.Join(p.Signals, ","), p.SampleTarget)
		}
	}

	if s.Confusion != nil {
		cm := s.Confusion
		fmt.Fprintf(&b, "\nConfusion Matrix:\n")
		fmt.Fprintf(&b, "  Labeled: %d | TP: %d | FP: %d | TN: %d | FN: %d\n", cm.Labeled, cm.TP, cm.FP, cm.TN, cm.FN)
		fmt.Fprintf(&b, "  Precision: %s | Recall: %s | FPR: %s | FNR: %s\n",
			formatRate(cm.Precision), formatRate(cm.Recall), formatRate(cm.FPR), formatRate(cm.FNR))
	}
	return b.String()
}

// FormatMarkdownReport renders a Markdown report with overview, latency, top blocked rules,
// friction hotspots, and recent blocked entries.
func FormatMarkdownReport(s Summary, recentBlocked []Entry) string {
	var b strings.Builder
	b.WriteString("# MYA Audit Report\n\n")
	b.WriteString("## Overview\n\n")
	b.WriteString("| Metric | Value |\n| --- | --- |\n")
	fmt.Fprintf(&b, "| Total | %d |\n", s.Total)
	fmt.Fprintf(&b, "| Allowed | %d |\n", s.Allowed)
	fmt.Fprintf(&b, "| Blocked | %d |\n", s.Blocked)
	fmt.Fprintf(&b, "| Pass-Through | %d |\n", s.PassThrough)
	fmt.Fprintf(&b, "| Passed | %d |\n", s.Passed)
	fmt.Fprintf(&b, "| Failed | %d |\n", s.Failed)
	fmt.Fprintf(&b, "| Block Rate | %.1f%% |\n", s.BlockRate)
	fmt.Fprintf(&b, "| Latency p50 | %d ms |\n", s.P50DurationMS)
	fmt.Fprintf(&b, "| Latency p95 | %d ms |\n", s.P95DurationMS)

	b.WriteString("\n## Top Blocked Rules\n\n")
	if len(s.ByRule) == 0 {
		b.WriteString("No rule entries recorded.\n")
	} else {
		b.WriteString("| Rule | Blocked | Total |\n| --- | --- | --- |\n")
		for _, item := range s.ByRule {
			fmt.Fprintf(&b, "| %s | %d | %d |\n", escapeMD(item.Key), item.Blocked, item.Total)
		}
	}

	b.WriteString("\n## Friction Hotspots\n\n")
	if len(s.Hotspots) == 0 {
		b.WriteString("No friction hotspots detected.\n")
	} else {
		b.WriteString("| Rule | Category | Count | Session | Sample Reason |\n| --- | --- | --- | --- | --- |\n")
		for _, h := range s.Hotspots {
			fmt.Fprintf(&b, "| %s | %s | %d | %s | %s |\n",
				escapeMD(h.Rule), escapeMD(h.Category), h.Count, escapeMD(h.SessionID), escapeMD(h.SampleReason))
		}
	}

	b.WriteString("\n## Recent Blocks\n\n")
	if len(recentBlocked) == 0 {
		b.WriteString("No recent blocks.\n")
	} else {
		b.WriteString("| Timestamp | Runtime | Rule | Target | Reason |\n| --- | --- | --- | --- | --- |\n")
		for _, e := range recentBlocked {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n",
				escapeMD(e.Timestamp), escapeMD(e.Runtime), escapeMD(e.Rule), escapeMD(e.Target), escapeMD(e.Reason))
		}
	}

	if s.KnownResolvedCount > 0 || len(s.Regressions) > 0 || len(s.Probes) > 0 {
		b.WriteString("\n## KEDB Triage\n\n")
		fmt.Fprintf(&b, "- Known-Resolved Hidden: %d\n", s.KnownResolvedCount)
		for _, r := range s.Regressions {
			fmt.Fprintf(&b, "- Regression **%s** (%dx, resolved in gen %d): %s\n",
				escapeMD(r.KnownError.ID), r.Count, r.KnownError.ResolvedInGen, escapeMD(r.KnownError.Title))
		}
		for _, p := range s.Probes {
			fmt.Fprintf(&b, "- Probe session=`%s` rule=`%s` (%dx) signals=`%s`\n",
				escapeMD(p.SessionID), escapeMD(p.Rule), p.Count, escapeMD(strings.Join(p.Signals, ",")))
		}
	}

	if s.Confusion != nil {
		cm := s.Confusion
		b.WriteString("\n## Confusion Matrix\n\n")
		b.WriteString("| Metric | Value |\n| --- | --- |\n")
		fmt.Fprintf(&b, "| Labeled | %d |\n", cm.Labeled)
		fmt.Fprintf(&b, "| TP | %d |\n", cm.TP)
		fmt.Fprintf(&b, "| FP | %d |\n", cm.FP)
		fmt.Fprintf(&b, "| TN | %d |\n", cm.TN)
		fmt.Fprintf(&b, "| FN | %d |\n", cm.FN)
		fmt.Fprintf(&b, "| Precision | %s |\n", formatRate(cm.Precision))
		fmt.Fprintf(&b, "| Recall | %s |\n", formatRate(cm.Recall))
		fmt.Fprintf(&b, "| FPR | %s |\n", formatRate(cm.FPR))
		fmt.Fprintf(&b, "| FNR | %s |\n", formatRate(cm.FNR))
	}
	return b.String()
}

func escapeMD(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	return s
}

func targetLogPath(repoDir string, useGlobal bool) string {
	if useGlobal {
		return filepath.Join(ResolveConfigDir(os.Getenv), DefaultLogFilename)
	}
	repo := strings.TrimSpace(repoDir)
	if repo == "" {
		repo = "."
	}
	return filepath.Join(repo, ".mya", DefaultLogFilename)
}

func writeAuditJSON(w io.Writer, v any) int {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return 1
	}
	return 0
}

// RunCLI executes the `mya audit` subcommand.
func RunCLI(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	_ = ctx
	_ = stdin
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, "Usage: mya audit <on|off|status|summary|tail|export|blindspots|label|clear> [flags]")
		return 1
	}

	sub, rest := args[0], args[1:]
	switch sub {
	case "on", "off":
		enabled := sub == "on"
		cfgPath, err := SetGlobalEnabled(enabled, os.Getenv)
		if err != nil {
			fmt.Fprintf(stderr, "FAIL [audit/%s]: %v\n", sub, err)
			return 1
		}
		state := "disabled"
		if enabled {
			state = "enabled"
		}
		fmt.Fprintf(stdout, "Audit logging globally %s (%s)\n", state, cfgPath)
		return 0

	case "status":
		fs := flag.NewFlagSet("audit status", flag.ContinueOnError)
		fs.SetOutput(stderr)
		repoDir := fs.String("repo", ".", "Repository root")
		asJSON := fs.Bool("json", false, "Emit JSON output")
		if err := fs.Parse(rest); err != nil {
			return 1
		}
		st := ResolveStatus(*repoDir, LoadRepoAuditLog(*repoDir), os.Getenv)
		if *asJSON {
			return writeAuditJSON(stdout, st)
		}
		fmt.Fprintf(stdout, "Enabled: %t (source: %s)\n", st.Enabled, st.Source)
		fmt.Fprintf(stdout, "Config:  %s\n", st.ConfigPath)
		fmt.Fprintf(stdout, "Global:  %s (%d bytes)\n", st.GlobalLogPath, st.GlobalLogBytes)
		if st.RepoLogPath != "" {
			fmt.Fprintf(stdout, "Repo:    %s (%d bytes)\n", st.RepoLogPath, st.RepoLogBytes)
		}
		return 0

	case "summary":
		fs := flag.NewFlagSet("audit summary", flag.ContinueOnError)
		fs.SetOutput(stderr)
		repoDir := fs.String("repo", ".", "Repository root")
		useGlobal := fs.Bool("global", false, "Read global audit log")
		sinceStr := fs.String("since", "", "Filter entries within duration (e.g. 1h, 24h)")
		rule := fs.String("rule", "", "Filter by rule name")
		workflowID := fs.String("workflow", "", "Filter by workflow ID")
		runtimeName := fs.String("runtime", "", "Filter by runtime")
		current := fs.Bool("current-version", false, "Filter to current build version or fix generation")
		resolved := fs.Bool("include-resolved", false, "Include known-resolved KEDB entries")
		asJSON := fs.Bool("json", false, "Emit JSON output")
		if err := fs.Parse(rest); err != nil {
			return 1
		}
		var since time.Duration
		if strings.TrimSpace(*sinceStr) != "" {
			var err error
			since, err = time.ParseDuration(strings.TrimSpace(*sinceStr))
			if err != nil {
				fmt.Fprintf(stderr, "FAIL [audit/summary]: invalid --since duration: %v\n", err)
				return 1
			}
		}
		entries, err := ReadEntries(targetLogPath(*repoDir, *useGlobal))
		if err != nil {
			fmt.Fprintf(stderr, "FAIL [audit/summary]: %v\n", err)
			return 1
		}
		opts := FilterOptions{
			Since:              since,
			Rule:               *rule,
			WorkflowID:         *workflowID,
			Runtime:            *runtimeName,
			CurrentVersionOnly: *current,
			IncludeResolved:    *resolved,
		}
		sum := Summarize(entries, opts)
		filtered := FilterEntries(entries, opts)
		labels := readLabels(targetLabelsPath(*repoDir, *useGlobal))
		sum.Confusion = computeConfusionMatrix(filtered, labels)
		if *asJSON {
			return writeAuditJSON(stdout, sum)
		}
		fmt.Fprint(stdout, FormatSummaryText(sum))
		return 0

	case "tail":
		fs := flag.NewFlagSet("audit tail", flag.ContinueOnError)
		fs.SetOutput(stderr)
		n := fs.Int("n", 20, "Maximum number of trailing entries")
		repoDir := fs.String("repo", ".", "Repository root")
		useGlobal := fs.Bool("global", false, "Read global audit log")
		blocked := fs.Bool("blocked", false, "Show only blocked/failed entries")
		allowed := fs.Bool("allowed", false, "Show only allowed entries")
		passThrough := fs.Bool("pass-through", false, "Show only pass-through entries")
		rule := fs.String("rule", "", "Filter by rule name")
		workflowID := fs.String("workflow", "", "Filter by workflow ID")
		runtimeFilter := fs.String("runtime", "", "Filter by runtime (agy, codex, cli)")
		current := fs.Bool("current-version", false, "Filter to current build version or fix generation")
		resolved := fs.Bool("include-resolved", false, "Include known-resolved KEDB entries")
		asJSON := fs.Bool("json", false, "Emit JSON output")
		if err := fs.Parse(rest); err != nil {
			return 1
		}
		if *n <= 0 {
			fmt.Fprintln(stderr, "FAIL [audit/tail]: --n must be greater than 0")
			return 1
		}
		entries, err := ReadEntries(targetLogPath(*repoDir, *useGlobal))
		if err != nil {
			fmt.Fprintf(stderr, "FAIL [audit/tail]: %v\n", err)
			return 1
		}
		filtered := FilterEntries(entries, FilterOptions{
			Rule:               *rule,
			WorkflowID:         *workflowID,
			Runtime:            *runtimeFilter,
			CurrentVersionOnly: *current,
			IncludeResolved:    *resolved,
		})
		if *blocked || *allowed || *passThrough {
			decisionFiltered := make([]Entry, 0, len(filtered))
			for _, e := range filtered {
				dec := strings.ToLower(strings.TrimSpace(e.Decision))
				if (*blocked && isBlockedDecision(dec)) || (*allowed && dec == "allow") || (*passThrough && dec == "pass-through") {
					decisionFiltered = append(decisionFiltered, e)
				}
			}
			filtered = decisionFiltered
		}
		if len(filtered) > *n {
			filtered = filtered[len(filtered)-*n:]
		}
		if *asJSON {
			type tailEntry struct {
				ID string `json:"id"`
				Entry
			}
			out := make([]tailEntry, 0, len(filtered))
			for _, e := range filtered {
				out = append(out, tailEntry{ID: entryID(e), Entry: e})
			}
			return writeAuditJSON(stdout, out)
		}
		for _, e := range filtered {
			fmt.Fprintf(stdout, "%s [%s] [%s/%s] %s rule=%s target=%s reason=%s (%dms)\n",
				e.Timestamp, entryID(e), e.Event, e.Runtime, e.Decision, e.Rule, e.Target, e.Reason, e.DurationMS)
		}
		return 0

	case "export":
		fs := flag.NewFlagSet("audit export", flag.ContinueOnError)
		fs.SetOutput(stderr)
		repoDir := fs.String("repo", ".", "Repository root")
		useGlobal := fs.Bool("global", false, "Read global audit log")
		format := fs.String("format", "md", "Export format: md or json")
		sinceStr := fs.String("since", "", "Filter entries within duration (e.g. 1h, 24h)")
		blocked := fs.Bool("blocked", false, "Include only blocked/failed entries")
		if err := fs.Parse(rest); err != nil {
			return 1
		}
		var since time.Duration
		if strings.TrimSpace(*sinceStr) != "" {
			var err error
			since, err = time.ParseDuration(strings.TrimSpace(*sinceStr))
			if err != nil {
				fmt.Fprintf(stderr, "FAIL [audit/export]: invalid --since duration: %v\n", err)
				return 1
			}
		}
		entries, err := ReadEntries(targetLogPath(*repoDir, *useGlobal))
		if err != nil {
			fmt.Fprintf(stderr, "FAIL [audit/export]: %v\n", err)
			return 1
		}
		opts := FilterOptions{Since: since, BlockedOnly: *blocked}
		filtered := FilterEntries(entries, opts)
		switch strings.ToLower(strings.TrimSpace(*format)) {
		case "json":
			return writeAuditJSON(stdout, filtered)
		case "md", "markdown":
			sum := Summarize(filtered, FilterOptions{})
			labels := readLabels(targetLabelsPath(*repoDir, *useGlobal))
			sum.Confusion = computeConfusionMatrix(filtered, labels)
			var recentBlocks []Entry
			for _, e := range filtered {
				if isBlockedDecision(e.Decision) {
					recentBlocks = append(recentBlocks, e)
				}
			}
			if len(recentBlocks) > 10 {
				recentBlocks = recentBlocks[len(recentBlocks)-10:]
			}
			fmt.Fprint(stdout, FormatMarkdownReport(sum, recentBlocks))
			return 0
		default:
			fmt.Fprintf(stderr, "FAIL [audit/export]: unsupported --format %q (expected md or json)\n", *format)
			return 1
		}

	case "blindspots":
		return runBlindspotsCLI(rest, stdout, stderr)

	case "label":
		return runLabelCLI(rest, stdout, stderr)

	case "clear":
		fs := flag.NewFlagSet("audit clear", flag.ContinueOnError)
		fs.SetOutput(stderr)
		repoDir := fs.String("repo", ".", "Repository root")
		useGlobal := fs.Bool("global", false, "Clear global audit log")
		if err := fs.Parse(rest); err != nil {
			return 1
		}
		p := targetLogPath(*repoDir, *useGlobal)
		lp := targetLabelsPath(*repoDir, *useGlobal)
		for _, target := range []string{p, p + ".1", lp} {
			if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
				fmt.Fprintf(stderr, "FAIL [audit/clear]: %v\n", err)
				return 1
			}
		}
		fmt.Fprintf(stdout, "Cleared audit log %s\n", p)
		return 0

	default:
		fmt.Fprintf(stderr, "FAIL [audit]: unknown subcommand %q (expected: on, off, status, summary, tail, export, blindspots, label, clear)\n", sub)
		return 1
	}
}
