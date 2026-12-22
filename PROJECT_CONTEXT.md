# Project Context (`PROJECT_CONTEXT.md`)

## Stack & Invariants
- **Harness CLI (`mya`)**: Go `>= 1.22` (`go.mod`), **stdlib-only** (zero external runtime dependencies); local workflow state lives in ignored `.mya/workflows/`.
- **Single Source of Truth for Tests**: `make test` runs `go test -race` across `./...` and enforces `>= 85%` aggregate statement coverage across `internal/` via the integration gate.
- **Integration coverage**: Go workflows use `mya contract-integration-gate --go-test-packages './...' --go-cover-packages './internal/...'` to run all tests and compute internal aggregate statement coverage from a temporary profile; non-Go workflows may use `--test-cmd '<cmd>'` (without `--coverage` or `--test-exit-code`) to run the real command with hygiene enforcement and `coverage: null`.
- **Workflow concurrency**: `execution_waves` computes disjoint-target waves; the workflow engine supports multi-bolt wave dispatch with per-worker `(workflow_id, bolt_id, cwd, target)` write isolation, multi-workflow ownership routing in `internal/workflow/write_policy.go` and `internal/guard/workflow_guard.go` (routing both AGY write tools and Codex `apply_patch`, plus multi-workflow audit attribution, treating `StatusCanceled` as terminal), cross-workflow overlap advisories via `OverlappingWorkflowTargets` (`internal/workflow/overlap.go`), and serial integration via `mya sandbox integrate` with `ErrIntegrationStaleBase` base-freshness checks (`internal/sandbox/integrate.go`).
- **Workflow locking**: Unix workflow locks use `flock` in `internal/workflow/lock_unix.go`, which the OS releases when a process exits; `lock_other.go` provides the non-Unix implementation, avoiding stale lock files that block later workflows.
- **Project configuration & guard hardening**: `.mya.json` supports `allowed_commands` (managed via `mya allow-cmd <binary>`) and `auto_detect_commands` (default `true`, detects ecosystem toolchains from root manifests via `os.Stat` like `project.godot`, `package.json`, `pyproject.toml`, `Cargo.toml`, `pom.xml`/`build.gradle*`, `*.csproj`/`*.sln`, `go.mod`). Under `approval_mode: "chat"`, `mya allow-cmd` keeps script interpreters (`python*`, `node`, `ruby`, `perl`, `php`, `lua`, `awk`/`gawk`/`mawk`) terminal-only; active workflows block inline-eval file mutations while allowing read-only `!` negation and sandbox-confined `curl -o`/`--output`.
- **PreToolUse optimization & MCP pass-through**: Unified `--workflow --golden-rule` guard mode skips `CheckGoldenRule` for strictly read-only shell commands/pipelines (still runs on mutating commands, unknown commands, and file writes) and passes non-shell/non-write MCP/plugin tools through with `decision: "pass-through"`, `category: "mcp"`, `rule: "mcp-passthrough"`.
- **Live E2E profiles**: `runtime-hooks` and `agent-workflow` produce separate local evidence records bound to one clean commit/tree; path policy can require both.
- **Golden Rule**: Protected test files (`internal/**/*_test.go` by default, or customized per project via `.mya.json`) must not be tampered with during feature work (`mya guard --golden-rule`); intentional test refactors can use the explicit `MYA_ALLOW_TEST_EDIT=1` bypass.
- **Decision auditing (`mya audit`)**: local `.mya/audit.jsonl` + global `<configDir>/audit.jsonl` (enabled by default; precedence `MYA_AUDIT` env > `.mya.json` `audit_log` > global `config.json` `audit_enabled` > default `true`; fail-safe, stdlib-only, never alters exit codes).
- **Invariant**: Do not add external Go dependencies, bash wrapper duplicates, or domain-specific rules to the harness core.

## Canonical Directory Structure
- `cmd/mya/` — Single CLI entrypoint (`init`, `guard`, `sandbox`, `workflow`, `context`, `validate-interface-contract`, `contract-integration-gate`, `metrics-collector`, `verify`, `install`, `trace`, `audit`, `allow-cmd`, `version`).
- `assets.go` — `//go:embed` canonical runtime assets (`hooks.json`, `plugin.json`, `rules/AGENTS.md`, `skills/*/SKILL.md`, `agents/*/agent.md`, `adapters/codex/hooks.json`) bundled into the `mya` binary.
- `internal/` — Pure Go deterministic engine (`adapter/`, `audit/`, `cli/`, `contract/`, `ctxloader/`, `gate/`, `guard/`, `installer/`, `metrics/`, `sandbox/`, `verify/`, `workflow/`); `audit/` provides structured local/global JSONL decision auditing and `mya audit` CLI (global/local toggle, secret redaction, 5 MiB rotation, p50/p95 latency, retry-loop friction hotspots, `tail --runtime`, `blindspots` analyzer with multi-hook block deduplication, `label`, and confusion-matrix auditing TP/FP/TN/FN); `gate/` includes the 5-stage Hygiene Gate (scope, naming, orphans, boundaries, and `DOC_DRIFT`), and `guard/` enforces command safety (including `destructive-state` protection outside temp dirs), Golden Rule, and workflow boundaries.
- `adapters/codex/hooks.json` — Native Codex CLI hook configuration.
- `agents/` — Canonical domain-agnostic roles: `researcher`, `software-architect`, `planner`, `implementer`, `quality-engineer`, `reviewer`.
- `skills/` — Universal workflow skills: `orchestrate-development`, `specify-change`, `implement-change`, `review-change`.
- `rules/AGENTS.md` — Minimal cognitive workflow rules (~1.5 KB).
- `hooks.json` & `plugin.json` — Fail-closed AGY plugin surface calling `mya`.
- `Makefile` — `make build`, `make vet`, `make test`, `make demo`.

## Architectural Boundaries & Non-Goals (Self-Governance)
When modifying `my-agents` itself, enforce these invariants:
1. **Constructive `.md` vs. Deterministic Go:** Never add long negative prohibition lists ("do not do X") to `rules/`, `agents/`, or `skills/`. Enforce verifiable prohibitions in Go (`mya guard` / `mya gate`); keep Markdown focused on constructive engineering patterns and workflow guidance.
2. **Zero External Coupling:** Never integrate `gh`, GitHub Projects/Wiki, Jira, or network calls into `mya` or base prompts. Keep execution 100% local-first.
3. **Domain Agnosticism:** Never add framework- or domain-specific personas/skills (UI/UX, Game Dev, React, K8s) to the core plugin.
4. **Strict Least Privilege:** `researcher`, `software-architect`, and `planner` remain read-only; deterministic gates live in the `mya` CLI without write/auto-fix capabilities; `quality-engineer` and `reviewer` run in independent contexts.
5. **Stdlib-Only & Fast Cold Start:** `go.mod` must have zero external `require` directives; no heavy parsers/LSPs; `MYA_DEV_MODE` stays strictly in `internal/cli` as a passive stream tee.
6. **Multi-Wave Isolation:** Never collapse specification, implementation, quality, and review into a single monolithic context; preserve `mya sandbox` worktree isolation.
7. **Fail-Closed Gates:** Every check in `guard` and `gate` must exit non-zero on failure (`exit 1`/`2`/`3`); never downgrade violations to `exit 0` warnings.
