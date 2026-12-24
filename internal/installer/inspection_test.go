package installer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	myagents "github.com/VitorJacom/my-agents"
)

func TestInspectHooksRequiresManagedHandlersInTemplateShape(t *testing.T) {
	for _, runtime := range []string{"agy", "codex"} {
		t.Run(runtime, func(t *testing.T) {
			home := t.TempDir()
			target := t.TempDir()
			binary := filepath.Join(home, ".local", "bin", "mya")
			if err := os.MkdirAll(filepath.Dir(binary), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(fixtureBinary(t), binary); err != nil {
				t.Fatal(err)
			}

			asset, group := "hooks.json", "context-loader"
			if runtime == "codex" {
				asset, group = "adapters/codex/hooks.json", "hooks"
			}
			doc, err := readJSONObjectFromFS(myagents.EmbeddedAssets, asset)
			if err != nil {
				t.Fatal(err)
			}
			inspect := func() error {
				data, err := json.Marshal(doc)
				if err != nil {
					t.Fatal(err)
				}
				writeFixtureFile(t, filepath.Join(target, "hooks.json"), string(data))
				return inspectHooks(home, target, runtime)
			}
			if err := inspect(); err != nil {
				t.Fatalf("embedded hooks: %v", err)
			}

			events := doc[group].(map[string]any)
			if runtime == "agy" {
				events["SessionStart"] = []any{map[string]any{"hooks": events["SessionStart"]}}
				if err := inspect(); err == nil || !strings.Contains(err.Error(), "SessionStart") {
					t.Fatalf("expected rewrapped SessionStart to fail, got %v", err)
				}
			}

			foreign := map[string]any{"type": "command", "command": "third-party --runtime " + runtime}
			if runtime == "codex" {
				foreign = map[string]any{"matcher": "startup", "hooks": []any{foreign}}
			} else {
				doc["safety-guard"] = map[string]any{"enabled": true}
			}
			delete(events, "PreToolUse")
			events["SessionStart"] = []any{foreign}
			if err := inspect(); err == nil || !strings.Contains(err.Error(), "found 0") {
				t.Fatalf("expected foreign-only hooks to fail, got %v", err)
			}
		})
	}
}
