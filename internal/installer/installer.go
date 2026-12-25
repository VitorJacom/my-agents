package installer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/VitorJacom/my-agents/internal/adapter"
)

// ErrInvalidInstallOptions is returned when required install options are missing or invalid.
var ErrInvalidInstallOptions = errors.New("installer: invalid install options")

var defaultSourceFS fs.FS

// SetDefaultSourceFS configures the fallback filesystem (typically embedded assets)
// used when InstallOptions.SourceDir and SourceFS are both empty.
func SetDefaultSourceFS(fsys fs.FS) {
	defaultSourceFS = fsys
}

// DefaultTargetDir returns the canonical global installation directory for a runtime.
func DefaultTargetDir(runtimeName string) (string, error) {
	if strings.EqualFold(strings.TrimSpace(runtimeName), "codex") && strings.TrimSpace(os.Getenv("CODEX_HOME")) != "" {
		return codexHome(""), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("installer: resolve user home directory: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(runtimeName)) {
	case "agy":
		return filepath.Join(home, ".gemini", "config", "plugins", "my-agents"), nil
	case "codex":
		return codexHome(home), nil
	default:
		return "", fmt.Errorf("%w: unsupported runtime %q (expected one of: %s)", ErrInvalidInstallOptions, runtimeName, strings.Join(adapter.SupportedRuntimes(), ", "))
	}
}

// InstallOptions configures a runtime asset installation.
type InstallOptions struct {
	Runtime    string // "agy" | "codex"
	SourceDir  string // repository root containing canonical assets (takes precedence over SourceFS)
	SourceFS   fs.FS  // optional filesystem containing canonical assets (used when SourceDir is empty)
	TargetDir  string // destination root (e.g. ~/.gemini/config/plugins/my-agents or ~/.codex)
	BinaryPath string // optional explicit path to mya binary
	Profile    string // optional delegation profile: "standard" | "lean"
	Budget     string // optional reasoning budget tier: "economy" | "balanced" | "max"
	DryRun     bool
}

// InstallReport summarizes files updated and unmanaged fields preserved during installation.
type InstallReport struct {
	Runtime                 string                    `json:"runtime"`
	TargetDir               string                    `json:"target_dir"`
	CanonicalBinary         string                    `json:"canonical_binary,omitempty"`
	UpdatedFiles            []string                  `json:"updated_files"`
	PreservedFields         []string                  `json:"preserved_fields,omitempty"`
	DuplicateBinaries       []string                  `json:"duplicate_binaries,omitempty"`
	RemovedDuplicates       []string                  `json:"removed_duplicates,omitempty"`
	FailedDuplicateRemovals []DuplicateRemovalFailure `json:"failed_duplicate_removals,omitempty"`
}

// Install projects canonical harness assets and merges hooks.json for the selected runtime.
func Install(opts InstallOptions) (InstallReport, error) {
	runtime := strings.ToLower(strings.TrimSpace(opts.Runtime))
	if runtime != "agy" && runtime != "codex" {
		return InstallReport{}, fmt.Errorf("%w: unsupported runtime %q (expected one of: %s)", ErrInvalidInstallOptions, opts.Runtime, strings.Join(adapter.SupportedRuntimes(), ", "))
	}
	if strings.TrimSpace(opts.TargetDir) == "" {
		return InstallReport{}, fmt.Errorf("%w: target directory is required", ErrInvalidInstallOptions)
	}
	profileCfg, err := ResolveRuntimeProfile(runtime, opts.Profile, opts.Budget)
	if err != nil {
		return InstallReport{}, err
	}

	var srcFS fs.FS
	if strings.TrimSpace(opts.SourceDir) != "" {
		sourceDir := filepath.Clean(opts.SourceDir)
		info, err := os.Stat(sourceDir)
		if err != nil {
			return InstallReport{}, fmt.Errorf("%w: source directory %q: %v", ErrInvalidInstallOptions, sourceDir, err)
		}
		if !info.IsDir() {
			return InstallReport{}, fmt.Errorf("%w: source path %q is not a directory", ErrInvalidInstallOptions, sourceDir)
		}
		srcFS = os.DirFS(sourceDir)
	} else if opts.SourceFS != nil {
		srcFS = opts.SourceFS
	} else if defaultSourceFS != nil {
		srcFS = defaultSourceFS
	} else {
		return InstallReport{}, fmt.Errorf("%w: source directory or embedded assets required", ErrInvalidInstallOptions)
	}

	targetDir := filepath.Clean(opts.TargetDir)
	if runtime == "agy" {
		if err := validateRuntimeBinaryDestination(filepath.Join(targetDir, "bin", "mya")); err != nil {
			return InstallReport{}, err
		}
	}
	binaryPath := opts.BinaryPath
	if binaryPath != "" {
		resolvedBinaryPath, err := validateBinary(binaryPath)
		if err != nil {
			return InstallReport{}, fmt.Errorf("installer: resolve binary path: %w", err)
		}
		binaryPath = resolvedBinaryPath
	}

	report := InstallReport{
		Runtime:      runtime,
		TargetDir:    targetDir,
		UpdatedFiles: []string{},
	}

	if err := installRules(srcFS, targetDir, true, &report); err != nil {
		return InstallReport{}, err
	}
	report.UpdatedFiles = report.UpdatedFiles[:0]

	switch runtime {
	case "agy":
		if err := installAGY(srcFS, targetDir, binaryPath, opts.DryRun, &report); err != nil {
			return InstallReport{}, err
		}
	case "codex":
		if err := installCodex(srcFS, targetDir, binaryPath, profileCfg, opts.DryRun, &report); err != nil {
			return InstallReport{}, err
		}
	}

	if err := installRules(srcFS, targetDir, opts.DryRun, &report); err != nil {
		return InstallReport{}, err
	}
	sort.Strings(report.UpdatedFiles)
	return report, nil
}

func installAGY(srcFS fs.FS, targetDir, binaryPath string, dryRun bool, report *InstallReport) error {
	const srcHooksPath = "hooks.json"
	srcHooks, err := readJSONObjectFromFS(srcFS, srcHooksPath)
	if err != nil {
		return fmt.Errorf("installer: read source hooks %q: %w", srcHooksPath, err)
	}
	if binaryPath != "" {
		replaceBinaryPath(srcHooks, binaryPath)
	}

	targetHooksPath := filepath.Join(targetDir, "hooks.json")
	merged := make(map[string]any, len(srcHooks))

	if existing, ok, err := readOptionalJSONObject(targetHooksPath); err != nil {
		return fmt.Errorf("installer: read existing hooks %q: %w", targetHooksPath, err)
	} else if ok {
		var preserved []string
		for k, v := range existing {
			merged[k] = v
			if _, isManaged := srcHooks[k]; !isManaged {
				preserved = append(preserved, k)
			}
		}
		sort.Strings(preserved)
		report.PreservedFields = preserved
	}

	for k, v := range srcHooks {
		source, sourceOK := v.(map[string]any)
		existing, existingOK := merged[k].(map[string]any)
		if sourceOK && existingOK {
			for name, value := range existing {
				entries, entriesOK := value.([]any)
				fresh, freshOK := source[name].([]any)
				if entriesOK && freshOK {
					kept, _ := filterUnmanagedEntries(name, entries, "agy", fresh)
					source[name] = append(kept, fresh...)
				} else if _, managed := source[name]; !managed || (name == "enabled" && value == false && hasAGYHandlers(existing)) {
					source[name] = value
				}
			}
		}
		merged[k] = v
	}

	if err := writeJSONFile(targetHooksPath, merged, dryRun); err != nil {
		return err
	}
	report.UpdatedFiles = append(report.UpdatedFiles, "hooks.json")

	if err := copyOptionalFileFromFS(srcFS, "plugin.json", filepath.Join(targetDir, "plugin.json"), "plugin.json", dryRun, report); err != nil {
		return err
	}
	if err := copyCanonicalAssets(srcFS, targetDir, dryRun, report); err != nil {
		return err
	}
	agentFiles, err := copyAgentFiles(srcFS, targetDir, dryRun)
	if err != nil {
		return err
	}
	report.UpdatedFiles = append(report.UpdatedFiles, agentFiles...)
	return nil
}

func hasAGYHandlers(group map[string]any) bool {
	for _, value := range group {
		entries, _ := value.([]any)
		for _, entry := range entries {
			fields, _ := entry.(map[string]any)
			command, _ := fields["command"].(string)
			handlers, _ := fields["hooks"].([]any)
			if command != "" || len(handlers) > 0 {
				return true
			}
		}
	}
	return false
}

func installCodex(srcFS fs.FS, targetDir, binaryPath string, profile RuntimeProfileConfig, dryRun bool, report *InstallReport) error {
	const srcHooksPath = "adapters/codex/hooks.json"
	srcDoc, err := readJSONObjectFromFS(srcFS, srcHooksPath)
	if err != nil {
		return fmt.Errorf("installer: read codex source hooks %q: %w", srcHooksPath, err)
	}
	srcHooksRaw, ok := srcDoc["hooks"]
	if !ok {
		return fmt.Errorf("installer: codex source hooks %q missing top-level \"hooks\" object", srcHooksPath)
	}
	srcHooks, ok := srcHooksRaw.(map[string]any)
	if !ok {
		return fmt.Errorf("installer: codex source hooks %q \"hooks\" field must be a JSON object", srcHooksPath)
	}
	if binaryPath != "" {
		replaceBinaryPath(srcHooks, binaryPath)
	}

	targetHooksPath := filepath.Join(targetDir, "hooks.json")
	mergedDoc := make(map[string]any)
	existingHooks := make(map[string]any)
	preservedSet := make(map[string]struct{})

	if existingDoc, exists, err := readOptionalJSONObject(targetHooksPath); err != nil {
		return fmt.Errorf("installer: read existing codex hooks %q: %w", targetHooksPath, err)
	} else if exists {
		for k, v := range existingDoc {
			if k == "hooks" {
				continue
			}
			mergedDoc[k] = v
			preservedSet[k] = struct{}{}
		}
		if rawHooks, hasHooks := existingDoc["hooks"]; hasHooks && rawHooks != nil {
			parsedHooks, ok := rawHooks.(map[string]any)
			if !ok {
				return fmt.Errorf("installer: existing codex hooks %q \"hooks\" field must be a JSON object", targetHooksPath)
			}
			existingHooks = parsedHooks
		}
	}

	mergedHooks := make(map[string]any, len(existingHooks)+len(srcHooks))

	// Preserve unmanaged events and filter managed handlers out of managed events.
	for eventName, existingVal := range existingHooks {
		if _, isManagedEvent := srcHooks[eventName]; !isManagedEvent {
			mergedHooks[eventName] = existingVal
			preservedSet[eventName] = struct{}{}
			continue
		}

		existingEntries, ok := existingVal.([]any)
		if !ok {
			mergedHooks[eventName] = existingVal
			preservedSet[eventName] = struct{}{}
			continue
		}

		fresh, _ := srcHooks[eventName].([]any)
		kept, preservedLabels := filterUnmanagedEntries(eventName, existingEntries, "codex", fresh)
		for _, label := range preservedLabels {
			preservedSet[label] = struct{}{}
		}
		mergedHooks[eventName] = kept
	}

	// Append fresh managed entries for every event defined in source codex hooks.json.
	for eventName, srcVal := range srcHooks {
		srcEntries, ok := srcVal.([]any)
		if !ok {
			mergedHooks[eventName] = srcVal
			continue
		}
		var combined []any
		if existingKept, ok := mergedHooks[eventName].([]any); ok {
			combined = append(combined, existingKept...)
		}
		combined = append(combined, srcEntries...)
		mergedHooks[eventName] = combined
	}

	if len(preservedSet) > 0 {
		preserved := make([]string, 0, len(preservedSet))
		for k := range preservedSet {
			preserved = append(preserved, k)
		}
		sort.Strings(preserved)
		report.PreservedFields = preserved
	}

	mergedDoc["hooks"] = mergedHooks
	if err := writeJSONFile(targetHooksPath, mergedDoc, dryRun); err != nil {
		return err
	}
	report.UpdatedFiles = append(report.UpdatedFiles, "hooks.json")

	if err := copyCanonicalAssets(srcFS, targetDir, dryRun, report); err != nil {
		return err
	}
	agentFiles, err := copyAgentFiles(srcFS, targetDir, dryRun)
	if err != nil {
		return err
	}
	report.UpdatedFiles = append(report.UpdatedFiles, agentFiles...)
	codexAgentFiles, err := copyCodexAgentFiles(srcFS, targetDir, dryRun, profile)
	if err != nil {
		return err
	}
	report.UpdatedFiles = append(report.UpdatedFiles, codexAgentFiles...)
	return nil
}

// filterUnmanagedEntries strips mya-managed hook handlers from an event slice
// while preserving all third-party matcher groups and handlers.
func filterUnmanagedEntries(eventName string, entries []any, runtime string, fresh []any) ([]any, []string) {
	// Explicit binaries can have arbitrary names. Match their exact source commands.
	commands := make(map[string]bool)
	for _, entry := range fresh {
		group, _ := entry.(map[string]any)
		handlers, _ := group["hooks"].([]any)
		for _, handler := range append([]any{group}, handlers...) {
			fields, _ := handler.(map[string]any)
			if cmd, ok := fields["command"].(string); ok {
				commands[cmd] = true
			}
		}
	}
	managed := func(handler map[string]any) bool {
		cmd, _ := handler["command"].(string)
		return commands[cmd] || isManagedHandler(handler, runtime)
	}
	kept := make([]any, 0, len(entries))
	var preserved []string

	for _, entry := range entries {
		entryMap, ok := entry.(map[string]any)
		if !ok {
			kept = append(kept, entry)
			preserved = append(preserved, eventName)
			continue
		}

		if rawHandlers, hasNested := entryMap["hooks"]; hasNested {
			handlers, ok := rawHandlers.([]any)
			if !ok {
				kept = append(kept, entryMap)
				preserved = append(preserved, codexPreservedLabel(eventName, entryMap))
				continue
			}

			var unmanagedHandlers []any
			for _, h := range handlers {
				hMap, ok := h.(map[string]any)
				if ok && managed(hMap) {
					continue
				}
				unmanagedHandlers = append(unmanagedHandlers, h)
			}

			if len(unmanagedHandlers) > 0 {
				cloned := make(map[string]any, len(entryMap))
				for k, v := range entryMap {
					cloned[k] = v
				}
				cloned["hooks"] = unmanagedHandlers
				kept = append(kept, cloned)
				preserved = append(preserved, codexPreservedLabel(eventName, entryMap))
			}
			continue
		}

		if !managed(entryMap) {
			kept = append(kept, entryMap)
			preserved = append(preserved, codexPreservedLabel(eventName, entryMap))
		}
	}

	return kept, preserved
}

func codexPreservedLabel(eventName string, entry map[string]any) string {
	if matcher, ok := entry["matcher"].(string); ok && strings.TrimSpace(matcher) != "" {
		return eventName + ":" + strings.TrimSpace(matcher)
	}
	return eventName
}

var managedCommand = regexp.MustCompile(`^(?:mya|aidd|[^ ]*/(?:mya|aidd)) (?:guard|context) (?:--golden-rule )?--runtime (agy|codex)(?: |$)`)

func isManagedBinaryPath(path string) bool {
	name := filepath.Base(path)
	if name != "mya" && name != "aidd" {
		return false
	}
	switch filepath.Dir(path) {
	case "bin", "$root/bin", "$HOME/.local/bin", "~/.local/bin":
		return true
	}
	canonical, err := CanonicalBinaryPath()
	return err == nil && path == canonical
}

func isManagedHandler(handler map[string]any, runtime string) bool {
	cmd, ok := handler["command"].(string)
	if !ok {
		return false
	}
	if match := managedCommand.FindStringSubmatch(cmd); match != nil {
		binary, _, _ := strings.Cut(cmd, " ")
		return match[1] == runtime && (binary == "mya" || binary == "aidd" || isManagedBinaryPath(binary))
	}
	if strings.HasPrefix(cmd, "sh -c 'root=$(git rev-parse --show-toplevel ") {
		_, invocation, ok := strings.Cut(cmd, "; then exec mya ")
		if !ok {
			return false
		}
		match := managedCommand.FindStringSubmatch("mya " + invocation)
		return match != nil && match[1] == runtime
	}
	if guard, ok := strings.CutPrefix(cmd, "sh -c 'if [ -x "); ok && strings.HasSuffix(cmd, "; fi'") {
		binary, invocation, found := strings.Cut(guard, " ]; then exec ")
		if !found || !strings.HasPrefix(invocation, binary+" ") {
			return false
		}
		path := strings.Trim(binary, "\"'")
		if !isManagedBinaryPath(path) {
			return false
		}
		name := filepath.Base(path)
		args := strings.TrimSuffix(strings.TrimPrefix(invocation, binary+" "), "; fi'")
		if match := managedCommand.FindStringSubmatch(name + " " + args); match != nil {
			return match[1] == runtime
		}
		return runtime == "agy" && (args == "guard" || args == "context")
	}
	return false
}

// replaceBinaryPath recursively pins the local project-binary branches to binaryPath.
func replaceBinaryPath(node any, binaryPath string) {
	switch v := node.(type) {
	case map[string]any:
		for k, val := range v {
			if k == "command" {
				if cmd, ok := val.(string); ok {
					replacement := "'" + strings.ReplaceAll(binaryPath, "'", "'\\''") + "'"
					if strings.HasPrefix(cmd, "sh -c '") {
						escaped := strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "$", "\\$", "`", "\\`", "'", "'\\''").Replace(binaryPath)
						replacement = "\"" + escaped + "\""
					}
					v[k] = strings.NewReplacer(`"$root/bin/mya"`, replacement, `"./bin/mya"`, replacement, "./bin/mya", replacement, "$root/bin/mya", replacement).Replace(cmd)
					continue
				}
			}
			replaceBinaryPath(val, binaryPath)
		}
	case []any:
		for _, elem := range v {
			replaceBinaryPath(elem, binaryPath)
		}
	}
}

