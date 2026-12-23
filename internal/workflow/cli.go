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
	State     *WorkflowState `json:"state,omitempty"`
	Directive *Directive     `json:"directive,omitempty"`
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
		fmt.Fprintln(stderr, "Usage: mya workflow <start|next|report|approve|cancel|amend-targets|status|list|deps|wait> [flags] [id]")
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
	owner := fs.String("owner", callerSession, "Owner session ID binding this workflow")
	var dependsOn stringSliceFlag
	fs.Var(&dependsOn, "depends-on", "Workflow ID dependency (repeatable or comma-separated)")
	waitTimeout := fs.Duration("timeout", 10*time.Minute, "Maximum time to wait for dependencies")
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
			fs.PrintDefaults()
		}
	}
	if err := fs.Parse(rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	positionals := fs.Args()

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
		state, directive, err := engine.Start(StartRequest{
			Intent:       *intent,
			Scope:        Scope(*scope),
			RunIdeation:  *runIdeation,
			OwnerSession: *owner,
			DependsOn:    dependsOn,
		}, time.Now().UTC())
		if err != nil {
			recordWorkflowAudit(*repoDir, action, "", "", false, err.Error(), started)
			return workflowCLIError(stderr, action, err)
		}
		recordWorkflowAudit(*repoDir, action, state.ID, string(state.Stage), true, "", started)
		return emitWorkflowOutput(stdout, stderr, *asJSON, action, cliOutput{State: &state, Directive: &directive})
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
			return emitWorkflowOutput(stdout, stderr, *asJSON, action, cliOutput{State: &state, Directive: &directive})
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
			return emitWorkflowOutput(stdout, stderr, *asJSON, action, cliOutput{State: &state, Directive: &directive})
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
		return emitWorkflowOutput(stdout, stderr, *asJSON, action, cliOutput{State: &state, Directive: &directive})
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
			if len(state.DependsOn) > 0 {
				line += "\tdeps=" + strings.Join(state.DependsOn, ",")
			}
			fmt.Fprintln(stdout, line)
		}
		return 0
	case "deps":
		if len(positionals) != 1 || strings.TrimSpace(positionals[0]) == "" {
			return workflowCLIError(stderr, action, errors.New("expected exactly one workflow id"))
		}
		statuses, err := engine.DependenciesStatus(strings.TrimSpace(positionals[0]))
		if err != nil {
			return workflowCLIError(stderr, action, err)
		}
		if *asJSON {
			return encodeWorkflowJSON(stdout, stderr, statuses)
		}
		if len(statuses) == 0 {
			fmt.Fprintln(stdout, "No dependencies.")
			return 0
		}
		for _, dep := range statuses {
			fmt.Fprintf(stdout, "%s\t%s\t%s/%s\tterminal=%t\n", dep.ID, dep.Status, dep.Phase, dep.Stage, dep.Terminal)
		}
		return 0
	case "wait":
		if len(positionals) == 0 {
			return workflowCLIError(stderr, action, errors.New("expected at least one workflow id"))
		}
		waitCtx, cancel := context.WithTimeout(ctx, *waitTimeout)
		defer cancel()
		res, err := engine.WaitDependencies(waitCtx, positionals, 250*time.Millisecond)
		if err != nil && !res.TimedOut {
			return workflowCLIError(stderr, action, err)
		}
		if *asJSON {
			if rc := encodeWorkflowJSON(stdout, stderr, res); rc != 0 {
				return rc
			}
			if !res.Completed {
				return 1
			}
			return 0
		}
		for _, dep := range res.Dependencies {
			fmt.Fprintf(stdout, "%s\t%s\t%s/%s\tterminal=%t\n", dep.ID, dep.Status, dep.Phase, dep.Stage, dep.Terminal)
		}
		if res.TimedOut {
			fmt.Fprintf(stderr, "FAIL [workflow/wait]: timed out waiting for dependencies: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "PASS [workflow/wait]: all dependencies reached terminal status")
		return 0
	default:
		fmt.Fprintf(stderr, "FAIL [workflow]: unknown action %q (expected: start, next, report, approve, cancel, amend-targets, status, list, deps, wait)\n", action)
		return 1
	}
	return 1
}

func decodeWorkflowInput(r io.Reader, target any) error {
	if r == nil {
		return fmt.Errorf("JSON input is required on stdin (valid outcomes: complete, needs-revision, failed; example: %s)", reportJSONExample)
	}
	decoder := json.NewDecoder(io.LimitReader(r, maxWorkflowInputBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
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
