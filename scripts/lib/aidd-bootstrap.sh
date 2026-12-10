#!/usr/bin/env bash
set -euo pipefail

# =============================================================================
# aidd-bootstrap.sh - Zero-friction resolver & executor for the `aidd` Go CLI
# =============================================================================
# Can be sourced to export `aidd_resolve_bin` and `aidd_exec`, or executed
# directly as a CLI:
#   scripts/lib/aidd-bootstrap.sh --print-path
#   scripts/lib/aidd-bootstrap.sh --exec <subcommand> [args...]
#   scripts/lib/aidd-bootstrap.sh -h | --help
#
# Environment variables:
#   AIDD_BIN                Absolute path to a pre-existing binary (priority 1)
#   AIDD_VERSION            Release tag (e.g. "v1.2.0") or "dev"
#   AIDD_CACHE_DIR          Cache directory (default: "${XDG_CACHE_HOME:-$HOME/.cache}/my-agents/bin")
#   AIDD_DOWNLOAD_BASE_URL  Release download base URL
#   AIDD_PREFER_LOCAL_BUILD "1" to prefer local `go build` when go.mod + go exist
#   AIDD_OS                 Override OS detection ("linux" | "darwin")
#   AIDD_ARCH               Override arch detection ("amd64" | "arm64")
#   AIDD_REPO_ROOT          Override repository root containing go.mod
# =============================================================================

_aidd_error() {
  printf '[AIDD_BOOTSTRAP_ERROR] %s\n' "$*" >&2
}

_aidd_usage() {
  cat <<'EOF'
Usage: aidd-bootstrap.sh [--print-path | --exec <subcommand> [args...] | -h | --help]

Options:
  --print-path                Resolve the `aidd` binary and print its absolute path (1 line on stdout)
  --exec <subcommand> [args]  Resolve the `aidd` binary and exec it with the provided arguments
  -h, --help                  Show this help message and exit 0

Environment Variables:
  AIDD_BIN                    Explicit binary path override (priority 1)
  AIDD_VERSION                Target version tag (default: derived from git tag or "dev")
  AIDD_CACHE_DIR              Binary cache directory (default: ${XDG_CACHE_HOME:-$HOME/.cache}/my-agents/bin)
  AIDD_DOWNLOAD_BASE_URL      Base URL for release downloads
  AIDD_PREFER_LOCAL_BUILD     Set to "1" to prioritize local `go build` when go.mod + go are available
  AIDD_OS                     Override OS ("linux" | "darwin")
  AIDD_ARCH                   Override architecture ("amd64" | "arm64")
  AIDD_REPO_ROOT              Override repository root containing go.mod
EOF
}

_aidd_default_repo_root() {
  local script_dir
  script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
  cd "${script_dir}/../.." && pwd
}

_aidd_detect_os() {
  local raw_os
  raw_os="${AIDD_OS:-$(uname -s)}"
  raw_os="$(printf '%s' "$raw_os" | tr '[:upper:]' '[:lower:]')"
  case "$raw_os" in
    linux|darwin)
      printf '%s\n' "$raw_os"
      ;;
    *)
      _aidd_error "Unsupported OS: '${raw_os}'. Supported values: linux, darwin."
      return 1
      ;;
  esac
}

_aidd_detect_arch() {
  local raw_arch
  raw_arch="${AIDD_ARCH:-$(uname -m)}"
  raw_arch="$(printf '%s' "$raw_arch" | tr '[:upper:]' '[:lower:]')"
  case "$raw_arch" in
    x86_64|amd64)
      printf 'amd64\n'
      ;;
    aarch64|arm64)
      printf 'arm64\n'
      ;;
    *)
      _aidd_error "Unsupported architecture: '${raw_arch}'. Supported values: amd64 (x86_64), arm64 (aarch64)."
      return 1
      ;;
  esac
}

