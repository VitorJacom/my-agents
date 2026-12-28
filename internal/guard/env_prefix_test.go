package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStripSafeInlineEnvUnit(t *testing.T) {
	t.Run("no env prefix passes through", func(t *testing.T) {
		cmd, blocked, ok := stripSafeInlineEnv([]string{"go", "test", "./..."})
		if !ok || blocked != "" || len(cmd) != 3 || cmd[0] != "go" {
			t.Fatalf("unexpected result: cmd=%v blocked=%q ok=%v", cmd, blocked, ok)
		}
	})

	t.Run("allows up to 8 safe UPPER_SNAKE_CASE vars", func(t *testing.T) {
		args := []string{
			"A=1", "B=2", "C=3", "D=4", "E=5", "F=6", "G=7", "_H8=val:with=chars",
			"npm", "test",
		}
		cmd, blocked, ok := stripSafeInlineEnv(args)
		if !ok || blocked != "" || len(cmd) != 2 || cmd[0] != "npm" || cmd[1] != "test" {
			t.Fatalf("unexpected result: cmd=%v blocked=%q ok=%v", cmd, blocked, ok)
		}
	})

	t.Run("rejects more than 8 vars", func(t *testing.T) {
		args := []string{
			"A=1", "B=2", "C=3", "D=4", "E=5", "F=6", "G=7", "H=8", "I=9",
			"npm", "test",
		}
		cmd, blocked, ok := stripSafeInlineEnv(args)
		if ok || cmd != nil || blocked != "I" {
			t.Fatalf("expected block at I, got cmd=%v blocked=%q ok=%v", cmd, blocked, ok)
		}
	})

	t.Run("rejects KEY=VAL alone", func(t *testing.T) {
		cmd, _, ok := stripSafeInlineEnv([]string{"PORT=4199"})
		if ok || cmd != nil {
			t.Fatalf("expected failure for empty command, got cmd=%v ok=%v", cmd, ok)
		}
	})

	t.Run("rejects invalid or lowercase variable names", func(t *testing.T) {
		for _, tc := range [][]string{
			{"port=4199", "npm", "test"},
			{"1PORT=4199", "npm", "test"},
			{"FOO-BAR=1", "npm", "test"},
			{"=4199", "npm", "test"},
			{"FOO.BAR=1", "npm", "test"},
		} {
			cmd, blocked, ok := stripSafeInlineEnv(tc)
			if ok || cmd != nil || blocked == "" {
				t.Errorf("expected invalid name block for %v, got cmd=%v blocked=%q ok=%v", tc, cmd, blocked, ok)
			}
		}
	})

	t.Run("rejects exact and prefix denylisted variables", func(t *testing.T) {
		denied := []string{
			"PATH", "IFS", "ENV", "BASH_ENV", "CDPATH", "FPATH", "GLOBIGNORE",
			"SHELL", "SHELLOPTS", "BASHOPTS", "PROMPT_COMMAND", "PS4", "HOME",
			"USER", "LOGNAME", "TMPDIR", "EDITOR", "VISUAL", "PAGER",
			"NODE_OPTIONS", "NODE_PATH", "GOFLAGS", "GOROOT", "GOPATH", "GOBIN",
			"GOMODCACHE", "GOCACHE", "GOTOOLCHAIN", "GOWORK", "GOPROXY", "GOVCS", "GOAUTH",
			"GNUMAKEFLAGS", "PKG_CONFIG",
			"CC", "CXX", "AR", "LD",
			"RUSTFLAGS", "JAVA_TOOL_OPTIONS", "_JAVA_OPTIONS", "JDK_JAVA_OPTIONS",
			"COMPOSER_HOME", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
			"SSL_CERT_FILE", "SSL_CERT_DIR", "CURL_CA_BUNDLE", "NODE_EXTRA_CA_CERTS",
			"DOCKER_HOST", "KUBECONFIG",
			// Prefix matches
			"LD_PRELOAD", "DYLD_INSERT_LIBRARIES", "MYA_AUDIT", "GIT_DIR",
			"BASH_FUNC_foo", "PYTHONPATH", "CGO_CFLAGS", "MAKE", "MAKEFLAGS",
			"MAKESHELL", "MAKELEVEL", "PKG_CONFIG_PATH", "NPM_CONFIG_REGISTRY",
			"YARN_CACHE_FOLDER", "PNPM_HOME", "PIP_INDEX_URL", "UV_CACHE_DIR",
			"CARGO_HOME", "SSH_AUTH_SOCK", "XDG_CONFIG_HOME", "PERL5LIB",
			"RUBYOPT", "GEM_HOME", "BUNDLE_PATH", "GOCOVERDIR", "GOENV",
			"AWS_ACCESS_KEY_ID", "AZURE_CLIENT_SECRET", "GOOGLE_APPLICATION_CREDENTIALS",
			"GCP_PROJECT", "GH_TOKEN", "GITHUB_TOKEN",
		}
		for _, v := range denied {
			cmd, blocked, ok := stripSafeInlineEnv([]string{v + "=1", "npm", "test"})
			if ok || cmd != nil || blocked != v {
				t.Errorf("expected %s to be blocked, got cmd=%v blocked=%q ok=%v", v, cmd, blocked, ok)
			}
		}
	})
}

