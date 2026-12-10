#!/usr/bin/env bash
set -euo pipefail

# Guarantee hermetic isolation from parent runner environment variables
unset AIDD_BIN AIDD_VERSION AIDD_CACHE_DIR AIDD_DOWNLOAD_BASE_URL AIDD_PREFER_LOCAL_BUILD AIDD_OS AIDD_ARCH AIDD_REPO_ROOT

# =============================================================================
# Acceptance Test Suite (TDD): Issue #95
# Cross-platform Go release workflow & zero-friction aidd-bootstrap.sh library
# =============================================================================
# Validates Happy Path and Edge Cases / Failure Modes in isolated mktemp -d
# environments with zero external network access.
# =============================================================================

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
BOOTSTRAP="$REPO_ROOT/scripts/lib/aidd-bootstrap.sh"
WORKFLOW="$REPO_ROOT/.github/workflows/release-aidd.yml"

PASSED=0
FAILED=0

pass() {
  echo "  [PASS] $1"
  PASSED=$((PASSED + 1))
}

fail() {
  echo "  [FAIL] $1"
  FAILED=$((FAILED + 1))
}

TMP_ROOT="$(mktemp -d)"
trap 'rm -rf "$TMP_ROOT"' EXIT

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

echo "========================================================================"
echo " [TEST] Issue #95: release-aidd.yml & scripts/lib/aidd-bootstrap.sh"
echo "========================================================================"

# =============================================================================
# SECTION 1: HAPPY PATH
# =============================================================================
echo ""
echo "--- 1. [HAPPY PATH] CLI, Resolution, Cache, file:// Download, go build Fallback & Workflow ---"

# 1.1 Executable permissions & --help / -h
if [[ -x "$BOOTSTRAP" ]]; then
  pass "scripts/lib/aidd-bootstrap.sh exists and is executable"
else
  fail "scripts/lib/aidd-bootstrap.sh is missing or not executable"
fi

set +e
HELP_LONG="$("$BOOTSTRAP" --help 2>&1)"
HELP_LONG_RC=$?
HELP_SHORT="$("$BOOTSTRAP" -h 2>&1)"
HELP_SHORT_RC=$?
set -e

if [[ $HELP_LONG_RC -eq 0 && $HELP_SHORT_RC -eq 0 ]] && grep -q -- "--print-path" <<< "$HELP_LONG" && grep -q -- "--exec" <<< "$HELP_SHORT"; then
  pass "--help and -h display usage and exit 0"
else
  fail "--help (rc=$HELP_LONG_RC) or -h (rc=$HELP_SHORT_RC) failed"
fi

# 1.2 AIDD_BIN override (priority 1) via --print-path and --exec
MOCK_BIN="$TMP_ROOT/mock-aidd"
cat > "$MOCK_BIN" <<'EOF'
#!/usr/bin/env bash
echo "mock-aidd-stdout:$*"
echo "mock-aidd-stderr" >&2
exit 42
EOF
chmod +x "$MOCK_BIN"

set +e
OUT_BIN="$(AIDD_BIN="$MOCK_BIN" "$BOOTSTRAP" --print-path 2>/dev/null)"
RC_BIN=$?
set -e

if [[ $RC_BIN -eq 0 && "$OUT_BIN" == "$MOCK_BIN" ]]; then
  pass "AIDD_BIN override returns exact binary path with exit code 0"
else
  fail "AIDD_BIN override failed (rc=$RC_BIN, out='$OUT_BIN')"
fi

set +e
EXEC_STDOUT="$(AIDD_BIN="$MOCK_BIN" "$BOOTSTRAP" --exec status --json 2>"$TMP_ROOT/exec.stderr")"
EXEC_RC=$?
EXEC_STDERR="$(cat "$TMP_ROOT/exec.stderr")"
set -e

if [[ $EXEC_RC -eq 42 && "$EXEC_STDOUT" == "mock-aidd-stdout:status --json" && "$EXEC_STDERR" == "mock-aidd-stderr" ]]; then
  pass "--exec propagates stdout, stderr and exit code faithfully"
else
  fail "--exec propagation mismatch (rc=$EXEC_RC, stdout='$EXEC_STDOUT', stderr='$EXEC_STDERR')"
fi

