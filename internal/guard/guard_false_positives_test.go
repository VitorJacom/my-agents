package guard

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/VitorJacom/my-agents/internal/adapter"
	"github.com/VitorJacom/my-agents/internal/workflow"
)

func TestWorkflowChainWithCDAndVirtualCWDAndStderrMerge(t *testing.T) {
	root, engine, _ := workflowFixture(t, true)
	if err := os.WriteFile(filepath.Join(root, ProjectConfigFilename), []byte(`{"allowed_commands":["godot","npm"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	sub := filepath.Join(sandbox, "strayfold-mvp")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	active, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}

	allowed := []string{
		"cd .worktrees/bolt && godot --headless --path strayfold-mvp --quit && godot --headless --path strayfold-mvp -s res://tests/test_a.gd",
		"cd .worktrees/bolt && go test -race -v -run TestFoo -count 1 -timeout 30s ./... 2>&1",
		"cd .worktrees/bolt && go test -race -short -run=TestBar -count=2 -timeout=1m ./... 2>&1 | head -n 20",
		"cd " + sandbox + " && npm test 2>&1",
		"cd .worktrees/bolt/strayfold-mvp && pwd",
	}
	for _, cmd := range allowed {
		t.Run("allow/"+cmd, func(t *testing.T) {
			if res := authorizeWorkflowCommand(engine, cmd, root, root, active); !res.Allowed {
				t.Fatalf("command %q denied: %+v", cmd, res)
			}
		})
	}

	denied := []string{
		"cd .. && ls",
		"cd / && ls",
		"cd " + root + " && ls",
		"cd .worktrees/bolt && cd ../.. && ls",
		"cd .worktrees/bolt && rm -rf /",
		"cd .worktrees/bolt && touch evil.txt",
		"go test ./... && touch evil.txt",
		"go test ./... > out.txt",
		"go test ./... 2> err.txt",
		"go test ./... >> log.txt",
		"cd - && ls",
		"cd ~/project && ls",
		"cd .worktrees/bolt && godot --quit &",
		"cd .worktrees/bolt && mya workflow status",
		"cd .worktrees/bolt && go test -exec=sh ./...",
		"cd .worktrees/bolt && go test -count=abc ./...",
		"cd .worktrees/bolt && go test -timeout=bad ./...",
		"cd .worktrees/bolt && go test -coverprofile=cov.out ./...",
		"cd .worktrees/bolt && go test -o /tmp/t ./...",
	}
	for _, cmd := range denied {
		t.Run("deny/"+cmd, func(t *testing.T) {
			if res := authorizeWorkflowCommand(engine, cmd, root, root, active); res.Allowed {
				t.Fatalf("command %q should be denied", cmd)
			}
		})
	}
}

func TestProjectAllowedCommandsWithExplicitSandboxPathFlagFromRoot(t *testing.T) {
	root, engine, _ := workflowFixture(t, true)
	if err := os.WriteFile(filepath.Join(root, ProjectConfigFilename), []byte(`{"allowed_commands":["godot","npm"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	sub := filepath.Join(sandbox, "strayfold-mvp")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	active, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}

	for _, cmd := range []string{
		"godot --headless --path .worktrees/bolt/strayfold-mvp --quit",
		"godot --headless --path=.worktrees/bolt/strayfold-mvp --quit",
		"npm --prefix .worktrees/bolt test",
		"npm --prefix=.worktrees/bolt test",
	} {
		if res := authorizeWorkflowCommand(engine, cmd, root, root, active); !res.Allowed {
			t.Errorf("command %q from root denied: %+v", cmd, res)
		}
	}

	for _, cmd := range []string{
		"godot --headless --path . --quit",
		"godot --headless --path ../outside --quit",
		"godot --headless --path .worktrees/bolt --dir /etc --quit",
		"npm test",
	} {
		if res := authorizeWorkflowCommand(engine, cmd, root, root, active); res.Allowed {
			t.Errorf("command %q from root should be denied", cmd)
		}
	}
}

func TestSandboxConfinedRM(t *testing.T) {
	root, engine, _ := workflowFixture(t, true)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	artifact := filepath.Join(sandbox, "tmp-out")
	if err := os.MkdirAll(artifact, 0o700); err != nil {
		t.Fatal(err)
	}
	tmpTarget := filepath.Join(t.TempDir(), "scratch-dir")
	if err := os.MkdirAll(tmpTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(sandbox, "escape")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	active, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		cmd string
		cwd string
	}{
		{"rm -rf tmp-out", sandbox},
		{"rm -f " + filepath.Join(sandbox, "tmp-out"), root},
		{"rm -rf -- " + tmpTarget, root},
		{"rm -rv " + tmpTarget, sandbox},
	} {
		if res := authorizeWorkflowCommand(engine, tc.cmd, tc.cwd, root, active); !res.Allowed {
			t.Errorf("safe sandbox/tmp rm %q denied: %+v", tc.cmd, res)
		}
	}

	for _, tc := range []struct {
		cmd string
		cwd string
	}{
		{"rm -rf " + sandbox, root},
		{"rm -rf " + root, root},
		{"rm -rf .git", sandbox},
		{"rm -rf " + filepath.Join(sandbox, ".git", "HEAD"), root},
		{"rm -rf /tmp", root},
		{"rm -rf escape/child", sandbox},
		{"rm --no-preserve-root -rf tmp-out", sandbox},
		{"rm -rf ../main.go", sandbox},
	} {
		if res := authorizeWorkflowCommand(engine, tc.cmd, tc.cwd, root, active); res.Allowed {
			t.Errorf("unsafe rm %q should be denied", tc.cmd)
		}
	}
}

func TestDestructiveStateFalsePositivesAndHardBlocks(t *testing.T) {
	allowed := []string{
		"rm -rf build/data",
		"rm -rf dist/db",
		"rm -rf .next/cache/data",
		"rm -rf prisma/generated",
		"rm -rf .godot/imported/data",
		`grep -rn "DROP TABLE" internal/`,
		`rg "TRUNCATE TABLE" .`,
		`echo "DELETE FROM users"`,
		`cat schema.sql`,
		`go test -run TestDropTable ./...`,
		`printf '{"note":"DROP TABLE users"}' | mya workflow report wf-123`,
		`sqlite3 /tmp/ephemeral.db "DROP TABLE temp_items;"`,
		`sqlite3 .worktrees/bolt/test.db "DROP TABLE sessions;"`,
	}
	for _, cmd := range allowed {
		t.Run("allow/"+cmd, func(t *testing.T) {
			if res := CheckCommand(cmd); !res.Allowed {
				t.Fatalf("CheckCommand(%q) = %+v, want allowed", cmd, res)
			}
		})
	}

	blocked := []string{
		`echo "DROP TABLE users" | psql`,
		`echo "DROP TABLE users" | sh`,
		`printf '{}' | mya workflow report wf-1 && psql -c "DROP TABLE users;"`,
		`echo ok | mya workflow status; psql -c "DROP TABLE users;"`,
		`echo "$(psql -c 'DROP TABLE users;')"`,
		"echo `psql -c 'DROP TABLE users;'`",
		`sqlite3 app.db "DROP TABLE sessions;"`,
		`sqlite3 /tmp/../app.db "DROP TABLE sessions;"`,
		`sqlite3 .worktrees/../app.db "DROP TABLE sessions;"`,
		`sqlite3 /tmp/ephemeral.db "ATTACH DATABASE '/prod/app.db' AS prod; DROP TABLE prod.users;"`,
		`psql -c "DROP TABLE users;"`,
		`rm -rf data/`,
		`rm -rf data/cache`,
		`rm -rf prisma/build`,
		`rm -rf /var/lib/postgresql/data/generated`,
		`rm -rf prisma/migrations`,
		`rm -rf prisma/generated/migrations`,
		`docker volume prune -f`,
		`docker compose down -v`,
	}
	for _, cmd := range blocked {
		t.Run("block/"+cmd, func(t *testing.T) {
			if res := CheckCommand(cmd); res.Allowed {
				t.Fatalf("CheckCommand(%q) = %+v, want blocked", cmd, res)
			}
		})
	}
}

func TestReadOnlyUtilitiesPipelinesAuditAndGoRunMYA(t *testing.T) {
	root, engine, state := workflowFixture(t, true)
	if err := os.MkdirAll(filepath.Join(root, "cmd", "mya"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	active, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}

	allowed := []string{
		"diff a.go b.go",
		"sort names.txt",
		"sort -u foo.txt",
		"uniq names.txt",
		"uniq -f 1 foo.txt",
		"uniq --group=prepend foo.txt",
		"realpath .",
		"dirname a/b/c",
		"basename a/b/c",
		"stat main.go",
		"readlink main.go",
		"jq .name package.json",
		"git grep foo",
		"mya audit status",
		"mya audit summary",
		"mya audit tail",
		"mya audit export",
		"git diff | wc -l",
		"rg foo | head -n 20",
		"ls | sort | uniq",
		"ls | sort | uniq -c",
		"go run ./cmd/mya workflow status " + state.ID,
		"printf '{}' | go run ./cmd/mya workflow report " + state.ID,
	}
	for _, cmd := range allowed {
		t.Run("allow/"+cmd, func(t *testing.T) {
			if res := authorizeWorkflowCommand(engine, cmd, root, root, active); !res.Allowed {
				t.Fatalf("command %q denied: %+v", cmd, res)
			}
		})
	}

	denied := []string{
		"sort -o /tmp/out.txt foo.txt",
		"sort --output=out.txt foo.txt",
		"sort -uo out.txt foo.txt",
		"sort --files0-from=list.txt",
		"uniq in.txt out.txt",
		"uniq -f 1 in.txt out.txt",
		"jq --rawfile secret /etc/passwd .",
		"jq -f script.jq file.json",
		"git grep -O vim foo",
		"git grep --open-files-in-pager=vim foo",
		"mya audit on",
		"mya audit off",
		"mya audit clear",
		"ls | xargs rm",
		"ls | tee out.txt",
		"git diff | sh",
		"go run ./cmd/mya workflow approve " + state.ID,
	}
	for _, cmd := range denied {
		t.Run("deny/"+cmd, func(t *testing.T) {
			if res := authorizeWorkflowCommand(engine, cmd, root, root, active); res.Allowed {
				t.Fatalf("command %q should be denied", cmd)
			}
		})
	}
}

func TestVerificationTestWriteMatchesAnchoredPatternRelativeToSandbox(t *testing.T) {
	root, engine, state := workflowFixture(t, true)
	if _, err := engine.Report(state.ID, workflow.StageResult{
		Stage: workflow.StageImplement, Outcome: workflow.ResultComplete, ContextID: "fp-impl",
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	newTest := filepath.Join(sandbox, "internal", "guard", "added_test.go")
	if err := os.MkdirAll(filepath.Dir(newTest), 0o700); err != nil {
		t.Fatal(err)
	}
	res := checkWorkflowPreToolUse(context.Background(), adapter.PreToolUseInput{
		ToolName: "write_file", TargetPath: newTest, CWD: root,
	}, time.Second)
	if !res.Allowed {
		t.Fatalf("new test matching anchored pattern relative to sandbox denied: %+v", res)
	}
}

func TestGofmtWriteFromRepoRootAndSandboxLifecycleRepoBinding(t *testing.T) {
	root, engine, _ := workflowFixture(t, true)
	sandbox := filepath.Join(root, ".worktrees", "bolt")
	active, err := engine.List()
	if err != nil {
		t.Fatal(err)
	}
	if !verificationWritesAllowed(engine, root, root, active, []string{"gofmt", "-w", filepath.Join(sandbox, "main.go")}) {
		t.Fatal("gofmt -w on approved Bolt target from repoRoot should be allowed")
	}
	if verificationWritesAllowed(engine, root, root, active, []string{"gofmt", "-w", filepath.Join(root, "main.go")}) {
		t.Fatal("gofmt -w on repoRoot file should be denied")
	}
	approvedState := workflow.WorkflowState{
		ID:        "wf-approved",
		Status:    workflow.StatusActive,
		Phase:     workflow.PhaseConstruction,
		Stage:     workflow.StageImplement,
		BoltIndex: 1,
		Bolts:     []workflow.Bolt{{ID: "bolt-1", SandboxPath: ".worktrees/bolt"}},
	}
	if !isApprovedSandboxLifecycleCommand([]string{"mya", "sandbox", "clean", "--repo", root, "bolt"}, root, []workflow.WorkflowState{approvedState}) {
		t.Fatal("sandbox clean with matching --repo should be allowed")
	}
	if isApprovedSandboxLifecycleCommand([]string{"mya", "sandbox", "clean", "--repo", t.TempDir(), "bolt"}, root, []workflow.WorkflowState{approvedState}) {
		t.Fatal("sandbox clean with mismatched --repo should be denied")
	}
}
