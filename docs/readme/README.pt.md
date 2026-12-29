<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo-dark.svg">
    <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo.svg" width="240" alt="deja-vu">
  </picture>
</p>

<p align="center"><b>Memória local instantânea para Claude Code, Codex, Cursor, OpenCode, Gemini CLI (+52 outros) — lê os logs de sessão que já estão no seu disco.</b><br>
Transição entre agentes &middot; sincronização SSH criptografada entre máquinas &middot; <b>0</b> chamadas de LLM, <b>$0</b> custo de API &middot; índice invertido local &middot; binário Go único.</p>

<!-- lang-switcher:start -->
<p align="center"><a href="../../README.md">English</a> | <a href="README.zh.md">简体中文</a> | <a href="README.zh-TW.md">繁體中文</a> | <a href="README.ja.md">日本語</a> | <a href="README.ko.md">한국어</a> | <a href="README.es.md">Español</a> | Português | <a href="README.fr.md">Français</a> | <a href="README.de.md">Deutsch</a> | <a href="README.ru.md">Русский</a> | <a href="README.tr.md">Türkçe</a> | <a href="README.hi.md">हिन्दी</a></p>
<!-- lang-switcher:end -->

<!-- badges:start -->
<p align="center">
  <a href="https://trendshift.io/repositories/83640" target="_blank"><img src="https://trendshift.io/api/badge/trendshift/repositories/83640/daily?language=Go" alt="vshulcz/deja-vu — #1 Go Repository Of The Day on Trendshift" width="250" height="55"></a>
</p>

<p align="center">
  <a href="https://github.com/vshulcz/deja-vu/actions/workflows/ci.yml"><img src="https://github.com/vshulcz/deja-vu/actions/workflows/ci.yml/badge.svg?branch=main&event=push" alt="CI"></a>
  <a href="https://app.codecov.io/gh/vshulcz/deja-vu"><img src="https://codecov.io/gh/vshulcz/deja-vu/graph/badge.svg?branch=main" alt="Coverage"></a>
  <a href="https://goreportcard.com/report/github.com/vshulcz/deja-vu"><img src="https://goreportcard.com/badge/github.com/vshulcz/deja-vu" alt="Go Report Card"></a>
  <a href="https://github.com/vshulcz/deja-vu/releases"><img src="https://img.shields.io/github/v/release/vshulcz/deja-vu" alt="Release"></a>
  <a href="../../LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="MIT License"></a>
  &middot;
  <a href="https://vshulcz.github.io/deja-vu/">Site</a> &middot; <a href="https://vshulcz.github.io/deja-vu/view/">Demo ao vivo</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/getting-started.html">Docs</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/benchmarks.html">Benchmarks</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/compare.html">Comparação</a> &middot; <a href="../ARCHITECTURE.md">Arquitetura</a>
</p>
<!-- badges:end -->

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif" width="720" alt="deja-vu respondendo a uma pergunta a partir do histórico de sessões"></p>

<!-- install-hero:start -->
```sh
brew install deja-vu && deja install --auto
npx @vshulcz/deja-vu install --auto                # instalar e conectar agentes detectados (~10 s)
sh -c 'installer=$(curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh) && sh -c "$installer" install.sh --install-auto'
```

<sub>Também via Homebrew, Scoop/winget e plugins nativos para Claude Code, Codex, Gemini CLI e opencode — veja <a href="#install">Instalação</a>.</sub>
<!-- install-hero:end -->

```sh
$ deja "jwt refresh token"             # busca lexical e estrutural em 57 agentes de programação
$ deja handoff --to codex              # transferir objetivo, decisões e trabalho pendente entre agentes
$ deja sync ssh devbox                 # sincroniza sessões e memórias criptografadas via SSH
$ deja restore internal/auth/jwt.go    # recuperar edições sobrescritas antes de git commit
$ deja blame internal/auth/jwt.go:42   # rastrear qual sessão de agente escreveu ou substituiu uma linha
```

## Visão geral

Agentes de programação já gravam transcrições localmente em JSONL e SQLite (`~/.claude`, `~/.codex`, Cursor `state.vscdb`, OpenCode, Gemini CLI, Hermes e todos os demais clientes suportados). O `deja` indexa essas transcrições no local em um índice invertido append-only em `~/.cache/deja` e expõe a memória via TUI no terminal, CLI, servidor MCP e hooks de ciclo de vida.

