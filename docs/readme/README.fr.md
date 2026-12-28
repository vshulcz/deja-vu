<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo-dark.svg">
    <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo.svg" width="240" alt="deja-vu">
  </picture>
</p>

<p align="center"><b>Mémoire locale immédiate pour Claude Code, Codex, Cursor, OpenCode, Gemini CLI (+52 autres) — lit les journaux de session déjà présents sur votre disque.</b><br>
Relais entre agents &middot; synchronisation SSH chiffrée entre machines &middot; <b>0</b> appel LLM, <b>$0</b> coût API &middot; index inversé local &middot; binaire Go unique.</p>

<!-- lang-switcher:start -->
<p align="center"><a href="../../README.md">English</a> | <a href="README.zh.md">简体中文</a> | <a href="README.zh-TW.md">繁體中文</a> | <a href="README.ja.md">日本語</a> | <a href="README.ko.md">한국어</a> | <a href="README.es.md">Español</a> | <a href="README.pt.md">Português</a> | Français | <a href="README.de.md">Deutsch</a> | <a href="README.ru.md">Русский</a> | <a href="README.tr.md">Türkçe</a> | <a href="README.hi.md">हिन्दी</a></p>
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
  <a href="https://vshulcz.github.io/deja-vu/">Site web</a> &middot; <a href="https://vshulcz.github.io/deja-vu/view/">Démo en ligne</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/getting-started.html">Docs</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/benchmarks.html">Benchmarks</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/compare.html">Comparatif</a> &middot; <a href="../ARCHITECTURE.md">Architecture</a>
</p>
<!-- badges:end -->

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif" width="720" alt="deja-vu répondant à une question depuis l'historique de session"></p>

<!-- install-hero:start -->
```sh
brew install deja-vu && deja install --auto
npx @vshulcz/deja-vu install --auto                # installer et connecter les agents détectés (~10 s)
sh -c 'installer=$(curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh) && sh -c "$installer" install.sh --install-auto'
```

<sub>Également via Homebrew, Scoop/winget et les plugins natifs pour Claude Code, Codex, Gemini CLI et opencode — voir <a href="#install">Installation</a>.</sub>
<!-- install-hero:end -->

```sh
$ deja "jwt refresh token"             # recherche lexicale et structurelle sur 57 agents de programmation
$ deja handoff --to codex              # transférer objectif, décisions et travail restant entre agents
$ deja sync ssh devbox                 # synchronise sessions et mémoires chiffrées par SSH
$ deja restore internal/auth/jwt.go    # récupérer des éditions écrasées avant git commit
$ deja blame internal/auth/jwt.go:42   # identifier quelle session d'agent a écrit ou remplacé une ligne
```

## Aperçu

Les agents de programmation écrivent déjà leurs transcriptions localement en JSONL et SQLite (`~/.claude`, `~/.codex`, Cursor `state.vscdb`, OpenCode, Gemini CLI, Hermes et tous les autres clients pris en charge). `deja` indexe ces transcriptions sur place dans un index inversé en ajout seul sous `~/.cache/deja` et expose cette mémoire via TUI terminal, CLI, serveur MCP et hooks de cycle de vie.

