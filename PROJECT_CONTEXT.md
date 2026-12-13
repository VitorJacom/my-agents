# Project Context (`PROJECT_CONTEXT.md`)

## Stack & Invariants
- **Harness CLI (`aidd`)**: Go `>= 1.22` (`go.mod`), **stdlib-only** (zero external runtime dependencies).
- **Single Source of Truth for Tests**: `go test -race -cover ./...` (minimum `>= 85%` coverage across `internal/`).
- **Golden Rule**: Protected test files (`internal/**/*_test.go` by default, or customized per project via `.aidd.json`) must not be tampered with during feature work (`aidd guard --golden-rule`); intentional test refactors can use the explicit `AIDD_ALLOW_TEST_EDIT=1` bypass.
- **Invariant**: Do not add external Go dependencies, bash wrapper duplicates, or domain-specific rules to the harness core.

## Canonical Directory Structure
- `cmd/aidd/` — Single CLI entrypoint (`guard`, `sandbox`, `context`, `validate-interface-contract`, `contract-integration-gate`, `metrics-collector`, `verify`, `install`, `trace`, `version`).
- `assets.go` — `//go:embed` canonical runtime assets (`hooks.json`, `plugin.json`, `rules/AGENTS.md`, `skills/*/SKILL.md`, `adapters/codex/hooks.json`) bundled into the `aidd` binary.
- `internal/` — Pure Go deterministic engine (`adapter/`, `cli/`, `contract/`, `ctxloader/`, `gate/`, `guard/`, `installer/`, `metrics/`, `sandbox/`, `verify/`); `gate/` includes the 5-stage Hygiene Gate (scope, naming, orphans, boundaries, and `DOC_DRIFT`).
- `adapters/codex/hooks.json` — Native Codex CLI hook configuration.
- `agents/` — Domain-agnostic engineering roles (`planner`, `system-architect`, `coder`, `qa-engineer`, `gatekeeper`).
- `skills/` — Universal engineering skills (`harness-loop`, `plan-feature`, `git-workflow`, `pr`).
- `rules/AGENTS.md` — Minimal cognitive workflow rules (~1.5 KB).
- `hooks.json` & `plugin.json` — Fail-closed AGY plugin surface calling `aidd`.
- `Makefile` — `make build`, `make vet`, `make test`, `make demo`.