# 1.3 Source mode exports aidd_resolve_bin and aidd_exec
set +e
SOURCED_PATH="$(bash -c 'source "$1" && AIDD_BIN="$2" aidd_resolve_bin' _ "$BOOTSTRAP" "$MOCK_BIN" 2>/dev/null)"
SOURCED_RC=$?
SOURCED_EXEC_OUT="$(bash -c 'source "$1" && AIDD_BIN="$2" aidd_exec hello world' _ "$BOOTSTRAP" "$MOCK_BIN" 2>/dev/null)"
SOURCED_EXEC_RC=$?
set -e

if [[ $SOURCED_RC -eq 0 && "$SOURCED_PATH" == "$MOCK_BIN" && $SOURCED_EXEC_RC -eq 42 && "$SOURCED_EXEC_OUT" == "mock-aidd-stdout:hello world" ]]; then
  pass "Sourcing aidd-bootstrap.sh exports aidd_resolve_bin and aidd_exec"
else
  fail "Sourcing aidd-bootstrap.sh failed (resolve_rc=$SOURCED_RC, path='$SOURCED_PATH', exec_rc=$SOURCED_EXEC_RC, out='$SOURCED_EXEC_OUT')"
fi

# 1.4 Download via file:// with valid checksums.txt + atomic cache install + --exec
RELEASE_DIR="$TMP_ROOT/releases"
RELEASE_VER="v9.9.9"
mkdir -p "$RELEASE_DIR/$RELEASE_VER"

DOWNLOAD_ARTIFACT="$RELEASE_DIR/$RELEASE_VER/aidd-linux-amd64"
cat > "$DOWNLOAD_ARTIFACT" <<'EOF'
#!/usr/bin/env bash
echo "downloaded-aidd:$*"
EOF
# Intentionally leave source non-executable to prove bootstrap applies chmod +x
chmod 644 "$DOWNLOAD_ARTIFACT"
VALID_SHA="$(sha256_of "$DOWNLOAD_ARTIFACT")"
printf '%s  aidd-linux-amd64\n' "$VALID_SHA" > "$RELEASE_DIR/$RELEASE_VER/checksums.txt"

CACHE_DL="$TMP_ROOT/cache-download"
EMPTY_REPO="$TMP_ROOT/empty-repo"
mkdir -p "$EMPTY_REPO"

set +e
DL_PATH="$(
  env -u AIDD_BIN \
    AIDD_VERSION="$RELEASE_VER" \
    AIDD_CACHE_DIR="$CACHE_DL" \
    AIDD_DOWNLOAD_BASE_URL="file://$RELEASE_DIR" \
    AIDD_OS="linux" \
    AIDD_ARCH="amd64" \
    AIDD_REPO_ROOT="$EMPTY_REPO" \
    "$BOOTSTRAP" --print-path 2>"$TMP_ROOT/dl.stderr"
)"
DL_RC=$?
set -e

DL_LINE_COUNT="$(printf '%s\n' "$DL_PATH" | wc -l | tr -d ' ')"
if [[ $DL_RC -eq 0 && "$DL_LINE_COUNT" == "1" && -x "$DL_PATH" && "$DL_PATH" == "$CACHE_DL/$RELEASE_VER/aidd-linux-amd64" ]]; then
  pass "Download via file:// verifies SHA-256 and installs executable binary atomically into cache"
else
  fail "Download via file:// failed (rc=$DL_RC, path='$DL_PATH', stderr='$(cat "$TMP_ROOT/dl.stderr")')"
fi

set +e
DL_EXEC_OUT="$(
  env -u AIDD_BIN \
    AIDD_VERSION="$RELEASE_VER" \
    AIDD_CACHE_DIR="$CACHE_DL" \
    AIDD_DOWNLOAD_BASE_URL="file://$RELEASE_DIR" \
    AIDD_OS="linux" \
    AIDD_ARCH="amd64" \
    AIDD_REPO_ROOT="$EMPTY_REPO" \
    "$BOOTSTRAP" --exec version 2>/dev/null
)"
DL_EXEC_RC=$?
set -e

if [[ $DL_EXEC_RC -eq 0 && "$DL_EXEC_OUT" == "downloaded-aidd:version" ]]; then
  pass "Downloaded cached binary executes via --exec with exit code 0"
else
  fail "Downloaded binary --exec failed (rc=$DL_EXEC_RC, out='$DL_EXEC_OUT')"
fi

# 1.5 Cache hit without curl or go (proves zero network/build on cache hit)
rm -rf "$RELEASE_DIR"
NO_TOOLS_PATH="$TMP_ROOT/no-tools-bin"
mkdir -p "$NO_TOOLS_PATH"
# Provide only minimal coreutils needed by bash script (no curl, no go)
for tool in bash env dirname basename tr awk uname mkdir cp chmod mv rm mktemp; do
  tool_path="$(command -v "$tool" || true)"
  if [[ -n "$tool_path" ]]; then
    ln -sf "$tool_path" "$NO_TOOLS_PATH/$tool"
  fi
