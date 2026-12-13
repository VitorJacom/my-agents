package gate

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/VitorJacom/my-agents/internal/contract"
)

var (
	// Standard interface/lifecycle methods excluded from orphan-symbol checks.
	ignoredPublicSymbols = map[string]bool{
		"main":          true,
		"init":          true,
		"String":        true,
		"Error":         true,
		"MarshalJSON":   true,
		"UnmarshalJSON": true,
		"ServeHTTP":     true,
		"Read":          true,
		"Write":         true,
		"Close":         true,
		"Len":           true,
		"Less":          true,
		"Swap":          true,
	}

	genericExportRe = regexp.MustCompile(`(?m)^[ \t]*(?:export\s+(?:default\s+)?(?:async\s+)?(?:function|class|const|let|type|interface)\s+|pub\s+(?:async\s+)?(?:fn|struct|enum|trait)\s+|public\s+(?:static\s+)?(?:class|interface|enum|func)\s+|def\s+)([A-Za-z][A-Za-z0-9_]*)`)
	diffCallTokenRe = regexp.MustCompile(`\b([A-Z][A-Za-z0-9_]{2,})\s*\(`)
	blockCommentRe  = regexp.MustCompile(`(?s)/\*.*?\*/`)
	lineCommentRe   = regexp.MustCompile(`(?m)//.*$|#.*$`)
	quotedStringRe  = regexp.MustCompile(`"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|` + "`[^`]*`")
)

type symbolDecl struct {
	Name string
	File string
	Line int
}

