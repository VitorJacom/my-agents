---
name: pr
description: Checklist técnico objetivo e auditoria determinística para revisão e abertura de Pull Requests, agnóstico de GitHub Projects ou taxonomia pessoal.
---

# Pull Request Review & Delivery

## 1. Inspeção de Integridade (Obrigatória)
Antes de aprovar ou abrir um PR, execute os gates locais:
```bash
aidd guard --golden-rule --base main --protected "internal/**/*_test.go"
go vet ./...
go test -race -cover ./...
```

## 2. Auditoria Técnica do Diff
Revise o diff (`git diff main...HEAD`) verificando:
- **Segurança**: ausência de segredos, injection, path traversal ou comandos sem timeout.
- **Contratos & Design**: aderência às interfaces públicas, baixo acoplamento, tratamento explícito de erros.
- **Testabilidade**: presença real de *Happy Path* e *Edge Cases / Failure Modes* (sem testes tautológicos).
- **Sincronização de Documentação**: verificar se novos subcomandos CLI, flags públicas, variáveis de ambiente ou pacotes/diretórios estão refletidos em `PROJECT_CONTEXT.md` e/ou `README.md`.

## 3. Formato da Entrega / Revisão
- **Veredito**: `APPROVE` ou `REQUEST CHANGES`.
- **Achados** (se houver): arquivo, linha, risco concreto e correção sugerida.
- **Evidências**: saída real dos comandos executados (testes, cobertura e `git status --short`).
- Se encerrar uma issue, inclua `Fixes #<id>` em texto puro (sem crases).
