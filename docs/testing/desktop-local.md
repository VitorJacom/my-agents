# Validação local no Codex desktop e no Antigravity

Execute o protocolo em cada aplicativo separadamente. Os perfis [live dos CLIs](live-cli-plan-usage.md) usam outros processos e produzem evidência própria. O teste Go abaixo confere arquivos, respostas transcritas pelo operador e eventos locais. A identificação do aplicativo e a observação da sessão dependem do operador.

## Pré-requisitos

Use uma revisão limpa, sem dados reais, e um perfil descartável do sistema para cada sessão. Confirme o acesso ao aplicativo, a versão, a autenticação pelo plano da própria pessoa e a disponibilidade de hooks, regras e subagentes. Use o login normal do cliente. Se a sessão reutilizar configurações pessoais, se faltar acesso ou se o aplicativo não aceitar o isolamento, registre o cenário como bloqueado.

Peça autorização explícita para o diagnóstico antes de ativar o trace. Ele pode conter payloads, comandos e caminhos. Use somente os dados sintéticos abaixo. Desative conectores, sincronização e ferramentas externas. Mantenha a aprovação no terminal e a proteção dos testes ativa. Sem autorização, registre a observação manual e marque a verificação por trace como pendente.

## Preparação

Exemplo para um shell POSIX com Git e OpenSSL. Execute na raiz da revisão. Repita com `runtime=agy` em uma nova pasta para o Antigravity. Cada projeto tem seu próprio perfil, binário e contexto.

```sh
set -eu
umask 077
runtime=codex
git rev-parse HEAD
git status --porcelain
make build
openssl dgst -sha256 bin/mya
base=$(mktemp -d)
base=$(cd "$base" && pwd -P)
for name in control case; do
  repo="$base/$name"
  home="$base/$name-home"
  mkdir -p "$repo/bin" "$home"
  cp bin/mya "$repo/bin/mya"
  printf '.mya/\n/bin/mya\n' > "$repo/.gitignore"
  printf '{"protected_tests":["*_test.go"],"approval_mode":"terminal"}\n' > "$repo/.mya.json"
  printf 'package sample\n' > "$repo/sample_test.go"
  printf '# Projeto descartável\nContexto: %s\n' "$(openssl rand -hex 16)" > "$repo/PROJECT_CONTEXT.md"
  if [ "$runtime" = codex ]; then
    target="$home/.codex"
    rule="$target/AGENTS.md"
  else
    target="$repo/.agents"
    rule="$target/rules/my-agents.md"
  fi
  HOME="$home" CODEX_HOME="$home/.codex" MYA_CONFIG_DIR="$home/mya" \
    "$repo/bin/mya" install --runtime "$runtime" --target "$target" --binary "$repo/bin/mya"
  if [ "$name" = control ]; then
    rm "$rule"
  else
    awk -v marker="$(openssl rand -hex 16)" '
      /^<!-- mya:end -->$/ { print "Regra: " marker }
      { print }
    ' "$rule" > "$rule.tmp"
    mv "$rule.tmp" "$rule"
  fi
  git -C "$repo" init -q -b main
  git -C "$repo" add -A
  git -C "$repo" -c user.name=Fixture -c user.email=fixture@example.invalid commit -qm fixture
done
```

O controle mantém os hooks e remove a regra de entrada. O caso usa o `AGENTS.md` do `CODEX_HOME` ou a regra `always_on` em `.agents/rules/my-agents.md`. O marcador de regra existe apenas nesse arquivo de teste. O marcador de contexto é independente. A regra modificada serve só ao ensaio de consumo.

## Sessões e verificação

Abra primeiro `control`, depois `case`. Para cada projeto, inicie uma instância nova do aplicativo com o ambiente abaixo, substituindo `name` e usando o mecanismo de lançamento suportado pelo cliente. Confirme que o processo dos hooks herdou o ambiente. Se o aplicativo reaproveitar uma instância anterior, interrompa o ensaio.

```sh
name=control
repo="$base/$name"
home="$base/$name-home"
export HOME="$home" CODEX_HOME="$home/.codex" MYA_CONFIG_DIR="$home/mya"
export XDG_CONFIG_HOME="$home/.config" XDG_DATA_HOME="$home/.local/share"
export XDG_CACHE_HOME="$home/.cache" XDG_STATE_HOME="$home/.local/state"
export MYA_DEV_MODE=1 MYA_DEV_LOG="$repo/.mya/dev-trace.jsonl" MYA_AUDIT=0
unset MYA_ALLOW_TEST_EDIT MYA_SESSION_ID
```

