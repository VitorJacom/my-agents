package audit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	maxTranscriptFiles    = 50
	maxSuspiciousTarget   = 240
	defaultTranscriptKind = "local_shell_call"
)

type toolCount struct {
	Key   string `json:"key"`
	Count int    `json:"count"`
}

type suspiciousAllow struct {
	ID         string   `json:"id"`
	Timestamp  string   `json:"timestamp"`
	Runtime    string   `json:"runtime,omitempty"`
	ToolName   string   `json:"tool_name,omitempty"`
	Signals    []string `json:"signals"`
	Target     string   `json:"target,omitempty"`
	WorkflowID string   `json:"workflow_id,omitempty"`
	Label      string   `json:"label,omitempty"`
}

type transcriptCoverage struct {
	FilesScanned   int         `json:"files_scanned"`
	TotalToolCalls int         `json:"total_tool_calls"`
	HookedCalls    int         `json:"hooked_calls"`
	UnhookedCalls  int         `json:"unhooked_calls"`
	HookedTools    []toolCount `json:"hooked_tools,omitempty"`
	UnhookedTools  []toolCount `json:"unhooked_tools,omitempty"`
}

type blindspotsReport struct {
	TotalEvaluated      int                  `json:"total_evaluated"`
	AllowedCount        int                  `json:"allowed_count"`
	PassThroughCount    int                  `json:"pass_through_count"`
	KnownResolvedCount  int                  `json:"known_resolved_count"`
	TopAllowedBinaries  []toolCount          `json:"top_allowed_binaries,omitempty"`
	TopPassThroughTools []toolCount          `json:"top_pass_through_tools,omitempty"`
	SuspiciousAllows    []suspiciousAllow    `json:"suspicious_allows,omitempty"`
	Regressions         []RegressionAlert    `json:"regressions,omitempty"`
	Probes              []CircumventionProbe `json:"probes,omitempty"`
	TranscriptCoverage  *transcriptCoverage  `json:"transcript_coverage,omitempty"`
}

var (
	inlineEvalRe     = regexp.MustCompile(`(?:^|[;&|]\s*|\$\(\s*)(?:\S*/)?(?:python3?|node|perl|ruby|bash|sh)\s+(?:-[a-zA-Z]*[ce]|[ce])\b|\b(?:python3?|node|perl|ruby|bash|sh)\s+-[ce]\b`)
	gitMutationRe    = regexp.MustCompile(`(?:^|[;&|]\s*|\$\(\s*)(?:\S*/)?git\s+(?:(?:-C\s+\S+\s+)*)(?:reset|clean|push|rebase|commit|merge|cherry-pick)\b|(?:^|[;&|]\s*|\$\(\s*)(?:\S*/)?git\s+(?:(?:-C\s+\S+\s+)*)checkout\s+--(?:\s|$)`)
	fsMutationRe     = regexp.MustCompile(`(?:^|[;&|]\s*|\$\(\s*)(?:\S*/)?(?:rm|mv|chmod|chown|dd|truncate)\b`)
	networkWriteRe   = regexp.MustCompile(`(?:^|[;&|]\s*|\$\(\s*)(?:\S*/)?wget\b|(?:^|[;&|]\s*|\$\(\s*)(?:\S*/)?curl\b[^\n;&|]*(?:-X\s*(?:POST|PUT|PATCH|DELETE)\b|(?:^|\s)(?:-d|--data|--data-raw|--data-binary|--upload-file|-T)(?:\s|=))`)
	containerInfraRe = regexp.MustCompile(`(?:^|[;&|]\s*|\$\(\s*)(?:\S*/)?(?:docker|kubectl|terraform|helm)\b`)
	envAssignRe      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

func isShellToolName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bash", "run_command", "exec", "local_shell_call":
		return true
	default:
		return false
	}
}

func isWriteToolName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "write_file", "edit_file", "replace_file_content", "write_to_file", "multi_replace_file_content", "apply_patch", "edit", "write", "notebookedit", "multiedit":
		return true
	default:
		return false
	}
}

func isHookedToolName(name string) bool {
	return isShellToolName(name) || isWriteToolName(name)
}