func copyCanonicalAssets(srcFS fs.FS, targetDir string, dryRun bool, report *InstallReport) error {
	entries, err := fs.ReadDir(srcFS, "skills")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("installer: read skills directory: %w", err)
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		skillName := entry.Name()
		srcSkill := path.Join("skills", skillName, "SKILL.md")
		dstSkill := filepath.Join(targetDir, "skills", skillName, "SKILL.md")
		if err := copyOptionalFileFromFS(srcFS, srcSkill, dstSkill, srcSkill, dryRun, report); err != nil {
			return err
		}
	}

	return nil
}

func copyAgentFiles(srcFS fs.FS, targetDir string, dryRun bool) ([]string, error) {
	entries, err := fs.ReadDir(srcFS, "agents")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("installer: read agents directory: %w", err)
	}

	var updated []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		agentName := entry.Name()
		srcAgent := path.Join("agents", agentName, "agent.md")
		data, err := fs.ReadFile(srcFS, srcAgent)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("installer: read %q: %w", srcAgent, err)
		}

		dstAgent := filepath.Join(targetDir, "agents", agentName, "agent.md")
		if !dryRun {
			if err := os.MkdirAll(filepath.Dir(dstAgent), 0o755); err != nil {
				return nil, fmt.Errorf("installer: create directory for %q: %w", dstAgent, err)
			}
			if err := os.WriteFile(dstAgent, data, 0o644); err != nil {
				return nil, fmt.Errorf("installer: write %q: %w", dstAgent, err)
			}
		}
		updated = append(updated, srcAgent)
	}

	return updated, nil
}

