package audit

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
	"strings"
	"time"
)

const defaultLabelsFilename = "audit-labels.jsonl"

type labelRecord struct {
	Timestamp string `json:"timestamp"`
	EntryID   string `json:"entry_id"`
	Label     string `json:"label"`
	Note      string `json:"note,omitempty"`
}

type confusionMatrix struct {
	Labeled   int      `json:"labeled"`
	TP        int      `json:"tp"`
	FP        int      `json:"fp"`
	TN        int      `json:"tn"`
	FN        int      `json:"fn"`
	Precision *float64 `json:"precision,omitempty"`
	Recall    *float64 `json:"recall,omitempty"`
	FPR       *float64 `json:"fpr,omitempty"`
	FNR       *float64 `json:"fnr,omitempty"`
}

func targetLabelsPath(repoDir string, useGlobal bool) string {
	if useGlobal {
		return filepath.Join(ResolveConfigDir(os.Getenv), defaultLabelsFilename)
	}
	repo := strings.TrimSpace(repoDir)
	if repo == "" {
		repo = "."
	}
	return filepath.Join(repo, ".mya", defaultLabelsFilename)
}

func isValidEntryID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isDigit := c >= '0' && c <= '9'
		isLower := c >= 'a' && c <= 'z'
		if !isDigit && !isLower {
			return false
		}
	}
	return true
}

func isValidLabel(label string) bool {
	switch label {
	case "tp", "fp", "tn", "fn":
		return true
	default:
		return false
	}
}

func appendLabel(path string, rec labelRecord) error {
	rec.EntryID = strings.ToLower(strings.TrimSpace(rec.EntryID))
	rec.Label = strings.ToLower(strings.TrimSpace(rec.Label))
	if !isValidEntryID(rec.EntryID) {
		return fmt.Errorf("invalid entry id %q (expected lowercase alphanumeric/hex)", rec.EntryID)
	}
	if !isValidLabel(rec.Label) {
		return fmt.Errorf("invalid label %q (expected tp, fp, tn, or fn)", rec.Label)
	}
	if strings.TrimSpace(rec.Timestamp) == "" {
		rec.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	rec.Note = CapBytes(RedactSecrets(strings.TrimSpace(rec.Note)), MaxFieldBytes)

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create labels dir: %w", err)
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("encode label: %w", err)
	}
	line = append(line, '\n')

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open labels file: %w", err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Write(line); err != nil {
		return fmt.Errorf("write label: %w", err)
	}
	return nil
}

func readLabels(path string) map[string]labelRecord {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return nil
	}
	defer func() { _ = f.Close() }()

	labels, _ := decodeLabels(f)
	return labels
}

func decodeLabels(input io.Reader) (map[string]labelRecord, error) {
	labels := map[string]labelRecord{}
	reader := bufio.NewReader(input)
	for {
		line, err := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var rec labelRecord
			if jsonErr := json.Unmarshal(trimmed, &rec); jsonErr == nil {
				rec.EntryID = strings.ToLower(strings.TrimSpace(rec.EntryID))
				rec.Label = strings.ToLower(strings.TrimSpace(rec.Label))
				if isValidEntryID(rec.EntryID) && isValidLabel(rec.Label) {
					labels[rec.EntryID] = rec
				}
			}
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return labels, err
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if len(labels) == 0 {
		return nil, nil
	}
	return labels, nil
}

// WorkflowLabels counts only labels whose entry ID uniquely identifies this
// workflow. The historical entry ID does not include the workflow identifier.
func WorkflowLabels(log, labels io.Reader, workflowID string) (labeled, falsePositives int, err error) {
	records, err := decodeLabels(labels)
	if err != nil || len(records) == 0 {
		return 0, 0, err
	}
	owners := make(map[string]string)
	scanner := bufio.NewScanner(log)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		var entry Entry
		if json.Unmarshal(scanner.Bytes(), &entry) != nil {
			continue
		}
		id := entryID(entry)
		if _, ok := records[id]; !ok {
			continue
		}
		if owner, seen := owners[id]; seen && owner != entry.WorkflowID {
			owners[id] = ""
		} else {
			owners[id] = entry.WorkflowID
		}
	}
	if scanner.Err() != nil {
		return 0, 0, scanner.Err()
	}
	for id, owner := range owners {
		if owner == "" || owner != workflowID {
			continue
		}
		labeled++
		if records[id].Label == "fp" {
			falsePositives++
		}
	}
	return labeled, falsePositives, nil
}

func pctRate(num, den int) *float64 {
	if den <= 0 {
		return nil
	}
	v := math.Round((float64(num)/float64(den))*1000) / 10
	return &v
}

func formatRate(p *float64) string {
	if p == nil {
		return "n/a"
	}
	return fmt.Sprintf("%.1f%%", *p)
}

func computeConfusionMatrix(entries []Entry, labels map[string]labelRecord) *confusionMatrix {
	if len(labels) == 0 || len(entries) == 0 {
		return nil
	}
	var cm confusionMatrix
	seen := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		id := entryID(e)
		if _, dup := seen[id]; dup {
			continue
		}
		rec, ok := labels[id]
		if !ok {
			continue
		}
		seen[id] = struct{}{}
		switch rec.Label {
		case "tp":
			cm.TP++
		case "fp":
			cm.FP++
		case "tn":
			cm.TN++
		case "fn":
			cm.FN++
		default:
			continue
		}
		cm.Labeled++
	}
	if cm.Labeled == 0 {
		return nil
	}
	cm.Precision = pctRate(cm.TP, cm.TP+cm.FP)
	cm.Recall = pctRate(cm.TP, cm.TP+cm.FN)
	cm.FPR = pctRate(cm.FP, cm.FP+cm.TN)
	cm.FNR = pctRate(cm.FN, cm.FN+cm.TP)
	return &cm
}

func splitLabelArgs(args []string) (positionals []string, flagArgs []string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flagArgs = append(flagArgs, arg)
			if !strings.Contains(arg, "=") && (arg == "--note" || arg == "-note" || arg == "--repo" || arg == "-repo") && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		positionals = append(positionals, arg)
	}
	return positionals, flagArgs
}

func runLabelCLI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("audit label", flag.ContinueOnError)
	fs.SetOutput(stderr)
	note := fs.String("note", "", "Optional note for the label")
	repoDir := fs.String("repo", ".", "Repository root")
	useGlobal := fs.Bool("global", false, "Write to global audit labels file")
	asJSON := fs.Bool("json", false, "Emit JSON output")

	positionals, flagArgs := splitLabelArgs(args)
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	if len(positionals) != 2 {
		fmt.Fprintln(stderr, "Usage: mya audit label <entry-id> <tp|fp|tn|fn> [--note \"...\"] [--repo <dir>] [--global] [--json]")
		return 1
	}

	rec := labelRecord{
		EntryID: positionals[0],
		Label:   positionals[1],
		Note:    *note,
	}
	path := targetLabelsPath(*repoDir, *useGlobal)
	if err := appendLabel(path, rec); err != nil {
		fmt.Fprintf(stderr, "FAIL [audit/label]: %v\n", err)
		return 1
	}
	rec.EntryID = strings.ToLower(strings.TrimSpace(rec.EntryID))
	rec.Label = strings.ToLower(strings.TrimSpace(rec.Label))
	rec.Note = CapBytes(RedactSecrets(strings.TrimSpace(rec.Note)), MaxFieldBytes)
	if *asJSON {
		return writeAuditJSON(stdout, rec)
	}
	fmt.Fprintf(stdout, "Labeled %s as %s (%s)\n", rec.EntryID, rec.Label, path)
	return 0
}