- **Retroativo desde o primeiro dia.** Transcrições anteriores de todos os [57 agentes](#supported-harnesses) ficam pesquisáveis imediatamente, sem daemon de captura em segundo plano nem chaves de API.
- **Sobrevive ao `/compact` e a reinícios de contexto.** Extrai trabalho ativo, decisões tomadas, arquivos alterados e comandos de verificação antes da compactação e injeta um pacote limitado de recuperação no próximo turno ([detalhes](../compaction.md)).
- **Transição entre agentes (`deja handoff`).** Transfere objetivo, regras duráveis, arquivos modificados, validações aprovadas e trabalho em aberto de um agente para outro.
- **Sincronização SSH criptografada entre máquinas (`deja sync ssh`).** Troca deltas de sessões criptografados, memórias fixadas e tombstones entre máquinas locais e devboxes remotos.
- **Recuperação de código e atribuição (`deja restore`, `deja blame`).** Indexa blocos de edição registrados, arquivos abertos e comandos com código de saída para restaurar edições não commitadas sobrescritas e associar commits ou linhas às sessões de origem.
- **Ciclo de vida de decisões e aviso de defasagem.** `deja remember ... --tag rejected` sinaliza abordagens descartadas em buscas futuras; a busca alerta quando arquivos referenciados mudaram após a sessão.
- **Memória de equipe isolada em Git.** `deja team init` e `deja team sync` compartilham cards redigidos com `summary + body` (`decision`, `gotcha`, `fix`, `topic`, `handoff`) em um repositório Git separado com arquivos fragmentados por usuário e detecção de defasagem por blob de arquivo ([detalhes](#team-memory)).
- **Indexação incremental e redação.** `records.bin` append-only, camadas de buckets de tokens e `manifest.gob` com marca d'água mantêm verificações repetidas em ~50 ms e o índice em ~4% de armazenamentos multi-GB; segredos conhecidos são mascarados ao indexar ([arquitetura](../ARCHITECTURE.md), [privacidade](#privacy)).

<!-- compare:start -->
### Como se compara

<p align="center">
  <a href="https://vshulcz.github.io/deja-vu/guide/day-zero.html">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison-dark.png">
      <source media="(prefers-color-scheme: light)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png">
      <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png" alt="Day-zero recall, cold index build time, MCP schema overhead, and repeat-task token spend across coding-agent memory tools" width="100%">
    </picture>
  </a>
</p>

| Ferramenta | Histórico existente (dia zero) | Requer LLM / chave | Custo MCP / turno | Indexar 19,195 sessões | Pegada em execução |
| --- | --- | --- | --- | --- | --- |
| **deja-vu** | **Sim** — 57 agentes (`36/100` hit@5) | **Não** (`$0`) | **477 tokens** (1 ferramenta) | **13.6 s** (`97 ms` p50) | **18.6 MB** binário Go, sem daemon |
| [claude-mem](https://github.com/thedotmack/claude-mem) | Não — começa vazio (`0/100`) | Sim (observador com modelo) | 2,307 tokens (15 ferramentas) | — (apenas adiante) | Worker Bun + SQLite + Chroma |
| [MemPalace](https://github.com/MemPalace/mempalace) | Via `mine` (`20/100` hit@5) | Embeddings locais | 8,183 tokens (45 ferramentas) | ≈3 h (`2.6 s` p50) | 312 MB + modelo 168 MB + Chroma |
| [agentmemory](https://github.com/rohitg00/agentmemory) | Importação JSONL Claude (`34/100`) | Opcional (BM25 sem chave) | 745 tokens (7 ferramentas) | 95 s (`145 ms` p50) | 689 MB npm + 28 MB motor, 4 portas |
| [Mem0](https://github.com/mem0ai/mem0) | Não — grava apenas adiante | Sim (`gpt-5-mini` / API) | Hosted / Docker / SDK | — (apenas adiante) | API em nuvem ou servidor Docker |

<sub>Cada driver, corpus e contador de tokens de `tools/list` (`tiktoken o200k_base`) está neste repo — [benchmark dia zero](https://vshulcz.github.io/deja-vu/guide/day-zero.html) &middot; [comparação completa](https://vshulcz.github.io/deja-vu/guide/compare.html) &middot; [LongMemEval e LoCoMo](https://vshulcz.github.io/deja-vu/guide/benchmarks.html).</sub>
<!-- compare:end -->

## Busca interativa

Rodar `deja` sem argumentos abre a busca no terminal destacando primeiro as sessões com alterações pendentes de commit (`deja orient` resume projetos ativos, comandos recentes e notas pessoais ou da equipe consolidadas).

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/tui.gif" width="720" alt="Busca interativa no terminal e transição entre agentes"></p>

- **Navegar:** `↑↓` seleciona sessão, `↵` abre no trecho encontrado, `/` busca dentro da transcrição, `]` / `[` salta entre turnos, `^s` alterna relevância/data (`deja search --sort date`).
- **Filtrar:** prefixe por agente (`codex:`), período (`today`, `yesterday`, `week`, `month`) ou projeto (`in:<projeto>`).
- **Agir:** `r` retoma no cliente nativo; `o` transfere para outro agente; `tab` alterna entre projeto atual, todos os projetos e **Deleted** (transcrições mantidas no índice após exclusão na origem; `R` restaura, `D` apaga, `?` exibe atalhos).

<a id="install"></a>

## Instalação

`install.sh` instala o binário em `~/.local/bin`; `deja install --auto` conecta busca MCP e hooks nos agentes detectados e cria o índice inicial (~10 s).

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/banner.png" width="700" alt="Resumo da primeira indexação e consulta de exemplo"></p>

<details>
<summary><b>Gerenciadores de pacotes, Windows (Scoop / winget), plugins nativos e uso só do binário</b></summary>

Outras formas de instalação: `brew install deja-vu`, `mise use -g aqua:vshulcz/deja-vu`, `nix run github:numtide/llm-agents.nix#deja-vu`, `go install github.com/vshulcz/deja-vu/cmd/deja@latest`, ou execute `npx @vshulcz/deja-vu "consulta"` sem instalar. Clientes MCP desktop podem abrir o pacote `.mcpb` assinado na [última versão](https://github.com/vshulcz/deja-vu/releases/latest).

Codex CLI, opencode, Claude Code, Gemini CLI, Qwen e OpenClaw também suportam marketplaces/registros nativos de plugins (além de [`cursor-plugin/`](../../cursor-plugin/) para Cursor e [`antigravity-plugin/`](../../antigravity-plugin/) para Antigravity; o Copilot CLI instala apenas a skill pelo bundle — rode `deja install copilot-auto` para ativar hooks e MCP):

```sh
claude plugin marketplace add vshulcz/deja-vu && claude plugin install deja-vu@deja-vu
codex plugin marketplace add https://github.com/vshulcz/deja-vu && codex plugin add deja-vu@deja-vu
gemini extensions install https://github.com/vshulcz/deja-vu
opencode plugin add opencode-deja
```

`install.sh` atende apenas macOS e Linux e encerra no Windows com `unsupported OS`. No Windows instale com Scoop ou winget, ou descompacte `deja-vu_<version>_windows_amd64.zip` da [última versão](https://github.com/vshulcz/deja-vu/releases/latest) no seu `PATH`:

```powershell
scoop install deja-vu
winget install vshulcz.deja-vu
```

O binário isolado executa indexação, busca, `show`, `ctx` e `blame` integralmente sem integração com clientes; rodar `deja install` para configurar MCP e hooks é opcional (`optional`). Sem configuração prévia, `deja doctor` aponta `config missing` ou `not-wired` para os alvos MCP detectados. `deja install` grava `~/.agents/skills/deja-search/SKILL.md` ([`skills/deja-search/SKILL.md`](../../skills/deja-search/SKILL.md)) para agentes que usam skills CLI em vez de MCP. `deja install --all` configura MCP sem hooks de início de sessão; veja o [guia de agentes](https://vshulcz.github.io/deja-vu/guide/agents.html).

</details>

<details>
<summary>Locais onde instruções do usuário são gravadas</summary>

`install` também grava orientações no nível de usuário para agentes detectados: Claude Code, Codex, opencode, Gemini CLI, Antigravity, Qwen, GigaCode CLI, Kimi Code, pi, Senpi, Copilot, VS Code Copilot Chat, Goose, OpenClaw, Hermes, Roo Code, omp, Amp, prime-agent, DeepSeek Harness, Continue, Crush, CodeBuddy Code, WorkBuddy, Zed, TRAE CLI, TRAE IDE, Muse Code, CodeWhale, ZCode e Junie recebem cada um seu arquivo de regras (ou sob `XDG_CONFIG_HOME`). Novas execuções atualizam apenas a skill ou o bloco marcado pelo deja, preservando instruções próprias. Passe `deja install --all --no-guidance` para pular; Grok Build, Devin CLI e Ante leem a skill compartilhada em `~/.agents/skills` (com `~/.grok/GROK.md` ao lado para o CLI comunitário de mesmo nome). O Cursor não possui arquivo global único de instruções, recebendo `~/.agents/skills` e carregando conforme relevância. Kilo Code, gajae-code, Kimchi, Command Code, Cherry Studio e Reasonix recebem skill, MiniMax Code vem empacotado no plugin e Kiro recebe skill e arquivo steering pelo alvo de instalação.

</details>

<a id="team-memory"></a>

## Memória da equipe

Para compartilhar decisões, armadilhas, correções, notas por tópico e transferências com a equipe sem poluir a árvore de trabalho do código, armazene cards em um repositório Git separado com JSONL fragmentado por usuário em `~/.local/share/deja/teams/`:

```text
$ deja team init --remote https://git.example.internal/acme/deja-team.git
$ deja remember "A repetição com jitter quebrou a idempotência porque o remetente reassina cada tentativa" --scope team --kind gotcha
$ deja team search idempotencia
4cd7e7bb9c [gotcha, verified] A repetição com jitter quebrou a idempotência porque o remetente reassina cada tentativa
$ deja team verify 4cd7e7bb9c
```

Tanto na gravação quanto na extração automática, segredos, `$HOME`, caminhos locais e IPs privados são redigidos (padrões de credenciais restantes são bloqueados), e o SHA do blob de arquivo sinaliza cards defasados após alterações no código. No GitHub Actions roda diretamente sem etapa prévia de instalação:

```yaml
- uses: vshulcz/deja-vu@main
  with:
    args: doctor --fail-on-secrets
```

<a id="privacy"></a>

## Privacidade

Indexação e busca rodam totalmente locais, sem inferência remota. Solicitações de rede só acontecem quando você executa explicitamente `deja update`, `deja sync ssh`, a checagem de versão do `deja doctor`, um endpoint configurado em `deja embed` ou a verificação diária de release (`DEJA_OFFLINE=1` ou `DEJA_NO_UPDATE_NOTICE=1` desativam).

Padrões conhecidos de credenciais (chaves de nuvem/provedores, tokens Bearer, JWTs, blocos PEM/PGP, credenciais em URLs, flags de senha em CLI, atribuições de alta entropia) são substituídos por `[redacted:<kind>]` na indexação, mantendo o texto ao redor pesquisável. `deja secrets [--scrub]` audita e opcionalmente limpa segredos nas transcrições originais (com backup). `deja forget` exclui sessões de reconstruções futuras; `~/.config/deja/exclude` filtra projetos ou clientes inteiros (`harness:opencode`). Veja o [modelo de segurança](../SECURITY-MODEL.md).

## CLI e MCP

```text
$ deja "jwt refresh token"
[claude] api        · Jul 8 · 8f31c0a9 — 2 matches
  login started failing after refresh token rotation; jwt kid mismatch in tests
  fixed by reloading jwks cache after rotateKey and adding a clock-skew test
[codex]  web        · Jul 1 · b77d91e2 — 1 match
  refresh token cookie needed SameSite=Lax in local callback flow
```

| Comando | O que faz |
| --- | --- |
| `deja <query>` | Busca AND multipalavra e frases exatas em todos os armazenamentos com fallback morfológico/aproximado (`code` acha `opencode`). Aceita `--sort date`, `--harness`, `--project`, `--since`, `--role`. |
| `deja` | Abre o seletor TUI interativo. |
| `deja orient` | Mostra comandos recentes, arquivos envolvidos e erros recorrentes. Use `--since 7d --json` para ver os últimos sete dias com referências às sessões. |
| `deja handoff` | Gera pacote estruturado e ponto de parada para a próxima sessão ou outro agente (`--to`, `--exec`, `--scope`, `--json`). |
| `deja blame <path\|rev\|range>` | Lista sessões ligadas ao arquivo, atribui linhas (`<path>:<line> --attribution --json`) ou mapeia commits e intervalos (`--scope`). |
| `deja review [rev\|range]` | Exibe sessões anteriores e notas pessoais ou da equipe consolidadas ligadas aos arquivos alterados no diff ou intervalo (`--scope`). |
| `deja how <what>` | Exibe comandos e flags observados anteriormente neste projeto ou máquina (`--all-projects`, `--scope`). |
| `deja fix <error>` | Exibe comandos bem-sucedidos registrados após a mesma mensagem de erro (`--scope`). |
| `deja doctor [--sources\|--secrets\|--json]` | Verifica armazenamentos, sessões apagadas, edições recuperáveis, segredos (`--fail-on-secrets`) e integração hooks/MCP (`--deep`, `--verify`). |

<details>
<summary>Inspeção de sessões, curadoria, equipe e diagnóstico</summary>

| Comando | O que faz |
| --- | --- |
| `deja ctx <query\|id>` | Resumo Markdown com trechos alterados para colar em prompts (`--scope all\|personal\|team`). |
| `deja recall <words>` | Mesma página limitada (~4 KB) do modo `recall` no MCP (`DEJA_RECALL_GLOBAL=1`, `--scope`). |
| `deja show <id>` / `deja last [n]` | Lê uma sessão mensagem por mensagem ou lista sessões recentes. |
| `deja resume <id>` | Reabre a sessão no agente nativo (`--exec`, `--write-back`, `--app`). |
| `deja restore <path>` | Recupera texto `old_string` sobrescrito antes de commit sem alterar o arquivo de trabalho automaticamente. |
| `deja remember "<text>"` | Grava uma nota priorizada sobre transcrições (`--tag rejected\|gotcha`, `--scope personal\|team\|auto`, `--kind`, `--topic`, `--body`, `--team`). |
| `deja team <subcomando>` | Compartilha cards da equipe via repositório Git isolado (`init`, `join`, `sync`, `status`, `search`, `show`, `verify`, `retract`, `queue`, `leave`, `import-repo`). |
| `deja sync [export\|import\|ssh]` | Replicação append-only idempotente por marca d'água entre máquinas. |
| `deja stats [--json]` | Exibe métricas dos armazenamentos, totais de redação e atividade (`--redaction`, `--no-index`). |
| `deja secrets [--scrub]` | Lista ou limpa padrões de segredos nas transcrições originais. |
| `deja rules [sync\|candidates]` | Sincroniza regras duráveis de `~/.config/deja/rules.md` ou extrai candidatos de correções. |
| `deja index` / `deja embed` / `deja mcp` | Indexa sessões, constrói o sidecar semântico ou inicia o servidor MCP (`--http`, `--unix-socket`, `--connect`). |

</details>

Referência: [comandos CLI](https://vshulcz.github.io/deja-vu/guide/commands.html) · [esquema JSON](../json-output.md).

### Ferramentas MCP

`deja mcp` registra **uma única ferramenta** `deja`, roteada via `mode` (477 tokens de esquema por turno; os seis nomes antigos continuam compatíveis em `tools/call`). `deja mcp --context-search` expõe uma única ferramenta `context_search` para o Qwen Code External Context MCP Profile v1 ([detalhes](../registry/qwen.md)).

<details>
<summary>Esquema da ferramenta e modos</summary>

| Ferramenta | Argumentos | O que retorna |
| --- | --- | --- |
| `deja` | `mode`, `q`, `scope?`, `kind?`, `topic?`, `body?`, `harness?`, `project?`, `since?`, `limit?`, `offset?`, `role?` | Resposta compacta específica do modo. |

| Modo | `q` | Outros argumentos | O que retorna |
| --- | --- | --- | --- |
| `recall` | 1–3 termos exatos (caminho, erro, flag, símbolo) | `scope?`, `harness?`, `limit?`, `offset?` | Trechos compactos pessoais e da equipe limitados a ~4 KB. |
| `context` | Termos, ID da sessão ou `team:<id>` | `scope?`, `harness?` | Resumo de tamanho limitado com trechos de código alterados ou corpo completo do card da equipe. |
| `show` | ID exato da sessão | `harness` (obrigatório), `role?` (`user` / `assistant`), `offset?`, `limit?` | [Diálogo indexado](../INTEGRATING.md#reading-a-session-over-mcp). Passe `next_offset` como `offset` até que seu valor seja `null`. |
| `blame` | Caminho de arquivo (opcional `:line`) ou commit/intervalo | `scope?`, `harness?`, `project?`, `since?`, `limit?`, `all?` | Sessões, atribuição de linha/commit e decisões ligadas ao escopo. |
| `fix` | Mensagem exata do erro | `scope?`, `limit?` | Comandos bem-sucedidos e correções da equipe após o mesmo erro. |
| `how` | Comando ou ferramenta (ex.: `go test`) | `scope?`, `project?`, `limit?` | Chamadas e flags observados aqui. |
| `orient` | Vazio ou tópico do projeto | `project?`, `scope?`, `since?`, `limit?` | Comandos frequentes do projeto, arquivos ativos e erros recorrentes. |
| `remember` | Fato ou correção | `scope?`, `kind?`, `topic?`, `body?`, `project?`, `tags?` | Grava nota pessoal ou compartilha card da equipe com `scope:"team"` ou `"auto"`. |
| `handoff` | ID da sessão, nome do agente ou vazio para o projeto atual | `scope?`, `project?`, `harness?` | Pacote estruturado de continuidade e cards `handoff` da equipe. |
| `review` | Árvore de trabalho, diff ou revisão | `scope?`, `harness?`, `project?`, `limit?` | Sessões anteriores e notas pessoais ou da equipe consolidadas para arquivos alterados. |

</details>

<a id="supported-harnesses"></a>

## Agentes suportados

Todos os 57 agentes de programação suportados compartilham o mesmo índice, CLI e servidor MCP (`DEJA_*_ROOT` e variáveis nativas são respeitadas; [registro de formatos de sessão](https://vshulcz.github.io/deja-vu/registry/README.html)). O TRAE IDE criptografa o banco de chat, então `deja install trae-ide` configura MCP e skills (e hooks via `trae-ide-auto` quando ativado na IDE) sem ler transcrições.

<!-- matrix:start -->
Claude Code &middot; Codex CLI &middot; Cursor &middot; opencode &middot; Gemini CLI &middot; Antigravity &middot; OpenClaw &middot; Hermes &middot; Zed &middot; aider &middot; Amp &middot; Ante &middot; FreeHand &middot; Cherry Studio &middot; Claw Code &middot; Cline &middot; CodeArts Desktop &middot; CodeBuddy Code &middot; CodeWhale &middot; Command Code &middot; Continue &middot; Copilot CLI &middot; VS Code Copilot Chat &middot; Crush &middot; DeepSeek Harness &middot; Devin CLI &middot; Doubao &middot; gajae-code &middot; Goose &middot; Grok Build &middot; JetBrains AI Assistant &middot; Junie &middot; Kilo Code &middot; Kimchi Coding &middot; Kimi Code &middot; Kiro &middot; MiniMax Code &middot; MiMo-Code &middot; Muse Code &middot; TeleAgent &middot; Omnigent &middot; omp (Oh My Pi) &middot; Orca &middot; pi &middot; PI-Desktop &middot; Pi Roam &middot; prime-agent (PrimeIntellect) &middot; Qoder &middot; Qwen Code &middot; GigaCode CLI &middot; Reasonix &middot; Roo Code &middot; Senpi &middot; TRAE CLI &middot; Windsurf / Devin Desktop &middot; ZCode &middot; Zenflow.

<details>
<summary>O que cada agente suporta</summary>

| Agente | MCP recall | Auto-recall | Skill | Comando | Retomar | Handoff | Requisitos |
| --- | :-: | :-: | :-: | :-: | :-: | :-: | --- |
| aider | ⚠ | ✅ | ✕ | ⚠ | ✕ | ✅ | deja install aider |
| Amp | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | threads from 0.0.1774963753 on live on ampcode.com; deja reads those its plugin has written out, and older local ones |
| Ante | ✅ | ✕ | ✅ | ✅ | ✅ | ✅ | — |
| FreeHand | ✅ | ✅ | ✅ | ✕ | ✕ | colar | — |
| Antigravity | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Cherry Studio | ✅ | ✅ | ✅ | ✕ | ✕ | colar | import the server once in Settings -> MCP; enable the skill for the agent |
| Claude Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Claw Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Cline | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| CodeArts Desktop | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | colar | — |
| CodeBuddy Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| CodeWhale | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Codex CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Command Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Continue | ✅ | ⚠ | ✅ | ✅ | ✅ | ✅ | — |
| Copilot CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| VS Code Copilot Chat | ✅ | ✅ | ✅ | ✅ | ✕ | ✅ | — |
| Crush | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Cursor | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (IDE chats, CLI tool output) |
| DeepSeek Harness | ✅ | ✅ | ✅ | ✅ | ✕ | ✅ | zstd |
| Devin CLI | ✅ | ✅ | ✅ | ✕ | ✅ | ✅ | sqlite3 |
| Doubao | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | colar | — |
| Gemini CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| gajae-code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Goose | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | deja install goose |
| Grok Build | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (grok-dev store) |
| Hermes | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| JetBrains AI Assistant | ✅ | ⚠ | ⚠ | ⚠ | ✕ | colar | none |
| Junie | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kilo Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI store |
| Kimchi Coding | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kimi Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Kiro | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| MiniMax Code | ✅ | ✅ | ✅ | ✕ | ✅ | ✅ | the MiniMax Code CLI (`mcode`) for `deja resume` and `deja handoff --to mcode --exec`; `sqlite3` for the session's workspace |
| MiMo-Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Muse Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TeleAgent | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | colar | sqlite3 |
| Omnigent | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| omp (Oh My Pi) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| OpenClaw | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (2026.8+ store); zstd for .zst archives and compressed events (2026.9.9+) |
| opencode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Orca | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| pi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| PI-Desktop | — | — | — | — | — | colar | sqlite3 (project metadata) |
| Pi Roam | — | — | — | — | ✕ | colar | sqlite3 |
| prime-agent (PrimeIntellect) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Qoder | ✅ | ✅ | ✅ | — | ✅ | colar | none |
| Qwen Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| GigaCode CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Reasonix | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | zstd for 1.x sessions |
| Roo Code | ✅ | ✕ | ✅ | ✅ | ✅ | colar | roo CLI (editor tasks reopen in the editor) |
| Senpi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TRAE CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Windsurf / Devin Desktop | ✅ | ⚠ | ✅ | ✅ | ✕ | colar | none |
| ZCode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| Zed | ✅ | ✕ | ✅ | ✅ | ✕ | colar | sqlite3 + zstd |
| Zenflow | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | colar | sqlite3 |

✅ funciona &middot; — possível, pendente &middot; ✕ sem suporte no agente &middot; ⚠ aguardando o agente &middot; ? não investigado

</details>
<!-- matrix:end -->

<details>
<summary><h3>Agentes com pacote próprio</h3></summary>

`deja install --auto` configura todas as integrações. Para instalação pelo gerenciador nativo de cada ecossistema, existem pacotes dedicados que coexistem sem duplicidade:

<!-- packages:start -->
| Agente / Cliente | Pacote | Instalação |
| --- | --- | --- |
| opencode | npm `opencode-deja` | `opencode plugin add opencode-deja` |
| DeepSeek Harness | npm `dsh-deja` | `dsh plugin --profile web add dsh-deja` |
| Zed | `deja-context-server` | Zed → Extensions → deja |
| Kimi Code | plugin `deja` | `/plugins install https://github.com/vshulcz/deja-vu` |
| Gemini CLI | extension `@vshulcz/deja` | `gemini extensions install https://github.com/vshulcz/deja-vu` |
| Antigravity | plugin `deja-vu` ([`antigravity-plugin/`](../../antigravity-plugin/)) | `agy plugin install deja-vu` |
| Codex CLI | plugin `deja-vu` | `codex plugin marketplace add https://github.com/vshulcz/deja-vu` then `codex plugin add deja-vu@deja-vu` |
| Grok Build | plugin `deja` | `grok plugin marketplace add vshulcz/deja-vu` then `grok plugin install deja` |
| OpenClaw | ClawHub &amp; npm `@vshulcz/openclaw-deja` | `openclaw plugins install clawhub:@vshulcz/openclaw-deja` |
| pi (and omp) | npm `@vshulcz/pi-deja` | `pi install npm:@vshulcz/pi-deja` |
| Hermes | memory provider `deja-memory` | `hermes plugins install vshulcz/deja-vu/extensions/hermes` |
| Magpie | npm `@vshulcz/magpie-deja` | `magpie plugin add @vshulcz/magpie-deja` |
| Orca | v2 `trusted-worker` plugin `deja` | `Orca → Plugins → extensions/orca` |
| CodeWhale | bundle `deja-vu` | `/plugin install extensions/codewhale` |
| VS Code / Cursor / Windsurf | status extension `vshulcz.deja-status` | `code --install-extension vshulcz.deja-status` |
| JetBrains IDEs | [JetBrains Marketplace](https://plugins.jetbrains.com/plugin/35998-deja-vu-cross-agent-ai-session-memory) | `idea installPlugins com.github.vshulcz.deja-vu` |
| Neovim | `lazy.nvim` &amp; CodeCompanion ([`extensions/nvim/`](../../extensions/nvim/)) | `{ "vshulcz/deja-vu", opts = {} }` |
| tmux | TPM popup &amp; status (`deja.tmux`) | `set -g @plugin 'vshulcz/deja-vu'` |
| Raycast | [Raycast Store](https://www.raycast.com/vshulcz/deja-vu) | `open raycast://extensions/vshulcz/deja-vu` |
| Spec Kit | Spec Kit extension | `specify extension add deja-vu --from https://github.com/vshulcz/deja-vu/releases/latest/download/deja-spec-kit.zip` |
| CC Switch | 1-click import (`ccswitch://`) | [Add MCP to CC Switch](ccswitch://v1/import?resource=mcp&apps=claude,codex,gemini,opencode&config=eyJtY3BTZXJ2ZXJzIjp7ImRlamEiOnsiY29tbWFuZCI6Im5weCIsImFyZ3MiOlsiLXkiLCJAdnNodWxjei9kZWphLXZ1Iiwic2VydmUiXX19fQ==) |
<!-- packages:end -->

**Recuperação opcional por turno para o OpenClaw.** O OpenClaw 2026.8.1 e posteriores exigem `hooks.allowConversationAccess` para o hook `before_prompt_build` do plugin. Essa permissão permite que o deja compare o prompt atual com seu índice local de sessões e forneça ao modelo o histórico relevante. A recuperação no início da sessão funciona sem essa permissão. Para ativar, execute

```sh
openclaw config set plugins.entries.deja-vu.hooks.allowConversationAccess true
```

Skills independentes (`npx skills add https://github.com/vshulcz/deja-vu --skill deja-search`, `openclaw skills install @vshulcz/deja-search`, `hermes skills install vshulcz/deja-vu/skills/deja-search`) chamam o binário `deja` já instalado.

</details>

## Busca semântica (opcional)

Aponte `DEJA_EMBED_URL` no `deja embed` para Ollama local, LM Studio ou um endpoint compatível com OpenAI para habilitar reranqueamento vetorial híbrido sobre BM25. Sem endpoint configurado ou acessível, a busca lexical e o recall MCP continuam funcionando normalmente.

<details>
<summary>Variáveis de endpoint, prefixos e armazenamento lateral</summary>

```sh
export DEJA_EMBED_URL='https://api.openai.com/v1/embeddings'
export DEJA_EMBED_MODEL='text-embedding-3-small'
export OPENAI_API_KEY='sk-...'
deja embed
```

Quando `DEJA_EMBED_URL` não está definida, `deja embed` testa `localhost:11434` e `localhost:1234`, exceto se `DEJA_EMBED_OFF=1` ou `DEJA_EMBED_URL=off`. Use `DEJA_EMBED_KEY` para endpoints próprios (`OPENAI_API_KEY` só é enviada para `https://api.openai.com`). Modelos com prefixo de instrução aceitam `DEJA_EMBED_QUERY_PREFIX` e `DEJA_EMBED_PASSAGE_PREFIX`.

Os vetores ficam em `.vectors.bin` ao lado de `index.db`. Embeddings float32 de 1,024 dimensões usam ~4 MB por 1k mensagens. Apenas texto redigido e truncado em ~2k caracteres é enviado.

</details>

## Benchmarks

88.9% hit@1 (470 questões limpas no LongMemEval-S), `88.2% hit@1` e `97.2% R@5` (500 questões completas), `71.9% hit@1` no LoCoMo, `58%` menos tokens em tarefas repetidas no repositório e consultas em processo de `0.7–0.8 ms` (`go run ./scripts/bench recall`). Scripts reproduzíveis estão incluídos no repositório ([guia de benchmarks](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)).

<!-- metrics:start -->
<table align="center">
<tr>
<td align="center" width="33%">Recall<br><b>97.2% R@5</b> (LongMemEval-S)<br><sub>todas as 500 perguntas</sub></td>
<td align="center" width="33%">Custo de tokens<br><b>58% menos tokens</b> em tarefas repetidas<br><sub>53,558 vs 126,222 · 477 tokens de esquema/turno · 0 chamadas LLM</sub></td>
<td align="center" width="33%">Velocidade<br><b>13.6 s</b> para indexar 19,195 sessões<br><sub>0.7–0.8 ms no processo · 26 ms 1ª resposta · 97 ms p50</sub></td>
</tr>
</table>
<!-- metrics:end -->

```sh
go run ./scripts/bench recall     # regressão bilíngue de ranqueamento (100 consultas)
go run ./scripts/bench context    # 30 cadeias fixas de tarefas + controles negativos
go run ./scripts/bench block      # sobrevivência à compactação e início de sessão
go run ./scripts/bench prompt     # precisão e falsos positivos por turno
go run ./scripts/bench ingest     # custo de append, reescrita e renomeação
go run ./scripts/bench read       # benchmark de escala dos leitores SQLite
```

<details>
<summary>Números medidos e comparação de arquitetura</summary>

- **LongMemEval-S / LoCoMo:** artefatos JSON versionados em [`docs/benchmarks/`](../benchmarks/) mostram `88.9% hit@1` (470 questões), `88.2% hit@1` / `97.2% R@5` (500 questões) e `71.9% hit@1` no LoCoMo.
- **Custo em tokens (`Bench` A/B):** 53,558 vs 126,222 tokens sem memória (**`58%` menos tokens**); 52,815 vs 103,443 em série alternada de 11 execuções (**`~49%` menos tokens**).
- **Latência medida em armazenamentos reais (2,419–2,754 sessões, 179k–358k mensagens, 1.9–5.7 GB):** 0.7–0.8 ms mediana em processo (~15 ms no LongMemEval-S), `~0.2–0.25 s` CLI ponta a ponta com checagem de atualizações, `~50 ms` sem alterações novas, ~`4%` do tamanho original (232 MB em 5.7 GB; 185 MB compactado para 19k sessões).

| Modelo | Histórico anterior à instalação | Etapa de captura | Dependência em execução | Recuperação de arquivos |
| --- | --- | --- | --- | --- |
| **deja-vu** (índice de transcrições) | Armazenamentos completos de 57 agentes | Nenhuma | Binário Go único | `deja restore <path>` |
| Servidores MCP de registro futuro | Começam vazios | Gravações explícitas / hooks observadores | Worker em segundo plano / chamadas LLM | Não |
| Grep bruto nas transcrições | Logs completos | Nenhuma | Busca manual, alto ruído | Não |

Detalhes metodológicos em [metodologia de comparação](https://vshulcz.github.io/deja-vu/guide/compare.html).

</details>

## Configuração e perguntas frequentes

<details>
<summary><b>Arquivos de configuração em ~/.config/deja</b></summary>

- `policy.json` (`DEJA_POLICY_FILE`): políticas de ativação por origem (`local`/`imported` para `search`/`mcp`/`auto`), globs `ignore`, `auto_index`, `search_only`.
- `exclude`: linhas com nomes de projeto, padrões de caminho ou `harness:<name>` (`DEJA_EXCLUDE_PROJECTS`, `DEJA_EXCLUDE_HARNESSES`).
- `projects`: mapeamentos `<path> = <name>` reunindo várias worktrees sob o mesmo projeto.
- `rules.md`: regras permanentes sincronizadas com arquivos de instrução via `deja rules sync`.
- Escopo de hooks: `DEJA_RECALL=safe` (padrão, teto 2 KB / 3 sessões), `aggressive` (4 KB / 6 sessões) ou `off`.

</details>

<details>
<summary><b>Projetos com múltiplos checkouts e remoção completa</b></summary>

Agrupe checkouts em `~/.config/deja/projects` (`~/work/repo = work`) e execute `deja index --rebuild`. Para remover todo estado e hooks instalados:

```sh
deja uninstall --all
rm -rf ~/.cache/deja ~/.local/share/deja ~/.config/deja
```

</details>

## Documentação

- [Primeiros passos](https://vshulcz.github.io/deja-vu/guide/getting-started.html) · [Arquitetura](../ARCHITECTURE.md) · [Referência de CLI e configuração](https://vshulcz.github.io/deja-vu/guide/commands.html)
- [Recuperação de compactação](../compaction.md) · [Modelo de segurança](../SECURITY-MODEL.md) · [Registro de formatos de sessão](https://vshulcz.github.io/deja-vu/registry/README.html)
- [Onde as sessões são salvas](https://vshulcz.github.io/deja-vu/guide/where-sessions-are-stored.html) · [Benchmarks](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)

## Contribuição e suporte

Rode `make build test lint` antes de enviar um PR; veja [CONTRIBUTING.md](../../CONTRIBUTING.md) e [ROADMAP.md](../../ROADMAP.md). Novos parsers começam em [`docs/ARCHITECTURE.md#source-parsers`](../ARCHITECTURE.md#source-parsers).

Abra bugs em [GitHub Issues](https://github.com/vshulcz/deja-vu/issues) e relate falhas de segurança via [SECURITY.md](../../SECURITY.md).

MIT © [Vladislav Shulcz](https://github.com/vshulcz)

<!-- source-sha256: fbedb50a27996275 -->
