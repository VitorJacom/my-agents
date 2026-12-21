# my-agents (`mya`)

Adaptação do **AWS AI-DLC (AI-Driven Development Lifecycle)** para **desenvolvedor solo + agentes especialistas isolados**, acoplada a um **harness determinístico em Go (`stdlib-only`, zero dependências externas)**. Integra-se ao **OpenAI Codex CLI** e ao **Antigravity (AGY)** para conduzir mudanças em 5 fases verificáveis e impor invariantes via código de saída (`exit != 0`).

![Real Codex CLI session with mya hooks, worktree sandbox, gate, and verify](docs/assets/demo.gif)

---

## Por que não resolver só com um bom prompt — e por que não é só guardrail?

Quem usa agentes de código no dia a dia costuma cair em dois extremos:

- **Só prompts (`AGENTS.md` / skills soltas):** funciona bem no turno 1. Mas depois de dezenas de turnos, compactação de contexto ou falhas seguidas de teste, prompts continuam sendo probabilísticos — o agente tende a pular especificação, afrouxar asserções em um `*_test.go` existente para o build ficar verde ou alterar arquivos fora do combinado.
- **Só guardrails (hooks bloqueando comandos destrutivos):** evita desastres como `git push --force` ou `rm -rf`, mas não melhora a qualidade do código gerado nem impede um único chat de especificar, implementar, testar e aprovar a própria solução com viés de confirmação.

Assim como **linter, `pre-commit` e branch protection**, você não usa o `mya` porque escreve prompts ruins — usa porque **invariantes críticos não devem depender da memória do modelo nem de revisão manual em cada turno**, enquanto a **metodologia em skills** reduz improviso antes da primeira linha de código.

| Situação real com agentes | Só prompt (`AGENTS.md`) | Só guardrail | `my-agents` (Skills + `mya`) |
| :--- | :--- | :--- | :--- |
| Requisito ambíguo / casos de borda | Depende de o modelo perguntar antes de codar | Não trata | `specify-change` exige especificação + Bolts antes de Construction |
| Viés de auto-revisão no mesmo chat | Mesmo contexto escreve e aprova | Não trata | `implementer`, `quality-engineer` e `reviewer` rodam em contextos separados |
| Agente altera `*_test.go` para passar | Regra pode ser ignorada sob pressão | Depende de regra | Bloqueado deterministicamente (`--golden-rule`, `exit 2`) até `MYA_ALLOW_TEST_EDIT=1` |
| Agente tenta aprovar o próprio gate humano | Pode ignorar instrução em texto | Não trata | `mya guard --workflow` bloqueia `workflow approve` no shell do agente (`exit 2`) |
| `git push --force`, `DROP TABLE`, `rm -rf data/` | Exige aprovação manual de cada comando | Bloqueia | Bloqueado antes da execução no `PreToolUse` (`exit 2`) |
| Agente afirma "testes passando" sem provar | Conferência manual | Não trata | `mya gate` roda a suíte real, mede cobertura (Go) e audita higiene do diff |

---

## Metodologia: AWS AI-DLC adaptado para desenvolvedor solo (5 fases)

A AWS propôs o **AI-DLC (AI-Driven Development Lifecycle)** substituindo sprints tradicionais por **Bolts** (ciclos curtos executados por IA sob validação humana) em *Inception → Construction → Operations*, com sessões presenciais de equipe (*Mob Elaboration* e *Mob Construction*).

O `my-agents` traz essa disciplina para **1 desenvolvedor solo**, trocando reuniões de equipe por **6 papéis especialistas em contextos isolados** e materializando o ciclo em **5 fases executáveis no engine Go (`internal/workflow`)**:

