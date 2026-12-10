#!/usr/bin/env python3
"""
scripts/pipeline/validate-interface-contract.py
=============================================================================
Thin Strangler Fig shim delegating to the `aidd` Go CLI via aidd-bootstrap.sh.
Resolves the `aidd` binary via `--print-path` and replaces the current process
with `os.execv`, preserving stdin, stdout, stderr, and exit codes.
=============================================================================
"""

import os
import subprocess
import sys


def main() -> None:
    script_dir = os.path.dirname(os.path.abspath(__file__))
    bootstrap = os.path.normpath(os.path.join(script_dir, "..", "lib", "aidd-bootstrap.sh"))

    try:
        result = subprocess.run(
            [bootstrap, "--print-path"],
            capture_output=True,
            text=True,
            timeout=60,
            check=False,
        )
    except subprocess.TimeoutExpired:
        print(
            "❌ [INTERFACE_CONTRACT_ERROR] Timeout ao resolver binário 'aidd' via aidd-bootstrap.sh.",
            file=sys.stderr,
        )
        sys.exit(1)

    if result.returncode != 0:
        if result.stderr:
            sys.stderr.write(result.stderr)
        sys.exit(result.returncode)

    bin_path = result.stdout.strip()
    if not bin_path:
        print(
            "❌ [INTERFACE_CONTRACT_ERROR] aidd-bootstrap.sh retornou caminho vazio para o binário 'aidd'.",
            file=sys.stderr,
        )
        sys.exit(1)

    os.execv(bin_path, [bin_path, "validate-interface-contract", *sys.argv[1:]])


if __name__ == "__main__":
    main()
