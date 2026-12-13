package gate

import (
	"strings"
	"testing"
)

func TestNormalizeCanonicalPathV2(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want string
	}{
		{"internal/foo/bar.go", "internal/foo/bar.go"},
		{"./internal/foo/bar.go", "internal/foo/bar.go"},
		{"/workspace/my-agents/internal/foo/bar.go", "internal/foo/bar.go"},
		{" /workspace/my-agents/internal/foo/bar_test.go ", "internal/foo/bar_test.go"},
		{"cmd/aidd/main.go", "cmd/aidd/main.go"},
		{"./cmd/aidd/main.go", "cmd/aidd/main.go"},
		{"/workspace/my-agents/cmd/aidd/main.go", "cmd/aidd/main.go"},
	}

	for _, tc := range tests {
		if got := NormalizeCanonicalPath(tc.in); got != tc.want {
			t.Errorf("NormalizeCanonicalPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestVerifyPersonaConfinementV2HappyPath(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		qaFiles    []string
		coderFiles []string
	}{
		{
			name:       "qa edits Go tests under internal and cmd while coder edits Go production files",
			qaFiles:    []string{"internal/foo/bar_test.go", "cmd/aidd/main_test.go"},
			coderFiles: []string{"internal/foo/bar.go", "cmd/aidd/main.go"},
		},
		{
			name: "absolute paths for allowed Go test and production edits",
			qaFiles: []string{
				"/workspace/my-agents/internal/gate/confinement_go_test.go",
				"/workspace/my-agents/cmd/aidd/main_test.go",
			},
			coderFiles: []string{
				"/workspace/my-agents/internal/gate/integration_gate.go",
				"/workspace/my-agents/cmd/aidd/main.go",
			},
		},
		{
			name:       "non-production docs and configs allowed",
			qaFiles:    []string{"docs/README.md"},
			coderFiles: []string{"go.mod"},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ok, msg := VerifyPersonaConfinement(tc.qaFiles, tc.coderFiles)
			if !ok {
				t.Fatalf("expected confinement OK, got violation: %s", msg)
			}
		})
	}
}

func TestVerifyPersonaConfinementV2Violations(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		qaFiles     []string
		coderFiles  []string
		wantSubstr  string
	}{
		{
			name:       "coder modifying internal Go test file",
			coderFiles: []string{"internal/foo/bar_test.go"},
			wantSubstr: "coder violou a Trava Anti-Fraude ao modificar arquivo de teste: 'internal/foo/bar_test.go'",
		},
		{
			name:       "coder modifying absolute internal Go test file",
			coderFiles: []string{"/workspace/my-agents/internal/foo/bar_test.go"},
			wantSubstr: "coder violou a Trava Anti-Fraude ao modificar arquivo de teste: 'internal/foo/bar_test.go'",
		},
		{
			name:       "coder modifying cmd Go test file",
			coderFiles: []string{"cmd/aidd/main_test.go"},
			wantSubstr: "coder violou a Trava Anti-Fraude ao modificar arquivo de teste: 'cmd/aidd/main_test.go'",
		},
		{
			name:       "coder modifying root Go test file",
			coderFiles: []string{"root_test.go"},
			wantSubstr: "coder violou a Trava Anti-Fraude ao modificar arquivo de teste: 'root_test.go'",
		},
		{
			name:       "coder modifying js/ts spec and __tests__ files",
			coderFiles: []string{"src/web/app.spec.ts", "src/web/__tests__/helper.ts"},
			wantSubstr: "coder violou a Trava Anti-Fraude ao modificar arquivo de teste: 'src/web/app.spec.ts'",
		},
		{
			name:       "qa modifying internal production Go file",
			qaFiles:    []string{"internal/foo/bar.go"},
			wantSubstr: "qa-engineer modificou arquivo de produção proibido: 'internal/foo/bar.go'",
		},
		{
			name:       "qa modifying absolute internal production Go file",
			qaFiles:    []string{"/workspace/my-agents/internal/foo/bar.go"},
			wantSubstr: "qa-engineer modificou arquivo de produção proibido: 'internal/foo/bar.go'",
		},
		{
			name:       "qa modifying cmd production Go file",
			qaFiles:    []string{"cmd/aidd/main.go"},
			wantSubstr: "qa-engineer modificou arquivo de produção proibido: 'cmd/aidd/main.go'",
		},
		{
			name:       "qa modifying absolute cmd production Go file",
			qaFiles:    []string{"/workspace/my-agents/cmd/aidd/main.go"},
			wantSubstr: "qa-engineer modificou arquivo de produção proibido: 'cmd/aidd/main.go'",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ok, msg := VerifyPersonaConfinement(tc.qaFiles, tc.coderFiles)
			if ok {
				t.Fatalf("expected confinement violation, got OK (msg=%q)", msg)
			}
			if !strings.Contains(msg, tc.wantSubstr) {
				t.Fatalf("msg = %q, want substring %q", msg, tc.wantSubstr)
			}
		})
	}

	t.Run("multiple v2 violations joined with pipe", func(t *testing.T) {
		t.Parallel()
		ok, msg := VerifyPersonaConfinement(
			[]string{"/workspace/repo/internal/foo/bar.go", "/workspace/repo/cmd/aidd/main.go"},
			[]string{"/workspace/repo/internal/foo/bar_test.go"},
		)
		if ok {
			t.Fatal("expected violations")
		}
		if strings.Count(msg, " | ") != 2 {
			t.Fatalf("expected 3 pipe-joined violations, got: %q", msg)
		}
	})
}

func TestHasInboundFileConsumerUnexportedSamePackage(t *testing.T) {
	t.Parallel()

	t.Run("referenced unexported helper in same package is consumed", func(t *testing.T) {
		t.Parallel()
		raw := map[string]string{
			"internal/gate/proc_unix.go":        "package gate\nfunc newTestCommand() {}\n",
			"internal/gate/integration_gate.go": "package gate\nfunc Run() { newTestCommand() }\n",
		}
		sources := map[string]string{
			"internal/gate/proc_unix.go":        stripCommentsAndStrings(raw["internal/gate/proc_unix.go"]),
			"internal/gate/integration_gate.go": stripCommentsAndStrings(raw["internal/gate/integration_gate.go"]),
		}
		if !hasInboundFileConsumer("internal/gate/proc_unix.go", "example.com/mod", raw, sources) {
			t.Fatal("expected proc_unix.go to be recognized as consumed by same-package caller")
		}
	})

	t.Run("unreferenced unexported helper in same package remains orphan", func(t *testing.T) {
		t.Parallel()
		raw := map[string]string{
			"internal/gate/dead_helper.go":      "package gate\nfunc deadHelper() {}\n",
			"internal/gate/integration_gate.go": "package gate\nfunc Run() {}\n",
		}
		sources := map[string]string{
			"internal/gate/dead_helper.go":      stripCommentsAndStrings(raw["internal/gate/dead_helper.go"]),
			"internal/gate/integration_gate.go": stripCommentsAndStrings(raw["internal/gate/integration_gate.go"]),
		}
		if hasInboundFileConsumer("internal/gate/dead_helper.go", "example.com/mod", raw, sources) {
			t.Fatal("expected dead_helper.go with unreferenced unexported symbol to remain orphan")
		}
	})
}