| Fase | Papel na metodologia | O que o `mya` impõe deterministicamente |
| :--- | :--- | :--- |
| **1. `Initialization`** | Lê `PROJECT_CONTEXT.md`, estado Git e worktrees antes de propor qualquer plano | `mya context` (`SessionStart`) injeta o contexto vivo; `mya workflow start` fixa o estado inicial |
| **2. `Ideation`** *(condicional)* | Compara alternativas arquiteturais e trade-offs com `researcher` e `software-architect` | Exige aprovação humana na direção escolhida antes de especificar |
| **3. `Inception`** (`specify-change`) | Produz 5 artefatos proporcionais (`requirements`, `edge_cases`, `architecture`, `test_plan`, `bolt_plan`) sem editar código de produção | `mya workflow` calcula SHA-256 dos artefatos e trava Construction até o gate humano (`mya guard` bloqueia `workflow approve` pelo agente) |
| **4. `Construction`** (`implement-change`) | Executa **Bolts** pequenos em `git worktree` isolada: `implementer` escreve; `quality-engineer` e `reviewer` validam em contextos novos | `mya sandbox` isola cada Bolt; `mya guard` impõe allowlist + `--golden-rule`; `mya gate` roda testes reais, cobertura (Go) e Hygiene Gate |
| **5. `Operation`** (`review-change`) | Consolida diff local, evidências e riscos abertos para decisão final do desenvolvedor | Mantém tudo local-first; merge, PR e deploy só ocorrem sob comando explícito do usuário |

### Como as duas camadas se conversam

O projeto separa estritamente **como estruturar a engenharia** (camada semântica em Markdown, enxuta e construtiva) do que **não pode ser violado** (camada determinística em Go, com política *fail-closed*):

```mermaid
flowchart LR
    subgraph M["Camada Semântica (AI-DLC Solo — 4 Skills & 6 Papéis)"]
        direction TB
        M1["1–3. Init · Ideation · Inception<br/>specify-change -> 5 artefatos + Bolts<br/>(researcher · software-architect · planner)"]
        M2["4. Construction · implement-change<br/>1 Bolt por worktree · implementer isolado<br/>quality-engineer em contexto limpo"]
        M3["5. Operation · review-change<br/>reviewer independente<br/>(sem histórico privado do implementer)"]
        M1 --> M2 --> M3
    end

    subgraph H["Camada Determinística (Cinto de Segurança — Binário Go mya)"]
        direction TB
        H1["mya workflow<br/>Estado em .mya/workflows/ · SHA-256 dos artefatos<br/>Trava transições até aprovação humana"]
        H2["mya sandbox + mya guard (PreToolUse)<br/>Worktree isolada · golden-rule · workflow approve<br/>force-push · SQL/rm/docker destrutivo"]
        H3["mya gate<br/>Executa testes reais · cobertura (Go)<br/>Hygiene Gate (escopo, órfãos, sufixos, DOC_DRIFT)"]
    end

    M1 <--> H1
    M2 <--> H2
    M3 <--> H3
```

### Por que funciona bem como cinto de segurança

- **Privilégio mínimo e contexto limpo:** `researcher`, `software-architect` e `planner` são somente leitura; `implementer` altera apenas os arquivos do Bolt aprovado; `quality-engineer` e `reviewer` auditam sem herdar o viés do chat de implementação.
- **Prompts curtos por design:** as proibições ficam no binário Go, não em listas extensas no Markdown — preservando a janela de contexto para o problema real.
- **Invisível no caminho feliz, rígido nos desvios:** enquanto o agente segue o contrato, o `mya` atua em milissegundos no `SessionStart`/`PreToolUse`. Ao tentar aprovar o próprio gate humano, alterar um teste protegido ou rodar comando destrutivo, encerra com `exit 2`.
- **Evidência real e reversão barata:** um "PASS" relatado por agente fica como `reported_unverified` até a execução do `mya gate` na worktree do Bolt (`mya sandbox`), preservando a branch principal intacta.

---

## Adoção progressiva (instale em 30 segundos, sem mudar seu fluxo)

Pré-requisitos: Go `>= 1.22` e Git. O binário embute todos os assets canônicos via `//go:embed`.

### Nível 1 — Apenas o Cinto de Segurança (qualquer stack: TS/JS, Python, Go)

```bash
# 1. Instalar o binário stdlib-only (garanta que $(go env GOPATH)/bin esteja no PATH)
go install github.com/VitorJacom/my-agents/cmd/mya@latest

# 2. Registrar hooks e assets no runtime (merge idempotente; preserva hooks existentes)
mya install --runtime codex   # ~/.codex/hooks.json + skills + subagentes .toml
mya install --runtime agy     # ~/.gemini/config/plugins/my-agents

# 3. Inicializar política no repositório alvo (.mya.json + .gitignore)
mya init
```

Você continua usando Codex ou AGY exatamente como hoje — mas com `SessionStart` (`mya context`) e `PreToolUse` (`mya guard` + `--golden-rule`) ativos automaticamente em background.

