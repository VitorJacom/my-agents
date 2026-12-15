## Summary

<!-- What changed and why? -->

## Validation

- [ ] `make test`
- [ ] `make vet`
- [ ] Other checks: <!-- commands and results -->

## E2E evidence

- Decision: <!-- required / passed / skipped / not required -->
- Profile: <!-- runtime-hooks / agent-workflow / not applicable -->
- Exact tested commit (full SHA): <!-- SHA or not run -->
- Codex CLI version: <!-- output of `codex --version` or not installed / not run -->
- AGY CLI version: <!-- output of `agy --version` or not installed / not run -->
- Skip or not-required reason: <!-- explain why; use "none" when applicable -->

`CLI Version and Install Smoke` in GitHub Actions checks CLI availability and
`aidd install --dry-run`; it does not authenticate to a model or validate live
agent behavior. See [the testing guide](../docs/testing/live-cli-plan-usage.md)
for the distinction and local E2E profiles.
