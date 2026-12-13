# Project Context (`PROJECT_CONTEXT.md`)

## Stack & Invariants
- **Harness CLI (`aidd`)**: Go `>= 1.22` (`go.mod`), **stdlib-only** (zero external runtime dependencies).
- **Plugin Surface (AGY)**: `plugin.json`, `hooks.json`, `rules/AGENTS.md`, `agents/` and `skills/`.
- **Invariant**: Do not add external Go dependencies or domain-specific rules (UI/UX, Game Dev, personal GitHub boards) to the harness core.

## Canonical Directory Structure
- `cmd/aidd/` — Single CLI entrypoint (`validate-interface-contract`, `contract-integration-gate`, `metrics-collector`, `version`; upcoming: `guard`, `sandbox`, `verify`).
- `internal/` — Pure Go deterministic engine packages (`cli/`, `contract/`, `gate/`, `metrics/`; upcoming: `guard/`, `sandbox/`, `verify/`). Target test coverage: `>= 85%`.
- `agents/` — Domain-agnostic engineering roles (`planner`, `system-architect`, `coder`, `qa-engineer`, `gatekeeper`).
- `skills/` — Universal engineering skills (`plan-feature`, `pr`, `git-workflow`).
- `rules/AGENTS.md` — Minimal cognitive workflow rules (~1.5 KB).
- `scripts/hooks/` & `scripts/pipeline/worktree-manager.sh` — Temporary shell hooks being migrated into `aidd` (Blocks 2–3).
- `tests/core/` — Protected core invariants (immutable during feature work).

## Verification Commands
```bash
go test -race -cover ./...
go build -o bin/aidd ./cmd/aidd
```
