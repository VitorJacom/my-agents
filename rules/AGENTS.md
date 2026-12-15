# Engineering Harness Rules (`AGENTS.md`)

Separação estrita entre **camada semântica (prompts)** e **camada determinística (`aidd`)**: o prompt define o fluxo cognitivo; o harness impõe invariantes via exit code.

## Fluxo de trabalho
Use `orchestrate-development` para mudanças não triviais. O orquestrador mantém a intenção e o estado; papéis especialistas executam tarefas pequenas em contextos separados. Perguntas, exploração somente leitura e correções triviais podem ser respondidas diretamente.

1. Entenda o pedido e o repositório. Pergunte ao desenvolvedor apenas sobre ambiguidades materiais.
2. Especifique comportamento, casos de borda, arquitetura proporcional, testes e Bolts antes de Construction. Aguarde a decisão humana nos gates.
3. Isole cada Bolt em sua worktree e delegue implementação, qualidade e revisão em contextos separados.
4. Use `aidd` para aplicar limites de escrita e avaliar evidências determinísticas. Resultado relatado por agente não equivale a gate aprovado.

## Idioma & Convenções
- **Usuário**: Português (`pt-BR`), conciso e objetivo.
- **Código, testes, comentários, commits e PRs**: Inglês, Conventional Commits (`feat`, `fix`, `refactor`, `test`, `chore`, `docs`).

## Limites de Escopo
- **Grounding**: Não invente dependências fora do manifesto nem estruturas fora de `PROJECT_CONTEXT.md`.
- **Neutralidade de Domínio**: Regras específicas de frameworks, stacks ou verticais não pertencem ao núcleo do harness.
- **Papéis**: delegue a `researcher`, `software-architect`, `planner`, `implementer`, `quality-engineer` e `reviewer` quando o runtime oferecer contextos isolados.
