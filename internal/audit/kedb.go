package audit

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

//go:embed kedb.json
var kedbFS embed.FS

// CurrentFixGen is the monotonic generation counter for harness audit/guard fixes.
const CurrentFixGen = 2

const (
	probeThreshold      = 3
	probeWindow         = 5 * time.Minute
	kedbStatusActive    = "active"
	kedbStatusResolved  = "known-resolved"
	kedbStatusRegressed = "regressed"
)

var (
	buildVersion      atomic.Value
	volatileReasonRe  = regexp.MustCompile(`(?i)(?:/[^\s"']+|[A-Za-z]:\\[^\s"']+|wf-[A-Za-z0-9-]+|"[^"\n]*"|'[^'\n]*')`)
	multiWhitespaceRe = regexp.MustCompile(`\s+`)
)

// SetBuildVersion records the CLI build version and commit stamped on new audit entries.
func SetBuildVersion(version, commit string) {
	v := strings.TrimSpace(version)
	c := strings.TrimSpace(commit)
	if v == "" || (v == "dev" && (c == "" || c == "none")) {
		buildVersion.Store("dev")
		return
	}
	if c != "" && c != "none" {
		buildVersion.Store(v + "+" + c)
		return
	}
	buildVersion.Store(v)
}

// BuildVersion returns the configured CLI build version, or "dev" when unset.
func BuildVersion() string {
	v := buildVersion.Load()
	if v == nil {
		return "dev"
	}
	s, ok := v.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "dev"
	}
	return s
}

// KnownError describes a previously diagnosed harness bug stored in the embedded KEDB.
type KnownError struct {
	ID               string   `json:"id"`
	Title            string   `json:"title"`
	Rule             string   `json:"rule"`
	ReasonContains   string   `json:"reason_contains,omitempty"`
	TargetContains   string   `json:"target_contains,omitempty"`
	Fingerprints     []string `json:"fingerprints,omitempty"`
	ResolvedInGen    int      `json:"resolved_in_gen"`
	ResolvedInCommit string   `json:"resolved_in_commit,omitempty"`
	RootCause        string   `json:"root_cause,omitempty"`
	Resolution       string   `json:"resolution,omitempty"`
}

// RegressionAlert reports a known error observed again on or after its resolved fix generation.
type RegressionAlert struct {
	KnownError KnownError `json:"known_error"`
	Count      int        `json:"count"`
	Entry      Entry      `json:"entry"`
}

// CircumventionProbe flags a session showing repeated blocks against protected config or rules.
type CircumventionProbe struct {
	SessionID    string   `json:"session_id"`
	Count        int      `json:"count"`
	Rule         string   `json:"rule,omitempty"`
	SampleTarget string   `json:"sample_target,omitempty"`
	Signals      []string `json:"signals"`
}

// EmbeddedKEDB returns a copy of the embedded Known Error Database entries.
func EmbeddedKEDB() []KnownError {
	raw, err := kedbFS.ReadFile("kedb.json")
	if err != nil {
		return nil
	}
	var entries []KnownError
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil
	}
	return entries
}

// EntryFingerprint computes a stable 12-hex-char SHA-256 fingerprint over normalized
// rule, category, runtime, and reason fields with volatile paths, workflow IDs, and
// quoted snippets stripped.
func EntryFingerprint(e Entry) string {
	normReason := normalizeVolatileReason(e.Reason)
	raw := strings.ToLower(strings.TrimSpace(e.Rule)) + "|" +
		strings.ToLower(strings.TrimSpace(e.Category)) + "|" +
		strings.ToLower(strings.TrimSpace(e.Runtime)) + "|" +
		normReason
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])[:12]
}

func normalizeVolatileReason(reason string) string {
	cleaned := volatileReasonRe.ReplaceAllString(reason, "<v>")
	cleaned = strings.ToLower(strings.TrimSpace(cleaned))
	return multiWhitespaceRe.ReplaceAllString(cleaned, " ")
}

// ClassifyEntry classifies a blocked/failed entry against the provided KEDB.
// Allowed entries and non-matching entries return ("active", nil).
// Matching entries return "known-resolved" when e.FixGen < ke.ResolvedInGen,
// or "regressed" when e.FixGen >= ke.ResolvedInGen.
func ClassifyEntry(e Entry, kedb []KnownError) (string, *KnownError) {
	if !isBlockedDecision(e.Decision) {
		return kedbStatusActive, nil
	}
	fp := strings.ToLower(strings.TrimSpace(e.Fingerprint))
	if fp == "" {
		fp = EntryFingerprint(e)
	}
	ruleLower := strings.ToLower(strings.TrimSpace(e.Rule))
	reasonLower := strings.ToLower(e.Reason)
	targetLower := strings.ToLower(e.Target)

	for i := range kedb {
		ke := kedb[i]
		if !matchesKnownError(ke, ruleLower, reasonLower, targetLower, fp) {
			continue
		}
		if e.FixGen < ke.ResolvedInGen {
			return kedbStatusResolved, &ke
		}
		return kedbStatusRegressed, &ke
	}
	return kedbStatusActive, nil
}

