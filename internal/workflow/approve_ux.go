package workflow

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

type approveOptions struct {
	Yes     bool
	Revise  bool
	Reject  bool
	Comment string
	AsJSON  bool
}

func runApproveAction(engine *Engine, positionals []string, opts approveOptions, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(positionals) > 1 {
		return workflowCLIError(stderr, "approve", errors.New("expected at most one workflow id"))
	}

	kindCount := 0
	var flagKind DecisionKind
	if opts.Yes {
		kindCount++
		flagKind = DecisionApprove
	}
	if opts.Revise {
		kindCount++
		flagKind = DecisionRevise
	}
	if opts.Reject {
		kindCount++
		flagKind = DecisionReject
	}
	if kindCount > 1 {
		return workflowCLIError(stderr, "approve", errors.New("specify at most one of --yes, --revise, or --reject"))
	}

	var id string
	if len(positionals) == 1 {
		id = strings.TrimSpace(positionals[0])
	}
	if id == "" {
		resolvedID, err := resolveSinglePendingWorkflow(engine)
		if err != nil {
			return workflowCLIError(stderr, "approve", err)
		}
		id = resolvedID
	}

	state, err := engine.State(id)
	if err != nil {
		return workflowCLIError(stderr, "approve", err)
	}

	var decision HumanDecision
	ergonomic := false
	if kindCount == 1 {
		if state.PendingApproval == nil {
			return workflowCLIError(stderr, "approve", fmt.Errorf("%w: workflow %s has no pending approval", ErrApprovalMismatch, id))
		}
		decision = HumanDecision{
			Kind:        flagKind,
			Gate:        state.PendingApproval.Gate,
			EventID:     state.PendingApproval.EventID,
			Fingerprint: state.PendingApproval.Fingerprint,
			Comment:     strings.TrimSpace(opts.Comment),
		}
		ergonomic = true
	} else {
		var raw []byte
		if stdin != nil {
			raw, err = io.ReadAll(io.LimitReader(stdin, maxWorkflowInputBytes))
			if err != nil {
				return workflowCLIError(stderr, "approve", fmt.Errorf("read stdin: %w", err))
			}
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 && trimmed[0] == '{' {
			if err := decodeWorkflowInput(bytes.NewReader(raw), &decision); err != nil {
				return workflowCLIError(stderr, "approve", err)
			}
		} else {
			if state.PendingApproval == nil {
				return workflowCLIError(stderr, "approve", fmt.Errorf("%w: workflow %s has no pending approval", ErrApprovalMismatch, id))
			}
			promptDecision, err := promptHumanDecision(state, bytes.NewReader(raw), stdout, opts.Comment)
			if err != nil {
				return workflowCLIError(stderr, "approve", err)
			}
			decision = promptDecision
			ergonomic = true
		}
	}

	now := time.Now().UTC()
	directive, err := engine.Approve(id, decision, now)
	if err != nil {
		return workflowCLIError(stderr, "approve", err)
	}
	updated, err := engine.State(id)
	if err != nil {
		return workflowCLIError(stderr, "approve", err)
	}

	// For quick-scope workflows (single Bolt), approving inception-specification
	// via the ergonomic CLI automatically confirms the paired bolt-plan gate so
	// the developer only approves once before Construction begins.
	if ergonomic && decision.Kind == DecisionApprove && updated.Scope == ScopeQuick && !updated.TwoDecisions &&
		decision.Gate == GateInception && updated.PendingApproval != nil && updated.PendingApproval.Gate == GateBoltPlan {
		chained := HumanDecision{
			Kind:        DecisionApprove,
			Gate:        updated.PendingApproval.Gate,
			EventID:     updated.PendingApproval.EventID,
			Fingerprint: updated.PendingApproval.Fingerprint,
			Comment:     decision.Comment,
		}
		directive, err = engine.Approve(id, chained, now.Add(time.Millisecond))
		if err != nil {
			return workflowCLIError(stderr, "approve", err)
		}
		updated, err = engine.State(id)
		if err != nil {
			return workflowCLIError(stderr, "approve", err)
		}
	}

	return emitWorkflowOutput(stdout, stderr, opts.AsJSON, "approve", cliOutput{State: &updated, Directive: &directive})
}

func resolveSinglePendingWorkflow(engine *Engine) (string, error) {
	states, err := engine.List()
	if err != nil {
		return "", err
	}
	var pending []string
	for _, st := range states {
		if st.Status == StatusAwaitingApproval && st.PendingApproval != nil {
			pending = append(pending, st.ID)
		}
	}
	switch len(pending) {
	case 0:
		return "", errors.New("no workflow awaiting human approval")
	case 1:
		return pending[0], nil
	default:
		return "", fmt.Errorf("multiple workflows awaiting approval (%s); specify a workflow id", strings.Join(pending, ", "))
	}
}

func promptHumanDecision(state WorkflowState, input io.Reader, out io.Writer, comment string) (HumanDecision, error) {
	if state.PendingApproval == nil {
		return HumanDecision{}, ErrApprovalMismatch
	}
	fmt.Fprintf(out, "Workflow: %s (%s, %s/%s)\n", state.ID, state.Scope, state.Phase, state.Stage)
	fmt.Fprintf(out, "Gate:     %s — %s\n", state.PendingApproval.Gate, state.PendingApproval.Subject)
	if len(state.Bolts) > 0 {
		parts := make([]string, 0, len(state.Bolts))
		for _, b := range state.Bolts {
			parts = append(parts, fmt.Sprintf("%s [%s]", b.ID, strings.Join(b.TargetFiles, ", ")))
		}
		fmt.Fprintf(out, "Bolts:    %s\n", strings.Join(parts, "; "))
	}
	fmt.Fprint(out, "Decision  [a]pprove / [r]evise / [x]reject: ")

	reader := bufio.NewReader(input)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return HumanDecision{}, fmt.Errorf("read decision: %w", err)
	}
	choice := strings.ToLower(strings.TrimSpace(line))
	var kind DecisionKind
	switch choice {
	case "a", "approve", "y", "yes":
		kind = DecisionApprove
	case "r", "revise":
		kind = DecisionRevise
	case "x", "reject", "n", "no":
		kind = DecisionReject
	case "":
		return HumanDecision{}, errors.New("no decision provided (pass --yes, --revise, --reject, or enter a/r/x)")
	default:
		return HumanDecision{}, fmt.Errorf("invalid decision %q (expected a/approve, r/revise, or x/reject)", choice)
	}
	return HumanDecision{
		Kind:        kind,
		Gate:        state.PendingApproval.Gate,
		EventID:     state.PendingApproval.EventID,
		Fingerprint: state.PendingApproval.Fingerprint,
		Comment:     strings.TrimSpace(comment),
	}, nil
}
