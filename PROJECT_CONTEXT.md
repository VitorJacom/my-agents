# Project Context (`PROJECT_CONTEXT.md`)

## Stack & Invariants
- **Harness CLI (`aidd`)**: Go `>= 1.22` (`go.mod`), **stdlib-only** (zero external runtime dependencies); local workflow state lives in ignored `.aidd/workflows/`.
- **Single Source of Truth for Tests**: `make test` runs `go test -race` across `./...` and enforces `>= 85%` aggregate statement coverage across `internal/` via the integration gate.
- **Integration coverage**: Go workflows use `aidd contract-integration-gate --go-test-packages './...' --go-cover-packages './internal/...'` to run all tests and compute internal aggregate statement coverage from a temporary profile; do not pass an agent-reported percentage in this mode.
- **Workflow concurrency**: `execution_waves` is a deterministic plan only. The workflow engine still permits one active Bolt per workflow; write fan-out stays disabled until dispatch, per-worker sandbox ownership, and serial integration are implemented.
- **Live E2E profiles**: `runtime-hooks` and `agent-workflow` produce separate local evidence records bound to one clean commit/tree; path policy can require both.
- **Golden Rule**: Protected test files (`internal/**/*_test.go` by default, or customized per project via `.aidd.json`) must not be tampered with during feature work (`aidd guard --golden-rule`); intentional test refactors can use the explicit `AIDD_ALLOW_TEST_EDIT=1` bypass.
- **Invariant**: Do not add external Go dependencies, bash wrapper duplicates, or domain-specific rules to the harness core.

## Canonical Directory Structure
- `cmd/aidd/` — Single CLI entrypoint (`guard`, `sandbox`, `workflow`, `context`, `validate-interface-contract`, `contract-integration-gate`, `metrics-collector`, `verify`, `install`, `trace`, `version`).
- `assets.go` — `//go:embed` canonical runtime assets (`hooks.json`, `plugin.json`, `rules/AGENTS.md`, `skills/*/SKILL.md`, `agents/*/agent.md`, `adapters/codex/hooks.json`) bundled into the `aidd` binary.
- `internal/` — Pure Go deterministic engine (`adapter/`, `cli/`, `contract/`, `ctxloader/`, `gate/`, `guard/`, `installer/`, `metrics/`, `sandbox/`, `verify/`, `workflow/`); `gate/` includes the 5-stage Hygiene Gate (scope, naming, orphans, boundaries, and `DOC_DRIFT`).
- `adapters/codex/hooks.json` — Native Codex CLI hook configuration.
- `agents/` — Canonical domain-agnostic roles: `researcher`, `software-architect`, `planner`, `implementer`, `quality-engineer`, `reviewer`. Legacy definitions remain available for compatibility but are not part of new orchestration.
- `skills/` — Universal workflow skills: `orchestrate-development`, `specify-change`, `implement-change`, `review-change`.
- `rules/AGENTS.md` — Minimal cognitive workflow rules (~1.5 KB).
- `hooks.json` & `plugin.json` — Fail-closed AGY plugin surface calling `aidd`.
- `Makefile` — `make build`, `make vet`, `make test`, `make demo`.