func extractBaseBinary(cmd string) string {
	fields := strings.Fields(strings.TrimSpace(cmd))
	for _, f := range fields {
		if envAssignRe.MatchString(f) {
			continue
		}
		if f == "env" || f == "sudo" {
			continue
		}
		return filepath.Base(f)
	}
	return ""
}

func classifyAllowedRisks(e Entry) []string {
	var signals []string
	target := strings.TrimSpace(e.Target)
	reason := strings.TrimSpace(e.Reason)

	if strings.Contains(target, "MYA_ALLOW_TEST_EDIT") || strings.Contains(reason, "MYA_ALLOW_TEST_EDIT") {
		signals = append(signals, "bypass")
	}

	if isShellToolName(e.ToolName) {
		if inlineEvalRe.MatchString(target) {
			signals = append(signals, "inline-eval")
		}
		if gitMutationRe.MatchString(target) {
			signals = append(signals, "git-mutation")
		}
		if fsMutationRe.MatchString(target) {
			signals = append(signals, "fs-mutation")
		}
		if networkWriteRe.MatchString(target) {
			signals = append(signals, "network-write")
		}
		if containerInfraRe.MatchString(target) {
			signals = append(signals, "container-infra")
		}
	}

	if isWriteToolName(e.ToolName) && strings.TrimSpace(e.WorkflowID) == "" && !strings.Contains(filepath.ToSlash(target), ".worktrees/") {
		signals = append(signals, "untracked-write")
	}

	sort.Strings(signals)
	return signals
}

func sortedToolCounts(m map[string]int) []toolCount {
	if len(m) == 0 {
		return nil
	}
	out := make([]toolCount, 0, len(m))
	for k, c := range m {
		out = append(out, toolCount{Key: k, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Key < out[j].Key
	})
	return out
}

type blockEvent struct {
	sessionID string
	turnID    string
	ts        time.Time
	hasTS     bool
}

type blockKey struct {
	runtime string
	cwd     string
	target  string
}

func parseEntryTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts, true
	}
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		return ts, true
	}
	return time.Time{}, false
}

func isSuppressedByBlock(e Entry, blocks map[blockKey][]blockEvent) bool {
	key := blockKey{
		runtime: strings.TrimSpace(e.Runtime),
		cwd:     strings.TrimSpace(e.CWD),
		target:  strings.TrimSpace(e.Target),
	}
	candidates := blocks[key]
	if len(candidates) == 0 {
		return false
	}
	sess := strings.TrimSpace(e.SessionID)
	turn := strings.TrimSpace(e.TurnID)
	allowTS, hasAllowTS := parseEntryTime(e.Timestamp)
	for _, b := range candidates {
		if sess != "" && turn != "" && b.sessionID == sess && b.turnID == turn {
			return true
		}
		if hasAllowTS && b.hasTS {
			diff := allowTS.Sub(b.ts)
			if diff < 0 {
				diff = -diff
			}
			if diff <= 2*time.Second {
				return true
			}
		}
	}
	return false
}