// checkOrphans enforces Stage 3:
// 1. Newly added non-entrypoint source files must have >= 1 active non-test consumer.
// 2. Newly added public symbols (and symbols whose calls were removed in the diff) must have >= 1 active non-test caller.
func checkOrphans(
	ctx context.Context,
	repoDir, baseRef string,
	timeout time.Duration,
	entries []diffEntry,
	activeFiles []string,
	tc contract.TaskContract,
) []HygieneViolation {
	entrypoints := make(map[string]bool, len(tc.Entrypoints))
	for _, ep := range tc.Entrypoints {
		entrypoints[ep] = true
	}
	publicOutputs := make(map[string]bool, len(tc.PublicOutputs))
	for _, sym := range tc.PublicOutputs {
		publicOutputs[sym] = true
	}

	modulePath := readGoModulePath(repoDir)

	// Preload stripped contents of active non-test source files once for fast scanning.
	activeSources := make(map[string]string)
	activeRaw := make(map[string]string)
	for _, rel := range activeFiles {
		if isTestFile(rel) || isDocOrConfigFile(rel) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(repoDir, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		rawStr := string(raw)
		activeRaw[rel] = rawStr
		activeSources[rel] = stripCommentsAndStrings(rawStr)
	}

	var violations []HygieneViolation

	// 3A. Newly added files without external inbound consumers (ORPHAN_FILE).
	for _, e := range entries {
		if e.Status != "A" {
			continue
		}
		if isTestFile(e.Path) || isDocOrConfigFile(e.Path) || isEntrypointFile(e.Path) || entrypoints[e.Path] {
			continue
		}
		if !hasInboundFileConsumer(e.Path, modulePath, activeRaw, activeSources) {
			violations = append(violations, HygieneViolation{
				Code:   ViolationOrphanFile,
				Target: e.Path,
				Action: fmt.Sprintf("Wire %q into an active caller/entrypoint, remove it, or declare it in contract.entrypoints.", e.Path),
			})
		}
	}

	// 3B. Public symbols added in new/modified files with 0 external callers (ORPHAN_SYMBOL).
	checkedSymbols := make(map[string]bool)
	for _, e := range entries {
		if e.Status == "D" || isTestFile(e.Path) || isDocOrConfigFile(e.Path) || isEntrypointFile(e.Path) {
			continue
		}
		raw, ok := activeRaw[e.Path]
		if !ok {
			continue
		}
		var decls []symbolDecl
		if strings.HasSuffix(e.Path, ".go") {
			decls = extractGoExportedSymbols(e.Path, raw)
		} else {
			decls = extractGenericPublicSymbols(e.Path, raw)
		}

		// For modified files (M), only check symbols whose declaration line was added in the diff.
		addedLines := map[int]bool(nil)
		if e.Status == "M" {
			addedLines = collectAddedLineNumbers(ctx, repoDir, baseRef, timeout, e.Path)
		}

		for _, d := range decls {
			if ignoredPublicSymbols[d.Name] || publicOutputs[d.Name] || checkedSymbols[d.Name] {
				continue
			}
			if addedLines != nil && !addedLines[d.Line] {
				continue
			}
			checkedSymbols[d.Name] = true
			if countActiveSymbolReferences(d.Name, d.File, activeSources) == 0 {
				violations = append(violations, HygieneViolation{
					Code:   ViolationOrphanSymbol,
					Target: fmt.Sprintf("%s:%d (%s)", d.File, d.Line, d.Name),
					Action: fmt.Sprintf("Call %q from active code, unexport/remove it, or declare it in contract.public_outputs.", d.Name),
				})
			}
		}
	}

	// 3C. Abandoned legacy symbols: identifiers whose call sites were removed in '-' diff lines
	//     but whose public definition still exists in active code with 0 remaining callers.
	removedCallers := collectRemovedCallIdentifiers(ctx, repoDir, baseRef, timeout)
	if len(removedCallers) > 0 {
		allDecls := indexAllExportedDecls(activeRaw)
		for _, sym := range removedCallers {
			if ignoredPublicSymbols[sym] || publicOutputs[sym] || checkedSymbols[sym] {
				continue
			}
			decl, exists := allDecls[sym]
			if !exists {
				continue
			}
			checkedSymbols[sym] = true
			if countActiveSymbolReferences(sym, decl.File, activeSources) == 0 {
				violations = append(violations, HygieneViolation{
					Code:   ViolationOrphanSymbol,
					Target: fmt.Sprintf("%s:%d (%s)", decl.File, decl.Line, decl.Name),
					Action: fmt.Sprintf("Remove abandoned symbol %q (all callers were removed in this diff).", decl.Name),
				})
			}
		}
	}

	return violations
}

func hasInboundFileConsumer(relPath, modulePath string, activeRaw, activeSources map[string]string) bool {
	if strings.HasSuffix(relPath, ".go") {
		pkgDir := path.Dir(relPath)
		importKey := pkgDir
		if modulePath != "" && pkgDir != "." {
			importKey = modulePath + "/" + pkgDir
		}

		raw := activeRaw[relPath]
		decls := extractGoExportedSymbols(relPath, raw)
		symbolRegexes := make([]*regexp.Regexp, 0, len(decls))
		for _, d := range decls {
			symbolRegexes = append(symbolRegexes, regexp.MustCompile(`\b`+regexp.QuoteMeta(d.Name)+`\b`))
		}

		unexportedDecls := extractGoUnexportedSymbols(relPath, raw)
		unexportedRegexes := make([]*regexp.Regexp, 0, len(unexportedDecls))
		for _, d := range unexportedDecls {
			unexportedRegexes = append(unexportedRegexes, regexp.MustCompile(`\b`+regexp.QuoteMeta(d.Name)+`\b`))
		}

		for other, content := range activeRaw {
			if other == relPath {
				continue
			}
			samePkg := path.Dir(other) == pkgDir && strings.HasSuffix(other, ".go")
			importsPkg := strings.Contains(content, `"`+importKey+`"`)
			if !samePkg && !importsPkg {
				continue
			}
			// A Go file declaring exported symbols is considered consumed if at least
			// one exported symbol is actually referenced by another active non-test file.
			if len(symbolRegexes) > 0 {
				stripped := activeSources[other]
				for _, re := range symbolRegexes {
					if re.MatchString(stripped) {
						return true
					}
				}
			}
			// Package-internal helpers (unexported top-level symbols) count as consumed
			// when referenced by another same-package non-test .go file.
			if samePkg && len(unexportedRegexes) > 0 {
				stripped := activeSources[other]
				for _, re := range unexportedRegexes {
					if re.MatchString(stripped) {
						return true
					}
				}
			}
			// When a Go file exports no symbols, only an external package import executing
			// an init() function counts as a consumer; a same-package sibling alone does not.
			if len(symbolRegexes) == 0 && importsPkg && !samePkg && hasGoInitFunc(relPath, raw) {
				return true
			}
		}
		return false
	}

	noExt := strings.TrimSuffix(relPath, path.Ext(relPath))
	base := path.Base(noExt)
	for other, content := range activeRaw {
		if other == relPath {
			continue
		}
		if strings.Contains(content, noExt) || (len(base) >= 3 && (strings.Contains(content, "/"+base) || strings.Contains(content, `"`+base+`"`) || strings.Contains(content, `'`+base+`'`) || strings.Contains(content, "import "+base))) {
			return true
		}
	}
	return false
}

func hasGoInitFunc(relPath, src string) bool {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, relPath, src, 0)
	if err != nil {
		return false
	}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name != nil && fn.Name.Name == "init" {
			return true
		}
	}
	return false
}

