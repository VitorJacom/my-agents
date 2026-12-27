---
name: review-change
description: Revisa um diff local contra objetivo, contrato e evidências em contexto independente e prepara uma entrega local sem abrir PR ou integrar código automaticamente.
---

# Review Change

Use depois da implementação e dos checks, ou quando o usuário pedir revisão de um diff. Em workflow ativo, execute como `reviewer` em contexto separado; fora dele, mantenha a revisão read-only.

## Revisão

Antes de delegar, entregue estado Git, diff, alvos, eventuais `target_amendments`, checks e contexto relacionado. Limite o handoff a diff relevante e resumos; não despeje arquivos completos sem relação. Use sessão read-only sem elevação nem conectores com efeitos externos. No Codex, confira isso na sessão pai. Se isolamento faltar, registre e use sessão separada de leitura. Se faltar evidência, solicite o trecho e indique a lacuna.

1. Leia a intenção aprovada, critérios de aceite, casos de borda, arquitetura e plano de teste. Inspecione o estado Git e o diff completo da unidade revisada.
2. Confira comportamento, erros, segurança, compatibilidade, limites do Bolt, arquivos tocados, aderência aos critérios e quaisquer `target_amendments` realizados em voo (caminhos adicionados e justificativas), relatando-os junto ao diff e às evidências verificadas de gate. Procure casos ausentes e regressões concretas; não faça comentário de estilo sem risco prático.
3. Confira os resultados reais de testes e gates. Separe observação de código, claim de agente e evidência verificada pelo harness. Um parecer do reviewer nunca substitui um gate determinístico nem a decisão humana.
4. Não edite arquivos durante revisão. Para cada finding, informe severidade, caminho/linha, cenário de reprodução, impacto e correção sugerida. Se não houver achados, registre o que foi revisado, checks observados e limitações.
5. No workflow, reporte `stage`, `outcome` e um novo `context_id` ao engine. Findings retornam ao implementer em contexto separado. Sem findings, apresente o Bolt ao usuário para aprovação humana.
6. Na conclusão local, entregue resumo do diff, checks e próximos passos. Não crie PR, issue, branch remota, merge, publicação ou deploy. Essas ações exigem pedido e autorização próprios do usuário.
