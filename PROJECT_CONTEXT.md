# Project Context (`PROJECT_CONTEXT.md`)

## Stack & Invariants
- **Harness CLI (`aidd`)**: Go `>= 1.22` (`go.mod`), **stdlib-only** (zero external runtime dependencies); local workflow state lives in ignored `.aidd/workflows/`.
- **Single Source of Truth for Tests**: `make test` runs `go test -race` across `./...` and enforces `>= 85%` aggregate statement coverage across `internal/` via the integration gate.
- **Integration coverage**: Go workflows use `aidd contract-integration-gate --go-test-packages './...' --go-cover-packages './internal/...'` to run all tests and compute internal aggregate statement coverage from a temporary profile; do not pass an agent-reported percentage in this mode.
- **Workflow concurrency**: `execution_waves` computes disjoint-target waves; the workflow engine supports multi-bolt wave dispatch with per-worker `(workflow_id, bolt_id, cwd, target)` write isolation and serial integration via `aidd sandbox integrate`.
- **Live E2E profiles**: `runtime-hooks` and `agent-workflow` produce separate local evidence records bound to one clean commit/tree; path policy can require both.
- **Golden Rule**: Protected test files (`internal/**/*_test.go` by default, or customized per project via `.aidd.json`) must not be tampered with during feature work (`aidd guard --golden-rule`); intentional test refactors can use the explicit `AIDD_ALLOW_TEST_EDIT=1` bypass.
- **Invariant**: Do not add external Go dependencies, bash wrapper duplicates, or domain-specific rules to the harness core.

## Canonical Directory Structure
- `cmd/aidd/` — Single CLI entrypoint (`guard`, `sandbox`, `workflow`, `context`, `validate-interface-contract`, `contract-integration-gate`, `metrics-collector`, `verify`, `install`, `trace`, `version`).
- `assets.go` — `//go:embed` canonical runtime assets (`hooks.json`, `plugin.json`, `rules/AGENTS.md`, `skills/*/SKILL.md`, `agents/*/agent.md`, `adapters/codex/hooks.json`) bundled into the `aidd` binary.
- `internal/` — Pure Go deterministic engine (`adapter/`, `cli/`, `contract/`, `ctxloader/`, `gate/`, `guard/`, `installer/`, `metrics/`, `sandbox/`, `verify/`, `workflow/`); `gate/` includes the 5-stage Hygiene Gate (scope, naming, orphans, boundaries, and `DOC_DRIFT`).
- `adapters/codex/hooks.json` — Native Codex CLI hook configuration.
- `agents/` — Canonical domain-agnostic roles: `researcher`, `software-architect`, `planner`, `implementer`, `quality-engineer`, `reviewer`.
- `skills/` — Universal workflow skills: `orchestrate-development`, `specify-change`, `implement-change`, `review-change`.
- `rules/AGENTS.md` — Minimal cognitive workflow rules (~1.5 KB).
- `hooks.json` & `plugin.json` — Fail-closed AGY plugin surface calling `aidd`.
- `Makefile` — `make build`, `make vet`, `make test`, `make demo`.

## Architectural Boundaries & Non-Goals (Self-Governance)
When modifying `my-agents` itself, enforce these invariants:
1. **Constructive `.md` vs. Deterministic Go:** Never add long negative prohibition lists ("do not do X") to `rules/`, `agents/`, or `skills/`. Enforce verifiable prohibitions in Go (`aidd guard` / `aidd gate`); keep Markdown focused on constructive engineering patterns and workflow guidance.
2. **Zero External Coupling:** Never integrate `gh`, GitHub Projects/Wiki, Jira, or network calls into `aidd` or base prompts. Keep execution 100% local-first.
3. **Domain Agnosticism:** Never add framework- or domain-specific personas/skills (UI/UX, Game Dev, React, K8s) to the core plugin.
4. **Strict Least Privilege:** `researcher`, `software-architect`, and `planner` remain read-only; deterministic gates live in the `aidd` CLI without write/auto-fix capabilities; `quality-engineer` and `reviewer` run in independent contexts.
5. **Stdlib-Only & Fast Cold Start:** `go.mod` must have zero external `require` directives; no heavy parsers/LSPs; `AIDD_DEV_MODE` stays strictly in `internal/cli` as a passive stream tee.
6. **Multi-Wave Isolation:** Never collapse specification, implementation, quality, and review into a single monolithic context; preserve `aidd sandbox` worktree isolation.
7. **Fail-Closed Gates:** Every check in `guard` and `gate` must exit non-zero on failure (`exit 1`/`2`/`3`); never downgrade violations to `exit 0` warnings.