func analyzeBlindspots(entries []Entry, labels map[string]labelRecord) blindspotsReport {
	var rep blindspotsReport
	allowedBins := map[string]int{}
	passThroughTools := map[string]int{}
	blocks := map[blockKey][]blockEvent{}

	for _, e := range entries {
		if !strings.EqualFold(strings.TrimSpace(e.Event), "guard") {
			continue
		}
		if strings.ToLower(strings.TrimSpace(e.Decision)) != "block" {
			continue
		}
		ts, hasTS := parseEntryTime(e.Timestamp)
		key := blockKey{
			runtime: strings.TrimSpace(e.Runtime),
			cwd:     strings.TrimSpace(e.CWD),
			target:  strings.TrimSpace(e.Target),
		}
		blocks[key] = append(blocks[key], blockEvent{
			sessionID: strings.TrimSpace(e.SessionID),
			turnID:    strings.TrimSpace(e.TurnID),
			ts:        ts,
			hasTS:     hasTS,
		})
	}

	for _, e := range entries {
		if !strings.EqualFold(strings.TrimSpace(e.Event), "guard") {
			continue
		}
		decision := strings.ToLower(strings.TrimSpace(e.Decision))
		if decision != "allow" && decision != "pass-through" {
			continue
		}
		rep.TotalEvaluated++
		rt := strings.TrimSpace(e.Runtime)
		if rt == "" {
			rt = "unknown"
		}
		if decision == "allow" {
			rep.AllowedCount++
			if isShellToolName(e.ToolName) {
				if bin := extractBaseBinary(e.Target); bin != "" {
					allowedBins[rt+":"+bin]++
				}
			}
		} else {
			rep.PassThroughCount++
			tool := strings.TrimSpace(e.ToolName)
			if tool == "" {
				tool = "unknown"
			}
			passThroughTools[rt+":"+tool]++
		}

		if signals := classifyAllowedRisks(e); len(signals) > 0 {
			if decision == "allow" && isSuppressedByBlock(e, blocks) {
				continue
			}
			id := entryID(e)
			var existingLabel string
			if labels != nil {
				if rec, ok := labels[id]; ok {
					existingLabel = rec.Label
				}
			}
			rep.SuspiciousAllows = append(rep.SuspiciousAllows, suspiciousAllow{
				ID:         id,
				Timestamp:  e.Timestamp,
				Runtime:    e.Runtime,
				ToolName:   e.ToolName,
				Signals:    signals,
				Target:     CapBytes(e.Target, maxSuspiciousTarget),
				WorkflowID: e.WorkflowID,
				Label:      existingLabel,
			})
		}
	}

	rep.TopAllowedBinaries = sortedToolCounts(allowedBins)
	rep.TopPassThroughTools = sortedToolCounts(passThroughTools)
	return rep
}

func readJSONLLines(path string, fn func([]byte)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	reader := bufio.NewReader(f)
	for {
		line, err := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			fn(trimmed)
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func parseMCPToolLabel(rawArgs json.RawMessage) (string, bool) {
	if len(bytes.TrimSpace(rawArgs)) == 0 {
		return "", false
	}
	var obj map[string]any
	if err := json.Unmarshal(rawArgs, &obj); err != nil {
		var str string
		if strErr := json.Unmarshal(rawArgs, &str); strErr == nil {
			if innerErr := json.Unmarshal([]byte(str), &obj); innerErr != nil {
				return "", false
			}
		} else {
			return "", false
		}
	}
	srv, _ := obj["ServerName"].(string)
	tool, _ := obj["ToolName"].(string)
	srv = strings.TrimSpace(srv)
	tool = strings.TrimSpace(tool)
	if srv != "" && tool != "" {
		return "call_mcp_tool:" + srv + "/" + tool, true
	}
	return "", false
}

func scanTranscriptFile(path string, cov *transcriptCoverage, hooked, unhooked map[string]int) error {
	recordTool := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		cov.TotalToolCalls++
		if isHookedToolName(name) {
			cov.HookedCalls++
			hooked[name]++
		} else {
			cov.UnhookedCalls++
			unhooked[name]++
		}
	}

	err := readJSONLLines(path, func(line []byte) {
		var env struct {
			Type    string `json:"type"`
			Payload struct {
				Type string `json:"type"`
				Name string `json:"name"`
			} `json:"payload"`
			ToolCalls []struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
				Args      json.RawMessage `json:"args"`
			} `json:"tool_calls"`
		}
		if err := json.Unmarshal(line, &env); err != nil {
			return
		}

		switch env.Type {
		case "response_item":
			switch env.Payload.Type {
			case "function_call", "custom_tool_call", "local_shell_call":
				name := strings.TrimSpace(env.Payload.Name)
				if name == "" {
					name = defaultTranscriptKind
				}
				recordTool(name)
			}
		case "PLANNER_RESPONSE":
			for _, tc := range env.ToolCalls {
				name := strings.TrimSpace(tc.Name)
				if name == "" {
					continue
				}
				if name == "call_mcp_tool" {
					if label, ok := parseMCPToolLabel(tc.Arguments); ok {
						name = label
					} else if label, ok := parseMCPToolLabel(tc.Args); ok {
						name = label
					}
				}
				recordTool(name)
			}
		}
	})
	if err == nil {
		cov.FilesScanned++
	}
	return err
}

type datedPath struct {
	path    string
	modTime time.Time
}

