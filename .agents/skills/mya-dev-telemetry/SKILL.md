---
name: mya-dev-telemetry
description: Opt-in maintainer guide for local mya developer telemetry (audit, trace, and workflow metrics). Never enabled by default for consumer users.
---

# MYA Developer Telemetry (Maintainers Only)

Use these hidden commands only when debugging or benchmarking `mya` itself. Telemetry is strictly opt-in and local-only; never enable it by default in consumer repositories.

## Audit (guard/gate decisions)

```sh
./bin/mya audit on|off|status
./bin/mya audit summary|tail|export|clear
```

## Trace (Dev Mode wiretap)

Requires `MYA_DEV_MODE=1` to record hook I/O streams passively.

```sh
./bin/mya trace --tail 20
./bin/mya trace --blocks-only
./bin/mya trace --clear
```

## Metrics (workflow efficiency & transcripts)

```sh
./bin/mya metrics --workflow <workflow-id> [--repo <dir>] [--json]
./bin/mya metrics --all [--repo <dir>] [--json]
```

## Rules

- Keep telemetry artifacts local (`.mya/`) and untracked.
- Do not embed or copy this skill into consumer installations.