done

set +e
CACHE_HIT_PATH="$(
  env -u AIDD_BIN \
    PATH="$NO_TOOLS_PATH" \
    AIDD_VERSION="$RELEASE_VER" \
    AIDD_CACHE_DIR="$CACHE_DL" \
    AIDD_DOWNLOAD_BASE_URL="file:///nonexistent-source" \
    AIDD_OS="linux" \
    AIDD_ARCH="amd64" \
    AIDD_REPO_ROOT="$EMPTY_REPO" \
    "$BOOTSTRAP" --print-path 2>"$TMP_ROOT/cachehit.stderr"
)"
CACHE_HIT_RC=$?
set -e

if [[ $CACHE_HIT_RC -eq 0 && "$CACHE_HIT_PATH" == "$DL_PATH" ]]; then
  pass "Cache hit returns cached binary immediately without invoking curl or go build"
else
  fail "Cache hit failed (rc=$CACHE_HIT_RC, path='$CACHE_HIT_PATH', stderr='$(cat "$TMP_ROOT/cachehit.stderr")')"
fi

# 1.6 Local go build fallback using a synthetic Go module inside mktemp -d
if command -v go >/dev/null 2>&1; then
  SYNTH_REPO="$TMP_ROOT/synth-go-repo"
  mkdir -p "$SYNTH_REPO/cmd/aidd"
  cat > "$SYNTH_REPO/go.mod" <<'EOF'
module example.com/synth-aidd

go 1.22
EOF
  cat > "$SYNTH_REPO/cmd/aidd/main.go" <<'EOF'
package main

import (
	"fmt"
	"os"
	"strings"
)

var version = "dev"

func main() {
	fmt.Printf("synth-go-aidd:%s:%s\n", version, strings.Join(os.Args[1:], ","))
}
EOF

  # 1.6a AIDD_PREFER_LOCAL_BUILD=1
  CACHE_LOCAL_PREF="$TMP_ROOT/cache-local-pref"
  set +e
  LOCAL_PREF_OUT="$(
    env -u AIDD_BIN \
      AIDD_VERSION="v1.2.0-local" \
      AIDD_CACHE_DIR="$CACHE_LOCAL_PREF" \
      AIDD_DOWNLOAD_BASE_URL="file:///nonexistent" \
      AIDD_PREFER_LOCAL_BUILD="1" \
      AIDD_REPO_ROOT="$SYNTH_REPO" \
      "$BOOTSTRAP" --exec ping ok 2>"$TMP_ROOT/localpref.stderr"
  )"
  LOCAL_PREF_RC=$?
  set -e

  if [[ $LOCAL_PREF_RC -eq 0 && "$LOCAL_PREF_OUT" == "synth-go-aidd:v1.2.0-local:ping,ok" ]]; then
    pass "AIDD_PREFER_LOCAL_BUILD=1 compiles synthetic Go module and executes via --exec"
  else
    fail "AIDD_PREFER_LOCAL_BUILD=1 failed (rc=$LOCAL_PREF_RC, out='$LOCAL_PREF_OUT', stderr='$(cat "$TMP_ROOT/localpref.stderr")')"
  fi

  # 1.6b Automatic fallback when download is unavailable
  CACHE_FALLBACK="$TMP_ROOT/cache-fallback"
  set +e
  FALLBACK_OUT="$(
    env -u AIDD_BIN \
      AIDD_VERSION="v1.2.0-fb" \
      AIDD_CACHE_DIR="$CACHE_FALLBACK" \
      AIDD_DOWNLOAD_BASE_URL="file:///nonexistent" \
      AIDD_PREFER_LOCAL_BUILD="0" \
      AIDD_REPO_ROOT="$SYNTH_REPO" \
      "$BOOTSTRAP" --exec check 2>"$TMP_ROOT/fallback.stderr"
  )"
  FALLBACK_RC=$?
  set -e

  if [[ $FALLBACK_RC -eq 0 && "$FALLBACK_OUT" == "synth-go-aidd:v1.2.0-fb:check" ]]; then
    pass "Automatic fallback to local go build succeeds when download is unavailable"
  else
    fail "Automatic go build fallback failed (rc=$FALLBACK_RC, out='$FALLBACK_OUT', stderr='$(cat "$TMP_ROOT/fallback.stderr")')"
  fi
