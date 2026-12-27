---
name: specify-change
description: Entrevista o usuário e transforma uma mudança ambígua em requisitos, cenários, desenho proporcional, plano de teste e Bolts revisáveis, sem implementar código.
---

# Specify Change

Use antes de construir uma feature, integração, refatoração não trivial ou bug cujo comportamento esperado ainda precisa ser decidido. Também pode ser usada para preparar um plano somente; nesse caso, entregue a especificação e espere o usuário decidir se quer iniciar a implementação.

## Processo

Ao delegar a `researcher`, `software-architect` ou `planner`, forneça os arquivos, trechos de histórico, decisões e evidências relevantes no contrato. Use uma sessão de leitura com política de aprovação que impeça elevação e conectores sem efeitos externos. No Codex, confira essas condições na sessão pai. Se o isolamento estiver indisponível, registre a limitação e use uma sessão separada de leitura. Forneça pelo contexto os trechos que o agente não conseguir consultar.

1. Leia `PROJECT_CONTEXT.md`, examine os módulos e contratos relevantes, estado Git e workflows existentes. Use `researcher` para mapear fatos locais ou consultar documentação quando houver incerteza externa. Use `software-architect` para decisões estruturais e `planner` para decomposição; mantenha as perguntas e a síntese no contexto do orquestrador.
2. Descreva o resultado em linguagem do usuário. Pergunte sobre situação, comportamento esperado, limites, casos de erro e trade-offs que o repositório não resolve. Para alternativas, compare pelo uso real e restrições, em vez de presumir uma opção.
3. Registre defaults e premissas aceitas. Se a decisão mudar segurança, compatibilidade, dados ou custo de reversão, mantenha a pergunta aberta até o usuário decidir.
4. Escreva um pacote de especificação proporcional, com estes cinco conteúdos em toda mudança:
   - **Requisitos:** comportamento observável e escopo.
   - **Casos de borda:** entradas vazias/inválidas, falhas e condições relevantes.
   - **Arquitetura:** fronteiras, contratos, tipos, erros e impactos nos módulos existentes.
   - **Plano de teste:** critérios verificáveis, comandos necessários e resultados esperados.
   - **Plano de Bolts:** fatias verticais pequenas, dependências, arquivos-alvo e Definition of Done.
5. Formule critérios como comportamentos `Given / When / Then` quando ajudarem a esclarecer o domínio. Aplique DDD aos conceitos e invariantes de negócio quando existirem; não invente entidades para mudanças triviais. Valide `## Interface Contract` com `{CLI} validate-interface-contract <arquivo>` quando o harness do projeto o exigir.
6. Use um Bolt para `quick`. Para `feature` ou `deep`, divida por dependência e fronteiras de arquivos; paralelismo só é opção quando os contratos não se sobrepõem. Cada Bolt declara objetivo, critérios, bordas, arquivos-alvo (`target_files`), evidência de teste e pronto. Em `target_files`, use tanto caminhos explícitos quanto prefixos de diretório (`dir/`, `dir/**`) para reduzir atrito durante Construction preservando a proteção de caminhos reservados.
7. Com um workflow ativo, grave um arquivo por chave (`requirements`, `edge_cases`, `architecture`, `test_plan`, `bolt_plan`) em `.mya/workflows/<workflow-id>/artifacts/` e inclua cada par `key`/`path` no report. O engine calcula e vincula os fingerprints; omita-os. O report da especificação também inclui os Bolts com `id`, `goal`, `acceptance_criteria`, `edge_cases`, `target_files`, `test_evidence` e `definition_of_done`.
8. Apresente o pacote ao usuário com decisões abertas, premissas, riscos, Bolts e checks. Aguarde aprovação explícita do gate Inception antes de qualquer Construction. A skill não edita código de produção nem despacha o implementer.

## Saída

Retorne um resumo curto, caminhos dos artefatos, critérios aceitos, casos ainda sem resposta, divisão dos Bolts e o gate pendente. Se o usuário pediu apenas planejamento, pare após apresentar o pacote; não avance fases automaticamente.
