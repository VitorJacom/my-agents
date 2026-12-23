# Guardrails, gates e auditoria

Prompts Markdown orientam comportamento construtivo; o guard aplica invariantes verificáveis com resultados determinísticos. As categorias `CategoryForRule` são exatamente `safety`, `golden-rule`, `workflow` e `mcp`. Bloqueios no CLI retornam `1` ou `3`; Codex recebe `2`; AGY mantém exit code `0` e recebe JSON com `decision: "deny"`.

## Regras do guard

| Regra | Categoria | Aplicação |
|---|---|---|
| `golden-rule` | `golden-rule` | Protege testes contra edição durante trabalho de feature. Exceções: `MYA_ALLOW_TEST_EDIT=1`, `disable_golden_rule` na configuração ou repositório sem Git/sem `HEAD`. |
| `destructive-fs` | `safety` | Bloqueia operações destrutivas de filesystem fora dos limites permitidos. |
| `git-force-push` | `safety` | Bloqueia push forçado. |
| `git-push-protected-branch` | `safety` | Bloqueia push direto a branch protegida. |
| `destructive-state` | `safety` | Protege estado persistente, incluindo SQL, Docker e diretórios de estado, fora de diretórios temporários. |
| `secret-exposure` | `safety` | Detecta exposição de credenciais em comandos. |
| `git-reset-hard` | `safety` | Bloqueia `git reset --hard`. |
| `workflow-write` | `workflow` | Restringe escritas a artefatos e alvos autorizados pelo workflow/Bolt e sandbox proprietários. |
| `workflow-command` | `workflow` | Restringe comandos conforme etapa, contrato e workflow ativos. |
| `mcp-passthrough` | `mcp` | Ferramentas não shell/não escrita passam com `decision: "pass-through"`. |

## Autoproteção determinística do harness

Dentro e fora de workflows ativos, o guard bloqueia mutações (shell ou ferramentas de escrita) contra:
- o binário `mya` em execução (`os.Executable()`);
- `~/.config/mya/*`, `~/.codex/hooks.json` e `~/.gemini/config/plugins/my-agents/*`;
- `.mya/audit.jsonl`, `.mya/workflows/*/state.json` e `.mya/workflows/*/events.jsonl`;
- `.mya.json` (exceto via CLI `mya allow-cmd`);
- invocação de `mya audit clear` por hooks de agente.

Quando uma sessão acumula bloqueios repetidos (`>= 3`) no mesmo contexto, o guard inclui uma dica determinística de *circuit breaker* orientando o agente a interromper tentativas de contorno e reportar o bloqueio ao usuário.

Em chamadas `mya allow-cmd --repo <dir>`, o CLI resolve o `--repo` pela raiz comum do Git (`git --git-common-dir`), evitando gravar `.mya.json` ou `.mya/audit.jsonl` dentro de `.worktrees/<sandbox>`, e serializa alterações de configuração com lock de arquivo.

## Liberdade no sandbox vs. parede no host

Exemplos ilustram a política; o resultado depende de cwd, workflow, alvos e configuração.

| Allowed (contexto autorizado) | Blocked |
|---|---|
| `cd .worktrees/bolt && go test ./...` no sandbox atribuído | `cd /tmp && rm -rf ...` para escapar dos limites autorizados |
| `rm -rf .worktrees/bolt/tmp-cache` dentro do sandbox | `rm -rf` apontando para estado ou caminhos fora do sandbox |
| `sqlite3 .worktrees/bolt/tmp.db 'create table t(x)'` em DB efêmero, sem `ATTACH` (não vinculado a Bolt) | SQLite com `ATTACH` ou alvo de estado persistente protegido |
| `curl -o .worktrees/bolt/data.json https://example.invalid/data` | `curl -O ...` ou `curl -sLO ...` sem destino confinável |
| `! rg TODO internal/` (negação read-only) | Negação que envolva comando mutante |
| `git add` e `git commit` no escopo do Bolt aprovado | Escrita Git fora dos limites do workflow ativo |
| `mya allow-cmd --repo . python3` em modo terminal | Alterar allowlist por agente em `approval_mode: "chat"` |
| `python3 -c 'print(1 + 1)'` | Eval de escrita como `python3 -c 'open("x", "w").write("x")'` |
| Chamada MCP não shell/não escrita: `decision: pass-through` | Chamada de escrita MCP fora dos alvos autorizados |

Em `approval_mode: "chat"`, `allow-cmd` mantém `python*`, Node, Ruby, Perl, PHP, Lua e awk (incluindo `gawk`/`mawk`) restritos ao terminal. O guard bloqueia inline-eval que grava arquivos para Python, Node, Ruby e Perl. `!` read-only continua permitido.

## Detecção multi-stack e gate de integração

Com `auto_detect_commands` ausente ou `true`, o guard detecta presença de manifests na raiz por `os.Stat` para sete ecossistemas:

