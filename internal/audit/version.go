package audit

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"sync/atomic"
)

var (
	buildVersion    atomic.Value
	wsCollapseRE    = regexp.MustCompile(`\s+`)
	fpWorkflowIDRE  = regexp.MustCompile(`\bwf-[0-9a-fA-F]+\b`)
	fpDoubleQuoteRE = regexp.MustCompile(`"[^"]*"`)
	fpSingleQuoteRE = regexp.MustCompile(`'[^']*'`)
	fpWinPathRE     = regexp.MustCompile(`[A-Za-z]:\\[^\s"']+`)
	fpUnixPathRE    = regexp.MustCompile(`/[^\s"']+`)
)

func init() {
	buildVersion.Store("dev")
}

// SetBuildVersion records the current mya build version and optional commit hash.
func SetBuildVersion(version, commit string) {
	v := strings.TrimSpace(version)
	c := strings.TrimSpace(commit)
	if v == "" {
		v = "dev"
	}
	if c != "" && c != "none" && c != "unknown" {
		if len(c) > 7 {
			c = c[:7]
		}
		v = v + "+" + c
	}
	buildVersion.Store(v)
}

// BuildVersion returns the current mya build version string.
func BuildVersion() string {
	if v, ok := buildVersion.Load().(string); ok && strings.TrimSpace(v) != "" {
		return v
	}
	return "dev"
}

// EntryFingerprint returns a stable 12-hex-char digest over rule, category, runtime, and normalized reason.
func EntryFingerprint(e Entry) string {
	norm := func(s string) string {
		s = fpDoubleQuoteRE.ReplaceAllString(s, `"*"`)
		s = fpSingleQuoteRE.ReplaceAllString(s, `'*'`)
		s = fpWinPathRE.ReplaceAllString(s, `<path>`)
		s = fpUnixPathRE.ReplaceAllString(s, `<path>`)
		s = fpWorkflowIDRE.ReplaceAllString(s, `wf-<id>`)
		return strings.ToLower(strings.TrimSpace(wsCollapseRE.ReplaceAllString(s, " ")))
	}
	raw := norm(e.Rule) + "|" + norm(e.Category) + "|" + norm(e.Runtime) + "|" + norm(e.Reason)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:6])
}
