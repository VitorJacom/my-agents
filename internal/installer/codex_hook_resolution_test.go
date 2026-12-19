package installer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexHooksResolveLocalAIDDBeforeGlobal(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "adapters", "codex", "hooks.json"))
	if err != nil {
		t.Fatalf("read Codex hooks: %v", err)
	}

	var config struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatalf("decode Codex hooks: %v", err)
	}
	if len(config.Hooks) == 0 {
		t.Fatal("Codex hooks configuration contains no hook groups")
	}

	commandCount := 0
	for hookName, registrations := range config.Hooks {
		for registrationIndex, registration := range registrations {
			for commandIndex, hook := range registration.Hooks {
				commandCount++
				name := hookName + "/" + string(rune('0'+registrationIndex)) + "/" + string(rune('0'+commandIndex))
				t.Run(name, func(t *testing.T) {
					assertCodexHookResolutionOrder(t, hook.Command)
				})
			}
		}
	}
	if commandCount == 0 {
		t.Fatal("Codex hooks configuration contains no command hooks")
	}
}

func assertCodexHookResolutionOrder(t *testing.T, command string) {
	t.Helper()

	markers := []string{
		`[ -x "$root/bin/aidd" ]`,
		`exec "$root/bin/aidd"`,
		`[ -f "$root/go.mod" ] && [ -d "$root/cmd/aidd" ] && command -v go >/dev/null 2>&1`,
		`cd "$root" || exit 1`,
		`exec go run ./cmd/aidd`,
		`command -v aidd >/dev/null 2>&1`,
		`exec aidd`,
	}

	lastIndex := -1
	for _, marker := range markers {
		index := strings.Index(command, marker)
		if index < 0 {
			t.Errorf("command %q is missing resolution step %q", command, marker)
			return
		}
		if index <= lastIndex {
			t.Errorf("command %q has resolution step %q out of order", command, marker)
			return
		}
		lastIndex = index
	}
}