_aidd_detect_version() {
  local repo_root="$1"
  if [[ -n "${AIDD_VERSION:-}" ]]; then
    printf '%s\n' "$AIDD_VERSION"
    return 0
  fi

  local tag=""
  if command -v git >/dev/null 2>&1 && [[ -d "$repo_root/.git" || -f "$repo_root/.git" ]]; then
    tag="$(git -C "$repo_root" describe --tags --exact-match 2>/dev/null || true)"
    if [[ -z "$tag" ]]; then
      tag="$(git -C "$repo_root" describe --tags --abbrev=0 2>/dev/null || true)"
    fi
  fi

  if [[ -n "$tag" ]]; then
    printf '%s\n' "$tag"
  else
    printf 'dev\n'
  fi
}

_aidd_sha256_file() {
  local file_path="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$file_path" | awk '{print tolower($1)}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$file_path" | awk '{print tolower($1)}'
  else
    _aidd_error "Neither 'sha256sum' nor 'shasum' is available to verify SHA-256 checksums."
    return 1
  fi
}

_aidd_atomic_install() {
  local src_file="$1"
  local dest_file="$2"
  local dest_dir
  dest_dir="$(dirname "$dest_file")"
  mkdir -p "$dest_dir"

  local staged_file="${dest_file}.tmp.$$.${RANDOM}"
  cp "$src_file" "$staged_file"
  chmod +x "$staged_file"
  mv -f "$staged_file" "$dest_file"
}

_aidd_local_build() {
  local repo_root="$1"
  local dest_file="$2"
  local target_os="$3"
  local target_arch="$4"
  local version="$5"

  if [[ ! -f "$repo_root/go.mod" ]]; then
    _aidd_error "Local 'go build' requested, but go.mod was not found in '$repo_root'."
    return 1
  fi
  if ! command -v go >/dev/null 2>&1; then
    _aidd_error "Local 'go build' requested, but 'go' is not available in PATH."
    return 1
  fi

  local build_pkg="."
  if [[ -d "$repo_root/cmd/aidd" ]]; then
    build_pkg="./cmd/aidd"
  fi

  local tmp_dir
  tmp_dir="$(mktemp -d)"
  local tmp_bin="${tmp_dir}/aidd-${target_os}-${target_arch}"

  local commit="none"
  if command -v git >/dev/null 2>&1 && [[ -d "$repo_root/.git" || -f "$repo_root/.git" ]]; then
    commit="$(git -C "$repo_root" rev-parse --short HEAD 2>/dev/null || printf 'none')"
  fi

  if ! (
    cd "$repo_root"
    CGO_ENABLED=0 GOOS="$target_os" GOARCH="$target_arch" \
      go build -trimpath -ldflags="-s -w -X main.Version=${version} -X main.Commit=${commit}" \
      -o "$tmp_bin" "$build_pkg"
  ) >&2; then
    rm -rf "$tmp_dir"
    _aidd_error "Local 'go build' failed in '$repo_root' (pkg: $build_pkg, GOOS=$target_os, GOARCH=$target_arch)."
    return 1
  fi

  _aidd_atomic_install "$tmp_bin" "$dest_file"
  rm -rf "$tmp_dir"
  return 0
}

