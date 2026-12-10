#!/usr/bin/env python3
"""
metrics-collector.py: Thin Strangler Fig wrapper that resolves the `aidd` Go CLI
via scripts/lib/aidd-bootstrap.sh --print-path and delegates to `aidd metrics-collector`.
"""

import os
import subprocess
import sys


def main() -> None:
    script_dir = os.path.dirname(os.path.realpath(__file__))
    bootstrap = os.path.abspath(os.path.join(script_dir, "..", "lib", "aidd-bootstrap.sh"))

    if not os.path.isfile(bootstrap):
        print(f"Erro: bootstrap não encontrado em {bootstrap}", file=sys.stderr)
        sys.exit(1)

    try:
        proc = subprocess.run(
            [bootstrap, "--print-path"],
            capture_output=True,
            text=True,
            timeout=60,
            check=False,
        )
    except subprocess.TimeoutExpired:
        print("Erro: timeout ao resolver binário aidd via aidd-bootstrap.sh", file=sys.stderr)
        sys.exit(1)
    except OSError as exc:
        print(f"Erro ao executar aidd-bootstrap.sh: {exc}", file=sys.stderr)
        sys.exit(1)

    if proc.returncode != 0:
        if proc.stderr:
            sys.stderr.write(proc.stderr)
        else:
            print(f"Erro: aidd-bootstrap.sh falhou com código {proc.returncode}", file=sys.stderr)
        sys.exit(proc.returncode)

    aidd_bin = proc.stdout.strip().splitlines()[-1].strip() if proc.stdout.strip() else ""
    if not aidd_bin:
        print("Erro: aidd-bootstrap.sh não retornou o caminho do binário aidd", file=sys.stderr)
        sys.exit(1)

    os.execv(aidd_bin, [aidd_bin, "metrics-collector", *sys.argv[1:]])


if __name__ == "__main__":
    main()
