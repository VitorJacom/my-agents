package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/VitorJacom/my-agents/internal/audit"
)

const maxWorkflowInputBytes = 1 << 20

type cliOutput struct {
	State        *WorkflowState       `json:"-"`
	CompactState *compactStateSummary `json:"-"`
	Directive    *Directive           `json:"directive,omitempty"`
}

func (o cliOutput) MarshalJSON() ([]byte, error) {
	var state any = o.State
	if o.CompactState != nil {
		state = o.CompactState
	}
	return json.Marshal(struct {
		State     any        `json:"state,omitempty"`
		Directive *Directive `json:"directive,omitempty"`
	}{State: state, Directive: o.Directive})
}

func (o *cliOutput) UnmarshalJSON(data []byte) error {
	var raw struct {
		State     json.RawMessage `json:"state"`
		Directive *Directive      `json:"directive"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	o.Directive = raw.Directive
	if len(raw.State) == 0 || string(raw.State) == "null" {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw.State, &fields); err != nil {
		return err
	}
	if _, full := fields["schema_version"]; full {
		return json.Unmarshal(raw.State, &o.State)
	}
	var summary compactStateSummary
	if err := json.Unmarshal(raw.State, &summary); err != nil {
		return err
	}
	o.CompactState = &summary
	o.State = &WorkflowState{
		ID: summary.ID, OwnerSession: summary.OwnerSession, Intent: summary.Intent, Scope: summary.Scope,
		RunIdeation: summary.RunIdeation, TwoDecisions: summary.TwoDecisions,
		Runtime: summary.Runtime, DelegationProfile: summary.DelegationProfile,
		Phase: summary.Phase, Stage: summary.Stage, Status: summary.Status,
		Sequence: summary.Sequence, BoltIndex: summary.BoltIndex, PendingApproval: summary.PendingApproval,
	}
	return nil
}

type compactStateSummary struct {
	ID                string            `json:"id"`
	OwnerSession      string            `json:"owner_session,omitempty"`
	Intent            string            `json:"intent"`
	Scope             Scope             `json:"scope"`
	RunIdeation       bool              `json:"run_ideation,omitempty"`
	TwoDecisions      bool              `json:"two_decisions,omitempty"`
	Runtime           string            `json:"runtime,omitempty"`
	DelegationProfile DelegationProfile `json:"delegation_profile,omitempty"`
	Phase             Phase             `json:"phase"`
	Stage             Stage             `json:"stage"`
	Status            WorkflowStatus    `json:"status"`
	Sequence          uint64            `json:"sequence"`
	BoltIndex         int               `json:"bolt_index,omitempty"`
	PendingApproval   *ApprovalRequest  `json:"pending_approval,omitempty"`
}

func compactSummary(state WorkflowState) *compactStateSummary {
	return &compactStateSummary{
		ID: state.ID, OwnerSession: state.OwnerSession, Intent: state.Intent, Scope: state.Scope,
		RunIdeation: state.RunIdeation, TwoDecisions: state.TwoDecisions,
		Runtime: state.Runtime, DelegationProfile: state.DelegationProfile,
		Phase: state.Phase, Stage: state.Stage, Status: state.Status,
		Sequence: state.Sequence, BoltIndex: state.BoltIndex, PendingApproval: state.PendingApproval,
	}
}

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(value string) error {
	for _, part := range strings.Split(value, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			*s = append(*s, trimmed)
		}
	}
	return nil
}

// RunCLI executes the workflow lifecycle subcommand.
func RunCLI(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, "Usage: mya workflow <start|next|report|approve|cancel|handoff|amend-targets|status|list> [flags] [id]")
		return 1
	}

	action, rest := args[0], args[1:]
	callerSession := os.Getenv("MYA_SESSION_ID")
	fs := flag.NewFlagSet("workflow "+action, flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoDir := fs.String("repo", ".", "Repository root")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	intent := fs.String("intent", "", "Original task intent")
	scope := fs.String("scope", string(ScopeFeature), "Workflow scope: quick, feature, or deep")
	runIdeation := fs.Bool("ideation", false, "Run an explicit Ideation stage")
	twoDecisions := fs.Bool("two-decisions", false, "Use one plan and one final approval for quick/feature workflows without ideation")
	runtimeFlag := fs.String("runtime", "", "Target runtime for global defaults (e.g. codex, agy)")
	delegationFlag := fs.String("delegation", "", "Delegation profile: standard or lean")
	owner := fs.String("owner", callerSession, "Owner session ID binding this workflow")
	releaseFlag := fs.Bool("release", false, "Release workflow ownership for cross-session handoff")
	claimFlag := fs.Bool("claim", false, "Claim workflow ownership for the detected session")
	approveYes := fs.Bool("yes", false, "Approve the pending human gate without JSON input")
	approveYesShort := fs.Bool("y", false, "Shorthand for --yes")
	approveRevise := fs.Bool("revise", false, "Request revision on the pending human gate without JSON input")
	approveReject := fs.Bool("reject", false, "Reject/close the pending human gate without JSON input")
	approveComment := fs.String("comment", "", "Optional comment for approve/revise/reject/cancel/amend-targets")
	boltFlag := fs.String("bolt", "", "Target Bolt ID for amend-targets")
	var addTargets stringSliceFlag
	fs.Var(&addTargets, "add", "Target file path to add (repeatable or comma-separated) for amend-targets")
	if action == "report" {
		fs.Usage = func() {
			fmt.Fprintln(stderr, "Usage: mya workflow report [--repo <dir>] [--json] <wf-id>")
			fmt.Fprintln(stderr, "Reads a single StageResult JSON object from stdin.")
			fmt.Fprintln(stderr, "Valid outcomes: complete, needs-revision, failed")
			fmt.Fprintf(stderr, "Example: %s\n", reportJSONExample)
			fmt.Fprintln(stderr, `Evidence item shape: {"gate":"unit-tests","verdict":"PASS","checks":[{"command":"go test ./...","exit_code":0}]}`)
			fs.PrintDefaults()
		}
	}
	type boolFlagger interface {
		IsBoolFlag() bool
	}
	valueFlags := make(map[string]bool)
	fs.VisitAll(func(f *flag.Flag) {
		if bf, ok := f.Value.(boolFlagger); ok && bf.IsBoolFlag() {
			return
		}
		valueFlags[f.Name] = true
	})
	if err := fs.Parse(reorderInterspersedFlags(rest, valueFlags)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	positionals := fs.Args()
	twoDecisionsSet := false
	delegationSet := false
	ownerSet := false
	runtimeSet := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "two-decisions":
			twoDecisionsSet = true
		case "delegation":
			delegationSet = true
		case "owner":
			ownerSet = true
		case "runtime":
			runtimeSet = true
		}
	})
	if twoDecisionsSet && action != "start" {
		return workflowCLIError(stderr, action, errors.New("--two-decisions requires workflow start"))
	}
	if delegationSet && action != "start" && action != "handoff" {
		return workflowCLIError(stderr, action, errors.New("--delegation requires workflow start or handoff"))
	}

	engine, err := Open(*repoDir)
	if err != nil {
		return workflowCLIError(stderr, action, err)
	}

	switch action {
	case "start":
		started := time.Now()
		if len(positionals) != 0 {
			recordWorkflowAudit(*repoDir, action, "", "", false, "start does not accept a workflow id", started)
			return workflowCLIError(stderr, action, errors.New("start does not accept a workflow id"))
		}
		resolvedRuntime := detectRuntime(*runtimeFlag)
		resolvedTwoDecisions := *twoDecisions
		if !twoDecisionsSet {
			parsedScope := Scope(*scope)
			if (parsedScope == ScopeQuick || parsedScope == ScopeFeature) && !*runIdeation {
				resolvedTwoDecisions = loadRuntimeTwoDecisionsDefault(resolvedRuntime)
			}
		}
		resolvedDelegation := DelegationProfile(strings.ToLower(strings.TrimSpace(*delegationFlag)))
		if delegationSet {
			if resolvedDelegation == "" {
				err := fmt.Errorf("%w: delegation_profile must be standard or lean", ErrInvalidRequest)
				recordWorkflowAudit(*repoDir, action, "", "", false, err.Error(), started)
				return workflowCLIError(stderr, action, err)
			}
		} else {
			resolvedDelegation = loadRuntimeDelegationDefault(resolvedRuntime)
		}
		state, directive, err := engine.Start(StartRequest{
			Intent:            *intent,
			Scope:             Scope(*scope),
			RunIdeation:       *runIdeation,
			TwoDecisions:      resolvedTwoDecisions,
			Runtime:           resolvedRuntime,
			DelegationProfile: resolvedDelegation,
			OwnerSession:      *owner,
		}, time.Now().UTC())
		if err != nil {
			recordWorkflowAudit(*repoDir, action, "", "", false, err.Error(), started)
			return workflowCLIError(stderr, action, err)
		}
		recordWorkflowAudit(*repoDir, action, state.ID, string(state.Stage), true, "", started)
		return emitWorkflowOutput(stdout, stderr, *asJSON, action, cliOutput{State: &state, CompactState: compactSummary(state), Directive: &directive})
	case "approve":
		started := time.Now()
		var errBuf bytes.Buffer
		rc := runApproveAction(engine, positionals, approveOptions{
			Yes:     *approveYes || *approveYesShort,
			Revise:  *approveRevise,
			Reject:  *approveReject,
			Comment: *approveComment,
			AsJSON:  *asJSON,
		}, stdin, stdout, io.MultiWriter(stderr, &errBuf))
		wfID := ""
		stage := ""
		if len(positionals) == 1 {
			wfID = strings.TrimSpace(positionals[0])
			if st, stErr := engine.State(wfID); stErr == nil {
				stage = string(st.Stage)
			}
		}
		reason := ""
		if rc != 0 {
			reason = strings.TrimSpace(errBuf.String())
		}
		recordWorkflowAudit(*repoDir, action, wfID, stage, rc == 0, reason, started)
		return rc
	case "next", "report", "status":
		if len(positionals) != 1 || strings.TrimSpace(positionals[0]) == "" {
			return workflowCLIError(stderr, action, errors.New("expected exactly one workflow id"))
		}
		id := positionals[0]
		switch action {
		case "next":
			directive, err := engine.Next(id)
			if err != nil {
				return workflowCLIError(stderr, action, err)
			}
			state, err := engine.State(id)
			if err != nil {
				return workflowCLIError(stderr, action, err)
			}
			return emitWorkflowOutput(stdout, stderr, *asJSON, action, cliOutput{State: &state, CompactState: compactSummary(state), Directive: &directive})
		case "report":
			started := time.Now()
			var result StageResult
			if err := decodeWorkflowInput(stdin, &result); err != nil {
				recordWorkflowAudit(*repoDir, action, id, "", false, err.Error(), started)
				return workflowCLIError(stderr, action, err)
			}
			directive, err := engine.ReportAs(id, result, callerSession, time.Now().UTC())
			if err != nil {
				recordWorkflowAudit(*repoDir, action, id, string(result.Stage), false, err.Error(), started)
				return workflowCLIError(stderr, action, err)
			}
			state, err := engine.State(id)
			if err != nil {
				recordWorkflowAudit(*repoDir, action, id, string(result.Stage), false, err.Error(), started)
				return workflowCLIError(stderr, action, err)
			}
			recordWorkflowAudit(*repoDir, action, state.ID, string(state.Stage), true, "", started)
			return emitWorkflowOutput(stdout, stderr, *asJSON, action, cliOutput{State: &state, CompactState: compactSummary(state), Directive: &directive})
		case "status":
			state, err := engine.State(id)
			if err != nil {
				return workflowCLIError(stderr, action, err)
			}
			return emitWorkflowOutput(stdout, stderr, *asJSON, action, cliOutput{State: &state})
		}
	case "cancel":
		started := time.Now()
		if len(positionals) != 1 || strings.TrimSpace(positionals[0]) == "" {
			recordWorkflowAudit(*repoDir, action, "", "", false, "expected exactly one workflow id", started)
			return workflowCLIError(stderr, action, errors.New("expected exactly one workflow id"))
		}
		id := strings.TrimSpace(positionals[0])
		state, err := engine.CancelAs(id, *approveComment, callerSession, time.Now().UTC())
		if err != nil {
			recordWorkflowAudit(*repoDir, action, id, "", false, err.Error(), started)
			return workflowCLIError(stderr, action, err)
		}
		recordWorkflowAudit(*repoDir, action, state.ID, string(state.Stage), true, "", started)
		return emitWorkflowOutput(stdout, stderr, *asJSON, action, cliOutput{State: &state})
	case "handoff":
		started := time.Now()
		if len(positionals) != 1 || strings.TrimSpace(positionals[0]) == "" {
			recordWorkflowAudit(*repoDir, action, "", "", false, "expected exactly one workflow id", started)
			return workflowCLIError(stderr, action, errors.New("expected exactly one workflow id"))
		}
		id := strings.TrimSpace(positionals[0])
		handoffCaller := detectSessionID()
		if *claimFlag && (*releaseFlag || ownerSet) {
			err := fmt.Errorf("%w: --claim cannot be combined with --release or --owner", ErrInvalidRequest)
			recordWorkflowAudit(*repoDir, action, id, "", false, err.Error(), started)
			return workflowCLIError(stderr, action, err)
		}
		req := HandoffRequest{
			ReleaseOwner: *releaseFlag,
			Comment:      *approveComment,
		}
		if *claimFlag {
			if handoffCaller == "" {
				err := fmt.Errorf("%w: --claim requires a detected session ID (MYA_SESSION_ID, CODEX_THREAD_ID, ANTIGRAVITY_SESSION_ID, or AGY_SESSION_ID)", ErrInvalidRequest)
				recordWorkflowAudit(*repoDir, action, id, "", false, err.Error(), started)
				return workflowCLIError(stderr, action, err)
			}
			req.OwnerSession = handoffCaller
		} else if ownerSet {
			req.OwnerSession = strings.TrimSpace(*owner)
		}
		if runtimeSet {
			rt := strings.ToLower(strings.TrimSpace(*runtimeFlag))
			req.Runtime = rt
			if !delegationSet && validRuntime(rt) {
				req.DelegationProfile = loadRuntimeDelegationDefault(rt)
			}
		}
		if delegationSet {
			req.DelegationProfile = DelegationProfile(strings.ToLower(strings.TrimSpace(*delegationFlag)))
			if req.DelegationProfile == "" {
				err := fmt.Errorf("%w: delegation_profile must be standard or lean", ErrInvalidRequest)
				recordWorkflowAudit(*repoDir, action, id, "", false, err.Error(), started)
				return workflowCLIError(stderr, action, err)
			}
		}
		var (
			state     WorkflowState
			directive Directive
		)
		if handoffCaller == "" {
			state, directive, err = engine.Handoff(id, req, time.Now().UTC())
		} else {
			state, directive, err = engine.HandoffAs(id, req, handoffCaller, time.Now().UTC())
		}
		if err != nil {
			recordWorkflowAudit(*repoDir, action, id, "", false, err.Error(), started)
			return workflowCLIError(stderr, action, err)
		}
		recordWorkflowAudit(*repoDir, action, state.ID, string(state.Stage), true, "", started)
		return emitWorkflowOutput(stdout, stderr, *asJSON, action, cliOutput{State: &state, CompactState: compactSummary(state), Directive: &directive})
	case "amend-targets":
		started := time.Now()
		if len(positionals) != 1 || strings.TrimSpace(positionals[0]) == "" {
			recordWorkflowAudit(*repoDir, action, "", "", false, "expected exactly one workflow id", started)
			return workflowCLIError(stderr, action, errors.New("expected exactly one workflow id"))
		}
		id := strings.TrimSpace(positionals[0])
		directive, err := engine.AmendBoltTargetsAs(id, *boltFlag, addTargets, *approveComment, callerSession, time.Now().UTC())
		if err != nil {
			recordWorkflowAudit(*repoDir, action, id, "", false, err.Error(), started)
			return workflowCLIError(stderr, action, err)
		}
		state, err := engine.State(id)
		if err != nil {
			recordWorkflowAudit(*repoDir, action, id, "", false, err.Error(), started)
			return workflowCLIError(stderr, action, err)
		}
		recordWorkflowAudit(*repoDir, action, state.ID, string(state.Stage), true, "", started)
		return emitWorkflowOutput(stdout, stderr, *asJSON, action, cliOutput{State: &state, CompactState: compactSummary(state), Directive: &directive})
	case "list":
		if len(positionals) != 0 {
			return workflowCLIError(stderr, action, errors.New("list does not accept a workflow id"))
		}
		states, err := engine.List()
		if err != nil {
			return workflowCLIError(stderr, action, err)
		}
		if *asJSON {
			return encodeWorkflowJSON(stdout, stderr, states)
		}
		if len(states) == 0 {
			fmt.Fprintln(stdout, "No workflows.")
			return 0
		}
		for _, state := range states {
			line := fmt.Sprintf("%s\t%s\t%s\t%s/%s", state.ID, state.Status, state.Scope, state.Phase, state.Stage)
			if state.OwnerSession != "" {
				line += "\towner=" + state.OwnerSession
			}
			fmt.Fprintln(stdout, line)
		}
		return 0
	default:
		fmt.Fprintf(stderr, "FAIL [workflow]: unknown action %q (expected: start, next, report, approve, cancel, handoff, amend-targets, status, list)\n", action)
		return 1
	}
	return 1
}

// reorderInterspersedFlags moves flag tokens placed after positional arguments
// ahead of them so Go's flag.FlagSet accepts forms like "report wf-123 --json".
// Reordering stops at the "--" flag terminator.
func reorderInterspersedFlags(args []string, valueFlags map[string]bool) []string {
	var flags []string
	var positionals []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			out := make([]string, 0, len(args))
			out = append(out, flags...)
			out = append(out, "--")
			out = append(out, positionals...)
			out = append(out, args[i+1:]...)
			return out
		}
		if len(arg) > 1 && arg[0] == '-' {
			flags = append(flags, arg)
			if !strings.Contains(arg, "=") {
				name := arg[1:]
				if strings.HasPrefix(arg, "--") {
					name = arg[2:]
				}
				if valueFlags[name] && i+1 < len(args) {
					i++
					flags = append(flags, args[i])
				}
			}
			continue
		}
		positionals = append(positionals, arg)
	}
	out := make([]string, 0, len(args))
	out = append(out, flags...)
	out = append(out, positionals...)
	return out
}

var unknownFieldHints = map[string]string{
	"phase":      `did you mean "stage"?`,
	"summary":    `did you mean "findings"?`,
	"notes":      `did you mean "findings"?`,
	"message":    `did you mean "findings"?`,
	"status":     `did you mean "outcome"?`,
	"result":     `did you mean "outcome"?`,
	"bolt":       `did you mean "bolt_id"?`,
	"sandbox":    `did you mean "sandbox_path"?`,
	"context":    `did you mean "context_id"?`,
	"checks":     `did you mean "evidence"?`,
	"depends_on": `did you mean "dependencies"?`,
	"name":       `did you mean "command" (for EvidenceCheck)?`,
}

func unknownFieldSuggestion(err error) string {
	if err == nil {
		return ""
	}
	const prefix = `json: unknown field "`
	msg := err.Error()
	idx := strings.Index(msg, prefix)
	if idx < 0 {
		return ""
	}
	rest := msg[idx+len(prefix):]
	end := strings.IndexByte(rest, '"')
	if end <= 0 {
		return ""
	}
	if hint, ok := unknownFieldHints[rest[:end]]; ok {
		return hint
	}
	return ""
}

func decodeWorkflowInput(r io.Reader, target any) error {
	if r == nil {
		return fmt.Errorf("JSON input is required on stdin (valid outcomes: complete, needs-revision, failed; example: %s)", reportJSONExample)
	}
	decoder := json.NewDecoder(io.LimitReader(r, maxWorkflowInputBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		if hint := unknownFieldSuggestion(err); hint != "" {
			return fmt.Errorf("invalid JSON input: %w (%s; valid outcomes: complete, needs-revision, failed; example: %s)", err, hint, reportJSONExample)
		}
		return fmt.Errorf("invalid JSON input: %w (valid outcomes: complete, needs-revision, failed; example: %s)", err, reportJSONExample)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return errors.New("JSON input must contain exactly one value")
		}
		return fmt.Errorf("invalid trailing JSON input: %w", err)
	}
	return nil
}

func emitWorkflowOutput(stdout, stderr io.Writer, asJSON bool, action string, value cliOutput) int {
	if asJSON {
		if action == "start" || action == "next" || action == "report" || action == "amend-targets" || action == "handoff" {
			value.State = nil
		}
		return encodeWorkflowJSON(stdout, stderr, value)
	}
	if value.State == nil {
		fmt.Fprintf(stdout, "PASS [workflow/%s]\n", action)
		return 0
	}
	state := value.State
	fmt.Fprintf(stdout, "PASS [workflow/%s]: %s (%s, %s/%s)\n", action, state.ID, state.Status, state.Phase, state.Stage)
	if value.Directive != nil {
		fmt.Fprintf(stdout, "Next: %s", value.Directive.Kind)
		if value.Directive.Role != "" {
			fmt.Fprintf(stdout, " %s", value.Directive.Role)
		}
		if value.Directive.Task != "" {
			fmt.Fprintf(stdout, " — %s", value.Directive.Task)
		}
		fmt.Fprintln(stdout)
		if value.Directive.EventID != "" {
			fmt.Fprintf(stdout, "Approval event: %s (%s)\n", value.Directive.EventID, value.Directive.Fingerprint)
		}
	}
	if action == "status" {
		hasAmendments := false
		for _, bolt := range state.Bolts {
			if len(bolt.TargetAmendments) > 0 {
				hasAmendments = true
				break
			}
		}
		if hasAmendments {
			fmt.Fprintln(stdout, "Target amendments:")
			for _, bolt := range state.Bolts {
				for _, am := range bolt.TargetAmendments {
					if am.Reason != "" {
						fmt.Fprintf(stdout, "  - %s: +%s (%s)\n", bolt.ID, strings.Join(am.Paths, ", "), am.Reason)
					} else {
						fmt.Fprintf(stdout, "  - %s: +%s\n", bolt.ID, strings.Join(am.Paths, ", "))
					}
				}
			}
		}
	}
	return 0
}

func encodeWorkflowJSON(w, errWriter io.Writer, value any) int {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		fmt.Fprintf(errWriter, "FAIL [workflow/output]: %v\n", err)
		return 1
	}
	return 0
}

func workflowCLIError(stderr io.Writer, action string, err error) int {
	fmt.Fprintf(stderr, "FAIL [workflow/%s]: %v\n", action, err)
	return 1
}

func recordWorkflowAudit(repoDir, action, workflowID, stage string, ok bool, reason string, started time.Time) {
	decision := "fail"
	if ok {
		decision = "pass"
	}
	audit.Record(repoDir, audit.LoadRepoAuditLog(repoDir), audit.Entry{
		Event:      "workflow",
		Runtime:    "cli",
		CWD:        repoDir,
		Decision:   decision,
		Category:   "workflow",
		Rule:       "workflow-" + action,
		Reason:     reason,
		WorkflowID: workflowID,
		Stage:      stage,
		DurationMS: time.Since(started).Milliseconds(),
	})
}
