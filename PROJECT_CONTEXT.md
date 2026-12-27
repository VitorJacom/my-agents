# Project Context

> Stable repo map (<= 4 KB). Only update for stack, top-level dirs, or invariants; put feature, error, and test details in [docs/architecture-notes.md](docs/architecture-notes.md).

## Stack & invariants
- `mya` is Go >= 1.22 and stdlib-only; no external Go runtime dependencies. Workflow state is local in ignored `.mya/workflows/` and supports cross-runtime session transfer via `mya workflow handoff`.
- `make test` runs `go test -race ./...` and enforces >=85% aggregate statement coverage for `internal/` through the integration gate. Gates fail closed (nonzero on every failure).
- Do not add external Go dependencies, duplicate bash wrappers, or domain-specific rules to the harness core.
- Detailed feature, error, and test history: [docs/architecture-notes.md](docs/architecture-notes.md).

## Canonical structure
- `cmd/mya/`: sole CLI entrypoint (`init`, `guard`, `sandbox`, `workflow`, `context`, `validate-interface-contract`, `contract-integration-gate`, `metrics-collector`, `verify`, `install`, `trace`, `audit`, `allow-cmd`, `version`).
- `assets.go`: embeds canonical runtime assets (`hooks.json`, `plugin.json`, `rules/AGENTS.md`, skills, agents, Codex hooks).
- `internal/`: deterministic Go engine: `adapter/`, `audit/`, `cli/`, `contract/`, `ctxloader/`, `gate/`, `guard/`, `installer/`, `metrics/`, `sandbox/`, `verify/`, `workflow/`.
- `adapters/codex/hooks.json`: native Codex CLI hooks.
- `agents/`: domain-agnostic `researcher`, `software-architect`, `planner`, `implementer`, `quality-engineer`, `reviewer`.
- `skills/`: `orchestrate-development`, `specify-change`, `implement-change`, `review-change`.
- `rules/AGENTS.md`: concise cognitive workflow rules. `hooks.json` and `plugin.json`: fail-closed AGY surface. `Makefile`: `build`, `vet`, `test`, `demo`.

## Architectural boundaries & non-goals
When modifying this repository, preserve all seven boundaries:
1. **Constructive Markdown, deterministic Go:** Keep `rules/`, `agents/`, and `skills/` constructive; enforce verifiable prohibitions in `mya guard`/`mya gate`, not long negative prompt lists.
2. **Zero external coupling:** No `gh`, GitHub Projects/Wiki, Jira, or network calls in `mya` or base prompts; execution stays local-first.
3. **Domain agnosticism:** No framework- or domain-specific personas/skills (UI/UX, game development, React, K8s) in the core plugin.
4. **Strict least privilege:** `researcher`, `software-architect`, `planner`, and `reviewer` have read-only AGY tools; Codex disables shell, apps, plugins, and permission requests for them. Strong isolation requires a read-only parent, escalation-preventing approvals, and side-effect-free connectors. Report unavailable isolation with diff/evidence. PreToolUse cannot reliably identify roles. Deterministic CLI gates cannot write or auto-fix. `quality-engineer` and `reviewer` use independent contexts.
5. **Stdlib-only, fast cold start:** Zero external `require` directives in `go.mod`; no heavy parsers/LSPs. Keep `MYA_DEV_MODE` in `internal/cli` as a passive stream tee.
6. **Multi-wave isolation:** Keep specification, implementation, quality, and review in separate contexts; preserve `mya sandbox` worktree isolation.
7. **Fail-closed gates:** Every `guard`/`gate` check exits nonzero on failure (`1`/`2`/`3`); never turn violations into successful warnings.
