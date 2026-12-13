---
name: git-workflow
description: Higiene de branches semânticas, commits padronizados (Conventional Commits) e integração segura via worktree/PR.
---

# Git Workflow & Conventional Commits

## 1. Branches & Worktrees
- Prefira isolamento via `aidd sandbox create <task-id>` ou branches semânticas:
  - `feature/<nome-curto>`
  - `fix/<nome-curto>`
  - `refactor/<nome-curto>`
- Nunca dê push direto em `main` ou `master` (bloqueado pelo `aidd guard`).

## 2. Conventional Commits (Inglês)
Formato: `<type>(<scope>): <imperative description>`
- `feat`: nova funcionalidade
- `fix`: correção de bug
- `refactor`: melhoria interna sem mudar comportamento externo
- `test`: adição ou ajuste de testes
- `chore`: build, CI ou manutenção
- `docs`: documentação

## 3. Pré-Commit Determinístico
Antes de comitar ou abrir PR, garanta:
```bash
aidd guard --golden-rule --base main --protected "internal/**/*_test.go"
go test -race -cover ./...
```
