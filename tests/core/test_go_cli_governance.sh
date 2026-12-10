#!/usr/bin/env bash
# =============================================================================
# test_go_cli_governance.sh
# =============================================================================
# @core
# CORE_RULE: true
#
# Invariant governance test suite for the unified Go CLI ('aidd'):
#   1. Enforces Go toolchain >= 1.22 in PATH (Fail-Fast exit 1 if missing/old)
#   2. Enforces zero external dependencies in go.mod (no 'require' directive)
#   3. Forbids exec.Command( without Context across Go source files
#   4. Runs `go vet ./...`
#   5. Runs `go test -race -cover ./...` and enforces >= 85.0% coverage on
#      every internal/... package
#   6. Validates CLI smoke behavior (version, --help, missing args, unknown cmd)
#   7. Self-tests Failure Modes / Edge Cases (missing go in PATH, coverage < 85%,
#      exec.Command( detection, external require detection)
# =============================================================================

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

resolve_repo_root() {
  local dir="$1"
  while [[ "$dir" != "/" ]]; do
    if [[ -f "$dir/go.mod" ]]; then
      echo "$dir"
      return 0
    fi
    dir="$(dirname "$dir")"
  done
  git -C "$1" rev-parse --show-toplevel 2>/dev/null || return 1
}

REPO_ROOT="$(resolve_repo_root "$SCRIPT_DIR")"
TMP_DIR="$(mktemp -d)"
cleanup() {
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

# -----------------------------------------------------------------------------
# Governance Check Functions
# -----------------------------------------------------------------------------

check_go_toolchain() {
  if ! command -v go >/dev/null 2>&1; then
    echo "[FAIL] Go toolchain not found in PATH. Go >= 1.22 is required." >&2
    return 1
  fi

  local ver_out ver_token major minor
  ver_out="$(go version)"
  ver_token="$(echo "$ver_out" | awk '{print $3}')"
  if [[ ! "$ver_token" =~ ^go([0-9]+)\.([0-9]+) ]]; then
    echo "[FAIL] Unable to parse Go version from: $ver_out" >&2
    return 1
  fi

  major="${BASH_REMATCH[1]}"
  minor="${BASH_REMATCH[2]}"
  if (( major < 1 || (major == 1 && minor < 22) )); then
    echo "[FAIL] Go version $major.$minor is below minimum required 1.22 ($ver_out)." >&2
    return 1
  fi

  echo "[PASS] Go toolchain detected: $ver_out (>= 1.22)"
  return 0
}

check_zero_external_deps() {
  local gomod="$1"
  if [[ ! -f "$gomod" ]]; then
    echo "[FAIL] go.mod not found at: $gomod" >&2
    return 1
  fi

  if grep -Eq '^[[:space:]]*require([[:space:]]|\()' "$gomod"; then
    echo "[FAIL] External dependencies are forbidden in go.mod (found 'require' directive in $gomod)." >&2
    return 1
  fi

  echo "[PASS] Zero external dependencies verified in $gomod"
  return 0
}

check_no_exec_command_without_context() {
  local target_dir="$1"
  local violations=""
  local file

  while IFS= read -r file; do
    [[ -z "$file" ]] && continue
    local matches
    matches="$(grep -nE 'exec\.Command\(' "$file" | grep -Ev '^[0-9]+:[[:space:]]*//' || true)"
    if [[ -n "$matches" ]]; then
      violations+="${file}:\n${matches}\n"
    fi
  done < <(find "$target_dir" \
    -path "$target_dir/.git" -prune -o \
    -path "$target_dir/.worktrees" -prune -o \
    -path "$target_dir/vendor" -prune -o \
    -type f -name '*.go' -print)

  if [[ -n "$violations" ]]; then
    echo -e "[FAIL] Forbidden exec.Command( without Context detected (use exec.CommandContext):\n${violations}" >&2
    return 1
  fi

  echo "[PASS] No exec.Command( without Context found in Go sources"
  return 0
}

check_go_vet() {
  local repo_dir="$1"
  if ! (cd "$repo_dir" && timeout 60 go vet ./...); then
    echo "[FAIL] go vet ./... reported issues." >&2
    return 1
  fi
  echo "[PASS] go vet ./... passed cleanly"
  return 0
}

check_go_coverage_output() {
  local test_output="$1"
  local min_cov="${2:-85.0}"
  local found_internal=0
  local failed=0
  local line

  while IFS= read -r line; do
    if [[ "$line" == *"/internal/"* ]]; then
      found_internal=1
      if [[ "$line" =~ coverage:[[:space:]]*([0-9]+(\.[0-9]+)?)% ]]; then
        local cov="${BASH_REMATCH[1]}"
        local pkg
        pkg="$(echo "$line" | awk '{print $2}')"
        if awk -v c="$cov" -v m="$min_cov" 'BEGIN { exit !(c + 0 < m + 0) }'; then
          echo "[FAIL] Package $pkg coverage ${cov}% is below minimum threshold ${min_cov}%." >&2
          failed=1
        else
          echo "[PASS] Package $pkg coverage ${cov}% (>= ${min_cov}%)"
        fi
      else
        echo "[FAIL] Internal package missing coverage report: $line" >&2
        failed=1
      fi
    fi
  done <<< "$test_output"

  if [[ "$found_internal" -eq 0 ]]; then
    echo "[FAIL] No internal/... Go packages found in go test output." >&2
    return 1
  fi

  return "$failed"
}

check_go_test_and_coverage() {
  local repo_dir="$1"
  local output status

  set +e
  output="$(cd "$repo_dir" && timeout 60 go test -race -cover ./... 2>&1)"
  status=$?
  set -e

  if [[ "$status" -ne 0 ]]; then
    echo "[FAIL] go test -race -cover ./... failed (exit $status):" >&2
    echo "$output" >&2
    return 1
  fi

  echo "$output"
  check_go_coverage_output "$output" "85.0"
}

check_cli_smoke() {
  local repo_dir="$1"
  local bin="$TMP_DIR/aidd-smoke"

  (cd "$repo_dir" && timeout 60 go build -o "$bin" ./cmd/aidd)

  local ver_out help_out
  ver_out="$("$bin" version)"
  if [[ "$ver_out" != aidd\ * ]]; then
    echo "[FAIL] Unexpected 'aidd version' output: $ver_out" >&2
    return 1
  fi

  help_out="$("$bin" --help)"
  if [[ "$help_out" != *"Usage: aidd"* ]]; then
    echo "[FAIL] Unexpected 'aidd --help' output: $help_out" >&2
    return 1
  fi

  local rc=0 err_out=""
  set +e
  err_out="$("$bin" 2>&1 >/dev/null)"
  rc=$?
  set -e
  if [[ "$rc" -ne 1 || -z "$err_out" ]]; then
    echo "[FAIL] Expected 'aidd' (no args) to fail with exit 1 and stderr diagnostic (got exit=$rc, err='$err_out')." >&2
    return 1
  fi

  rc=0
  err_out=""
  set +e
  err_out="$("$bin" unknown-cmd 2>&1 >/dev/null)"
  rc=$?
  set -e
  if [[ "$rc" -ne 1 || -z "$err_out" ]]; then
    echo "[FAIL] Expected 'aidd unknown-cmd' to fail with exit 1 and stderr diagnostic (got exit=$rc, err='$err_out')." >&2
    return 1
  fi

  echo "[PASS] CLI smoke checks passed (version, --help, missing args, unknown command)"
  return 0
}

# -----------------------------------------------------------------------------
# Happy Path: Repository Governance Checks
# -----------------------------------------------------------------------------
echo "=== [Happy Path] Running Go CLI Governance Checks ==="
check_go_toolchain
check_zero_external_deps "$REPO_ROOT/go.mod"
check_no_exec_command_without_context "$REPO_ROOT"
check_go_vet "$REPO_ROOT"
check_go_test_and_coverage "$REPO_ROOT"
check_cli_smoke "$REPO_ROOT"

# -----------------------------------------------------------------------------
# Edge Cases & Failure Modes: Self-Validation of Governance Gates
# -----------------------------------------------------------------------------
echo "=== [Edge Cases] Validating Fail-Fast Behavior of Governance Gates ==="

# 1. Missing 'go' binary in PATH must fail with exit 1 and stderr diagnostic
set +e
missing_go_err="$(PATH="/nonexistent" check_go_toolchain 2>&1)"
missing_go_rc=$?
set -e
if [[ "$missing_go_rc" -eq 0 || "$missing_go_err" != *"[FAIL]"* ]]; then
  echo "[FAIL] Edge case failed: missing go in PATH did not trigger fail-fast." >&2
  exit 1
fi
echo "[PASS] Edge case verified: missing go in PATH fails fast (exit $missing_go_rc)"

# 2. Simulated coverage < 85.0% must fail
fake_low_cov=$'ok  \tgithub.com/VitorJacom/my-agents/internal/cli\t0.100s\tcoverage: 72.4% of statements'
set +e
low_cov_err="$(check_go_coverage_output "$fake_low_cov" "85.0" 2>&1)"
low_cov_rc=$?
set -e
if [[ "$low_cov_rc" -eq 0 || "$low_cov_err" != *"below minimum threshold"* ]]; then
  echo "[FAIL] Edge case failed: coverage < 85% was not rejected." >&2
  exit 1
fi
echo "[PASS] Edge case verified: simulated coverage < 85% fails fast (exit $low_cov_rc)"

# 3. Simulated exec.Command( without Context must fail
bad_exec_dir="$TMP_DIR/bad_exec"
mkdir -p "$bad_exec_dir"
cat > "$bad_exec_dir/bad.go" << 'EOF'
package bad

import "os/exec"

func run() {
	_ = exec.Command("echo", "unsafe")
}
EOF
set +e
bad_exec_err="$(check_no_exec_command_without_context "$bad_exec_dir" 2>&1)"
bad_exec_rc=$?
set -e
if [[ "$bad_exec_rc" -eq 0 || "$bad_exec_err" != *"exec.Command("* ]]; then
  echo "[FAIL] Edge case failed: exec.Command( without Context was not rejected." >&2
  exit 1
fi
echo "[PASS] Edge case verified: exec.Command( without Context fails fast (exit $bad_exec_rc)"

# 4. Simulated external dependency in go.mod must fail
bad_gomod="$TMP_DIR/go.mod"
cat > "$bad_gomod" << 'EOF'
module example.com/bad

go 1.22

require github.com/some/dep v1.0.0
EOF
set +e
bad_mod_err="$(check_zero_external_deps "$bad_gomod" 2>&1)"
bad_mod_rc=$?
set -e
if [[ "$bad_mod_rc" -eq 0 || "$bad_mod_err" != *"External dependencies are forbidden"* ]]; then
  echo "[FAIL] Edge case failed: external require in go.mod was not rejected." >&2
  exit 1
fi
echo "[PASS] Edge case verified: external require in go.mod fails fast (exit $bad_mod_rc)"

echo "=== All Go CLI Governance Checks Passed (GREEN) ==="