### Nível 2 — Metodologia completa em mudanças maiores (opcional)

Para features, integrações ou refatorações que justificam especificação e revisão independente, acione as skills instaladas (`orchestrate-development`, `specify-change`, `implement-change`, `review-change`) junto ao estado local de `mya workflow` e `mya sandbox`.

---

## Verificar localmente (sem API keys, sem rede)

```bash
git clone https://github.com/VitorJacom/my-agents.git
cd my-agents

# Compila ./bin/mya e executa 4 cenários em um repo Git temporário isolado (< 1s)
make demo

# Roda a suíte Go completa (-race) e valida cobertura agregada >= 85% em internal/
make test
```

Testando o hook `PreToolUse` diretamente via `stdin`:

```bash
# Retorna decision=block e exit status 2
printf '{"tool_name":"Bash","tool_input":{"command":"git push --force origin main"}}\n' \
  | ./bin/mya guard --runtime codex

# Verifica integridade dos testes protegidos contra origin/main
./bin/mya guard --golden-rule --repo . --base origin/main
```

---

## Configuração por repositório (`.mya.json`) e Subcomandos

```json
{
  "approval_mode": "terminal",
  "protected_tests": ["**/*.test.ts", "**/*.spec.ts", "tests/**/test_*.py", "internal/**/*_test.go"],
  "allowed_commands": [],
  "disable_golden_rule": false
}
```

- `approval_mode`: `terminal` (padrão) ou `chat` — define onde aprovações humanas de workflow são aceitas.
- `protected_tests`: globs protegidos pela Golden Rule; refatorações intencionais usam `MYA_ALLOW_TEST_EDIT=1`.
- `allowed_commands`: executáveis permitidos no sandbox endurecido para stacks não-Go.

| Subcomando | Função |
| :--- | :--- |
| `mya guard` | Hook `PreToolUse` (force-push, segredos, SQL/rm/docker destrutivo, workflow) e `--golden-rule` |
| `mya gate` (`contract-integration-gate`) | Executa testes com timeout, calcula cobertura real (Go) e roda o Hygiene Gate |
| `mya workflow` | Mantém estado em `.mya/workflows/`, hashes SHA-256 de artefatos e aprovações humanas |
| `mya sandbox` | Gerencia `git worktree` isoladas por Bolt (`create`, `list`, `clean`) |
| `mya context` | Hook `SessionStart`: injeta `PROJECT_CONTEXT.md`, estado Git e workflows ativos |
| `mya validate-interface-contract` | Valida os 5 pilares do contrato de interface |
| `mya install` / `init` / `verify` | Instalação multi-runtime (`codex`/`agy`), bootstrap de `.mya.json` e verificação local |
| `mya trace` / `metrics` / `version` | Inspeciona logs de `MYA_DEV_MODE=1`, telemetria local e versão |

---

## Escopo e limitações conhecidas

- **Não substitui bons testes nem revisão de domínio:** o `mya` aplica invariantes estruturais e operacionais verificáveis por exit code; a qualidade das asserções continua dependendo da sua suíte e dos critérios definidos em Inception.
- **Interceptação no Codex CLI:** nas versões atuais do Codex CLI, o hook `PreToolUse` dispara em chamadas de shell (`Bash`), mas ainda não intercepta `apply_patch` nativo antes da escrita em disco. Nesse runtime, `--golden-rule` bloqueia o avanço na próxima chamada de shell (ex.: `go test`) e no `mya gate`.
- **Cobertura automática:** a extração automática de cobertura (`--go-test-packages` / `--go-cover-packages`) suporta apenas projetos Go; outras stacks usam guardrails, worktrees, skills e `--test-cmd` sem extração automática de cobertura.
- **Testes E2E live:** `make e2e-live` executa `codex` e `agy` reais usando as sessões autenticadas da máquina e é manual/opcional (não integra `make test` nem o CI).

## Documentação adicional

- [docs/workflow.md](docs/workflow.md) — Instalação via clone, workflow local (`mya workflow`), gate de cobertura Go, testes E2E live e superfície do plugin.
- [docs/testing/live-cli-plan-usage.md](docs/testing/live-cli-plan-usage.md) — Escopo, isolamento de credenciais e limites de uso dos testes E2E live.
