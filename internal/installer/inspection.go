package installer

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	myagents "github.com/VitorJacom/my-agents"
)

// InspectRuntime checks a global installation against the embedded assets.
// A missing optional client differs from a configured installation with missing files.
func InspectRuntime(home, repo, runtime string) (bool, error) {
	target := codexHome(home)
	if runtime == "agy" {
		target = filepath.Join(home, ".gemini", "config", "plugins", "my-agents")
	}
	configPath := filepath.Join(home, ".config", "mya", "install.json")
	if current, _ := os.UserHomeDir(); current == home {
		if path, err := InstallConfigPath(); err == nil {
			configPath = path
		}
	}
	config, _ := LoadInstallConfig(configPath)
	present := slices.Contains(config.Runtimes, runtime)
	for _, name := range []string{"hooks.json", "rules/AGENTS.md"} {
		if _, err := os.Lstat(filepath.Join(target, name)); !errors.Is(err, fs.ErrNotExist) {
			present = true
		}
	}
	if runtime == "agy" {
		if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
			present = true
		}
		workspace := filepath.Join(repo, ".agents")
		if _, err := os.Lstat(filepath.Join(workspace, "rules", "my-agents.md")); !errors.Is(err, fs.ErrNotExist) {
			if err := inspectRules(workspace, runtime); err != nil {
				return true, err
			}
		}
	}
	if !present {
		return false, nil
	}
	if err := inspectHooks(home, target, runtime); err != nil {
		return true, fmt.Errorf("hooks.json: %w", err)
	}
	if runtime == "agy" {
		plugin, _, err := readOptionalJSONObject(filepath.Join(target, "plugin.json"))
		if err != nil {
			return true, fmt.Errorf("plugin.json: %w", err)
		}
		if plugin["name"] != "my-agents" || plugin["enabled"] == false || plugin["disabled"] == true {
			return true, errors.New("plugin.json: missing, invalid or disabled my-agents plugin")
		}
	} else {
		for _, dir := range []string{target, repo} {
			if _, err := os.Lstat(filepath.Join(dir, "AGENTS.override.md")); !errors.Is(err, fs.ErrNotExist) {
				return true, fmt.Errorf("review conflicting AGENTS.override.md in %s before reinstalling", dir)
			}
		}
	}
	return true, inspectRules(target, runtime)
}

func inspectRules(target, runtime string) error {
	const canonical = "rules/AGENTS.md"
	for _, dir := range []string{target, filepath.Join(target, "rules")} {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("missing or unsafe rules directory %q", dir)
		}
	}
	body, err := fs.ReadFile(myagents.EmbeddedAssets, canonical)
	if err != nil {
		return err
	}
	name := canonical
	workspace := runtime == "agy" && filepath.Base(target) == ".agents"
	if workspace {
		name = "rules/my-agents.md"
	}
	data, _, err := readRules(filepath.Join(target, name))
	if err != nil {
		return err
	}
	projected := projectedRulesBody(runtime, string(body))
	if workspace {
		block, err := mergeRules("", projected)
		if err != nil {
			return err
		}
		if string(data) != "---\ntrigger: always_on\n---\n"+block {
			return errors.New("rules/my-agents.md: invalid always_on workspace rules")
		}
		return nil
	}
	if !bytes.Equal(data, body) {
		return errors.New("rules/AGENTS.md: missing or stale canonical rules")
	}
	if runtime == "codex" {
		root, _, err := readRules(filepath.Join(target, "AGENTS.md"))
		if err != nil {
			return err
		}
		merged, err := mergeRules(string(root), projected)
		if err != nil || merged != string(root) {
			return errors.New("AGENTS.md: missing, stale or conflicting managed block")
		}
	}
	return nil
}

type hookHandler struct {
	group, event, matcher string
	nested                bool
	fields                map[string]any
}

// Flatten matcher groups so unrelated handlers may coexist with managed ones.
func hookHandlers(doc map[string]any) ([]hookHandler, error) {
	var result []hookHandler
	for group, value := range doc {
		events, _ := value.(map[string]any)
		for event, entries := range events {
			list, _ := entries.([]any)
			for _, entry := range list {
				fields, _ := entry.(map[string]any)
				matcher, _ := fields["matcher"].(string)
				nested, isNested := fields["hooks"].([]any)
				if !isNested {
					nested = []any{entry}
				}
				for _, item := range nested {
					handler, _ := item.(map[string]any)
					cmd, _ := handler["command"].(string)
					// The canonical wrapper also covers explicit binaries with arbitrary
					// names. A third-party command may have its own --runtime option.
					wrapper := strings.HasPrefix(cmd, "sh -c 'root=$(git rev-parse --show-toplevel ") &&
						(strings.Contains(cmd, "exec mya guard ") || strings.Contains(cmd, "exec mya context "))
					if !wrapper && !isManagedHandler(handler, "agy") && !isManagedHandler(handler, "codex") {
						continue
					}
					if fields["enabled"] == false || handler["enabled"] == false || fields["disabled"] == true || handler["disabled"] == true {
						return nil, fmt.Errorf("%s handler disabled", event)
					}
					result = append(result, hookHandler{group, event, matcher, isNested, handler})
				}
			}
		}
	}
	return result, nil
}

func inspectHooks(home, target, runtime string) error {
	path := "hooks.json"
	if runtime == "codex" {
		path = "adapters/codex/hooks.json"
	}
	template, err := readJSONObjectFromFS(myagents.EmbeddedAssets, path)
	if err != nil {
		return err
	}
	doc, _, err := readOptionalJSONObject(filepath.Join(target, "hooks.json"))
	if err != nil {
		return err
	}
	for name := range template {
		group, _ := doc[name].(map[string]any)
		if group == nil || group["disabled"] == true || group["enabled"] == false || (runtime == "agy" && group["enabled"] != true) {
			return fmt.Errorf("missing or disabled %s group", name)
		}
	}
	if doc["enabled"] == false || doc["disabled"] == true {
		return errors.New("hooks disabled")
	}
	actual, err := hookHandlers(doc)
	if err != nil {
		return err
	}
	expected, err := hookHandlers(template)
	if err != nil {
		return err
	}
	if len(expected) == 0 || len(actual) != len(expected) {
		return fmt.Errorf("expected %d managed handlers, found %d", len(expected), len(actual))
	}
	pin := pinnedBinary(actual[0].fields["command"].(string))
	if pin != "" {
		replaceBinaryPath(template, pin)
	}
	for _, want := range expected {
		index := slices.IndexFunc(actual, func(got hookHandler) bool { return reflect.DeepEqual(got, want) })
		if index < 0 {
			return fmt.Errorf("missing or conflicting %s handler for matcher %q", want.event, want.matcher)
		}
		actual = slices.Delete(actual, index, index+1)
	}
	if pin != "" {
		_, err = validateBinary(pin)
		return err
	}
	binary := filepath.Join(home, ".local", "bin", "mya")
	if err := validateCanonicalDestination(binary); err != nil {
		return err
	}
	_, err = validateBinary(binary)
	return err
}

// Decode only the installer's quoted executable slot. The full command must
// subsequently match the regenerated template, including every fallback.
func pinnedBinary(command string) string {
	_, rest, ok := strings.Cut(command, "; if [ -x \"")
	if !ok {
		return ""
	}
	quoted, _, _ := strings.Cut(rest, "\" ]; then exec ")
	path := strings.NewReplacer("\\\\", "\\", "\\\"", "\"", "\\$", "$", "\\\x60", "\x60", "'\\''", "'").Replace(quoted)
	if !filepath.IsAbs(path) {
		return ""
	}
	return path
}