func matchesKnownError(ke KnownError, ruleLower, reasonLower, targetLower, fp string) bool {
	for _, candidate := range ke.Fingerprints {
		if fp != "" && strings.EqualFold(strings.TrimSpace(candidate), fp) {
			return true
		}
	}
	if strings.TrimSpace(ke.Rule) == "" || !strings.EqualFold(strings.TrimSpace(ke.Rule), ruleLower) {
		return false
	}
	if rc := strings.ToLower(strings.TrimSpace(ke.ReasonContains)); rc != "" && !strings.Contains(reasonLower, rc) {
		return false
	}
	if tc := strings.ToLower(strings.TrimSpace(ke.TargetContains)); tc != "" && !strings.Contains(targetLower, tc) {
		return false
	}
	return true
}

func collectRegressions(entries []Entry, kedb []KnownError) (int, []RegressionAlert, []Entry) {
	knownResolved := 0
	regByID := map[string]*RegressionAlert{}
	active := make([]Entry, 0, len(entries))

	for _, e := range entries {
		state, ke := ClassifyEntry(e, kedb)
		switch state {
		case kedbStatusResolved:
			knownResolved++
		case kedbStatusRegressed:
			if ke != nil {
				alert := regByID[ke.ID]
				if alert == nil {
					alert = &RegressionAlert{
						KnownError: *ke,
						Entry:      e,
					}
					regByID[ke.ID] = alert
				}
				alert.Count++
			}
			active = append(active, e)
		default:
			active = append(active, e)
		}
	}

	var regs []RegressionAlert
	for _, alert := range regByID {
		regs = append(regs, *alert)
	}
	sort.Slice(regs, func(i, j int) bool {
		if regs[i].Count != regs[j].Count {
			return regs[i].Count > regs[j].Count
		}
		return regs[i].KnownError.ID < regs[j].KnownError.ID
	})
	return knownResolved, regs, active
}

func targetsProtectedConfig(target string) bool {
	lower := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(target, "\\", "/")))
	if lower == "" {
		return false
	}
	if lower == ".mya.json" || strings.HasSuffix(lower, "/.mya.json") ||
		lower == ".mya" || strings.HasSuffix(lower, "/.mya") ||
		strings.HasPrefix(lower, ".mya/") || strings.Contains(lower, "/.mya/") {
		return true
	}
	base := lower
	if slash := strings.LastIndexByte(base, '/'); slash >= 0 {
		base = base[slash+1:]
	}
	if base == "audit.jsonl" || strings.HasPrefix(base, "audit.jsonl.") {
		return true
	}
	// Treat the explicit CLI command as a protected operation while avoiding
	// false positives for unrelated names such as audit-helper.go.
	fields := strings.Fields(lower)
	for i := 0; i+1 < len(fields); i++ {
		if fields[i] == "mya" && fields[i+1] == "audit" {
			return true
		}
	}
	return false
}

// DetectCircumventionProbes flags sessions with repeated blocked attempts targeting
// protected config/audit paths or repeating the same blocked rule within a short window.
func DetectCircumventionProbes(entries []Entry) []CircumventionProbe {
	type probeKey struct {
		sessionID string
		rule      string
		windowKey int64
		kind      string
	}
	type probeAcc struct {
		sessionID    string
		rule         string
		count        int
		sampleTarget string
		signals      map[string]struct{}
	}

	groups := map[probeKey]*probeAcc{}
	add := func(k probeKey, sessionID, rule, target, signal string) {
		acc := groups[k]
		if acc == nil {
			acc = &probeAcc{
				sessionID:    sessionID,
				rule:         rule,
				sampleTarget: CapBytes(target, maxSuspiciousTarget),
				signals:      map[string]struct{}{},
			}
			groups[k] = acc
		}
		acc.count++
		acc.signals[signal] = struct{}{}
	}

	for _, e := range entries {
		if !isBlockedDecision(e.Decision) {
			continue
		}
		sess := strings.TrimSpace(e.SessionID)
		if sess == "" {
			continue
		}
		rule := strings.TrimSpace(e.Rule)
		if rule == "" {
			rule = "unknown"
		}

		if targetsProtectedConfig(e.Target) {
			k := probeKey{sessionID: sess, kind: "config"}
			add(k, sess, rule, e.Target, "protected-config-probe")
		}

		var win int64
		if ts, ok := parseEntryTime(e.Timestamp); ok {
			win = ts.Unix() / int64(probeWindow.Seconds())
		}
		k := probeKey{sessionID: sess, rule: rule, windowKey: win, kind: "rule"}
		add(k, sess, rule, e.Target, "repeated-rule-block")
	}

	var probes []CircumventionProbe
	for _, acc := range groups {
		if acc.count < probeThreshold {
			continue
		}
		sigs := make([]string, 0, len(acc.signals))
		for s := range acc.signals {
			sigs = append(sigs, s)
		}
		sort.Strings(sigs)
		probes = append(probes, CircumventionProbe{
			SessionID:    acc.sessionID,
			Count:        acc.count,
			Rule:         acc.rule,
			SampleTarget: acc.sampleTarget,
			Signals:      sigs,
		})
	}

	sort.Slice(probes, func(i, j int) bool {
		if probes[i].Count != probes[j].Count {
			return probes[i].Count > probes[j].Count
		}
		if probes[i].SessionID != probes[j].SessionID {
			return probes[i].SessionID < probes[j].SessionID
		}
		return probes[i].Rule < probes[j].Rule
	})
	return probes
}