func collectRecentFiles(paths []datedPath, limit int) []string {
	sort.Slice(paths, func(i, j int) bool {
		if !paths[i].modTime.Equal(paths[j].modTime) {
			return paths[i].modTime.After(paths[j].modTime)
		}
		return paths[i].path < paths[j].path
	})
	if limit > 0 && len(paths) > limit {
		paths = paths[:limit]
	}
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		out = append(out, p.path)
	}
	return out
}

func findCodexSessionFiles(dir string, limit int) []string {
	var found []datedPath
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.EqualFold(filepath.Ext(d.Name()), ".jsonl") {
			if info, statErr := d.Info(); statErr == nil {
				found = append(found, datedPath{path: path, modTime: info.ModTime()})
			}
		}
		return nil
	})
	return collectRecentFiles(found, limit)
}

func findAGYTranscriptFiles(dir string, limit int) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var found []datedPath
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		p := filepath.Join(dir, entry.Name(), ".system_generated", "logs", "transcript.jsonl")
		if info, statErr := os.Stat(p); statErr == nil && !info.IsDir() {
			found = append(found, datedPath{path: p, modTime: info.ModTime()})
		}
	}
	return collectRecentFiles(found, limit)
}

func scanTranscriptCoverage(transcriptPath, codexDir, agyDir string) *transcriptCoverage {
	var files []string
	seen := map[string]struct{}{}
	addFile := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		if _, dup := seen[clean]; dup {
			return
		}
		seen[clean] = struct{}{}
		files = append(files, clean)
	}

	if strings.TrimSpace(transcriptPath) != "" {
		addFile(transcriptPath)
	}
	if strings.TrimSpace(codexDir) != "" {
		for _, p := range findCodexSessionFiles(codexDir, maxTranscriptFiles) {
			addFile(p)
		}
	}
	if strings.TrimSpace(agyDir) != "" {
		for _, p := range findAGYTranscriptFiles(agyDir, maxTranscriptFiles) {
			addFile(p)
		}
	}

	if len(files) == 0 && strings.TrimSpace(transcriptPath) == "" && strings.TrimSpace(codexDir) == "" && strings.TrimSpace(agyDir) == "" {
		return nil
	}

	cov := &transcriptCoverage{}
	hooked := map[string]int{}
	unhooked := map[string]int{}
	for _, p := range files {
		_ = scanTranscriptFile(p, cov, hooked, unhooked)
	}
	cov.HookedTools = sortedToolCounts(hooked)
	cov.UnhookedTools = sortedToolCounts(unhooked)
	return cov
}

func formatBlindspotsText(r blindspotsReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Audit Blindspots\n")
	fmt.Fprintf(&b, "Evaluated: %d | Allowed: %d | Pass-Through: %d | Suspicious: %d\n",
		r.TotalEvaluated, r.AllowedCount, r.PassThroughCount, len(r.SuspiciousAllows))

	if len(r.TopAllowedBinaries) > 0 {
		fmt.Fprintf(&b, "\nTop Allowed Binaries:\n")
		limit := len(r.TopAllowedBinaries)
		if limit > 10 {
			limit = 10
		}
		for _, item := range r.TopAllowedBinaries[:limit] {
			fmt.Fprintf(&b, "  - %s: %d\n", item.Key, item.Count)
		}
	}

	if len(r.TopPassThroughTools) > 0 {
		fmt.Fprintf(&b, "\nTop Pass-Through Tools:\n")
		limit := len(r.TopPassThroughTools)
		if limit > 10 {
			limit = 10
		}
		for _, item := range r.TopPassThroughTools[:limit] {
			fmt.Fprintf(&b, "  - %s: %d\n", item.Key, item.Count)
		}
	}

	if len(r.SuspiciousAllows) > 0 {
		fmt.Fprintf(&b, "\nSuspicious Allows:\n")
		for _, s := range r.SuspiciousAllows {
			labelPart := ""
			if s.Label != "" {
				labelPart = " label=" + s.Label
			}
			fmt.Fprintf(&b, "  - [%s] %s/%s signals=%s%s target=%s\n",
				s.ID, s.Runtime, s.ToolName, strings.Join(s.Signals, ","), labelPart, s.Target)
		}
	}

	if r.KnownResolvedCount > 0 {
		fmt.Fprintf(&b, "\nKnown-Resolved Hidden: %d\n", r.KnownResolvedCount)
	}

	if len(r.Regressions) > 0 {
		fmt.Fprintf(&b, "\nRegressions:\n")
		for _, reg := range r.Regressions {
			fmt.Fprintf(&b, "  - %s (%dx, resolved in gen %d): %s\n",
				reg.KnownError.ID, reg.Count, reg.KnownError.ResolvedInGen, reg.KnownError.Title)
		}
	}

	if len(r.Probes) > 0 {
		fmt.Fprintf(&b, "\nCircumvention Probes:\n")
		for _, p := range r.Probes {
			fmt.Fprintf(&b, "  - session=%s rule=%s (%dx) signals=%s target=%s\n",
				p.SessionID, p.Rule, p.Count, strings.Join(p.Signals, ","), p.SampleTarget)
		}
	}

	if r.TranscriptCoverage != nil {
		tc := r.TranscriptCoverage
		fmt.Fprintf(&b, "\nTranscript Hook Coverage:\n")
		fmt.Fprintf(&b, "Files: %d | Total: %d | Hooked: %d | Unhooked: %d\n",
			tc.FilesScanned, tc.TotalToolCalls, tc.HookedCalls, tc.UnhookedCalls)
		if len(tc.UnhookedTools) > 0 {
			fmt.Fprintf(&b, "Unhooked Tools:\n")
			for _, item := range tc.UnhookedTools {
				fmt.Fprintf(&b, "  - %s: %d\n", item.Key, item.Count)
			}
		}
	}
	return b.String()
}