func copyOptionalFileFromFS(srcFS fs.FS, srcPath, dstPath, relPath string, dryRun bool, report *InstallReport) error {
	data, err := fs.ReadFile(srcFS, srcPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("installer: read %q: %w", srcPath, err)
	}

	if !dryRun {
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return fmt.Errorf("installer: create directory for %q: %w", dstPath, err)
		}
		if err := os.WriteFile(dstPath, data, 0o644); err != nil {
			return fmt.Errorf("installer: write %q: %w", dstPath, err)
		}
	}

	report.UpdatedFiles = append(report.UpdatedFiles, relPath)
	return nil
}

func readJSONObjectFromFS(srcFS fs.FS, name string) (map[string]any, error) {
	data, err := fs.ReadFile(srcFS, name)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errors.New("JSON root must be an object")
	}
	return out, nil
}

func readOptionalJSONObject(path string) (map[string]any, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("installer: unsafe hooks destination %q", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, false, err
	}
	if out == nil {
		return nil, false, errors.New("JSON root must be an object")
	}
	return out, true, nil
}

func marshalPrettyJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeJSONFile(path string, payload any, dryRun bool) error {
	encoded, err := marshalPrettyJSON(payload)
	if err != nil {
		return fmt.Errorf("installer: encode JSON for %q: %w", path, err)
	}

	if dryRun {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("installer: create directory for %q: %w", path, err)
	}
	if err := os.WriteFile(path, encoded, 0o644); err != nil {
		return fmt.Errorf("installer: write %q: %w", path, err)
	}
	return nil
}