- **Rétroactif dès le premier jour.** Les transcriptions existantes des [57 agents](#supported-harnesses) sont immédiatement interrogeables, sans démon de capture en arrière-plan ni clé API.
- **Survit à `/compact` et aux réinitialisations de contexte.** Extrait tâches en cours, décisions prises, fichiers touchés et commandes de contrôle avant la compaction, puis injecte un paquet de reprise borné au tour suivant ([détails](../compaction.md)).
- **Passage de relais entre agents (`deja handoff`).** Transmet objectif, règles durables, fichiers modifiés, vérifications réussies et tâches ouvertes d'un client à un autre.
- **Synchronisation SSH chiffrée entre machines (`deja sync ssh`).** Échange les deltas de sessions chiffrés, mémoires épinglées et marqueurs de suppression entre postes et serveurs distants.
- **Restauration de code et attribution (`deja restore`, `deja blame`).** Indexe les éditions enregistrées, fichiers ouverts et commandes avec code de retour pour restaurer des modifications non committées écrasées et relier commits ou lignes aux sessions d'origine.
- **Cycle de vie des décisions et alerte de péremption.** Les fiches d'équipe par sujet se mettent à jour via `deja remember --scope team --topic <key>` ou se retirent avec `deja team retract <id>`. La recherche avertit si des fichiers cités ont changé depuis la session.
- **Mémoire d'équipe sur Git.** `deja remember --scope team` partage décisions et impasses caviardées dans un dépôt Git dédié à l'équipe sans ajouter de fichiers dans l'arbre du projet ([détails](#team-memory)).
- **Indexation incrémentale et masquage.** Un `records.bin` append-only, des couches de buckets de tokens et `manifest.gob` horodaté maintiennent les re-vérifications à ~50 ms et la taille d'index à ~4% sur des dépôts multi-Go ; les secrets connus sont masqués à l'indexation ([architecture](../ARCHITECTURE.md), [confidentialité](#privacy)).

<!-- compare:start -->
### Comparaison

<p align="center">
  <a href="https://vshulcz.github.io/deja-vu/guide/day-zero.html">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison-dark.png">
      <source media="(prefers-color-scheme: light)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png">
      <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png" alt="Day-zero recall, cold index build time, MCP schema overhead, and repeat-task token spend across coding-agent memory tools" width="100%">
    </picture>
  </a>
</p>

| Outil | Historique existant (jour zéro) | LLM / clé requis | Taxe schéma MCP / tour | Indexer 19,195 sessions | Empreinte d’exécution |
| --- | --- | --- | --- | --- | --- |
| **deja-vu** | **Oui** — 57 agents (`36/100` hit@5) | **Non** (`$0`) | **477 tokens** (1 outil) | **13.6 s** (`97 ms` p50) | **18.6 MB** binaire Go, sans démon |
| [claude-mem](https://github.com/thedotmack/claude-mem) | Non — part de zéro (`0/100`) | Oui (modèle observateur) | 2,307 tokens (15 outils) | — (enregistrement futur uniquement) | Worker Bun + SQLite + Chroma |
| [MemPalace](https://github.com/MemPalace/mempalace) | Via `mine` (`20/100` hit@5) | Embeddings locaux | 8,183 tokens (45 outils) | ≈3 h (`2.6 s` p50) | 312 MB + modèle 168 MB + Chroma |
| [agentmemory](https://github.com/rohitg00/agentmemory) | Import JSONL Claude (`34/100`) | Optionnel (BM25 sans clé) | 745 tokens (7 outils) | 95 s (`145 ms` p50) | 689 MB npm + moteur 28 MB, 4 ports |
| [Mem0](https://github.com/mem0ai/mem0) | Non — enregistrement futur | Oui (`gpt-5-mini` / API) | Cloud / Docker / SDK | — (enregistrement futur) | API cloud ou serveur Docker |

<sub>Chaque pilote, corpus et compteur de tokens `tools/list` (`tiktoken o200k_base`) est dans ce dépôt — [benchmark jour zéro](https://vshulcz.github.io/deja-vu/guide/day-zero.html) &middot; [comparaison complète](https://vshulcz.github.io/deja-vu/guide/compare.html) &middot; [LongMemEval et LoCoMo](https://vshulcz.github.io/deja-vu/guide/benchmarks.html).</sub>
<!-- compare:end -->

## Recherche interactive

Lancer `deja` sans argument ouvre le sélecteur terminal en mettant d'abord les sessions liées aux modifications non committées.

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/tui.gif" width="720" alt="Recherche interactive en terminal et passage de relais entre agents"></p>

- **Naviguer :** `↑↓` sélectionne une session, `↵` ouvre sur l'occurrence, `/` cherche dans la transcription, `]` / `[` saute d'un tour à l'autre, `^s` bascule pertinence/date (`deja search --sort date`).
- **Filtrer :** préfixe par agent (`codex:`), période (`today`, `yesterday`, `week`, `month`) ou projet (`in:<projet>`).
- **Agir :** `r` reprend dans le client natif ; `o` passe le relais à un autre agent ; `tab` bascule entre projet courant, tous les projets et **Deleted** (transcriptions conservées après suppression dans l'outil source ; `R` restaure, `D` supprime, `?` affiche l'aide clavier).

<a id="install"></a>

## Installation

`install.sh` installe le binaire dans `~/.local/bin` ; `deja install --auto` raccorde la recherche MCP et les hooks aux agents détectés et construit l'index initial (~10 s).

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/banner.png" width="700" alt="Résumé de première indexation et requête exemple"></p>

<details>
<summary><b>Gestionnaires de paquets, Windows (Scoop / winget), plugins natifs et binaire seul</b></summary>

Autres options : `brew install deja-vu`, `mise use -g aqua:vshulcz/deja-vu`, `nix run github:numtide/llm-agents.nix#deja-vu`, `go install github.com/vshulcz/deja-vu/cmd/deja@latest`, ou `npx @vshulcz/deja-vu "requête"` sans installation. Les clients MCP de bureau peuvent ouvrir le paquet `.mcpb` signé depuis la [dernière release](https://github.com/vshulcz/deja-vu/releases/latest).

Codex CLI, opencode, Claude Code, Gemini CLI, Qwen et OpenClaw prennent aussi en charge leurs registres natifs de plugins (ainsi que [`cursor-plugin/`](../../cursor-plugin/) pour Cursor et [`antigravity-plugin/`](../../antigravity-plugin/) pour Antigravity ; Copilot CLI n'installe que la skill depuis le bundle — exécutez `deja install copilot-auto` pour activer hooks et MCP) :

```sh
claude plugin marketplace add vshulcz/deja-vu && claude plugin install deja-vu@deja-vu
codex plugin marketplace add https://github.com/vshulcz/deja-vu && codex plugin add deja-vu@deja-vu
gemini extensions install https://github.com/vshulcz/deja-vu
opencode plugin add opencode-deja
```

`install.sh` cible macOS et Linux uniquement et échoue sous Windows avec `unsupported OS`. Sous Windows, passez par Scoop ou winget, ou extrayez `deja-vu_<version>_windows_amd64.zip` depuis la [dernière release](https://github.com/vshulcz/deja-vu/releases/latest) dans votre `PATH` :

```powershell
scoop install deja-vu
winget install vshulcz.deja-vu
```

Le binaire autonome assure entièrement indexation, recherche, `show`, `ctx` et `blame` sans câblage ; exécuter `deja install` pour configurer MCP et les hooks est optionnel (`optional`). Avant configuration, `deja doctor` signale `config missing` ou `not-wired` pour les cibles MCP détectées. `deja install` écrit `~/.agents/skills/deja-search/SKILL.md` ([`skills/deja-search/SKILL.md`](../../skills/deja-search/SKILL.md)) pour les clients utilisant des skills CLI plutôt que MCP. `deja install --all` configure MCP sans hooks d'ouverture de session ; voir le [guide agents](https://vshulcz.github.io/deja-vu/guide/agents.html).

</details>

<details>
<summary>Emplacements d'écriture des instructions utilisateur</summary>

`install` écrit également les règles globales utilisateur pour les agents détectés : Claude Code, Codex, opencode, Gemini CLI, Antigravity, Qwen, GigaCode CLI, Kimi Code, pi, Senpi, Copilot, VS Code Copilot Chat, Goose, OpenClaw, Hermes, Roo Code, omp, Amp, prime-agent, DeepSeek Harness, Continue, Crush, CodeBuddy Code, WorkBuddy, Zed, TRAE CLI, TRAE IDE, Muse Code, CodeWhale, ZCode et Junie reçoivent chacun leur propre fichier de règles (ou sous `XDG_CONFIG_HOME`). Les exécutions suivantes ne mettent à jour que la skill ou le bloc balisé deja sans modifier le reste du fichier. Passez `deja install --all --no-guidance` pour ignorer ; Grok Build, Devin CLI et Ante lisent la skill partagée dans `~/.agents/skills` (avec `~/.grok/GROK.md` à côté pour la CLI communautaire homonyme). Cursor ne disposant pas d'un fichier global unique d'instructions, il reçoit `~/.agents/skills` déclenché à la demande. Kilo Code, gajae-code, Kimchi, Command Code, Cherry Studio et Reasonix reçoivent une skill, MiniMax Code est embarqué dans le plugin et Kiro reçoit une skill et un fichier steering selon sa cible d'installation.

</details>

<a id="team-memory"></a>

## Mémoire d'équipe

Pour partager décisions validées, impasses et passages de relais via un dépôt Git dédié à l'équipe sans ajouter de fichiers dans l'arbre du projet :

```text
$ deja team init --remote git@git.example.com:acme/team-memory.git
$ deja remember --scope team --kind decision --topic db-pool "Keep max_conns=16 on pgbouncer transaction pooling"
$ deja team sync
```

Les coéquipiers se connectent avec `deja team join <git-url>` sur tout serveur Git ou dépôt bare. Les entrées sont nettoyées avant écriture (secrets, chemins personnels et hôtes privés sont caviardés ou bloqués), stockées par membre en JSONL et chargées avec niveaux de confiance et contrôle d'obsolescence par empreinte de blob Git. Voir le [guide des commandes](https://vshulcz.github.io/deja-vu/guide/commands.html).

Dans GitHub Actions, exécutable sans étape d'installation préalable :

```yaml
- uses: vshulcz/deja-vu@main
  with:
    args: doctor --fail-on-secrets
```

<a id="privacy"></a>

## Confidentialité

L'indexation et la recherche s'exécutent entièrement en local sans inférence distante. Le réseau n'est sollicité que lors d'un `deja update` explicite, de `deja sync ssh`, de la vérification de version de `deja doctor`, d'un endpoint configuré dans `deja embed`, ou du contrôle quotidien de nouvelle version (`DEJA_OFFLINE=1` ou `DEJA_NO_UPDATE_NOTICE=1` le désactivent).

Les motifs de secrets connus (clés cloud/API, jetons Bearer, JWT, blocs PEM/PGP, identifiants dans les URL, options CLI de mot de passe, affectations à forte entropie) sont remplacés par `[redacted:<kind>]` lors de l'indexation tout en gardant le contexte environnant interrogeable. `deja secrets [--scrub]` audite et purge au choix les transcriptions sources (avec sauvegarde). `deja forget` exclut durablement une session des reconstructions ; `~/.config/deja/exclude` filtre par projet ou par client (`harness:opencode`). Voir le [modèle de sécurité](../SECURITY-MODEL.md).

## CLI et MCP

```text
$ deja "jwt refresh token"
[claude] api        · Jul 8 · 8f31c0a9 — 2 matches
  login started failing after refresh token rotation; jwt kid mismatch in tests
  fixed by reloading jwks cache after rotateKey and adding a clock-skew test
[codex]  web        · Jul 1 · b77d91e2 — 1 match
  refresh token cookie needed SameSite=Lax in local callback flow
```

| Commande | Rôle |
| --- | --- |
| `deja <query>` | Recherche ET multimots et expressions exactes sur tous les dépôts avec repli morphologique/flou (`code` retrouve `opencode`). Supporte `--sort date`, `--harness`, `--project`, `--since`, `--role`. |
| `deja` | Lance la recherche interactive TUI. |
| `deja handoff [id]` | Reconstruit le point d'arrêt actif (`handoff`) ou génère un dossier de relais entre agents (`--to <harness>`, `--all`). |
| `deja blame <path>[:line\|rev\|range]` | Liste les sessions liées à un fichier, attribue une ligne via Git + éditions enregistrées (`--attribution`, `--json`) ou trace l'origine d'un commit. |
| `deja review [rev\|range]` | Affiche sessions passées et notes curées liées aux fichiers touchés dans le diff ou la plage. |
| `deja how <tool>` | Affiche les appels de commande et options réellement observés dans cet environnement. |
| `deja fix <error>` | Affiche les commandes de correction ayant réussi après le même message d'erreur (jamais destructives). |
| `deja team <subcommand>` | Connaissance partagée d'équipe sur Git (`init`, `join`, `sync`, `status`, `search`, `show`, `verify`, `retract`, `queue`, `leave`). |

<details>
<summary>Inspection de session, curation, synchronisation et diagnostic</summary>

| Commande | Rôle |
| --- | --- |
| `deja ctx <query>` | Digest Markdown incluant les extraits de code modifiés à injecter dans un prompt. |
| `deja recall <words>` | Même page bornée (~4 Ko) que le mode `recall` MCP (`DEJA_RECALL_GLOBAL=1` désactive la préférence au projet courant). |
| `deja orient` | Affiche les commandes récentes, les fichiers concernés et les erreurs récurrentes. Utilisez `--since 7d --json` pour consulter les sept derniers jours avec les références aux sessions. |
| `deja resume <id>` | Rouvre la session dans son client natif (`--app` ouvre l'application desktop Codex). |
| `deja restore <path>` | Récupère le texte `old_string` écrasé avant commit sans écraser automatiquement le fichier courant. |
| `deja remember "<fact>"` | Enregistre une note locale durable ou une fiche d'équipe (`--scope`, `--kind`, `--topic`, `--tag`, `--project`). |
| `deja sync export\|import\|ssh` | Réplication append-only idempotente par horodatage entre machines. |
| `deja stats` | Affiche télémétrie et statistiques de l'index. |
| `deja secrets [--scrub]` | Signale ou purge les secrets détectés dans les transcriptions brutes. |
| `deja rules [sync\|candidates]` | Synchronise les règles durables de `~/.config/deja/rules.md` ou inspecte les tours de correction. |
| `deja doctor [--sources\|--secrets\|--json]` | Contrôle rétention, sessions purgées, éditions récupérables et câblage hooks/MCP. |
| `deja doctor [--deep]` / `deja mcp` | Vérifie la parité de l'index et démarre le serveur MCP stdio (`--http` pour Streamable HTTP). |

</details>

Référence : [commandes CLI](https://vshulcz.github.io/deja-vu/guide/commands.html) · [schéma JSON](../json-output.md).

### Outils MCP

`deja mcp` enregistre **un seul outil** `deja`, aiguillé via `mode` (477 tokens de schéma par tour ; les six anciens noms restent compatibles côté `tools/call`). `deja mcp --context-search` expose l'outil unique `context_search` pour Qwen Code External Context MCP Profile v1 ([détails](../registry/qwen.md)).

<details>
<summary>Schéma de l'outil et modes</summary>

| Outil | Arguments | Ce qu'il renvoie |
| --- | --- | --- |
| `deja` | `mode`, `q`, `scope?`, `kind?`, `topic?`, `body?`, `harness?`, `project?`, `since?`, `limit?`, `offset?`, `role?` | Charge utile bornée selon le mode demandé. |

| Mode | `q` | Autres arguments | Ce qu'il renvoie |
| --- | --- | --- | --- |
| `recall` | 1–3 termes exacts (chemin, erreur, flag, symbole) | `harness?`, `scope?`, `limit?`, `offset?` | Extraits compacts jusqu'à ~4 Ko. |
| `context` | Termes ou ID de session | `harness?` | Résumé de longueur limitée avec les extraits de code modifiés. |
| `show` | ID exact de session | `harness` (obligatoire), `role?` (`user` / `assistant`), `offset?`, `limit?` | [Dialogue indexé](../INTEGRATING.md#reading-a-session-over-mcp). Passez `next_offset` comme `offset` jusqu’à ce qu’il vaille `null`. |
| `blame` | Chemin de fichier (`:line`), commit ou plage `rev..rev` | `harness?`, `project?`, `scope?`, `since?`, `limit?`, `all?` | Sessions, attribution de ligne ou origine d'un commit. |
| `fix` | Chaîne exacte de l'erreur | `scope?`, `limit?` | Commandes réussies après la même erreur. |
| `how` | Commande ou outil (ex. `go test`) | `project?`, `scope?`, `limit?` | Appels et options observés sur cette machine. |
| `orient` | Vide ou sujet du projet | `project?`, `scope?`, `since?`, `limit?` | Commandes fréquentes du projet, fichiers actifs et erreurs récurrentes. |
| `remember` | Fait ou décision | `project?`, `scope?`, `kind?`, `topic?`, `body?`, `tags?` | Enregistre une note locale durable ou une fiche d'équipe. |
| `handoff` | ID de session, nom d'agent ou vide pour le point d'arrêt | `harness?`, `project?`, `scope?` | Dossier structuré ou point d'arrêt actif du projet. |
| `review` | Copie de travail, diff ou révision | `harness?`, `project?`, `scope?`, `limit?` | Sessions passées et notes liées aux fichiers modifiés. |

</details>

<a id="supported-harnesses"></a>

## Agents pris en charge

Les 57 agents de programmation pris en charge partagent le même index, le même CLI et le même serveur MCP (`DEJA_*_ROOT` et variables d'environnement natives sont respectées ; [registre des formats de session](https://vshulcz.github.io/deja-vu/registry/README.html)). TRAE IDE chiffre sa base de discussions ; `deja install trae-ide` configure MCP et les skills (et les hooks via `trae-ide-auto` une fois activés dans l'IDE) sans lire les transcriptions.

<!-- matrix:start -->
Claude Code &middot; Codex CLI &middot; Cursor &middot; opencode &middot; Gemini CLI &middot; Antigravity &middot; OpenClaw &middot; Hermes &middot; Zed &middot; aider &middot; Amp &middot; Ante &middot; FreeHand &middot; Cherry Studio &middot; Claw Code &middot; Cline &middot; CodeArts Desktop &middot; CodeBuddy Code &middot; CodeWhale &middot; Command Code &middot; Continue &middot; Copilot CLI &middot; VS Code Copilot Chat &middot; Crush &middot; DeepSeek Harness &middot; Devin CLI &middot; Doubao &middot; gajae-code &middot; Goose &middot; Grok Build &middot; JetBrains AI Assistant &middot; Junie &middot; Kilo Code &middot; Kimchi Coding &middot; Kimi Code &middot; Kiro &middot; MiniMax Code &middot; MiMo-Code &middot; Muse Code &middot; TeleAgent &middot; Omnigent &middot; omp (Oh My Pi) &middot; Orca &middot; pi &middot; PI-Desktop &middot; Pi Roam &middot; prime-agent (PrimeIntellect) &middot; Qoder &middot; Qwen Code &middot; GigaCode CLI &middot; Reasonix &middot; Roo Code &middot; Senpi &middot; TRAE CLI &middot; Windsurf / Devin Desktop &middot; ZCode &middot; Zenflow.

<details>
<summary>Fonctionnalités par agent</summary>

| Agent | MCP recall | Auto-rappel | Skill | Commande | Reprise | Passation | Prérequis |
| --- | :-: | :-: | :-: | :-: | :-: | :-: | --- |
| aider | ⚠ | ✅ | ✕ | ⚠ | ✕ | ✅ | deja install aider |
| Amp | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | threads from 0.0.1774963753 on live on ampcode.com; deja reads those its plugin has written out, and older local ones |
| Ante | ✅ | ✕ | ✅ | ✅ | ✅ | ✅ | — |
| FreeHand | ✅ | ✅ | ✅ | ✕ | ✕ | coller | — |
| Antigravity | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Cherry Studio | ✅ | ✅ | ✅ | ✕ | ✕ | coller | import the server once in Settings -> MCP; enable the skill for the agent |
| Claude Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Claw Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Cline | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| CodeArts Desktop | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | coller | — |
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
| Doubao | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | coller | — |
| Gemini CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| gajae-code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Goose | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | deja install goose |
| Grok Build | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (grok-dev store) |
| Hermes | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| JetBrains AI Assistant | ✅ | ⚠ | ⚠ | ⚠ | ✕ | coller | none |
| Junie | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kilo Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI store |
| Kimchi Coding | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kimi Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Kiro | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| MiniMax Code | ✅ | ✅ | ✅ | ✕ | ✅ | ✅ | the MiniMax Code CLI (`mcode`) for `deja resume` and `deja handoff --to mcode --exec`; `sqlite3` for the session's workspace |
| MiMo-Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Muse Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TeleAgent | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | coller | sqlite3 |
| Omnigent | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| omp (Oh My Pi) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| OpenClaw | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (2026.8+ store); zstd for .zst archives and compressed events (2026.9.9+) |
| opencode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Orca | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| pi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| PI-Desktop | — | — | — | — | — | coller | sqlite3 (project metadata) |
| Pi Roam | — | — | — | — | ✕ | coller | sqlite3 |
| prime-agent (PrimeIntellect) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Qoder | ✅ | ✅ | ✅ | — | ✅ | coller | none |
| Qwen Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| GigaCode CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Reasonix | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | zstd for 1.x sessions |
| Roo Code | ✅ | ✕ | ✅ | ✅ | ✅ | coller | roo CLI (editor tasks reopen in the editor) |
| Senpi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TRAE CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Windsurf / Devin Desktop | ✅ | ⚠ | ✅ | ✅ | ✕ | coller | none |
| ZCode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| Zed | ✅ | ✕ | ✅ | ✅ | ✕ | coller | sqlite3 + zstd |
| Zenflow | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | coller | sqlite3 |

✅ fonctionne &middot; — possible, non implémenté &middot; ✕ absent de l’agent &middot; ⚠ en attente côté agent &middot; ? non vérifié

</details>
<!-- matrix:end -->

<details>
<summary><h3>Agents dotés de leur propre paquet</h3></summary>

`deja install --auto` câble toutes les intégrations directement. Pour passer par les gestionnaires natifs de chaque écosystème, des paquets dédiés coexistent sans double enregistrement :

<!-- packages:start -->
| Agent / Client | Paquet | Installation |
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

**Rappel par tour optionnel pour OpenClaw.** OpenClaw 2026.8.1 et versions ultérieures exigent `hooks.allowConversationAccess` pour le hook `before_prompt_build` du plugin. Cette autorisation permet à deja de comparer le prompt courant à son index local de sessions et de fournir l'historique pertinent au modèle. Le rappel au démarrage de session fonctionne sans cette autorisation. Pour l'activer, exécutez

```sh
openclaw config set plugins.entries.deja-vu.hooks.allowConversationAccess true
```

Les skills autonomes (`npx skills add https://github.com/vshulcz/deja-vu --skill deja-search`, `openclaw skills install @vshulcz/deja-search`, `hermes skills install vshulcz/deja-vu/skills/deja-search`) appellent le binaire `deja` installé.

</details>

## Recherche sémantique (optionnelle)

Pointez `DEJA_EMBED_URL` sur `deja embed` vers Ollama local, LM Studio ou un point de terminaison compatible OpenAI pour activer le reclassement vectoriel hybride par-dessus BM25. Sans endpoint configuré ni accessible, la recherche lexicale et le rappel MCP continuent normalement.

<details>
<summary>Variables d'endpoint, préfixes et stockage annexe</summary>

```sh
export DEJA_EMBED_URL='https://api.openai.com/v1/embeddings'
export DEJA_EMBED_MODEL='text-embedding-3-small'
export OPENAI_API_KEY='sk-...'
deja embed
```

Lorsque `DEJA_EMBED_URL` est absent, `deja embed` sonde `localhost:11434` et `localhost:1234` sauf si `DEJA_EMBED_OFF=1` ou `DEJA_EMBED_URL=off`. Utilisez `DEJA_EMBED_KEY` pour vos propres endpoints (`OPENAI_API_KEY` n'est envoyée qu'à `https://api.openai.com`). Les modèles nécessitant un préfixe acceptent `DEJA_EMBED_QUERY_PREFIX` et `DEJA_EMBED_PASSAGE_PREFIX`.

Les vecteurs sont stockés dans `.vectors.bin` à côté de `index.db`. Les vecteurs float32 en 1 024 dimensions utilisent environ 4 Mo pour 1k messages. Seul du texte caviardé tronqué à ~2k caractères est transmis.

</details>

## Benchmarks

88.9% hit@1 (470 questions nettoyées sur LongMemEval-S), `88.2% hit@1` et `97.2% R@5` (500 questions au total), `71.9% hit@1` sur LoCoMo, `58%` de tokens en moins sur les tâches répétées de dépôt et recherche en processus à `0.7–0.8 ms` (`go run ./scripts/bench recall`). Tous les scripts reproductibles sont inclus dans le dépôt ([guide des benchmarks](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)).

<!-- metrics:start -->
<table align="center">
<tr>
<td align="center" width="33%">Rappel (Recall)<br><b>97.2% R@5</b> (LongMemEval-S)<br><sub>sur les 500 questions</sub></td>
<td align="center" width="33%">Coût en tokens<br><b>58% de tokens en moins</b><br><sub>53,558 vs 126,222 · 477 tokens de schéma/tour · 0 appel LLM</sub></td>
<td align="center" width="33%">Vitesse<br><b>13.6 s</b> pour indexer 19,195 sessions<br><sub>0.7–0.8 ms en mémoire · 26 ms 1re réponse · 97 ms p50</sub></td>
</tr>
</table>
<!-- metrics:end -->

```sh
go run ./scripts/bench recall     # porte de non-régression bilingue (100 requêtes)
go run ./scripts/bench context    # 30 chaînes de tâches fixes + contrôles négatifs
go run ./scripts/bench block      # taux de survie après compaction et démarrage de session
go run ./scripts/bench prompt     # précision par tour et suite de faux positifs
go run ./scripts/bench ingest     # coût d'ajout, réécriture et renommage
go run ./scripts/bench read       # benchmark de montée en charge des lecteurs SQLite
```

<details>
<summary>Mesures détaillées et comparaison d'architecture</summary>

- **LongMemEval-S / LoCoMo :** les artefacts JSON sous [`docs/benchmarks/`](../benchmarks/) mesurent `88.9% hit@1` (470 questions), `88.2% hit@1` / `97.2% R@5` (500 questions) et `71.9% hit@1` sur LoCoMo.
- **Coût en tokens (`Bench` A/B) :** 53,558 contre 126,222 tokens sans mémoire (**`58%` de tokens en moins**) ; 52,815 contre 103,443 sur une série alternée de 11 exécutions (**`~49%` de tokens en moins**).
- **Latence mesurée sur dépôts réels (2,419–2,754 sessions, 179k–358k messages, 1.9–5.7 Go) :** 0.7–0.8 ms médiane en processus (~15 ms sur le corpus LongMemEval-S), `~0.2–0.25 s` CLI de bout en bout avec contrôle de fraîcheur, `~50 ms` sans modification nouvelle, taille d'index ~`4%` (232 Mo pour 5.7 Go ; 185 Mo compacté pour 19k sessions).

| Modèle | Historique antérieur à l'installation | Étape de capture | Dépendance d'exécution | Restauration de fichiers |
| --- | --- | --- | --- | --- |
| **deja-vu** (index des transcriptions) | Dépôts complets sur 57 clients | Aucune | Binaire Go unique | `deja restore <path>` |
| Serveurs MCP d'enregistrement futur | Démarrent à vide | Écritures explicites / hooks d'observation | Démon en arrière-plan / appels LLM | Non |
| Grep brut sur les transcriptions | Journaux complets | Aucune | Recherche manuelle, beaucoup de bruit | Non |

Détails méthodologiques dans [méthodologie de comparaison](https://vshulcz.github.io/deja-vu/guide/compare.html).

</details>

## Configuration et FAQ

<details>
<summary><b>Fichiers de configuration sous ~/.config/deja</b></summary>

- `policy.json` (`DEJA_POLICY_FILE`) : règles d'activation par origine (`local`/`imported` pour `search`/`mcp`/`auto`), motifs `ignore`, `auto_index`, `search_only`.
- `exclude` : lignes par nom de projet, motif de chemin ou `harness:<name>` (`DEJA_EXCLUDE_PROJECTS`, `DEJA_EXCLUDE_HARNESSES`).
- `projects` : associations `<path> = <name>` regroupant plusieurs worktrees sous un même projet.
- `rules.md` : règles permanentes synchronisées vers les fichiers d'instructions via `deja rules sync`.
- Portée des hooks : `DEJA_RECALL=safe` (par défaut, plafond 2 Ko / 3 sessions), `aggressive` (4 Ko / 6 sessions) ou `off`.

</details>

<details>
<summary><b>Dépôts multi-checkout et désinstallation complète</b></summary>

Regroupez vos checkouts dans `~/.config/deja/projects` (`~/work/repo = work`) puis lancez `deja index --rebuild`. Pour supprimer intégralement données et hooks installés :

```sh
deja uninstall --all
rm -rf ~/.cache/deja ~/.local/share/deja ~/.config/deja
```

</details>

## Documentation

- [Démarrage rapide](https://vshulcz.github.io/deja-vu/guide/getting-started.html) · [Architecture](../ARCHITECTURE.md) · [Référence CLI et configuration](https://vshulcz.github.io/deja-vu/guide/commands.html)
- [Reprise après compaction](../compaction.md) · [Modèle de sécurité](../SECURITY-MODEL.md) · [Registre des formats de session](https://vshulcz.github.io/deja-vu/registry/README.html)
- [Où sont stockées les sessions](https://vshulcz.github.io/deja-vu/guide/where-sessions-are-stored.html) · [Benchmarks](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)

## Contribuer et support

Exécutez `make build test lint` avant d'ouvrir une PR ; voir [CONTRIBUTING.md](../../CONTRIBUTING.md) et [ROADMAP.md](../../ROADMAP.md). Les nouveaux parsers partent de [`docs/ARCHITECTURE.md#source-parsers`](../ARCHITECTURE.md#source-parsers).

Signalez les bugs dans [GitHub Issues](https://github.com/vshulcz/deja-vu/issues) et les failles de sécurité selon [SECURITY.md](../../SECURITY.md).

MIT © [Vladislav Shulcz](https://github.com/vshulcz)

<!-- source-sha256: fbedb50a27996275 -->
