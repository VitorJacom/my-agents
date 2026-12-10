#!/usr/bin/env bash
# =============================================================================
# scripts/pipeline/validate-interface-contract.sh
# =============================================================================
# Thin Strangler Fig wrapper delegating to the `aidd` Go CLI via aidd-bootstrap.sh.
# Validates Interface Contract compliance (Signatures, Types & Interfaces,
# Inputs, Outputs, Errors) in implementation_plan.md or issue proposals.
# =============================================================================

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BOOTSTRAP="$SCRIPT_DIR/../lib/aidd-bootstrap.sh"

exec "$BOOTSTRAP" --exec validate-interface-contract "$@"