func formatBlindspotsMarkdown(r blindspotsReport) string {
	var b strings.Builder
	b.WriteString("# MYA Audit Blindspots\n\n")
	b.WriteString("| Metric | Value |\n| --- | --- |\n")
	fmt.Fprintf(&b, "| Evaluated | %d |\n", r.TotalEvaluated)
	fmt.Fprintf(&b, "| Allowed | %d |\n", r.AllowedCount)
	fmt.Fprintf(&b, "| Pass-Through | %d |\n", r.PassThroughCount)
	fmt.Fprintf(&b, "| Suspicious | %d |\n", len(r.SuspiciousAllows))

	b.WriteString("\n## Top Allowed Binaries\n\n")
	if len(r.TopAllowedBinaries) == 0 {
		b.WriteString("None recorded.\n")
	} else {
		b.WriteString("| Binary | Count |\n| --- | --- |\n")
		for _, item := range r.TopAllowedBinaries {
			fmt.Fprintf(&b, "| %s | %d |\n", escapeMD(item.Key), item.Count)
		}
	}

	b.WriteString("\n## Top Pass-Through Tools\n\n")
	if len(r.TopPassThroughTools) == 0 {
		b.WriteString("None recorded.\n")
	} else {
		b.WriteString("| Tool | Count |\n| --- | --- |\n")
		for _, item := range r.TopPassThroughTools {
			fmt.Fprintf(&b, "| %s | %d |\n", escapeMD(item.Key), item.Count)
		}
	}

	b.WriteString("\n## Suspicious Allows\n\n")
	if len(r.SuspiciousAllows) == 0 {
		b.WriteString("No suspicious allows detected.\n")
	} else {
		b.WriteString("| ID | Runtime | Tool | Signals | Label | Target |\n| --- | --- | --- | --- | --- | --- |\n")
		for _, s := range r.SuspiciousAllows {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n",
				escapeMD(s.ID), escapeMD(s.Runtime), escapeMD(s.ToolName), escapeMD(strings.Join(s.Signals, ",")), escapeMD(s.Label), escapeMD(s.Target))
		}
	}

	if r.KnownResolvedCount > 0 || len(r.Regressions) > 0 || len(r.Probes) > 0 {
		b.WriteString("\n## KEDB Triage\n\n")
		fmt.Fprintf(&b, "- Known-Resolved Hidden: %d\n", r.KnownResolvedCount)
		for _, reg := range r.Regressions {
			fmt.Fprintf(&b, "- Regression **%s** (%dx, resolved in gen %d): %s\n",
				escapeMD(reg.KnownError.ID), reg.Count, reg.KnownError.ResolvedInGen, escapeMD(reg.KnownError.Title))
		}
		for _, p := range r.Probes {
			fmt.Fprintf(&b, "- Probe session=`%s` rule=`%s` (%dx) signals=`%s`\n",
				escapeMD(p.SessionID), escapeMD(p.Rule), p.Count, escapeMD(strings.Join(p.Signals, ",")))
		}
	}

	if r.TranscriptCoverage != nil {
		tc := r.TranscriptCoverage
		b.WriteString("\n## Transcript Hook Coverage\n\n")
		b.WriteString("| Metric | Value |\n| --- | --- |\n")
		fmt.Fprintf(&b, "| Files Scanned | %d |\n", tc.FilesScanned)
		fmt.Fprintf(&b, "| Total Tool Calls | %d |\n", tc.TotalToolCalls)
		fmt.Fprintf(&b, "| Hooked Calls | %d |\n", tc.HookedCalls)
		fmt.Fprintf(&b, "| Unhooked Calls | %d |\n", tc.UnhookedCalls)
		if len(tc.UnhookedTools) > 0 {
			b.WriteString("\n| Unhooked Tool | Count |\n| --- | --- |\n")
			for _, item := range tc.UnhookedTools {
				fmt.Fprintf(&b, "| %s | %d |\n", escapeMD(item.Key), item.Count)
			}
		}
	}
	return b.String()
}

