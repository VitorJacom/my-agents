package metrics

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ErrInvalidAgentsJSON is returned when the --agents JSON input is malformed,
// is not a JSON object, or contains non-string values.
var ErrInvalidAgentsJSON = errors.New("invalid agents JSON")

// AgentEntry represents a single ordered role-to-conversation-ID mapping.
type AgentEntry struct {
	Role           string
	ConversationID string
}

// AgentMetrics holds aggregated telemetry metrics for an agent or the full pipeline.
type AgentMetrics struct {
	InputTokens     int
	OutputTokens    int
	CacheTokens     int
	TotalTokens     int
	DurationSeconds float64
}

// AgentResult pairs an agent role with its collected metrics.
type AgentResult struct {
	Role    string
	Metrics AgentMetrics
}

// MetricsReport holds the ordered agent results, totals, and optional issue number.
type MetricsReport struct {
	Agents   []AgentResult
	Totals   AgentMetrics
	IssueNum string
}

type transcriptEntry struct {
	CreatedAt       *string `json:"created_at"`
	InputTokens     int     `json:"input_tokens"`
	OutputTokens    int     `json:"output_tokens"`
	CacheReadTokens int     `json:"cache_read_tokens"`
}

// ParseAgentsJSON parses a JSON object mapping agent roles to conversation IDs,
// preserving the deterministic key order from the input JSON.
func ParseAgentsJSON(raw string) ([]AgentEntry, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("%w: empty input", ErrInvalidAgentsJSON)
	}

	dec := json.NewDecoder(strings.NewReader(raw))

	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidAgentsJSON, err)
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, fmt.Errorf("%w: expected JSON object", ErrInvalidAgentsJSON)
	}

	entries := make([]AgentEntry, 0)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidAgentsJSON, err)
		}
		role, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("%w: expected string key", ErrInvalidAgentsJSON)
		}

		valTok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidAgentsJSON, err)
		}
		cid, ok := valTok.(string)
		if !ok {
			return nil, fmt.Errorf("%w: value for key %q must be a string", ErrInvalidAgentsJSON, role)
		}

		entries = append(entries, AgentEntry{
			Role:           role,
			ConversationID: cid,
		})
	}

	endTok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidAgentsJSON, err)
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
		return nil, fmt.Errorf("%w: expected closing brace", ErrInvalidAgentsJSON)
	}

	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("%w: unexpected trailing data", ErrInvalidAgentsJSON)
	}

	return entries, nil
}

func parseTimestamp(ts string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02T15:04:05.999999999", ts)
}

// ParseTranscript parses a transcript.jsonl file and aggregates token counts and duration.
// Malformed JSON lines are skipped gracefully without aborting the aggregation.
func ParseTranscript(transcriptPath string) (*AgentMetrics, error) {
	f, err := os.Open(transcriptPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var (
		inTokens    int
		outTokens   int
		cacheTokens int
		timestamps  []time.Time
	)

	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var entry transcriptEntry
			if err := json.Unmarshal(trimmed, &entry); err == nil {
				valid := true
				if entry.CreatedAt != nil {
					ts, tsErr := parseTimestamp(*entry.CreatedAt)
					if tsErr != nil {
						valid = false
					} else {
						timestamps = append(timestamps, ts)
					}
				}
				if valid {
					inTokens += entry.InputTokens
					outTokens += entry.OutputTokens
					cacheTokens += entry.CacheReadTokens
				}
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, readErr
		}
	}

	var duration float64
	if len(timestamps) > 1 {
		duration = timestamps[len(timestamps)-1].Sub(timestamps[0]).Seconds()
	}

	return &AgentMetrics{
		InputTokens:     inTokens,
		OutputTokens:    outTokens,
		CacheTokens:     cacheTokens,
		TotalTokens:     inTokens + outTokens,
		DurationSeconds: duration,
	}, nil
}

// FormatDuration formats a duration in seconds as "Xm Y.Ys" when >= 60s, or "Y.Ys" when < 60s.
func FormatDuration(seconds float64) string {
	if seconds >= 60 {
		mins := int(math.Floor(seconds / 60))
		secs := math.Mod(seconds, 60)
		return fmt.Sprintf("%dm %.1fs", mins, secs)
	}
	return fmt.Sprintf("%.1fs", seconds)
}