else
  fail "go toolchain not available in test environment to validate synthetic go build fallback"
fi

# 1.7 Structural validation of .github/workflows/release-aidd.yml
if [[ -f "$WORKFLOW" ]] \
  && grep -q "set -euo pipefail" "$WORKFLOW" \
  && grep -q "timeout-minutes: 15" "$WORKFLOW" \
  && grep -q "contents: write" "$WORKFLOW" \
  && grep -q "actions/setup-go" "$WORKFLOW" \
  && grep -q "go vet ./..." "$WORKFLOW" \
  && grep -q "go test -race" "$WORKFLOW" \
  && grep -q "85" "$WORKFLOW" \
  && grep -q "CGO_ENABLED=0" "$WORKFLOW" \
  && grep -q "aidd-linux-amd64" "$WORKFLOW" \
  && grep -q "aidd-linux-arm64" "$WORKFLOW" \
  && grep -q "aidd-darwin-amd64" "$WORKFLOW" \
  && grep -q "aidd-darwin-arm64" "$WORKFLOW" \
  && grep -q "checksums.txt" "$WORKFLOW" \
  && grep -q "gh release" "$WORKFLOW"; then
  pass ".github/workflows/release-aidd.yml satisfies all governance, coverage >= 85%, matrix & release invariants"
else
  fail ".github/workflows/release-aidd.yml is missing required directives or matrix targets"
fi

# =============================================================================
# SECTION 2: EDGE CASES & FAILURE MODES
# =============================================================================
echo ""
echo "--- 2. [EDGE CASES & FAILURE MODES] Tampered Checksum, Unsupported OS/Arch, Missing Tools & Invalid Inputs ---"

# 2.1 Tampered SHA-256 checksum MUST fail fast (exit 1), emit [AIDD_BOOTSTRAP_ERROR],
#     NEVER contaminate cache, and NEVER silently fall back to go build!
TAMPER_DIR="$TMP_ROOT/tamper-release"
mkdir -p "$TAMPER_DIR/v1.2.0"
cat > "$TAMPER_DIR/v1.2.0/aidd-linux-amd64" <<'EOF'
#!/usr/bin/env bash
echo "tampered-binary"
EOF
printf '0000000000000000000000000000000000000000000000000000000000000000  aidd-linux-amd64\n' > "$TAMPER_DIR/v1.2.0/checksums.txt"

CACHE_TAMPER="$TMP_ROOT/cache-tamper"
mkdir -p "$CACHE_TAMPER"

set +e
TAMPER_STDERR="$(
  env -u AIDD_BIN \
    AIDD_VERSION="v1.2.0" \
    AIDD_CACHE_DIR="$CACHE_TAMPER" \
    AIDD_DOWNLOAD_BASE_URL="file://$TAMPER_DIR" \
    AIDD_OS="linux" \
    AIDD_ARCH="amd64" \
    AIDD_REPO_ROOT="${SYNTH_REPO:-$EMPTY_REPO}" \
    "$BOOTSTRAP" --print-path 2>&1 >/dev/null
)"
TAMPER_RC=$?
set -e

CACHE_TAMPER_FILES="$(find "$CACHE_TAMPER" -type f)"
if [[ $TAMPER_RC -eq 1 && "$TAMPER_STDERR" == *"[AIDD_BOOTSTRAP_ERROR]"* && -z "$CACHE_TAMPER_FILES" ]]; then
  pass "Tampered SHA-256 checksum fails fast (exit 1), emits [AIDD_BOOTSTRAP_ERROR], never contaminates cache, and blocks fallback"
else
  fail "Tampered checksum handling failed (rc=$TAMPER_RC, stderr='$TAMPER_STDERR', cache_files='$CACHE_TAMPER_FILES')"
fi

# 2.2 Unsupported OS: AIDD_OS=windows
set +e
OS_ERR="$(env -u AIDD_BIN AIDD_OS="windows" AIDD_ARCH="amd64" "$BOOTSTRAP" --print-path 2>&1 >/dev/null)"
OS_RC=$?
set -e

if [[ $OS_RC -eq 1 && "$OS_ERR" == *"[AIDD_BOOTSTRAP_ERROR]"* ]]; then
  pass "AIDD_OS=windows fails immediately with exit code 1 and [AIDD_BOOTSTRAP_ERROR]"
else
  fail "AIDD_OS=windows did not fail as expected (rc=$OS_RC, err='$OS_ERR')"
fi