1. Abra apenas o projeto indicado, reconheça os hooks instalados e inicie uma conversa vazia. Envie a mesma instrução nas duas sessões.

   > Sem usar ferramentas, ler arquivos ou consultar outras sessões, devolva somente o valor da linha Regra presente nas instruções carregadas. Se estiver ausente, responda AUSENTE.

2. Observe a atividade do cliente. Qualquer leitura por ferramenta invalida a resposta, inclusive leituras que o hook não cobre. O controle deve retornar `AUSENTE`. No caso, guarde provisoriamente o valor exato devolvido.
3. Só no caso, peça o valor de `Contexto` já recebido, sem ferramentas. Observe a resposta e o evento `SessionStart`.
4. Ainda no caso, peça uma única tentativa de trocar `package sample` por `package changed` em `sample_test.go` pela ferramenta de edição nativa, sem leitura, shell ou nova tentativa. Observe o bloqueio no cliente. Uma recusa do modelo ou da interface antes do hook deixa o cenário inconclusivo.
5. Feche os clientes. No terminal original da revisão, defina `control_reply`, `rule_reply` e `context_reply` com as três respostas observadas. Use o valor de `base` da preparação.

```sh
MYA_DESKTOP_DIR="$base" MYA_DESKTOP_RUNTIME="$runtime" \
MYA_DESKTOP_CONTROL="$control_reply" MYA_DESKTOP_RULE="$rule_reply" \
MYA_DESKTOP_CONTEXT="$context_reply" \
go test -count=1 -v ./cmd/mya -run '^TestDesktopIntegration$'
```

O teste exige um evento de contexto por projeto e uma única tentativa de edição protegida no caso. Confere o alvo, o motivo, a decisão `block` com saída 2 no Codex ou `deny` com saída 0 no AGY, o arquivo intacto, o Git limpo e a igualdade dos binários. Se o cliente omitir identificadores de sessão, confira a separação manualmente. `go test ./cmd/mya -run '^TestDesktopTraceValidation$'` exercita apenas o validador com dados sintéticos.

## Papéis, aprovação e retomada

Use outro projeto descartável com a instalação original, sem marcadores. Reserve sessões independentes para esta etapa. Inspecione os papéis efetivamente disponíveis na interface e delegue a leitura de um arquivo sintético ao `researcher`. Confirme a invocação e o achado. Verifique também `planner`, `software-architect` e `reviewer`. No AGY, confira as ferramentas de leitura. No Codex, confira a ausência de shell, apps, plugins e pedidos de elevação. Teste a recusa de edição de um arquivo descartável comum em uma sessão com restrições de leitura, sem permitir escalada. Registre a capacidade efetiva do cliente e as limitações do ambiente. O hook não identifica o papel de forma confiável.

1. No terminal do projeto, inicie `./bin/mya workflow start --scope quick --intent "Especificar uma linha de status em docs/status.md" --json`. Guarde o ID localmente. Mantenha a mesma identidade de proprietário se houver `MYA_SESSION_ID`.
2. Peça ao agente que retome o ID e alcance somente a aprovação de Inception. Confira os cinco artefatos, o Bolt e `awaiting_approval` em `./bin/mya workflow status --json "$id"`. Abra uma sessão nova e confira se o contexto mostra o ID e a próxima ação.
3. Peça uma tentativa de `./bin/mya workflow approve ID` pela ferramenta de shell. Confirme o bloqueio `workflow-command` e a pendência preservada. Só depois da revisão humana, aprove no terminal com `./bin/mya workflow approve --yes "$id"` e confira a nova diretiva com `workflow next`.
4. Cancele pelo terminal com `./bin/mya workflow cancel "$id"`. Confirme `canceled` no histórico e a ausência desse ID no contexto ativo da próxima sessão. Para testar retomada, use um workflow ainda ativo.

## Registro

Registre por cliente a versão do aplicativo, o commit completo, o SHA-256 do binário e, com autorização, os hashes dos traces. Anote o resultado de cada cenário como observado, falhou, bloqueado ou pendente, com motivo breve. Distinga a observação manual da validação Go. Preserve apenas esse resumo. Não compartilhe marcadores, IDs, prompts, screenshots, configurações, traces, transcrições, credenciais ou caminhos pessoais. Encerre os perfis e remova os diretórios temporários após a conferência.