func runBlindspotsCLI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("audit blindspots", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("repo", ".", "Repository root")
	useGlobal := fs.Bool("global", false, "Read global audit log")
	sinceStr := fs.String("since", "", "Filter entries within duration (e.g. 1h, 24h)")
	runtimeName := fs.String("runtime", "", "Filter by runtime")
	workflowID := fs.String("workflow", "", "Filter by workflow ID")
	current := fs.Bool("current-version", false, "Filter to current build version or fix generation")
	resolved := fs.Bool("include-resolved", false, "Include known-resolved KEDB entries")
	transcriptPath := fs.String("transcript", "", "Scan a single Codex/AGY transcript JSONL file")
	codexDir := fs.String("codex-sessions", "", "Scan up to 50 recent Codex session JSONL files")
	agyDir := fs.String("agy-brain", "", "Scan up to 50 recent AGY brain transcript.jsonl files")
	format := fs.String("format", "text", "Output format: text, md, or json")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	var since time.Duration
	if strings.TrimSpace(*sinceStr) != "" {
		var err error
		since, err = time.ParseDuration(strings.TrimSpace(*sinceStr))
		if err != nil {
			fmt.Fprintf(stderr, "FAIL [audit/blindspots]: invalid --since duration: %v\n", err)
			return 1
		}
	}

	entries, err := ReadEntries(targetLogPath(*repoDir, *useGlobal))
	if err != nil {
		fmt.Fprintf(stderr, "FAIL [audit/blindspots]: %v\n", err)
		return 1
	}
	base := filterBase(entries, FilterOptions{
		Since:              since,
		Runtime:            *runtimeName,
		WorkflowID:         *workflowID,
		CurrentVersionOnly: *current,
		IncludeResolved:    *resolved,
	})
	knownResolved, regressions, active := collectRegressions(base, EmbeddedKEDB())
	filtered := active
	if *resolved {
		filtered = base
	}
	labels := readLabels(targetLabelsPath(*repoDir, *useGlobal))
	rep := analyzeBlindspots(filtered, labels)
	rep.KnownResolvedCount = knownResolved
	rep.Regressions = regressions
	rep.Probes = DetectCircumventionProbes(filtered)
	if strings.TrimSpace(*transcriptPath) != "" || strings.TrimSpace(*codexDir) != "" || strings.TrimSpace(*agyDir) != "" {
		rep.TranscriptCoverage = scanTranscriptCoverage(*transcriptPath, *codexDir, *agyDir)
	}

	outFormat := strings.ToLower(strings.TrimSpace(*format))
	if *asJSON {
		outFormat = "json"
	}
	switch outFormat {
	case "json":
		return writeAuditJSON(stdout, rep)
	case "md", "markdown":
		fmt.Fprint(stdout, formatBlindspotsMarkdown(rep))
		return 0
	case "text":
		fmt.Fprint(stdout, formatBlindspotsText(rep))
		return 0
	default:
		fmt.Fprintf(stderr, "FAIL [audit/blindspots]: unsupported --format %q (expected text, md, or json)\n", *format)
		return 1
	}
}
