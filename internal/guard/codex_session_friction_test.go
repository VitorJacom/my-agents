package guard

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestCodexSessionHelpAndReadOnlyWorkflowCommands(t *testing.T) {
	root, engine, _ := workflowFixture(t, true)
	active, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}

	allowed := []string{
		"mya --help",
		"mya -h",
		"mya help",
		"mya workflow --help",
		"mya workflow approve --help",
		"mya workflow approve -h",
		"mya allow-cmd --help",
		"mya approve --help",
		"mya contract-integration-gate --help",
		"mya gate -h",
		"mya sandbox --help",
		"mya sandbox integrate --help",
		"mya audit -h",
		"cat .mya.json && mya workflow status wf-1",
		"mya workflow status wf-1 && git status --short",
		"mya workflow status wf-1 && mya workflow next wf-1",
		"mya workflow list && git branch --show-current",
	}
	for _, cmd := range allowed {
		t.Run("allow/"+cmd, func(t *testing.T) {
			if res := authorizeWorkflowCommand(engine, cmd, root, root, active); !res.Allowed {
				t.Fatalf("command %q denied: %+v", cmd, res)
			}
		})
	}

	denied := []string{
		"mya workflow approve --yes --help",
		"mya approve --yes --help",
		"mya approve wf-1 --help",
		"mya allow-cmd --repo . --help",
		"mya allow-cmd python --help",
		"mya contract-integration-gate --test-cmd x --help",
		"mya guard --command x --help",
		"mya audit on --help",
		"mya audit off --help",
		"mya guard foo --help",
		"mya -f --help",
		"mya workflow report wf-1 && git status --short",
		"git status --short && mya workflow approve --yes",
		"mya workflow start foo && ls",
	}
	for _, cmd := range denied {
		t.Run("deny/"+cmd, func(t *testing.T) {
			if res := authorizeWorkflowCommand(engine, cmd, root, root, active); res.Allowed {
				t.Fatalf("command %q should be denied", cmd)
			}
		})
	}
}

func TestCodexSessionReadOnlySemicolonLists(t *testing.T) {
	root, engine, _ := workflowFixture(t, true)
	active, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}

	allowed := []string{
		"git worktree list --porcelain; git status --short; sed -n '1,100p' README.md",
		"pwd; ls -la; mya workflow status wf-1",
		"cat a.txt 2>/dev/null; git branch --show-current 2>&1",
		"git log -n 5 | head -n 5; wc -l README.md",
	}
	for _, cmd := range allowed {
		t.Run("allow/"+cmd, func(t *testing.T) {
			if res := authorizeWorkflowCommand(engine, cmd, root, root, active); !res.Allowed {
				t.Fatalf("command %q denied: %+v", cmd, res)
			}
		})
	}

	denied := []string{
		"ls; rm -rf /",
		"git status; git commit -m x",
		"cd .worktrees/bolt; ls",
		"go test ./...; ls",
		"ls; mya workflow approve --yes",
		"cat a.txt; touch evil.txt",
		"git status; mya workflow report wf-1",
	}
	for _, cmd := range denied {
		t.Run("deny/"+cmd, func(t *testing.T) {
			if res := authorizeWorkflowCommand(engine, cmd, root, root, active); res.Allowed {
				t.Fatalf("command %q should be denied", cmd)
			}
		})
	}
}

