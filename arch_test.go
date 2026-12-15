package myagents

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestArch_StdlibOnly(t *testing.T) {
	data, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	for i, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		if line == "require (" || strings.HasPrefix(line, "require ") || strings.HasPrefix(line, "require\t") {
			t.Fatalf("go.mod:%d violates stdlib-only invariant: %q", i+1, line)
		}
	}
}

func TestArch_NoOsExitInInternal(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir("internal", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		osAliases := map[string]bool{}
		for _, imp := range file.Imports {
			unquoted, err := strconv.Unquote(imp.Path.Value)
			if err != nil || unquoted != "os" {
				continue
			}
			if imp.Name != nil && imp.Name.Name != "_" && imp.Name.Name != "." {
				osAliases[imp.Name.Name] = true
			} else if imp.Name == nil {
				osAliases["os"] = true
			}
		}
		if len(osAliases) == 0 {
			return nil
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Exit" {
				return true
			}
			ident, ok := sel.X.(*ast.Ident)
			if ok && osAliases[ident.Name] {
				pos := fset.Position(call.Pos())
				t.Errorf("%s:%d calls %s.Exit; os.Exit is forbidden inside internal/", pos.Filename, pos.Line, ident.Name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal/: %v", err)
	}
}

func TestArch_DevModeIsolation(t *testing.T) {
	for _, root := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			slash := filepath.ToSlash(path)
			if strings.HasPrefix(slash, "internal/cli/") {
				return nil
			}
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			if strings.Contains(string(data), "AIDD_DEV_MODE") {
				t.Errorf("%s references AIDD_DEV_MODE outside internal/cli/", slash)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
}

func TestArch_NoLegacyOrDomainBloat(t *testing.T) {
	for _, forbiddenDir := range []string{"scripts", "archive"} {
		if _, err := os.Stat(forbiddenDir); err == nil {
			t.Errorf("forbidden legacy directory %q exists at repository root", forbiddenDir)
		}
	}

	// Verify exact canonical agent inventory.
	wantAgents := []string{
		"implementer",
		"planner",
		"quality-engineer",
		"researcher",
		"reviewer",
		"software-architect",
	}
	gotAgents := listSubdirs(t, "agents")
	if !reflect.DeepEqual(gotAgents, wantAgents) {
		t.Errorf("agents/ inventory = %v, want %v", gotAgents, wantAgents)
	}

	// Verify exact canonical skill inventory.
	wantSkills := []string{
		"implement-change",
		"orchestrate-development",
		"review-change",
		"specify-change",
	}
	gotSkills := listSubdirs(t, "skills")
	if !reflect.DeepEqual(gotSkills, wantSkills) {
		t.Errorf("skills/ inventory = %v, want %v", gotSkills, wantSkills)
	}

	// Verify healthy Markdown size bounds (800B .. 8KB) for rules, agents, and skills.
	const minBytes = 800
	const maxBytes = 8 * 1024
	var mdFiles []string
	mdFiles = append(mdFiles, filepath.Join("rules", "AGENTS.md"))
	for _, agent := range gotAgents {
		mdFiles = append(mdFiles, filepath.Join("agents", agent, "agent.md"))
	}
	for _, skill := range gotSkills {
		mdFiles = append(mdFiles, filepath.Join("skills", skill, "SKILL.md"))
	}
	for _, path := range mdFiles {
		info, err := os.Stat(path)
		if err != nil {
			t.Errorf("stat %s: %v", path, err)
			continue
		}
		if info.Size() < minBytes || info.Size() > maxBytes {
			t.Errorf("%s size = %d bytes, want within [%d..%d]", filepath.ToSlash(path), info.Size(), minBytes, maxBytes)
		}
	}
}

func listSubdirs(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read %s: %v", root, err)
	}
	var dirs []string
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, entry.Name())
		}
	}
	sort.Strings(dirs)
	return dirs
}