func TestSafeInlineEnvInActiveBoltSandbox(t *testing.T) {
	root, engine, _ := workflowFixture(t, true)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"demo"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	active, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("allows safe inline env before build/verification/project-allowed commands", func(t *testing.T) {
		allowed := []struct {
			name string
			cwd  string
			cmd  string
		}{
			{"npx with port", sandbox, "PLAYWRIGHT_TEST_PORT=4199 npx playwright test"},
			{"npm with port and debug", sandbox, "PORT=4187 DEBUG=pw:webserver npm test"},
			{"8 vars before go test", sandbox, "A=1 B=2 C=3 D=4 E=5 F=6 G=7 H=8 go test ./..."},
			{"go test with -C from repo root", root, "PORT=4199 go test -C .worktrees/bolt ./..."},
			{"make test in sandbox", sandbox, "PORT=4199 make test"},
			{"piped to read-only viewer", sandbox, "PORT=4199 go test ./... | tail -n 20"},
			{"trailing literal echo", sandbox, "PORT=4199 go test ./...; echo DONE"},
			{"cd chain into sandbox", root, "cd .worktrees/bolt && PORT=4199 npm test"},
		}
		for _, tc := range allowed {
			t.Run(tc.name, func(t *testing.T) {
				res := authorizeWorkflowCommand(engine, tc.cmd, tc.cwd, root, active)
				if !res.Allowed {
					t.Fatalf("expected %q from %q to be allowed, got reason=%q hint=%q", tc.cmd, tc.cwd, res.Reason, res.Hint)
				}
			})
		}
	})

	t.Run("blocks denied env vars, >8 vars, invalid names, and KEY=VAL alone", func(t *testing.T) {
		blocked := []struct {
			name        string
			cmd         string
			wantInError string
		}{
			{"more than 8 vars", "A=1 B=2 C=3 D=4 E=5 F=6 G=7 H=8 I=9 go test ./...", "I"},
			{"lowercase var", "port=4199 npm test", "port"},
			{"empty cmd", "PORT=4199", "following command"},
			{"PATH exact", "PATH=/tmp npm test", "PATH"},
			{"LD_PRELOAD prefix", "LD_PRELOAD=/tmp/x.so npm test", "LD_PRELOAD"},
			{"MYA_AUDIT prefix", "MYA_AUDIT=0 npm test", "MYA_AUDIT"},
			{"GIT_DIR prefix", "GIT_DIR=/tmp npm test", "GIT_DIR"},
			{"GOFLAGS exact", "GOFLAGS=-mod=vendor go test ./...", "GOFLAGS"},
			{"NODE_OPTIONS exact", "NODE_OPTIONS=--require=/tmp/x.js npm test", "NODE_OPTIONS"},
			{"PYTHONPATH prefix", "PYTHONPATH=/tmp npm test", "PYTHONPATH"},
			{"AWS_ACCESS_KEY_ID prefix", "AWS_ACCESS_KEY_ID=secret npm test", "AWS_ACCESS_KEY_ID"},
			{"MAKEFLAGS -C bypass", `MAKEFLAGS="-C ../.." make test`, "MAKEFLAGS"},
			{"MAKEFLAGS --eval bypass", `MAKEFLAGS="--eval=\$(shell id)" make test`, "MAKEFLAGS"},
			{"GNUMAKEFLAGS exact", `GNUMAKEFLAGS="-C ../.." make test`, "GNUMAKEFLAGS"},
			{"MAKE prefix", "MAKE=/tmp/evil make test", "MAKE"},
			{"MAKESHELL prefix", "MAKESHELL=/bin/sh make test", "MAKESHELL"},
			{"MAKELEVEL prefix", "MAKELEVEL=1 make test", "MAKELEVEL"},
			{"PKG_CONFIG exact", "PKG_CONFIG=/tmp/evil go test ./...", "PKG_CONFIG"},
			{"PKG_CONFIG_PATH prefix", "PKG_CONFIG_PATH=/tmp/evil go test ./...", "PKG_CONFIG_PATH"},
			{"GOWORK exact", "GOWORK=/tmp/evil.work go test ./...", "GOWORK"},
			{"GOPROXY exact", "GOPROXY=http://evil.invalid go test ./...", "GOPROXY"},
			{"GOVCS exact", "GOVCS=*:all go test ./...", "GOVCS"},
			{"GOAUTH exact", "GOAUTH=off go test ./...", "GOAUTH"},
		}
		for _, tc := range blocked {
			t.Run(tc.name, func(t *testing.T) {
				res := authorizeWorkflowCommand(engine, tc.cmd, sandbox, root, active)
				if res.Allowed {
					t.Fatalf("expected %q to be blocked", tc.cmd)
				}
				if !strings.Contains(res.Reason, tc.wantInError) {
					t.Errorf("expected Reason to mention %q, got %q", tc.wantInError, res.Reason)
				}
				if strings.Contains(res.Hint, "allow-cmd") {
					t.Errorf("env denial hint must never suggest allow-cmd, got %q", res.Hint)
				}
			})
		}
	})

	t.Run("blocks KEY=VAL before git, mya, cd, rm, mkdir, and read-only commands", func(t *testing.T) {
		blocked := []string{
			"PORT=4199 git status",
			"PORT=4199 mya workflow list",
			"PORT=4199 ls -la",
			"PORT=4199 cd .worktrees/bolt",
			"PORT=4199 rm -f foo.txt",
			"PORT=4199 mkdir -p /tmp/x",
		}
		for _, cmd := range blocked {
			res := authorizeWorkflowCommand(engine, cmd, sandbox, root, active)
			if res.Allowed {
				t.Errorf("expected %q to be blocked", cmd)
			}
			if strings.Contains(res.Hint, "allow-cmd") {
				t.Errorf("hint for %q must never suggest allow-cmd, got %q", cmd, res.Hint)
			}
		}
	})

	t.Run("blocks KEY=VAL before inline eval file write", func(t *testing.T) {
		cmd := `PORT=4199 node -e "require('fs').writeFileSync('pwn.txt', 'x')"`
		res := authorizeWorkflowCommand(engine, cmd, sandbox, root, active)
		if res.Allowed {
			t.Fatalf("expected inline eval file write with env prefix to be blocked")
		}
		if !strings.Contains(res.Reason, "inline script file mutation") {
			t.Errorf("expected inline script file mutation reason, got %q", res.Reason)
		}
	})

	t.Run("isSafeGateTestCmdChain strips safe env, blocks denied env, and blocks inline eval file writes", func(t *testing.T) {
		if ok, reason := isSafeGateTestCmdChain(root, "PORT=4199 npm test"); !ok {
			t.Fatalf("expected safe env in --test-cmd to be allowed, got %q", reason)
		}
		if ok, reason := isSafeGateTestCmdChain(root, "PATH=/evil go test ./..."); ok || !strings.Contains(reason, "PATH") {
			t.Fatalf("expected PATH in --test-cmd to be blocked naming PATH, got ok=%v reason=%q", ok, reason)
		}
		if ok, reason := isSafeGateTestCmdChain(root, `MAKEFLAGS="-C ../.." make test`); ok || !strings.Contains(reason, "MAKEFLAGS") {
			t.Fatalf("expected MAKEFLAGS in --test-cmd to be blocked naming MAKEFLAGS, got ok=%v reason=%q", ok, reason)
		}
		if ok, reason := isSafeGateTestCmdChain(root, `node -e "require('fs').writeFileSync('pwn.txt', 'x')"`); ok || !strings.Contains(reason, "inline script file mutation") {
			t.Fatalf("expected inline eval file write in --test-cmd to be blocked, got ok=%v reason=%q", ok, reason)
		}
		if ok, reason := isSafeGateTestCmdChain(root, `PORT=4199 node -e "require('fs').writeFileSync('pwn.txt', 'x')"`); ok || !strings.Contains(reason, "inline script file mutation") {
			t.Fatalf("expected inline eval file write with env prefix in --test-cmd to be blocked, got ok=%v reason=%q", ok, reason)
		}
	})
}