func TestCodexSessionApprovedSandboxGitAddAndCommit(t *testing.T) {
	root, engine, _ := workflowFixture(t, true)
	approvedDir := filepath.Join(root, ".worktrees", "b1")
	activeDir := filepath.Join(root, ".worktrees", "bolt")
	if err := os.MkdirAll(approvedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(activeDir, 0o700); err != nil {
		t.Fatal(err)
	}

	states, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 {
		t.Fatalf("expected 1 active workflow, got %d", len(states))
	}

	// Build a workflow state where b1 is approved (index 0 < BoltIndex 1) and
	// bolt is currently active (index 1 == BoltIndex 1).
	state := states[0]
	state.Bolts = append([]workflow.Bolt{{
		ID:          "b1",
		SandboxPath: ".worktrees/b1",
		TargetFiles: []string{"src/a.go"},
	}}, state.Bolts...)
	state.BoltIndex = 1
	active := []workflow.WorkflowState{state}

	allowed := []struct {
		name string
		cwd  string
		cmd  string
	}{
		{"add relative from approved", approvedDir, "git add src/a.go"},
		{"add -A with -C from root", root, "git -C .worktrees/b1 add -A"},
		{"add -u with -C abs", root, "git -C " + approvedDir + " add -u"},
		{"commit -m from approved", approvedDir, `git commit -m "feat: b1"`},
		{"commit --message= from root", root, `git -C .worktrees/b1 commit --message="feat: b1"`},
		{"cd then add and commit", root, `cd .worktrees/b1 && git add src/a.go && git commit -m "feat: b1"`},
		{"add on active construction bolt", activeDir, "git add src/a.go"},
		{"rm on active construction bolt", activeDir, "git rm -- src/a.go"},
		{"commit on active construction bolt", activeDir, `git commit -m "feat: x"`},
		{"add -C active construction bolt", root, "git -C .worktrees/bolt add src/a.go"},
	}
	for _, tc := range allowed {
		t.Run("allow/"+tc.name, func(t *testing.T) {
			if res := authorizeWorkflowCommand(engine, tc.cmd, tc.cwd, root, active); !res.Allowed {
				t.Fatalf("command %q from %q denied: %+v", tc.cmd, tc.cwd, res)
			}
		})
	}

	denied := []struct {
		name string
		cwd  string
		cmd  string
	}{
		{"add on main", root, "git add src/a.go"},
		{"commit on main", root, `git commit -m "feat: x"`},
		{"add -C parent traversal from active bolt", activeDir, "git -C .. add src/a.go"},
		{"add -C cross-bolt from active bolt", activeDir, "git -C " + approvedDir + " add src/a.go"},
		{"rm force on active bolt", activeDir, "git rm -f src/a.go"},
		{"commit --no-edit without MERGE_HEAD", activeDir, "git commit --no-edit"},
		{"commit --amend on approved", approvedDir, `git commit --amend -m "feat: b1"`},
		{"commit --no-verify on approved", approvedDir, `git commit --no-verify -m "feat: b1"`},
		{"commit -n on approved", approvedDir, `git commit -n -m "feat: b1"`},
		{"commit missing message", approvedDir, "git commit"},
		{"commit -F file", approvedDir, "git commit -F msg.txt"},
		{"git -c config override", approvedDir, `git -c core.hooksPath=/dev/null commit -m "x"`},
		{"add parent traversal", approvedDir, "git add ../outside"},
		{"add absolute path", approvedDir, "git add /etc/passwd"},
		{"add .git path", approvedDir, "git add .git/config"},
		{"add interactive", approvedDir, "git add -p src/a.go"},
		{"add force", approvedDir, "git add -f src/a.go"},
	}
	for _, tc := range denied {
		t.Run("deny/"+tc.name, func(t *testing.T) {
			if res := authorizeWorkflowCommand(engine, tc.cmd, tc.cwd, root, active); res.Allowed {
				t.Fatalf("command %q from %q should be denied", tc.cmd, tc.cwd)
			}
		})
	}
}

func TestLineContinuationsAndTrailingEchoVerification(t *testing.T) {
	root, engine, _ := workflowFixture(t, true)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	active, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}

	allowed := []struct {
		name string
		cwd  string
		cmd  string
	}{
		{"LF continuation after &&", root, "cd .worktrees/bolt && \\\n  go test ./..."},
		{"CRLF continuation", root, "git status \\\r\n  --short"},
		{"LF continuation inside double quotes", root, "echo \"hello\\\nworld\""},
		{"trailing echo after go test in sandbox", sandbox, "go test ./...; echo DONE"},
		{"trailing echo -n after go test in sandbox", sandbox, "go test ./...; echo -n OK"},
		{"cd + go test + trailing echo from root", root, "cd .worktrees/bolt && go test ./...; echo DONE"},
		{"piped verification + trailing echo", sandbox, "go test ./... | tail -n 5; echo DONE"},
		{"multiline cd + go test + trailing echo", root, "cd .worktrees/bolt && \\\n  go vet ./... && \\\n  go test ./...; echo PASS"},
	}
	for _, tc := range allowed {
		t.Run("allow/"+tc.name, func(t *testing.T) {
			if res := authorizeWorkflowCommand(engine, tc.cmd, tc.cwd, root, active); !res.Allowed {
				t.Fatalf("command %q from %q denied: %+v", tc.cmd, tc.cwd, res)
			}
		})
	}

	denied := []struct {
		name string
		cwd  string
		cmd  string
	}{
		{"raw unescaped LF", root, "git status\nls"},
		{"raw unescaped CR", root, "git status\rls"},
		{"backslash newline inside single quotes", root, "echo 'a\\\nb'"},
		{"raw newline inside double quotes", root, "echo \"a\nb\""},
		{"trailing backslash at EOF", root, "git status \\"},
		{"trailing echo with unquoted var", sandbox, "go test ./...; echo $VAR"},
		{"trailing echo with double-quoted var", sandbox, `go test ./...; echo "$VAR"`},
		{"trailing echo with backticks", sandbox, "go test ./...; echo \"`id`\""},
		{"trailing echo with unsupported flag", sandbox, "go test ./...; echo -e hi"},
		{"multi-semicolon verification", sandbox, "go test ./...; echo A; echo B"},
		{"non-echo trailing after verification", sandbox, "go test ./...; ls"},
		{"cd only before semicolon echo", root, "cd .worktrees/bolt; echo DONE"},
		{"git add before semicolon echo", sandbox, "git add -A; echo DONE"},
		{"go test outside sandbox with trailing echo", root, "go test ./...; echo DONE"},
	}
	for _, tc := range denied {
		t.Run("deny/"+tc.name, func(t *testing.T) {
			if res := authorizeWorkflowCommand(engine, tc.cmd, tc.cwd, root, active); res.Allowed {
				t.Fatalf("command %q from %q should be denied", tc.cmd, tc.cwd)
			}
		})
	}
}
