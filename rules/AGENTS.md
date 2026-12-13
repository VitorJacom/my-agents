# Engineering Harness Rules (`AGENTS.md`)

Separação estrita entre **camada semântica (prompts)** e **camada determinística (`aidd`)**: o prompt define o fluxo cognitivo; o harness impõe invariantes via exit code.

## Fluxo Cognitivo Obrigatório
> **Proporcionalidade**: O ciclo completo (`## Interface Contract` + worktree + gate) é obrigatório para **features, integrações e refatorações não triviais**. Perguntas puras, exploração somente-leitura e correções triviais (1–2 linhas) dispensam cerimônia completa.

1. **Entender & Especificar**: Defina o `## Interface Contract` (Signatures, Types & Interfaces, Inputs, Outputs, Errors) e valide com `aidd validate-interface-contract`.
2. **Isolar**: Trabalhe em branch/worktree isolada. Nunca dê push direto na `main`.
3. **Implementar & Testar**: Cubra **Happy Path** e **Edge Cases / Failure Modes**. Nunca altere ou remova testes protegidos pela Golden Rule.
4. **Validar no Gate**: Execute `aidd contract-integration-gate` (ou a suíte da stack). Em `FAIL`, leia o diagnóstico, corrija e re-execute até `PASS`.

## Idioma & Convenções
- **Usuário**: Português (`pt-BR`), conciso e objetivo.
- **Código, testes, comentários, commits e PRs**: Inglês, Conventional Commits (`feat`, `fix`, `refactor`, `test`, `chore`, `docs`).

## Limites de Escopo
- **Grounding**: Não invente dependências fora do manifesto nem estruturas fora de `PROJECT_CONTEXT.md`.
- **Neutralidade de Domínio**: Regras específicas de frameworks, stacks ou verticais não pertencem ao núcleo do harness.
- **Anti-Emulação**: Em fluxos multi-papel (`planner`, `system-architect`, `coder`, `qa-engineer`, `gatekeeper`), delegue via subagentes em vez de simular papéis em uma única resposta.