// FormatThousands formats an integer using a comma as the thousands separator (e.g. 1250 -> "1,250").
func FormatThousands(n int) string {
	s := strconv.Itoa(n)
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign = "-"
		s = s[1:]
	}
	if len(s) <= 3 {
		return sign + s
	}

	var b strings.Builder
	b.WriteString(sign)
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		b.WriteByte(',')
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// CollectMetrics reads transcripts for each ordered AgentEntry under brainDir and aggregates totals.
// Entries without an existing transcript are skipped gracefully.
func CollectMetrics(entries []AgentEntry, brainDir string, issueNum string) MetricsReport {
	results := make([]AgentResult, 0, len(entries))
	var totals AgentMetrics

	for _, entry := range entries {
		if strings.TrimSpace(brainDir) == "" || !validConversationID(entry.ConversationID) {
			continue
		}
		transcriptPath := filepath.Join(brainDir, entry.ConversationID, ".system_generated", "logs", "transcript.jsonl")
		m, err := ParseTranscript(transcriptPath)
		if err != nil || m == nil {
			continue
		}

		results = append(results, AgentResult{
			Role:    entry.Role,
			Metrics: *m,
		})
		totals.InputTokens += m.InputTokens
		totals.OutputTokens += m.OutputTokens
		totals.CacheTokens += m.CacheTokens
		totals.TotalTokens += m.TotalTokens
		totals.DurationSeconds += m.DurationSeconds
	}

	return MetricsReport{
		Agents:   results,
		Totals:   totals,
		IssueNum: issueNum,
	}
}

// RenderTerminal formats a MetricsReport as an 82-character Unicode terminal table.
func RenderTerminal(report MetricsReport) string {
	issueHeader := ""
	if report.IssueNum != "" {
		issueHeader = fmt.Sprintf(" (ISSUE #%s)", report.IssueNum)
	}

	border := strings.Repeat("=", 82)
	sep := strings.Repeat("─", 17) + "┼" +
		strings.Repeat("─", 12) + "┼" +
		strings.Repeat("─", 14) + "┼" +
		strings.Repeat("─", 12) + "┼" +
		strings.Repeat("─", 11) + "┼" +
		strings.Repeat("─", 14)

	lines := make([]string, 0, len(report.Agents)+8)
	lines = append(lines, border)
	lines = append(lines, fmt.Sprintf(" 📊 RELATÓRIO DE TELEMETRIA DA ESTEIRA%s", issueHeader))
	lines = append(lines, border)
	lines = append(lines, fmt.Sprintf("%-16s │ %-10s │ %-12s │ %-10s │ %-9s │ %-12s",
		"Agente", "Tempo", "Input", "Output", "Cache", "Total Tokens"))
	lines = append(lines, sep)

	for _, agent := range report.Agents {
		m := agent.Metrics
		dur := FormatDuration(m.DurationSeconds)
		lines = append(lines, fmt.Sprintf("%-16s │ %-10s │ %12s │ %10s │ %9s │ %12s",
			agent.Role,
			dur,
			FormatThousands(m.InputTokens),
			FormatThousands(m.OutputTokens),
			FormatThousands(m.CacheTokens),
			FormatThousands(m.TotalTokens),
		))
	}

	t := report.Totals
	durTotal := FormatDuration(t.DurationSeconds)
	lines = append(lines, sep)
	lines = append(lines, fmt.Sprintf("%-16s │ %-10s │ %12s │ %10s │ %9s │ %12s",
		"TOTAL ESTEIRA",
		durTotal,
		FormatThousands(t.InputTokens),
		FormatThousands(t.OutputTokens),
		FormatThousands(t.CacheTokens),
		FormatThousands(t.TotalTokens),
	))
	lines = append(lines, border)

	return strings.Join(lines, "\n")
}