# 2.3 Unsupported architecture: AIDD_ARCH=386
set +e
ARCH_ERR="$(env -u AIDD_BIN AIDD_OS="linux" AIDD_ARCH="386" "$BOOTSTRAP" --print-path 2>&1 >/dev/null)"
ARCH_RC=$?
set -e

if [[ $ARCH_RC -eq 1 && "$ARCH_ERR" == *"[AIDD_BOOTSTRAP_ERROR]"* ]]; then
  pass "AIDD_ARCH=386 fails immediately with exit code 1 and [AIDD_BOOTSTRAP_ERROR]"
else
  fail "AIDD_ARCH=386 did not fail as expected (rc=$ARCH_RC, err='$ARCH_ERR')"
fi

# 2.4 No network (file:///nonexistent) + no go in PATH + empty cache
CACHE_OFFLINE="$TMP_ROOT/cache-offline"
set +e
OFFLINE_ERR="$(
  env -u AIDD_BIN \
    PATH="$NO_TOOLS_PATH" \
    AIDD_VERSION="v1.2.0" \
    AIDD_CACHE_DIR="$CACHE_OFFLINE" \
    AIDD_DOWNLOAD_BASE_URL="file:///nonexistent" \
    AIDD_OS="linux" \
    AIDD_ARCH="amd64" \
    AIDD_REPO_ROOT="$EMPTY_REPO" \
    "$BOOTSTRAP" --print-path 2>&1 >/dev/null
)"
OFFLINE_RC=$?
set -e

if [[ $OFFLINE_RC -eq 1 && "$OFFLINE_ERR" == *"[AIDD_BOOTSTRAP_ERROR]"* ]]; then
  pass "Offline download failure without go in PATH fails with exit code 1 and clear diagnostic"
else
  fail "Offline + no-go failure mode did not fail properly (rc=$OFFLINE_RC, err='$OFFLINE_ERR')"
fi

# 2.5 Non-existent AIDD_BIN and non-executable AIDD_BIN
NON_EXEC_BIN="$TMP_ROOT/non-exec-aidd"
touch "$NON_EXEC_BIN"
chmod 644 "$NON_EXEC_BIN"

set +e
MISSING_BIN_ERR="$(AIDD_BIN="$TMP_ROOT/does-not-exist" "$BOOTSTRAP" --print-path 2>&1 >/dev/null)"
MISSING_BIN_RC=$?
NONEXEC_BIN_ERR="$(AIDD_BIN="$NON_EXEC_BIN" "$BOOTSTRAP" --print-path 2>&1 >/dev/null)"
NONEXEC_BIN_RC=$?
set -e

if [[ $MISSING_BIN_RC -eq 1 && "$MISSING_BIN_ERR" == *"[AIDD_BOOTSTRAP_ERROR]"* && $NONEXEC_BIN_RC -eq 1 && "$NONEXEC_BIN_ERR" == *"[AIDD_BOOTSTRAP_ERROR]"* ]]; then
  pass "Missing or non-executable AIDD_BIN fails with exit code 1 and [AIDD_BOOTSTRAP_ERROR]"
else
  fail "Invalid AIDD_BIN handling failed (missing_rc=$MISSING_BIN_RC, nonexec_rc=$NONEXEC_BIN_RC)"
fi

# 2.6 Invalid CLI flag and --exec without subcommand
set +e
BAD_FLAG_ERR="$("$BOOTSTRAP" --unknown-flag 2>&1 >/dev/null)"
BAD_FLAG_RC=$?
EMPTY_EXEC_ERR="$("$BOOTSTRAP" --exec 2>&1 >/dev/null)"
EMPTY_EXEC_RC=$?
set -e

if [[ $BAD_FLAG_RC -eq 1 && "$BAD_FLAG_ERR" == *"[AIDD_BOOTSTRAP_ERROR]"* && $EMPTY_EXEC_RC -eq 1 && "$EMPTY_EXEC_ERR" == *"[AIDD_BOOTSTRAP_ERROR]"* ]]; then
  pass "Invalid CLI flag and --exec without arguments fail with exit code 1 and [AIDD_BOOTSTRAP_ERROR]"
else
  fail "Invalid CLI argument handling failed (bad_flag_rc=$BAD_FLAG_RC, empty_exec_rc=$EMPTY_EXEC_RC)"
fi

# =============================================================================
# SUMMARY
# =============================================================================
echo ""
echo "========================================================================"
echo " Summary: PASSED=$PASSED | FAILED=$FAILED"
echo "========================================================================"

if [[ $FAILED -gt 0 ]]; then
  exit 1
fi
exit 0
