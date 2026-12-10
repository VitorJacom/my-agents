#!/usr/bin/env python3
"""
scripts/pipeline/validate-interface-contract.py
=============================================================================
Strangler Fig thin wrapper delegating to the unified Go CLI (`aidd`)
via scripts/lib/aidd-bootstrap.sh.
=============================================================================
"""

import os
import sys
from pathlib import Path


def main() -> None:
    script_dir = Path(__file__).resolve().parent
    bootstrap = script_dir.parent / "lib" / "aidd-bootstrap.sh"
    os.execv(
        str(bootstrap),
        [str(bootstrap), "--exec", "validate-interface-contract", *sys.argv[1:]],
    )


if __name__ == "__main__":
    main()