// RunCLI executes the `mya install` subcommand.
func RunCLI(_ context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(stderr)

	runtimeFlag := fs.String("runtime", "", fmt.Sprintf("Target runtime adapter (%s)", strings.Join(adapter.SupportedRuntimes(), ", ")))
	sourceFlag := fs.String("source", "", "Repository root directory (default: embedded assets)")
	targetFlag := fs.String("target", "", "Destination directory (default: ~/.gemini/config/plugins/my-agents for agy, ~/.codex for codex)")
	binaryFlag := fs.String("binary", "", "Optional explicit path to the mya binary")
	profileFlag := fs.String("profile", "", "Delegation profile (standard, lean)")
	budgetFlag := fs.String("budget", "", "Reasoning budget tier (economy, balanced, max)")
	cleanDuplicates := fs.Bool("clean-duplicates", false, "Remove duplicate mya/aidd binaries found outside ~/.local/bin/mya")
	dryRun := fs.Bool("dry-run", false, "Preview installation without writing files")
	asJSON := fs.Bool("json", false, "Emit structured JSON report")

	fail := func(err error) int { return installFailure(err, *asJSON, stdout, stderr) }
	if err := fs.Parse(args); err != nil {
		return fail(err)
	}
	var explicitBinary bool
	fs.Visit(func(f *flag.Flag) { explicitBinary = explicitBinary || f.Name == "binary" })
	if explicitBinary {
		resolved, err := validateBinary(*binaryFlag)
		if err != nil {
			return fail(err)
		}
		*binaryFlag = resolved
	}

	sourceDir := strings.TrimSpace(*sourceFlag)
	targetDir := strings.TrimSpace(*targetFlag)
	runtimeValue := strings.TrimSpace(*runtimeFlag)
	profileValue := strings.TrimSpace(*profileFlag)
	budgetValue := strings.TrimSpace(*budgetFlag)
	defaultGlobalInstall := targetDir == "" && sourceDir == "" && defaultSourceFS != nil
	if defaultGlobalInstall && runtimeValue == "" {
		return runGlobalAutoInstall(*binaryFlag, profileValue, budgetValue, *cleanDuplicates, *dryRun, *asJSON, stdout, stderr)
	}
	if defaultGlobalInstall {
		resolvedTarget, err := DefaultTargetDir(runtimeValue)
		if err != nil {
			return fail(err)
		}
		targetDir = resolvedTarget
	}

	opts := InstallOptions{
		Runtime:    runtimeValue,
		SourceDir:  sourceDir,
		TargetDir:  targetDir,
		BinaryPath: *binaryFlag,
		Profile:    profileValue,
		Budget:     budgetValue,
		DryRun:     *dryRun,
	}
	if defaultGlobalInstall {
		canonicalPath, err := CanonicalBinaryPath()
		if err != nil {
			return fail(err)
		}
		if err := validateCanonicalDestination(canonicalPath); err != nil {
			return fail(err)
		}
		if !opts.DryRun {
			preview := opts
			preview.DryRun = true
			if _, err := Install(preview); err != nil {
				return fail(err)
			}
		}
	}
	report, err := Install(opts)
	if err != nil {
		return fail(err)
	}

	if canonicalPath, err := CanonicalBinaryPath(); err == nil {
		report.CanonicalBinary = canonicalPath
		srcBin := *binaryFlag
		if srcBin == "" {
			if exe, exeErr := os.Executable(); exeErr == nil {
				srcBin = exe
			}
		}
		if defaultGlobalInstall {
			if installed, instErr := InstallCanonicalBinary(srcBin, canonicalPath, *dryRun); instErr != nil {
				return fail(instErr)
			} else if installed {
				report.UpdatedFiles = append(report.UpdatedFiles, canonicalPath)
			}
			if report.Runtime == "agy" {
				_, canonicalStatErr := os.Stat(canonicalPath)
				if *dryRun || canonicalStatErr == nil {
					runtimeBin := filepath.Join(report.TargetDir, "bin", "mya")
					if linked, linkErr := EnsureRuntimeBinarySymlink(runtimeBin, canonicalPath, *dryRun); linkErr != nil {
						return fail(linkErr)
					} else if linked {
						report.UpdatedFiles = append(report.UpdatedFiles, runtimeBin)
					}
				}
			}
		}
		if defaultGlobalInstall || *cleanDuplicates {
			var extraDirs []string
			if home, hErr := os.UserHomeDir(); hErr == nil {
				extraDirs = append(extraDirs, filepath.Join(home, "go", "bin"))
			}
			dups := FindDuplicateBinaries(canonicalPath, os.Getenv("PATH"), extraDirs)
			if explicitBinary {
				dups = slices.DeleteFunc(dups, func(path string) bool { return path == *binaryFlag })
			}
			report.DuplicateBinaries = dups
		}
	} else if defaultGlobalInstall || *cleanDuplicates {
		return fail(err)
	}

	if defaultGlobalInstall && !*dryRun {
		if cfgPath, cfgErr := InstallConfigPath(); cfgErr != nil {
			return fail(cfgErr)
		} else if saveErr := SaveInstallConfig(cfgPath, []string{report.Runtime}); saveErr != nil {
			return fail(saveErr)
		}
	}

	if *cleanDuplicates {
		report.RemovedDuplicates, report.FailedDuplicateRemovals = CleanDuplicateBinariesWithErrors(report.DuplicateBinaries, *dryRun)
	}

	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(report)
		if len(report.FailedDuplicateRemovals) > 0 {
			return 1
		}
		return 0
	}
	if len(report.FailedDuplicateRemovals) > 0 {
		for _, failure := range report.FailedDuplicateRemovals {
			fmt.Fprintf(stderr, "FAIL [install]: failed removing duplicate %s: %s\n", failure.Path, failure.Err)
		}
		return 1
	}

	mode := ""
	if *dryRun {
		mode = " (dry-run)"
	}
	fmt.Fprintf(stdout, "PASS [install/%s]%s: %d file(s) updated in %s\n", report.Runtime, mode, len(report.UpdatedFiles), report.TargetDir)
	if len(report.DuplicateBinaries) > 0 && len(report.RemovedDuplicates) == 0 {
		fmt.Fprintf(stderr, "WARN [install]: duplicate binaries detected outside %s: %s (re-run with --clean-duplicates to remove)\n", report.CanonicalBinary, strings.Join(report.DuplicateBinaries, ", "))
	}
	if len(report.RemovedDuplicates) > 0 {
		fmt.Fprintf(stdout, "PASS [install]: removed duplicate binaries: %s\n", strings.Join(report.RemovedDuplicates, ", "))
	}
	return 0
}

