package gate

import "testing"

func TestMatchesAnyTargetDirectoryPrefixes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		filePath string
		patterns []string
		want     bool
	}{
		{
			name:     "trailing slash matches direct child",
			filePath: "src/foo/a.go",
			patterns: []string{"src/foo/"},
			want:     true,
		},
		{
			name:     "trailing slash matches nested child",
			filePath: "src/foo/sub/b.go",
			patterns: []string{"src/foo/"},
			want:     true,
		},
		{
			name:     "trailing slash rejects sibling prefix",
			filePath: "src/foobar/a.go",
			patterns: []string{"src/foo/"},
			want:     false,
		},
		{
			name:     "trailing slash rejects directory path itself",
			filePath: "src/foo",
			patterns: []string{"src/foo/"},
			want:     false,
		},
		{
			name:     "double star matches direct and nested children",
			filePath: "src/foo/sub/deep/c.go",
			patterns: []string{"src/foo/**"},
			want:     true,
		},
		{
			name:     "double star rejects sibling prefix",
			filePath: "src/foobar/a.go",
			patterns: []string{"src/foo/**"},
			want:     false,
		},
		{
			name:     "double star rejects directory path itself",
			filePath: "src/foo",
			patterns: []string{"src/foo/**"},
			want:     false,
		},
		{
			name:     "double star slash star matches nested child",
			filePath: "src/foo/sub/d.go",
			patterns: []string{"src/foo/**/*"},
			want:     true,
		},
		{
			name:     "double star slash star rejects sibling prefix",
			filePath: "src/foobar/d.go",
			patterns: []string{"src/foo/**/*"},
			want:     false,
		},
		{
			name:     "double star slash star rejects directory path itself",
			filePath: "src/foo",
			patterns: []string{"src/foo/**/*"},
			want:     false,
		},
		{
			name:     "normalizes dot-slash and backslashes in dir prefix and file path",
			filePath: `./src\foo\sub\a.go`,
			patterns: []string{`./src\foo\`},
			want:     true,
		},
		{
			name:     "normalizes dot-slash and backslashes in exact match",
			filePath: `.\internal\gate\hygiene_scope.go`,
			patterns: []string{"./internal/gate/hygiene_scope.go"},
			want:     true,
		},
		{
			name:     "preserves path.Match single-level glob",
			filePath: "pkg/util.go",
			patterns: []string{"pkg/*.go"},
			want:     true,
		},
		{
			name:     "single-level glob rejects nested path",
			filePath: "pkg/sub/util.go",
			patterns: []string{"pkg/*.go"},
			want:     false,
		},
		{
			name:     "preserves recursive extension glob",
			filePath: "internal/cli/sub/registry.go",
			patterns: []string{"internal/cli/**/*.go"},
			want:     true,
		},
		{
			name:     "recursive extension glob rejects mismatched extension",
			filePath: "internal/cli/sub/notes.txt",
			patterns: []string{"internal/cli/**/*.go"},
			want:     false,
		},
		{
			name:     "non-reserved dot directory remains allowed",
			filePath: ".github/workflows/ci.yml",
			patterns: []string{".github/"},
			want:     true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := matchesAnyTarget(tc.filePath, tc.patterns); got != tc.want {
				t.Fatalf("matchesAnyTarget(%q, %v) = %v, want %v", tc.filePath, tc.patterns, got, tc.want)
			}
		})
	}
}

func TestMatchesAnyTargetFailClosedOnUnsafeAndReservedPaths(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		filePath string
		patterns []string
	}{
		{name: "empty file path", filePath: "", patterns: []string{"**"}},
		{name: "dot file path", filePath: ".", patterns: []string{"**", "."}},
		{name: "dotdot file path", filePath: "..", patterns: []string{"**", ".."}},
		{name: "traversal in file path", filePath: "../outside.go", patterns: []string{"**", "../outside.go"}},
		{name: "nested traversal in file path", filePath: "src/../secret.go", patterns: []string{"src/", "**"}},
		{name: "unix absolute file path", filePath: "/etc/passwd", patterns: []string{"/etc/", "**"}},
		{name: "windows drive file path", filePath: `C:\repo\main.go`, patterns: []string{`C:\repo\`, "**"}},
		{name: "windows slash drive file path", filePath: "D:/repo/main.go", patterns: []string{"D:/repo/", "**"}},
		{name: "reserved .git file", filePath: ".git/config", patterns: []string{".git/", ".git/config", "**"}},
		{name: "reserved .mya file", filePath: ".mya/state.json", patterns: []string{".mya/", ".mya/**", "**"}},
		{name: "reserved .mya.json exact", filePath: ".mya.json", patterns: []string{".mya.json", "*.json", "**"}},
		{name: "reserved .worktrees file", filePath: ".worktrees/b1/x.go", patterns: []string{".worktrees/", ".worktrees/**/*", "**"}},
		{name: "empty pattern ignored", filePath: "src/a.go", patterns: []string{""}},
		{name: "dot pattern ignored", filePath: "src/a.go", patterns: []string{".", "./", "./**"}},
		{name: "root slash pattern ignored", filePath: "src/a.go", patterns: []string{"/", "/**", "/**/*"}},
		{name: "traversal dir pattern ignored", filePath: "src/a.go", patterns: []string{"../src/", "foo/../src/"}},
		{name: "absolute dir pattern ignored", filePath: "src/a.go", patterns: []string{"/src/"}},
		{name: "windows drive dir pattern ignored", filePath: "src/a.go", patterns: []string{`C:\src\`}},
		{name: "reserved pattern ignored", filePath: "src/a.go", patterns: []string{".git/", ".mya/", ".worktrees/", ".mya.json"}},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := matchesAnyTarget(tc.filePath, tc.patterns); got {
				t.Fatalf("matchesAnyTarget(%q, %v) = true, want false (fail-closed)", tc.filePath, tc.patterns)
			}
		})
	}
}
