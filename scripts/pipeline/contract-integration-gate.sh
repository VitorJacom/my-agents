#!/usr/bin/env bash
# =============================================================================
# scripts/pipeline/contract-integration-gate.sh
# =============================================================================
# Strangler Fig thin wrapper delegating to the unified Go CLI (`aidd`)
# via scripts/lib/aidd-bootstrap.sh.
# =============================================================================

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BOOTSTRAP="$SCRIPT_DIR/../lib/aidd-bootstrap.sh"

exec "$BOOTSTRAP" --exec contract-integration-gate "$@"
