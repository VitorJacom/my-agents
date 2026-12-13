# Engineering Harness Rules (`AGENTS.md`)

Este repositório segue uma separação estrita entre **camada semântica (prompts)** e **camada determinística (binário `aidd`)**. O prompt define o fluxo cognitivo; o harness impõe as invariantes mecanicamente via exit code.

## Fluxo Cognitivo Obrigatório
1. **Entender & Especificar**: Antes de escrever código de produção, defina o `## Interface Contract` (Signatures, Types & Interfaces, Inputs, Outputs, Errors) e valide com `aidd validate-interface-contract`.
2. **Isolar**: Trabalhe sempre em branch/worktree isolada. Nunca dê push direto na `main`.
3. **Implementar & Testar**: Escreva código de produção e testes cobrindo **Happy Path** e **Edge Cases / Failure Modes**. Nunca modifique ou remova testes protegidos pela Golden Rule.
4. **Validar no Gate**: Execute `aidd contract-integration-gate` (ou a suíte de testes da stack do projeto). Se o harness retornar `FAIL`, leia o diagnóstico curto, corrija o código e re-execute até obter `PASS`.

## Idioma & Convenções
- **Comunicação com o usuário**: Português (`pt-BR`), concisa e objetiva.
- **Código, testes, comentários, commits e PRs**: Inglês, seguindo Conventional Commits (`feat`, `fix`, `refactor`, `test`, `chore`, `docs`).

## Limites de Escopo
- **Grounding**: Não invente dependências fora do manifesto do projeto nem estruturas fora de `PROJECT_CONTEXT.md`.
- **Neutralidade de Domínio**: Regras de domínio específico (frameworks, stacks ou verticais particulares) não pertencem ao núcleo deste harness.
- **Anti-Emulação**: Quando um fluxo exigir papéis distintos (`planner`, `system-architect`, `coder`, `qa-engineer`, `gatekeeper`), delegue via subagentes em vez de simular papéis em uma única resposta.
