package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestCheckCommandDestructiveState(t *testing.T) {
	blocked := []string{
		`psql -c "DROP TABLE users;"`,
		`sqlite3 app.db "drop table sessions"`,
		`psql -c "TRUNCATE TABLE events;"`,
		`psql -c "TRUNCATE events;"`,
		`psql -c "DELETE FROM users;"`,
		`mysql -e "DELETE FROM sessions"`,
		"rm -rf data/",
		"rm -rf ./db",
		"rm -r -f migrations/",
		"sudo rm -fr prisma/migrations",
		"env -i rm --recursive --force ./src/migrations",
		"rm -rf supabase/",
		"rm -rf /tmp/mytest/../project/data",
		"docker volume rm pgdata",
		"sudo docker --context local volume remove pgdata",
		"docker volume prune -f",
		"docker compose down -v",
		"docker compose down -vf",
		"docker compose down -fv",
		"docker compose -f compose.yml down --remove-orphans --volumes",
		"docker-compose down -v",
		"docker-compose down --volumes",
	}
	for _, command := range blocked {
		t.Run(command, func(t *testing.T) {
			res := CheckCommand(command)
			if res.Allowed || res.Rule != "destructive-state" {
				t.Fatalf("CheckCommand(%q) = %+v, want blocked by destructive-state", command, res)
			}
		})
	}

	allowed := []string{
		`psql -c "DELETE FROM sessions WHERE expired = 1;"`,
		`psql -c "SELECT * FROM users;"`,
		`git commit -m "fix: truncate log output"`,
		"truncate -s 0 app.log",
		"rm -rf /tmp/mytest/data/",
		"rm -rf build/",
		"rm -rf dist/",
		"docker compose down",
		"docker compose up -d",
		"docker volume ls",
	}
	for _, command := range allowed {
		t.Run(command, func(t *testing.T) {
			res := CheckCommand(command)
			if !res.Allowed {
				t.Fatalf("CheckCommand(%q) = %+v, want allowed", command, res)
			}
		})
	}
}

func TestCheckCommandInDirDestructiveStateTempExemption(t *testing.T) {
	commands := []string{
		`psql -c "DROP TABLE users;"`,
		"rm -rf data/",
		"docker compose down -v",
	}
	for _, command := range commands {
		t.Run(command, func(t *testing.T) {
			if res := CheckCommandInDir(command, t.TempDir()); !res.Allowed {
				t.Fatalf("temporary work directory should allow %q, got %+v", command, res)
			}
			if res := CheckCommandInDir(command, "/home/user/project"); res.Allowed || res.Rule != "destructive-state" {
				t.Fatalf("non-temporary work directory should block %q, got %+v", command, res)
			}
		})
	}
}

func TestRunCLI_CodexBlocksDestructiveState(t *testing.T) {
	commands := []string{
		`psql -c "DROP TABLE users;"`,
		"rm -rf data/",
		"docker compose down -v",
	}
	for _, command := range commands {
		t.Run(command, func(t *testing.T) {
			payload, err := json.Marshal(map[string]any{
				"tool_name":  "Bash",
				"tool_input": map[string]string{"command": command},
				"cwd":        "/home/user/project",
			})
			if err != nil {
				t.Fatalf("marshal payload: %v", err)
			}
			var stdout, stderr bytes.Buffer
			code := RunCLI(context.Background(), []string{"--runtime", "codex"}, strings.NewReader(string(payload)), &stdout, &stderr)
			if code != 2 {
				t.Fatalf("RunCLI exit = %d, want 2 (stderr=%q)", code, stderr.String())
			}
			var response map[string]string
			if err := json.Unmarshal(stdout.Bytes(), &response); err != nil {
				t.Fatalf("invalid Codex response %q: %v", stdout.String(), err)
			}
			if response["decision"] != "block" {
				t.Fatalf("Codex response = %+v, want decision=block", response)
			}
		})
	}
}