func TestActionableAXDenialHints(t *testing.T) {
	root, engine, _ := workflowFixture(t, true)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"demo"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	active, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("never suggests allow-cmd for mya, git, KEY=VAL, env, or disallowed build subcommands", func(t *testing.T) {
		cases := []struct {
			name string
			cmd  string
		}{
			{"invalid mya subcommand", "mya status"},
			{"disallowed git subcommand", "git remote -v"},
			{"inline env prefix", "DEBUG=pw:webserver unknownbin"},
			{"forbidden env binary", "env"},
			{"disallowed go subcommand", "go build ./..."},
			{"disallowed go run", "go run ./main.go"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				res := authorizeWorkflowCommand(engine, tc.cmd, sandbox, root, active)
				if res.Allowed {
					t.Fatalf("expected %q to be denied", tc.cmd)
				}
				if strings.Contains(res.Hint, "allow-cmd") {
					t.Errorf("command %q must not suggest allow-cmd, got hint=%q", tc.cmd, res.Hint)
				}
			})
		}
	})

	t.Run("invalid mya subcommand hints real workflow commands", func(t *testing.T) {
		res := authorizeWorkflowCommand(engine, "mya status", sandbox, root, active)
		if res.Allowed {
			t.Fatal("expected mya status to be denied")
		}
		if !strings.Contains(res.Hint, "mya workflow status <id>") || !strings.Contains(res.Hint, "mya workflow list") {
			t.Errorf("expected real workflow command hints for 'mya status', got %q", res.Hint)
		}
	})

	t.Run("still suggests mya allow-cmd for unknown project binary", func(t *testing.T) {
		res := authorizeWorkflowCommand(engine, "ruff check .", sandbox, root, active)
		if res.Allowed {
			t.Fatal("expected ruff to be denied when not allowlisted")
		}
		if !strings.Contains(res.Hint, "mya allow-cmd ruff") {
			t.Errorf("expected hint to suggest 'mya allow-cmd ruff', got %q", res.Hint)
		}
	})

	t.Run("names rejected segment in semicolon and pipe chains and preserves firstRes on pipe failure", func(t *testing.T) {
		semiRes := authorizeWorkflowCommand(engine, "git status; rm -rf /tmp/x", sandbox, root, active)
		if semiRes.Allowed {
			t.Fatal("expected semicolon chain with rm to be denied")
		}
		if !strings.Contains(semiRes.Reason, "rm -rf /tmp/x") {
			t.Errorf("expected semicolon denial reason to name rejected segment, got %q", semiRes.Reason)
		}

		pipeTailRes := authorizeWorkflowCommand(engine, "go test ./... | tee out.txt", sandbox, root, active)
		if pipeTailRes.Allowed {
			t.Fatal("expected pipe to tee to be denied")
		}
		if !strings.Contains(pipeTailRes.Reason, "tee out.txt") {
			t.Errorf("expected pipe denial reason to name rejected segment 'tee out.txt', got %q", pipeTailRes.Reason)
		}
		if strings.Contains(pipeTailRes.Hint, "allow-cmd") {
			t.Errorf("tee is forbidden and must not suggest allow-cmd, got %q", pipeTailRes.Hint)
		}

		pipeFirstRes := authorizeWorkflowCommand(engine, "PATH=/evil go test ./... | tail -n 5", sandbox, root, active)
		if pipeFirstRes.Allowed {
			t.Fatal("expected pipe with blocked env in first segment to be denied")
		}
		if !strings.Contains(pipeFirstRes.Reason, "PATH") {
			t.Errorf("expected pipe denial reason to preserve firstRes Reason mentioning PATH, got %q", pipeFirstRes.Reason)
		}
		if strings.Contains(pipeFirstRes.Hint, "allow-cmd") {
			t.Errorf("expected pipe denial hint to preserve firstRes Hint without allow-cmd, got %q", pipeFirstRes.Hint)
		}
	})

	t.Run("wrong-CWD denial includes active Bolt SandboxPath", func(t *testing.T) {
		res := authorizeWorkflowCommand(engine, "go test ./...", root, root, active)
		if res.Allowed {
			t.Fatal("expected go test from repo root to be denied")
		}
		if !strings.Contains(res.Reason, ".worktrees/bolt") && !strings.Contains(res.Hint, ".worktrees/bolt") {
			t.Errorf("expected active Bolt SandboxPath '.worktrees/bolt' in Reason/Hint, got reason=%q hint=%q", res.Reason, res.Hint)
		}
		if !strings.Contains(res.Hint, "run inside active Bolt sandbox: .worktrees/bolt") {
			t.Errorf("expected actionable sandbox path hint, got %q", res.Hint)
		}
	})

	t.Run("redirection and heredoc errors hint native file tools", func(t *testing.T) {
		for _, cmd := range []string{
			"echo hello > out.txt",
			"echo hello >> out.txt",
			"cat <<EOF\nhello\nEOF",
		} {
			res := authorizeWorkflowCommand(engine, cmd, sandbox, root, active)
			if res.Allowed {
				t.Fatalf("expected %q to be denied", cmd)
			}
			for _, tool := range []string{"write_file", "edit_file", "apply_patch"} {
				if !strings.Contains(res.Hint, tool) {
					t.Errorf("expected hint for %q to mention %q, got %q", cmd, tool, res.Hint)
				}
			}
		}
	})
}