// RenderMarkdown formats a MetricsReport as a GitHub-Flavored Markdown table.
func RenderMarkdown(report MetricsReport) string {
	issueHeader := ""
	if report.IssueNum != "" {
		issueHeader = fmt.Sprintf(" - Issue #%s", report.IssueNum)
	}

	lines := make([]string, 0, len(report.Agents)+5)
	lines = append(lines, fmt.Sprintf("### 📊 Telemetria de Execução dos Agentes%s\n", issueHeader))
	lines = append(lines, "| Agente | Duração | Input Tokens | Output Tokens | Cache Read | Total Tokens |")
	lines = append(lines, "| :--- | :---: | :---: | :---: | :---: | :---: |")

	for _, agent := range report.Agents {
		m := agent.Metrics
		dur := FormatDuration(m.DurationSeconds)
		lines = append(lines, fmt.Sprintf("| **%s** | %s | %s | %s | %s | %s |",
			agent.Role,
			dur,
			FormatThousands(m.InputTokens),
			FormatThousands(m.OutputTokens),
			FormatThousands(m.CacheTokens),
			FormatThousands(m.TotalTokens),
		))
	}

	t := report.Totals
	durTotal := FormatDuration(t.DurationSeconds)
	lines = append(lines, fmt.Sprintf("| **TOTAL** | **%s** | **%s** | **%s** | **%s** | **%s** |\n",
		durTotal,
		FormatThousands(t.InputTokens),
		FormatThousands(t.OutputTokens),
		FormatThousands(t.CacheTokens),
		FormatThousands(t.TotalTokens),
	))

	return strings.Join(lines, "\n")
}

func validConversationID(id string) bool {
	return strings.TrimSpace(id) != "" && filepath.IsLocal(id) && filepath.Base(id) == id
}

func resolveBrainDir(flagVal string) string {
	if strings.TrimSpace(flagVal) != "" {
		return flagVal
	}
	return strings.TrimSpace(os.Getenv("MYA_BRAIN_DIR"))
}