func extractGoExportedSymbols(relPath, src string) []symbolDecl {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, relPath, src, 0)
	if err != nil {
		return nil
	}
	var decls []symbolDecl
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name != nil && d.Name.IsExported() {
				decls = append(decls, symbolDecl{
					Name: d.Name.Name,
					File: relPath,
					Line: fset.Position(d.Name.Pos()).Line,
				})
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if s.Name != nil && s.Name.IsExported() {
						decls = append(decls, symbolDecl{
							Name: s.Name.Name,
							File: relPath,
							Line: fset.Position(s.Name.Pos()).Line,
						})
					}
				case *ast.ValueSpec:
					for _, ident := range s.Names {
						if ident != nil && ident.IsExported() {
							decls = append(decls, symbolDecl{
								Name: ident.Name,
								File: relPath,
								Line: fset.Position(ident.Pos()).Line,
							})
						}
					}
				}
			}
		}
	}
	return decls
}

func extractGoUnexportedSymbols(relPath, src string) []symbolDecl {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, relPath, src, 0)
	if err != nil {
		return nil
	}
	var decls []symbolDecl
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name != nil && !d.Name.IsExported() && d.Name.Name != "init" && d.Name.Name != "_" {
				decls = append(decls, symbolDecl{
					Name: d.Name.Name,
					File: relPath,
					Line: fset.Position(d.Name.Pos()).Line,
				})
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if s.Name != nil && !s.Name.IsExported() && s.Name.Name != "_" {
						decls = append(decls, symbolDecl{
							Name: s.Name.Name,
							File: relPath,
							Line: fset.Position(s.Name.Pos()).Line,
						})
					}
				case *ast.ValueSpec:
					for _, ident := range s.Names {
						if ident != nil && !ident.IsExported() && ident.Name != "_" {
							decls = append(decls, symbolDecl{
								Name: ident.Name,
								File: relPath,
								Line: fset.Position(ident.Pos()).Line,
							})
						}
					}
				}
			}
		}
	}
	return decls
}

func extractGenericPublicSymbols(relPath, src string) []symbolDecl {
	var decls []symbolDecl
	lines := strings.Split(src, "\n")
	for idx, line := range lines {
		m := genericExportRe.FindStringSubmatch(line)
		if len(m) >= 2 && !strings.HasPrefix(m[1], "_") {
			decls = append(decls, symbolDecl{
				Name: m[1],
				File: relPath,
				Line: idx + 1,
			})
		}
	}
	return decls
}