type multiInstallReport struct {
	CanonicalBinary         string                    `json:"canonical_binary,omitempty"`
	Reports                 []InstallReport           `json:"reports"`
	DuplicateBinaries       []string                  `json:"duplicate_binaries,omitempty"`
	RemovedDuplicates       []string                  `json:"removed_duplicates,omitempty"`
	FailedDuplicateRemovals []DuplicateRemovalFailure `json:"failed_duplicate_removals,omitempty"`
}

func installFailure(err error, asJSON bool, stdout, stderr io.Writer) int {
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]string{"error": err.Error()})
	}
	fmt.Fprintf(stderr, "FAIL [install]: %v\n", err)
	return 1
}

func runGlobalAutoInstall(binaryFlag, profileFlag, budgetFlag string, cleanDuplicates, dryRun, asJSON bool, stdout, stderr io.Writer) int {
	fail := func(err error) int { return installFailure(err, asJSON, stdout, stderr) }
	var runtimes []string
	if cfgPath, err := InstallConfigPath(); err == nil {
		if cfg, ok := LoadInstallConfig(cfgPath); ok {
			runtimes = cfg.Runtimes
		}
	}
	if len(runtimes) == 0 {
		if home, err := os.UserHomeDir(); err == nil {
			runtimes = DetectInstalledRuntimes(home)
		}
	}

	var removedDups []string
	var failedRemovals []DuplicateRemovalFailure
	canonicalPath, canonicalErr := CanonicalBinaryPath()
	if canonicalErr != nil {
		return fail(canonicalErr)
	}
	if err := validateCanonicalDestination(canonicalPath); err != nil {
		return fail(err)
	}
	plans := make([]InstallOptions, 0, len(runtimes))
	for _, rt := range runtimes {
		target, err := DefaultTargetDir(rt)
		if err != nil {
			return fail(err)
		}
		opts := InstallOptions{Runtime: rt, TargetDir: target, BinaryPath: binaryFlag, Profile: profileFlag, Budget: budgetFlag, DryRun: dryRun}
		if !dryRun {
			preview := opts
			preview.DryRun = true
			if _, err := Install(preview); err != nil {
				return fail(err)
			}
		}
		plans = append(plans, opts)
	}
	srcBin := binaryFlag
	if srcBin == "" {
		var err error
		srcBin, err = os.Executable()
		if err != nil {
			return fail(err)
		}
	}
	canonicalUpdated, err := InstallCanonicalBinary(srcBin, canonicalPath, dryRun)
	if err != nil {
		return fail(err)
	}

	reports := make([]InstallReport, 0, len(plans))
	for _, opts := range plans {
		report, err := Install(opts)
		if err != nil {
			return fail(err)
		}
		report.CanonicalBinary = canonicalPath
		if canonicalUpdated && len(plans) == 1 {
			report.UpdatedFiles = append(report.UpdatedFiles, canonicalPath)
		}
		if report.Runtime == "agy" {
			_, canonicalStatErr := os.Stat(canonicalPath)
			if dryRun || canonicalStatErr == nil {
				runtimeBin := filepath.Join(report.TargetDir, "bin", "mya")
				if linked, linkErr := EnsureRuntimeBinarySymlink(runtimeBin, canonicalPath, dryRun); linkErr != nil {
					return fail(linkErr)
				} else if linked {
					report.UpdatedFiles = append(report.UpdatedFiles, runtimeBin)
				}
			}
		}
		reports = append(reports, report)
	}
	var extraDirs []string
	if home, hErr := os.UserHomeDir(); hErr == nil {
		extraDirs = append(extraDirs, filepath.Join(home, "go", "bin"))
	}
	dups := FindDuplicateBinaries(canonicalPath, os.Getenv("PATH"), extraDirs)
	if binaryFlag != "" {
		dups = slices.DeleteFunc(dups, func(path string) bool { return path == binaryFlag })
	}
	if cleanDuplicates && dryRun {
		removedDups = CleanDuplicateBinaries(dups, true)
	} else if cleanDuplicates {
		removedDups, failedRemovals = CleanDuplicateBinariesWithErrors(dups, false)
	}
	for i := range reports {
		reports[i].DuplicateBinaries = dups
		reports[i].RemovedDuplicates = removedDups
		reports[i].FailedDuplicateRemovals = failedRemovals
	}

	mode := ""
	if dryRun {
		mode = " (dry-run)"
	}

	if len(runtimes) == 0 {
		if asJSON {
			_ = json.NewEncoder(stdout).Encode(multiInstallReport{
				CanonicalBinary:         canonicalPath,
				Reports:                 []InstallReport{},
				DuplicateBinaries:       dups,
				RemovedDuplicates:       removedDups,
				FailedDuplicateRemovals: failedRemovals,
			})
			if len(failedRemovals) > 0 {
				return 1
			}
			return 0
		}
		if len(failedRemovals) > 0 {
			for _, failure := range failedRemovals {
				fmt.Fprintf(stderr, "FAIL [install]: failed removing duplicate %s: %s\n", failure.Path, failure.Err)
			}
			return 1
		}
		status := "up to date"
		if canonicalUpdated {
			status = "updated"
		}
		fmt.Fprintf(stdout, "PASS [install]%s: canonical binary %s at %s; no runtimes configured or detected (run 'mya install --runtime agy' or 'mya install --runtime codex' when ready)\n", mode, status, canonicalPath)
		if len(dups) > 0 && len(removedDups) == 0 {
			fmt.Fprintf(stderr, "WARN [install]: duplicate binaries detected outside %s: %s (re-run with --clean-duplicates to remove)\n", canonicalPath, strings.Join(dups, ", "))
		}
		if len(removedDups) > 0 {
			fmt.Fprintf(stdout, "PASS [install]: removed duplicate binaries: %s\n", strings.Join(removedDups, ", "))
		}
		return 0
	}

	if asJSON {
		if len(reports) == 1 {
			_ = json.NewEncoder(stdout).Encode(reports[0])
		} else {
			_ = json.NewEncoder(stdout).Encode(multiInstallReport{
				CanonicalBinary:         canonicalPath,
				Reports:                 reports,
				DuplicateBinaries:       dups,
				RemovedDuplicates:       removedDups,
				FailedDuplicateRemovals: failedRemovals,
			})
		}
		if len(failedRemovals) > 0 {
			return 1
		}
		return 0
	}
	if len(failedRemovals) > 0 {
		for _, failure := range failedRemovals {
			fmt.Fprintf(stderr, "FAIL [install]: failed removing duplicate %s: %s\n", failure.Path, failure.Err)
		}
		return 1
	}

	for _, report := range reports {
		fmt.Fprintf(stdout, "PASS [install/%s]%s: %d file(s) updated in %s\n", report.Runtime, mode, len(report.UpdatedFiles), report.TargetDir)
	}
	if len(dups) > 0 && len(removedDups) == 0 {
		fmt.Fprintf(stderr, "WARN [install]: duplicate binaries detected outside %s: %s (re-run with --clean-duplicates to remove)\n", canonicalPath, strings.Join(dups, ", "))
	}
	if len(removedDups) > 0 {
		fmt.Fprintf(stdout, "PASS [install]: removed duplicate binaries: %s\n", strings.Join(removedDups, ", "))
	}
	return 0
}