// RunCLI parses CLI flags, collects telemetry metrics, and renders the report.
func RunCLI(args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	fs := flag.NewFlagSet("metrics-collector", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		agentsRaw string
		taskID    string
		issueNum  string
		markdown  bool
		brainDir  string
	)

	fs.StringVar(&agentsRaw, "agents", "", `JSON object mapping agent roles to conversation IDs (e.g. '{"Planner":"c1","Coder":"c2"}')`)
	fs.StringVar(&taskID, "task", "", "Optional task identifier (canonical)")
	fs.StringVar(&issueNum, "issue", "", "Optional issue number (legacy alias for --task)")
	fs.BoolVar(&markdown, "markdown", false, "Render report as GitHub-Flavored Markdown")
	fs.StringVar(&brainDir, "brain-dir", "", "Antigravity CLI brain directory (required unless MYA_BRAIN_DIR is set)")
	workflowID := fs.String("workflow", "", "Workflow ID for a local efficiency report")
	allWorkflows := fs.Bool("all", false, "Aggregate quality report across all workflows in --repo")
	repo := fs.String("repo", ".", "Repository root for --workflow or --all")
	jsonOutput := fs.Bool("json", false, "Render the workflow report as JSON")
	auditPath := fs.String("audit", "", "Project audit JSONL file (requires --labels)")
	labelsPath := fs.String("labels", "", "Project labels JSONL file (requires --audit)")
	tokenMap := fs.String("token-map", "", "JSON mapping workflow context IDs to runtime and transcript path")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	var agentMode, workflowMode, allMode, sharedWorkflowFlag, allConflict, emptyFlag bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "agents", "task", "issue", "brain-dir", "markdown":
			agentMode = true
			allConflict = true
		case "all":
			allMode = true
		case "repo", "json":
			sharedWorkflowFlag = true
			emptyFlag = emptyFlag || strings.TrimSpace(f.Value.String()) == ""
		default:
			workflowMode = true
			allConflict = true
			emptyFlag = emptyFlag || strings.TrimSpace(f.Value.String()) == ""
		}
	})
	if allMode {
		if fs.NArg() != 0 || allConflict || emptyFlag {
			fmt.Fprintln(stderr, "Use --all apenas com --repo e --json (não combine com --workflow, --agents, --audit, --labels, --token-map, --brain-dir, --task, --issue ou --markdown)")
			return 1
		}
		if !*allWorkflows {
			fmt.Fprintln(stderr, "Informe --all para gerar o relatório agregado de qualidade")
			return 1
		}
		report, err := QualityReport(*repo)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if *jsonOutput {
			err = json.NewEncoder(stdout).Encode(report)
		} else {
			_, err = fmt.Fprint(stdout, RenderQualityReport(report))
		}
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	if sharedWorkflowFlag {
		workflowMode = true
	}
	if fs.NArg() != 0 || (workflowMode && agentMode) || emptyFlag {
		fmt.Fprintln(stderr, "Use --all, --workflow ID ou --agents JSON com as opções correspondentes")
		return 1
	}
	if workflowMode {
		if *workflowID == "" || (*auditPath == "") != (*labelsPath == "") {
			fmt.Fprintln(stderr, "Informe --workflow ID e use --audit e --labels juntos")
			return 1
		}
		report, err := WorkflowReport(*repo, *workflowID, *auditPath, *labelsPath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		tokens, err := WorkflowTokens(*repo, *tokenMap, report.Contexts)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		result := workflowMetrics{Report: report, Tokens: tokens}
		if tokens == nil {
			result.Gaps = append(result.Gaps, "No token usage available for the linked contexts")
		}
		if *jsonOutput {
			err = json.NewEncoder(stdout).Encode(result)
		} else {
			_, err = fmt.Fprint(stdout, result.render())
		}
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}

	if strings.TrimSpace(agentsRaw) == "" {
		fmt.Fprintln(stderr, "Erro: --agents é obrigatório")
		return 1
	}

	entries, err := ParseAgentsJSON(agentsRaw)
	if err != nil {
		fmt.Fprintf(stderr, "Erro ao parsear --agents JSON: %v\n", err)
		return 1
	}

	resolvedTaskID := issueNum
	if strings.TrimSpace(taskID) != "" {
		resolvedTaskID = taskID
	}

	resolvedBrainDir := resolveBrainDir(brainDir)
	if resolvedBrainDir == "" {
		fmt.Fprintln(stderr, "Erro: informe --brain-dir ou defina MYA_BRAIN_DIR")
		return 1
	}
	for _, entry := range entries {
		if !validConversationID(entry.ConversationID) {
			fmt.Fprintln(stderr, "Erro: cada ID de conversa em --agents deve ser um nome de diretório local")
			return 1
		}
	}
	report := CollectMetrics(entries, resolvedBrainDir, resolvedTaskID)

	if markdown {
		fmt.Fprintln(stdout, RenderMarkdown(report))
	} else {
		fmt.Fprintln(stdout, RenderTerminal(report))
	}
	return 0
}

type workflowMetrics struct {
	Report
	Tokens *TokenTotals `json:"tokens"`
}

func metricValue[T any](value *T) string {
	if value == nil {
		return "indisponível"
	}
	return fmt.Sprint(*value)
}

func metricKeys[T any](values map[string]T) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func workflowText(value string) string {
	quoted := strconv.Quote(value)
	return quoted[1 : len(quoted)-1]
}

func (r workflowMetrics) render() string {
	var out strings.Builder
	fmt.Fprintf(&out, "Workflow %s (%s)\n", workflowText(r.WorkflowID), workflowText(r.Status))
	fmt.Fprintf(&out, "Duração em segundos %s\n", metricValue(r.TotalSeconds))
	fmt.Fprintf(&out, "Espera por aprovação em segundos %s\n", metricValue(r.ApprovalWaitSeconds))
	if r.PhaseSeconds == nil {
		fmt.Fprintln(&out, "Tempos por fase indisponíveis")
	}
	for _, phase := range metricKeys(r.PhaseSeconds) {
		fmt.Fprintf(&out, "Fase %s em segundos %v\n", workflowText(phase), r.PhaseSeconds[phase])
	}
	fmt.Fprintf(&out, "Decisões humanas %s\n", metricValue(r.Interventions))
	if r.Bolts == nil {
		fmt.Fprintln(&out, "Devoluções e achados por Bolt indisponíveis")
	}
	for _, id := range metricKeys(r.Bolts) {
		bolt := r.Bolts[id]
		fmt.Fprintf(&out, "Bolt %s | devoluções %d | achados %d\n", workflowText(id), bolt.Rework, bolt.Findings)
	}
	fmt.Fprintf(&out, "Rótulos %s | falsos positivos %s\n", metricValue(r.Labeled), metricValue(r.FalsePositives))
	if r.Tokens == nil {
		fmt.Fprintln(&out, "Tokens indisponíveis")
	} else {
		fmt.Fprintf(&out, "Tokens de entrada %d | saída %d | cache %s | total %d\n",
			r.Tokens.Input, r.Tokens.Output, metricValue(r.Tokens.Cache), r.Tokens.Total)
	}
	for _, gap := range r.Gaps {
		fmt.Fprintf(&out, "Lacuna — %s\n", workflowText(gap))
	}
	return out.String()
}