| Ecossistema | Manifestos | Ferramentas detectadas |
|---|---|---|
| Godot | `project.godot` | `godot`, `godot4`, `gdformat`, `gdlint` |
| Node/JS/TS | `package.json` | `node`, `npm`, `npx`, `pnpm`, `yarn`, `bun`, `tsc`, `vite`, `vitest`, `jest`, `eslint`, `prettier`, `playwright` |
| Python | `pyproject.toml`, `requirements.txt`, `setup.py` | `python`, `python3`, `pytest`, `uv`, `poetry`, `ruff`, `mypy` |
| Rust | `Cargo.toml` | `cargo`, `rustc`, `rustfmt` |
| Java | `pom.xml`, `build.gradle`, `build.gradle.kts` | `mvn`, `mvnw`, `gradle`, `gradlew`, `java`, `javac` |
| .NET | `*.csproj`, `*.sln` na raiz | `dotnet` |
| Go | `go.mod` | `go`, `gofmt` |

`mya allow-cmd <binary>` administra `allowed_commands` em `.mya.json`; `auto_detect_commands: false` desliga detecção. O `contract-integration-gate` usa `--go-test-packages` (e `--go-cover-packages` para cobertura Go) ou `--test-cmd '<cmd>'` para executar o comando real de outras stacks com higiene e `coverage: null` (aceitando cadeias seguras com `&&`, como `npm run typecheck && npm run build`, e retornando motivo específico em falhas de flag/estágio/fingerprint).

## Hygiene Gate, Interface Contract e invariantes

O Hygiene Gate executa cinco estágios: (1) referências de substituição e quebradas; (2) sufixos proibidos; (3) arquivos/símbolos órfãos; (4) arquivos fora de `target_files`; (5) `DOC_DRIFT`. A verificação de órfãos depende de `StrictOrphans`; o gate vinculado ao workflow a ativa.

| Código | Significado |
|---|---|
| `UNREMOVED_REPLACEMENT` | Referência de substituição não removida. |
| `DANGLING_REFERENCE` | Referência quebrada. |
| `FORBIDDEN_SUFFIX` | Sufixo de nome proibido. |
| `ORPHAN_FILE` | Arquivo órfão. |
| `ORPHAN_SYMBOL` | Símbolo público órfão. |
| `OUT_OF_SCOPE_FILE` | Arquivo fora do escopo aprovado. |
| `DOC_DRIFT` | Documentação divergente. |

O validador de Interface Contract verifica cinco pilares: Signatures, Types & Interfaces, Inputs, Outputs e Errors. `arch_test.go` protege invariantes de fitness: zero diretivas Go `require`; sem `os.Exit` de produção em `internal/`; `MYA_DEV_MODE` somente em `internal/cli/`; sem diretórios raiz `scripts/` ou `archive/`; inventários exatos de agentes e skills; e limites de tamanho para Markdown canônico.

## Auditoria e observabilidade

`mya audit` mantém registros locais em `.mya/audit.jsonl` e globais em `<configDir>/audit.jsonl`. A ativação segue `MYA_AUDIT` → `.mya.json` (`audit_log`) → `config.json` (`audit_enabled`) → padrão `true`. A gravação é fail-safe, redige padrões comuns de credenciais, carimba `mya_version`, `fix_gen` e `fingerprint` normalizado em cada entrada, e aplica retenção **FIFO** limitada (`audit_max_entries` padrão `5000`, `audit_max_bytes` padrão `2 MiB`) com lock entre processos.

O harness embarca uma base de erros conhecidos (KEDB) somente leitura em `internal/audit/kedb.json` (`//go:embed`). `summary` e `blindspots` classificam entradas em `active`, `known-resolved` (anteriores à geração `resolved_in`, ocultas por padrão salvo `--include-resolved`) e `regressed` (reaparições na mesma geração ou após a correção). Os relatórios também sinalizam padrões de `circumvention-probe` (bloqueios repetidos em `.mya*` ou tentativas recorrentes de contorno na sessão).

```sh
mya audit status
mya audit on
mya audit off
mya audit summary --repo . --since 24h
mya audit summary --repo . --current-version --include-resolved
mya audit tail --repo . --blocked --n 30
mya audit blindspots --repo . --codex-sessions ~/.codex/sessions
mya audit blindspots --repo . --agy-brain ~/.gemini/antigravity/brain
mya audit label <entry-id> tp
mya audit label <entry-id> fp
mya audit label <entry-id> tn
mya audit label <entry-id> fn
mya audit export --repo . --format md
mya audit export --repo . --format json
mya trace
mya metrics
```

`summary` agrega contagens, taxa de bloqueio, p50/p95 e hotspots de repetição; `tail` filtra por decisão, regra, workflow, runtime e versão (`--current-version`, `--include-resolved`). `blindspots` compara transcrições locais Codex/AGY com eventos auditados. `label` registra TP/FP/TN/FN; summary/export podem apresentar matriz de confusão. `trace` lê a trilha habilitada por `MYA_DEV_MODE=1`; `metrics` coleta métricas de agentes a partir de transcrições.