func countActiveSymbolReferences(symbol, declFile string, activeSources map[string]string) int {
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(symbol) + `\b`)
	total := 0
	for rel, stripped := range activeSources {
		matches := re.FindAllStringIndex(stripped, -1)
		if rel == declFile {
			// Subtract the declaration occurrence itself; allow intra-file usage if > 1.
			if len(matches) > 1 {
				total += len(matches) - 1
			}
			continue
		}
		total += len(matches)
	}
	return total
}

func indexAllExportedDecls(activeRaw map[string]string) map[string]symbolDecl {
	index := make(map[string]symbolDecl)
	for rel, raw := range activeRaw {
		if isEntrypointFile(rel) {
			continue
		}
		var decls []symbolDecl
		if strings.HasSuffix(rel, ".go") {
			decls = extractGoExportedSymbols(rel, raw)
		} else {
			decls = extractGenericPublicSymbols(rel, raw)
		}
		for _, d := range decls {
			if _, exists := index[d.Name]; !exists {
				index[d.Name] = d
			}
		}
	}
	return index
}

func collectAddedLineNumbers(ctx context.Context, repoDir, baseRef string, timeout time.Duration, relPath string) map[int]bool {
	args := []string{"diff", "-U0"}
	if strings.TrimSpace(baseRef) != "" {
		args = append(args, baseRef)
	} else {
		args = append(args, "HEAD")
	}
	args = append(args, "--", relPath)

	out, err := runHygieneGit(ctx, repoDir, timeout, args...)
	if err != nil {
		return nil
	}

	lines := make(map[int]bool)
	hunkRe := regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)
	for _, rawLine := range strings.Split(out, "\n") {
		m := hunkRe.FindStringSubmatch(rawLine)
		if len(m) < 2 {
			continue
		}
		var start, count int
		_, _ = fmt.Sscanf(m[1], "%d", &start)
		count = 1
		if len(m) >= 3 && m[2] != "" {
			_, _ = fmt.Sscanf(m[2], "%d", &count)
		}
		for i := 0; i < count; i++ {
			lines[start+i] = true
		}
	}
	return lines
}

func collectRemovedCallIdentifiers(ctx context.Context, repoDir, baseRef string, timeout time.Duration) []string {
	args := []string{"diff", "-U0"}
	if strings.TrimSpace(baseRef) != "" {
		args = append(args, baseRef)
	} else {
		args = append(args, "HEAD")
	}
	out, err := runHygieneGit(ctx, repoDir, timeout, args...)
	if err != nil {
		return nil
	}

	seen := make(map[string]bool)
	var idents []string
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "-") || strings.HasPrefix(line, "---") {
			continue
		}
		for _, m := range diffCallTokenRe.FindAllStringSubmatch(line[1:], -1) {
			if len(m) >= 2 && !seen[m[1]] {
				seen[m[1]] = true
				idents = append(idents, m[1])
			}
		}
	}
	return idents
}

func readGoModulePath(repoDir string) string {
	raw, err := os.ReadFile(filepath.Join(repoDir, "go.mod"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "module "))
		}
	}
	return ""
}

func stripCommentsAndStrings(src string) string {
	s := blockCommentRe.ReplaceAllString(src, " ")
	s = quotedStringRe.ReplaceAllString(s, `""`)
	s = lineCommentRe.ReplaceAllString(s, " ")
	return s
}

func isTestFile(rel string) bool {
	lower := strings.ToLower(rel)
	base := path.Base(lower)
	return strings.HasSuffix(base, "_test.go") ||
		strings.Contains(base, ".test.") ||
		strings.Contains(base, ".spec.") ||
		strings.Contains(lower, "/__tests__/") ||
		strings.HasPrefix(lower, "tests/")
}

func isEntrypointFile(rel string) bool {
	lower := strings.ToLower(rel)
	base := path.Base(lower)
	return strings.HasPrefix(lower, "cmd/") ||
		strings.HasPrefix(lower, "bin/") ||
		strings.HasPrefix(base, "main.") ||
		strings.HasPrefix(base, "index.") ||
		strings.HasPrefix(base, "app.")
}
