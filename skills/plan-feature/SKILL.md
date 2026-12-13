---
name: plan-feature
description: Quebra requisitos em contratos de interface congelados e Execution Waves paralelas com fronteiras disjuntas de arquivos, sem acoplamento a boards pessoais.
---

# Plan Feature (Requisitos ➔ Contrato ➔ Execution Waves)

Acione esta skill antes de implementar uma nova funcionalidade ou refatoração não-trivial.

## Protocolo

1. **Clareza de Escopo**
   - Leia `PROJECT_CONTEXT.md` e os módulos existentes impactados.
   - Se houver ambiguidade crítica de requisito, alinhe com o usuário antes de congelar o contrato.

2. **Congelar o Contrato (`## Interface Contract`)**
   Documente obrigatoriamente os 5 pilares:
   - `Signatures`
   - `Types & Interfaces`
   - `Inputs`
   - `Outputs`
   - `Errors`

3. **Definir Execution Waves Paralelas**
   - Quebre a entrega em sub-tasks atômicas com `Target Files` disjuntos.
   - Mudanças estruturais (adição/remoção de pacotes ou diretórios de topo), novos subcomandos CLI, flags públicas ou variáveis de ambiente devem incluir `PROJECT_CONTEXT.md` e/ou `README.md` em `target_files` do `task_contract.json` (ou `doc_exempt: true` quando justificado) para garantir aprovação no Doc Drift Guard (`DOC_DRIFT`).
   - Indique o comando de isolamento para cada sub-task: `aidd sandbox create <task-id>`.
   - Liste cenários de teste explícitos (*Happy Path* e *Edge Cases / Failure Modes*).

4. **Validar no Harness**
   ```bash
   aidd validate-interface-contract <plano.md>
   ```
   O plano só está pronto para implementação após exit code `0` e aprovação do usuário.
