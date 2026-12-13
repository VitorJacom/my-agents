package contract

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestParseTaskContract_DocFields(t *testing.T) {
	t.Parallel()

	t.Run("doc_exempt defaults to false when omitted", func(t *testing.T) {
		tc, err := ParseTaskContract([]byte(`{"task_id":"doc-default"}`))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if tc.DocExempt {
			t.Fatal("expected DocExempt=false by default")
		}
		if len(tc.TrackedDocs) != 0 {
			t.Fatalf("expected empty TrackedDocs, got %+v", tc.TrackedDocs)
		}
	})

	t.Run("doc_exempt parses true and false explicitly", func(t *testing.T) {
		tcTrue, err := ParseTaskContract([]byte(`{"doc_exempt": true}`))
		if err != nil {
			t.Fatalf("unexpected error for doc_exempt=true: %v", err)
		}
		if !tcTrue.DocExempt {
			t.Fatal("expected DocExempt=true")
		}

		tcFalse, err := ParseTaskContract([]byte(`{"doc_exempt": false}`))
		if err != nil {
			t.Fatalf("unexpected error for doc_exempt=false: %v", err)
		}
		if tcFalse.DocExempt {
			t.Fatal("expected DocExempt=false")
		}
	})

	t.Run("tracked_docs normalizes valid relative paths and skips blank entries", func(t *testing.T) {
		raw := `{
			"doc_exempt": false,
			"tracked_docs": [
				"  ",
				"",
				"./README.md",
				"docs\\GUIDE.md",
				"  docs/arch/OVERVIEW.md  "
			]
		}`
		tc, err := ParseTaskContract([]byte(raw))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"README.md", "docs/GUIDE.md", "docs/arch/OVERVIEW.md"}
		if len(tc.TrackedDocs) != len(want) {
			t.Fatalf("len(TrackedDocs)=%d (%+v), want %d (%+v)", len(tc.TrackedDocs), tc.TrackedDocs, len(want), want)
		}
		for i, w := range want {
			if tc.TrackedDocs[i] != w {
				t.Fatalf("TrackedDocs[%d]=%q, want %q", i, tc.TrackedDocs[i], w)
			}
		}
	})

	t.Run("tracked_docs rejects unsafe and invalid paths", func(t *testing.T) {
		invalidCases := []struct {
			name string
			path string
		}{
			{name: "parent traversal", path: "../README.md"},
			{name: "nested traversal", path: "docs/../secret.md"},
			{name: "double dot only", path: ".."},
			{name: "unix absolute path", path: "/etc/passwd"},
			{name: "backslash absolute path", path: `\abs\file`},
			{name: "windows uppercase drive", path: `C:\file.md`},
			{name: "windows lowercase drive", path: `d:file.md`},
			{name: "asterisk wildcard", path: "docs/*.md"},
			{name: "question wildcard", path: "docs/?.md"},
			{name: "bracket wildcard", path: "docs/[a].md"},
			{name: "dot only", path: "."},
			{name: "dot slash only", path: "./"},
		}

		for _, tc := range invalidCases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				raw := `{"tracked_docs": [` + jsonQuote(tc.path) + `]}`
				_, err := ParseTaskContract([]byte(raw))
				if err == nil {
					t.Fatalf("expected error for tracked_docs=%q, got nil", tc.path)
				}
				if !errors.Is(err, ErrInvalidTaskContract) {
					t.Fatalf("expected ErrInvalidTaskContract for %q, got %v", tc.path, err)
				}
			})
		}
	})

	t.Run("LoadTaskContract loads doc_exempt and tracked_docs from disk", func(t *testing.T) {
		dir := t.TempDir()
		fp := filepath.Join(dir, "doc_contract.json")
		content := `{"task_id":"doc-guard","doc_exempt":true,"tracked_docs":["./PROJECT_CONTEXT.md","docs\\ARCH.md"]}`
		if err := os.WriteFile(fp, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}

		tc, err := LoadTaskContract(fp)
		if err != nil {
			t.Fatalf("LoadTaskContract failed: %v", err)
		}
		if !tc.DocExempt {
			t.Fatal("expected DocExempt=true")
		}
		if len(tc.TrackedDocs) != 2 || tc.TrackedDocs[0] != "PROJECT_CONTEXT.md" || tc.TrackedDocs[1] != "docs/ARCH.md" {
			t.Fatalf("unexpected TrackedDocs: %+v", tc.TrackedDocs)
		}
	})
}

func jsonQuote(s string) string {
	out := make([]byte, 0, len(s)+2)
	out = append(out, '"')
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' || s[i] == '"' {
			out = append(out, '\\')
		}
		out = append(out, s[i])
	}
	out = append(out, '"')
	return string(out)
}