aidd_resolve_bin() {
  # Priority 1: Explicit AIDD_BIN override
  if [[ -n "${AIDD_BIN:-}" ]]; then
    if [[ -f "$AIDD_BIN" && -x "$AIDD_BIN" ]]; then
      printf '%s\n' "$AIDD_BIN"
      return 0
    fi
    _aidd_error "AIDD_BIN is set to '$AIDD_BIN', but the file does not exist or is not executable."
    return 1
  fi

  # Validate OS and architecture before proceeding
  local target_os target_arch
  target_os="$(_aidd_detect_os)" || return 1
  target_arch="$(_aidd_detect_arch)" || return 1

  local repo_root version cache_dir artifact_name cached_bin
  repo_root="${AIDD_REPO_ROOT:-$(_aidd_default_repo_root)}"
  version="$(_aidd_detect_version "$repo_root")"
  cache_dir="${AIDD_CACHE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/my-agents/bin}"
  artifact_name="aidd-${target_os}-${target_arch}"
  cached_bin="${cache_dir}/${version}/${artifact_name}"

  # Priority 2: Explicit local build preference when go.mod + go are available
  if [[ "${AIDD_PREFER_LOCAL_BUILD:-0}" == "1" ]] && [[ -f "$repo_root/go.mod" ]] && command -v go >/dev/null 2>&1; then
    _aidd_local_build "$repo_root" "$cached_bin" "$target_os" "$target_arch" "$version" || return 1
    printf '%s\n' "$cached_bin"
    return 0
  fi

  # Priority 3: Local cache hit
  if [[ -f "$cached_bin" && -x "$cached_bin" ]]; then
    printf '%s\n' "$cached_bin"
    return 0
  fi

  # Priority 4: Download via curl + SHA-256 verification + atomic cache install
  local base_url bin_url checksums_url
  base_url="${AIDD_DOWNLOAD_BASE_URL:-https://github.com/VitorJacom/my-agents/releases/download}"
  base_url="${base_url%/}"
  bin_url="${base_url}/${version}/${artifact_name}"
  checksums_url="${base_url}/${version}/checksums.txt"

  if command -v curl >/dev/null 2>&1; then
    local tmp_dir tmp_bin tmp_checksums
    tmp_dir="$(mktemp -d)"
    tmp_bin="${tmp_dir}/${artifact_name}"
    tmp_checksums="${tmp_dir}/checksums.txt"

    if curl -fsSL --connect-timeout 15 --max-time 60 -o "$tmp_bin" "$bin_url" 2>/dev/null \
      && curl -fsSL --connect-timeout 15 --max-time 60 -o "$tmp_checksums" "$checksums_url" 2>/dev/null; then

      local expected_sha actual_sha
      expected_sha="$(awk -v target="$artifact_name" '$2 == target {print tolower($1); exit}' "$tmp_checksums")"
      if [[ -z "$expected_sha" ]]; then
        rm -rf "$tmp_dir"
        _aidd_error "Checksum entry for '${artifact_name}' not found in '${checksums_url}'. Refusing to install unverified binary."
        return 1
      fi

      actual_sha="$(_aidd_sha256_file "$tmp_bin")" || {
        rm -rf "$tmp_dir"
        return 1
      }

      if [[ "$actual_sha" != "$expected_sha" ]]; then
        rm -rf "$tmp_dir"
        _aidd_error "SHA-256 checksum mismatch for '${artifact_name}' (expected: ${expected_sha}, actual: ${actual_sha}). Cache untouched."
        return 1
      fi

      _aidd_atomic_install "$tmp_bin" "$cached_bin"
      rm -rf "$tmp_dir"
      printf '%s\n' "$cached_bin"
      return 0
    fi

    rm -rf "$tmp_dir"
  fi

  # Priority 5: Automatic fallback to local `go build` when go.mod + go are available
  if [[ -f "$repo_root/go.mod" ]] && command -v go >/dev/null 2>&1; then
    _aidd_local_build "$repo_root" "$cached_bin" "$target_os" "$target_arch" "$version" || return 1
    printf '%s\n' "$cached_bin"
    return 0
  fi

  _aidd_error "Unable to download '${artifact_name}' from '${bin_url}' and local 'go build' fallback is unavailable (missing go.mod in '${repo_root}' or 'go' in PATH)."
  return 1
}

aidd_exec() {
  if [[ $# -eq 0 ]]; then
    _aidd_error "Missing subcommand for aidd_exec / --exec."
    return 1
  fi

  local bin_path
  bin_path="$(aidd_resolve_bin)" || return 1
  exec "$bin_path" "$@"
}

_aidd_cli_main() {
  if [[ $# -eq 0 ]]; then
    _aidd_error "No arguments provided. Use --print-path, --exec <subcommand> [args...], or --help."
    return 1
  fi

  case "$1" in
    -h|--help)
      _aidd_usage
      return 0
      ;;
    --print-path)
      if [[ $# -gt 1 ]]; then
        _aidd_error "Unexpected extra arguments for --print-path: ${*:2}"
        return 1
      fi
      aidd_resolve_bin
      ;;
    --exec)
      shift
      aidd_exec "$@"
      ;;
    *)
      _aidd_error "Unknown flag or argument: '$1'. Use --help for usage."
      return 1
      ;;
  esac
}

if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
  _aidd_cli_main "$@"
fi
