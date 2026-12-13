---
name: harness-loop
description: Ciclo determinístico fechado do harness AIDD — isolar em worktree, implementar contra contrato, rodar gates (guard + contract + integration gate), auto-corrigir até PASS e limpar sandbox.
---

# Harness Loop (Ciclo Determinístico Fechado)

Acione esta skill ao executar qualquer tarefa de engenharia sob o harness `aidd`.

## Ciclo em 5 Passos

1. **Isolar ambiente (`aidd sandbox`)**
   ```bash
   aidd sandbox create <task-id> --base main
   ```
   Execute todas as edições exclusivamente dentro da worktree retornada (`.worktrees/<task-id>`).

2. **Validar contrato antes de codar (`aidd validate-interface-contract`)**
   ```bash
   aidd validate-interface-contract <plano.md>
   ```
   Não avance para implementação se o contrato falhar.

3. **Implementar e testar na worktree**
   - Cubra *Happy Path* e *Edge Cases / Failure Modes*.
   - Nunca modifique ou remova testes protegidos pela Golden Rule.

4. **Rodar os gates determinísticos e auto-corrigir até `PASS`**
   ```bash
   aidd guard --golden-rule --repo .worktrees/<task-id> --base main
   aidd contract-integration-gate --base-ref main --test-cmd "<comando-de-teste-da-stack>" --min-coverage 85
   ```
   Os padrões de testes protegidos pela Golden Rule podem ser customizados por projeto via `.aidd.json`. Se retornar `FAIL`, leia o diagnóstico no `stderr`, corrija o código e repita o passo 4 até exit code `0`.

5. **Integrar e limpar sandbox**
   Após merge/commit aprovado, limpe a worktree:
   ```bash
   aidd sandbox clean <task-id> --delete-branch
   ```
