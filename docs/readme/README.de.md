<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo-dark.svg">
    <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo.svg" width="240" alt="deja-vu">
  </picture>
</p>

<p align="center"><b>Sofortiger lokaler Speicher für Claude Code, Codex, Cursor, OpenCode, Gemini CLI (+52 weitere) — liest die Session-Logs, die bereits auf deiner Platte liegen.</b><br>
Agent-übergreifender Handoff &middot; verschlüsselter SSH-Sync zwischen Rechnern &middot; <b>0</b> LLM-Aufrufe, <b>$0</b> API-Kosten &middot; lokaler invertierter Index &middot; eine Go-Binary.</p>

<!-- lang-switcher:start -->
<p align="center"><a href="../../README.md">English</a> | <a href="README.zh.md">简体中文</a> | <a href="README.zh-TW.md">繁體中文</a> | <a href="README.ja.md">日本語</a> | <a href="README.ko.md">한국어</a> | <a href="README.es.md">Español</a> | <a href="README.pt.md">Português</a> | <a href="README.fr.md">Français</a> | Deutsch | <a href="README.ru.md">Русский</a> | <a href="README.tr.md">Türkçe</a> | <a href="README.hi.md">हिन्दी</a></p>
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
  <a href="https://vshulcz.github.io/deja-vu/">Website</a> &middot; <a href="https://vshulcz.github.io/deja-vu/view/">Live-Demo</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/getting-started.html">Doku</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/benchmarks.html">Benchmarks</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/compare.html">Vergleich</a> &middot; <a href="../ARCHITECTURE.md">Architektur</a>
</p>
<!-- badges:end -->

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif" width="720" alt="deja-vu beantwortet eine Frage aus früherer Session-Historie"></p>

<!-- install-hero:start -->
```sh
brew install deja-vu && deja install --auto
npx @vshulcz/deja-vu install --auto                # installieren und erkannte Agenten automatisch verdrahten (~10 s)
sh -c 'installer=$(curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh) && sh -c "$installer" install.sh --install-auto'
```

<sub>Auch via Homebrew, Scoop/winget sowie native Plugins für Claude Code, Codex, Gemini CLI und opencode — siehe <a href="#install">Installation</a>.</sub>
<!-- install-hero:end -->

```sh
$ deja "jwt refresh token"             # lexikalische & strukturelle Suche über 57 Coding-Agenten
$ deja handoff --to codex              # Ziel, Entscheidungen & offene Arbeit zwischen Agenten übergeben
$ deja sync ssh devbox                 # verschlüsselte Sessions & Erinnerungen per SSH abgleichen
$ deja restore internal/auth/jwt.go    # vor git commit überschriebene Edit-Spans wiederherstellen
$ deja blame internal/auth/jwt.go:42   # verfolgen, welche Agent-Session eine Zeile geschrieben hat
```

## Überblick

Coding-Agenten speichern Transkripte bereits lokal in JSONL- und SQLite-Stores (`~/.claude`, `~/.codex`, Cursor `state.vscdb`, OpenCode, Gemini CLI, Hermes und die übrigen unterstützten Harnesses). `deja` indiziert diese Transkripte direkt vor Ort in einen Append-Only-Invertierten-Index unter `~/.cache/deja` und stellt den Verlauf per Terminal-TUI, CLI, MCP-Server und Lifecycle-Hooks bereit.

- **Funktioniert ab Tag eins rückwirkend.** Bestehende Transkripte aller [57 Agenten](#supported-harnesses) sind sofort durchsuchbar, ohne Hintergrund-Daemon und ohne API-Keys.
- **Überlebt `/compact` und Kontext-Resets.** Erfasst vor der Komprimierung laufende Aufgaben, getroffene Entscheidungen, Dateien und Prüfkommandos und injiziert im nächsten Zug ein begrenztes Recovery-Paket ([Details](../compaction.md)).
- **Agent-übergreifender Handoff (`deja handoff`).** Überträgt Ziel, Regeln, berührte Dateien, bestandene Checks und offene Punkte zwischen Harnesses.
- **Verschlüsselter SSH-Sync zwischen Rechnern (`deja sync ssh`).** Synchronisiert verschlüsselte Session-Deltas, gepinnte Notizen und Tombstones per SSH zwischen Arbeitsplatz und Devbox.
- **Code-Wiederherstellung & Zuordnung (`deja restore`, `deja blame`).** Indiziert aufgezeichnete Edit-Spans, geöffnete Dateien und Befehle mit Exit-Code, um überschriebene uncommittete Änderungen zurückzuholen und Commits/Zeilen auf Sessions zurückzuführen.
- **Entscheidungslebenszyklus & Veralterungsprüfung.** Team-Wissenskarten lassen sich per `deja remember --scope team --topic <key>` aktualisieren oder mit `deja team retract <id>` zurückziehen; die Suche warnt, wenn sich referenzierte Dateien seit der Session geändert haben.
- **Geteilter Team-Speicher über Git.** `deja remember --scope team` teilt redigierte Entscheidungen und Sackgassen über ein separates Team-Git-Repo ohne Dateien im Codebaum ([Details](#team-memory)).
- **Inkrementelle Indizierung & Redaktion.** Append-only `records.bin`, Token-Bucket-Overlays und `manifest.gob` mit Watermark halten erneute Frischeprüfungen bei ~50 ms und die Indexgröße bei ~4% auf Multi-GB-Stores; bekannte Geheimnisse werden beim Indizieren maskiert ([Architektur](../ARCHITECTURE.md), [Datenschutz](#privacy)).

<!-- compare:start -->
### Vergleich

<p align="center">
  <a href="https://vshulcz.github.io/deja-vu/guide/day-zero.html">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison-dark.png">
      <source media="(prefers-color-scheme: light)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png">
      <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png" alt="Day-zero recall, cold index build time, MCP schema overhead, and repeat-task token spend across coding-agent memory tools" width="100%">
    </picture>
  </a>
</p>

| Tool | Bestehender Verlauf (Tag 0) | LLM / Key nötig | MCP-Schema-Overhead / Turn | 19,195 Sessions bauen | Laufzeit-Footprint |
| --- | --- | --- | --- | --- | --- |
| **deja-vu** | **Ja** — 57 Agenten (`36/100` hit@5) | **Nein** (`$0`) | **477 Tokens** (1 Tool) | **13.6 s** (`97 ms` p50) | **18.6 MB** Go-Binary, kein Daemon |
| [claude-mem](https://github.com/thedotmack/claude-mem) | Nein — startet leer (`0/100`) | Ja (Model-Observer) | 2,307 Tokens (15 Tools) | — (nur vorwärts) | Bun-Worker + SQLite + Chroma |
| [MemPalace](https://github.com/MemPalace/mempalace) | Über `mine` (`20/100` hit@5) | Lokale Embeddings | 8,183 Tokens (45 Tools) | ≈3 h (`2.6 s` p50) | 312 MB + 168 MB Modell + Chroma |
| [agentmemory](https://github.com/rohitg00/agentmemory) | Claude JSONL Import (`34/100`) | Optional (BM25 ohne Key) | 745 Tokens (7 Tools) | 95 s (`145 ms` p50) | 689 MB npm + 28 MB Engine, 4 Ports |
| [Mem0](https://github.com/mem0ai/mem0) | Nein — zeichnet nur neu auf | Ja (`gpt-5-mini` / API) | Hosted / Docker / SDK | — (nur vorwärts) | Cloud-API oder Docker-Server |

<sub>Jeder Treiber, Korpus und `tools/list`-Token-Zähler (`tiktoken o200k_base`) liegt in diesem Repo — [Day-Zero-Benchmark](https://vshulcz.github.io/deja-vu/guide/day-zero.html) &middot; [vollständiger Vergleich](https://vshulcz.github.io/deja-vu/guide/compare.html) &middot; [LongMemEval &amp; LoCoMo](https://vshulcz.github.io/deja-vu/guide/benchmarks.html).</sub>
<!-- compare:end -->

## Interaktive Suche

Ein Aufruf von `deja` ohne Argumente öffnet die Terminal-Suche mit Sessions zu uncommitteten Änderungen zuerst.

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/tui.gif" width="720" alt="Interaktive Terminalsuche und Agent-übergreifender Handoff"></p>

- **Navigieren:** `↑↓` wählt eine Session, `↵` öffnet an der Fundstelle, `/` sucht im Transkript, `]` / `[` springt zwischen Turns, `^s` schaltet Relevanz-/Datumssortierung um (`deja search --sort date`).
- **Filtern:** Präfix nach Agent (`codex:`), Zeitraum (`today`, `yesterday`, `week`, `month`) oder Projekt (`in:<project>`).
- **Aktionen:** `r` setzt im nativen Harness fort; `o` übergibt an einen anderen Agenten; `tab` wechselt zwischen aktuellem Projekt, allen Projekten und **Deleted** (gelöschte, im Index verbliebene Transkripte; `R` stellt wieder her, `D` löscht, `?` zeigt Tastenkürzel).

<a id="install"></a>

## Installation

`install.sh` installiert das Binary nach `~/.local/bin`; `deja install --auto` verbindet MCP-Recall und Hooks mit erkannten Agenten und erstellt den ersten Index (~10 s).

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/banner.png" width="700" alt="Index-Zusammenfassung beim ersten Lauf und Beispielabfrage"></p>

<details>
<summary><b>Paketmanager, Windows (Scoop / winget), native Plugin-Bundles und Nur-Binary-Setup</b></summary>

Weitere Installationswege: `brew install deja-vu`, `mise use -g aqua:vshulcz/deja-vu`, `nix run github:numtide/llm-agents.nix#deja-vu`, `go install github.com/vshulcz/deja-vu/cmd/deja@latest` oder direkt `npx @vshulcz/deja-vu "query"` ohne feste Installation. Desktop-MCP-Clients können das signierte `.mcpb`-Bundle aus dem [aktuellen Release](https://github.com/vshulcz/deja-vu/releases/latest) öffnen.

Codex CLI, opencode, Claude Code, Gemini CLI, Qwen und OpenClaw unterstützen zudem native Marketplace-/Registry-Installationen (neben [`cursor-plugin/`](../../cursor-plugin/) für Cursor und [`antigravity-plugin/`](../../antigravity-plugin/) für Antigravity; Copilot CLI installiert aus dem Bundle nur den Skill — für Hooks und MCP `deja install copilot-auto` ausführen):

```sh
claude plugin marketplace add vshulcz/deja-vu && claude plugin install deja-vu@deja-vu
codex plugin marketplace add https://github.com/vshulcz/deja-vu && codex plugin add deja-vu@deja-vu
gemini extensions install https://github.com/vshulcz/deja-vu
opencode plugin add opencode-deja
```

`install.sh` richtet sich an macOS sowie Linux und bricht unter Windows mit `unsupported OS` ab. Installiere unter Windows über Scoop oder winget oder entpacke `deja-vu_<version>_windows_amd64.zip` aus dem [aktuellen Release](https://github.com/vshulcz/deja-vu/releases/latest) in `PATH`:

```powershell
scoop install deja-vu
winget install vshulcz.deja-vu
```

Das Binary allein funktioniert für Indizierung, Suche, `show`, `ctx` und `blame` vollständig ohne Harness-Verdrahtung; `deja install` zum Einrichten von MCP und Hooks ist optional. Ohne Einrichtung meldet `deja doctor` erkannte MCP-Ziele als `config missing` oder `not-wired`. `deja install` legt außerdem `~/.agents/skills/deja-search/SKILL.md` ([`skills/deja-search/SKILL.md`](../../skills/deja-search/SKILL.md)) für Harnesses mit CLI-Skills statt MCP an. `deja install --all` richtet MCP ohne Session-Start-Hooks ein; Details im [Agent-Setup-Guide](https://vshulcz.github.io/deja-vu/guide/agents.html).

</details>

<details>
<summary>Ziele für benutzerweite Instruktionen</summary>

`install` schreibt zudem benutzerweite Instruktionen für erkannte Agenten: Claude Code, Codex, opencode, Gemini CLI, Antigravity, Qwen, GigaCode CLI, Kimi Code, pi, Senpi, Copilot, VS Code Copilot Chat, Goose, OpenClaw, Hermes, Roo Code, omp, Amp, prime-agent, DeepSeek Harness, Continue, Crush, CodeBuddy Code, WorkBuddy, Zed, TRAE CLI, TRAE IDE, Muse Code, CodeWhale, ZCode und Junie erhalten jeweils ihre eigene Regeldatei (bzw. unter `XDG_CONFIG_HOME`). Ein erneuter Lauf aktualisiert nur den Skill oder markierten Block, ohne Nutzertext anzutasten. Mit `deja install --all --no-guidance` deaktivierbar; Grok Build, Devin CLI und Ante lesen den gemeinsamen Skill unter `~/.agents/skills` (die daneben angelegte `~/.grok/GROK.md` ist für die Community-CLI gleichen Namens). Cursor hat keine benutzerweite Instruktionsdatei und nutzt daher `~/.agents/skills` bedarfsweise. Kilo Code, gajae-code, Kimchi, Command Code, Cherry Studio und Reasonix erhalten den Skill, MiniMax Code über das Plugin-Paket und Kiro Skill samt Steering-Datei aus seinem Installationsziel.

</details>

<a id="team-memory"></a>

## Team-Speicher

Um geprüfte Projektentscheidungen, Sackgassen und Übergaben über ein eigenes Team-Git-Repository zu teilen, ohne Dateien im Produkt-Codebaum abzulegen:

```text
$ deja team init --remote git@git.example.com:acme/team-memory.git
$ deja remember --scope team --kind decision --topic db-pool "Keep max_conns=16 on pgbouncer transaction pooling"
$ deja team sync
```

Teammitglieder verbinden sich auf jedem Git-Host oder Bare-Remote mit `deja team join <git-url>`. Einträge werden vor dem Schreiben bereinigt (Secrets, lokale Home-Pfade und private Hosts werden maskiert oder blockiert), pro Mitglieds-Shard in JSONL gespeichert und mit Vertrauensstufen sowie Git-Blob-Hash-Veraltungsprüfung geladen. Siehe [Befehlsreferenz](https://vshulcz.github.io/deja-vu/guide/commands.html).

In GitHub Actions direkt ohne separaten Installationsschritt nutzbar:

```yaml
- uses: vshulcz/deja-vu@main
  with:
    args: doctor --fail-on-secrets
```

<a id="privacy"></a>

## Datenschutz

Indizierung und Suche laufen vollständig lokal ohne Remote-Inferenz. Netzwerkverbindungen entstehen nur bei explizitem `deja update` / `deja sync ssh`, Versionschecks in `deja doctor`, konfigurierten `deja embed`-Endpunkten sowie einer täglichen Release-Prüfung (`DEJA_OFFLINE=1` oder `DEJA_NO_UPDATE_NOTICE=1` schaltet sie ab).

Bekannte Zugangsdatenmuster (Cloud-/Provider-Keys, Bearer-Tokens, JWTs, PEM/PGP-Blöcke, Credentials in URLs, CLI-Passwortflags, hoch-entropische Zuweisungen) werden beim Indizieren durch `[redacted:<kind>]` ersetzt, während der Kontext durchsuchbar bleibt. `deja secrets [--scrub]` prüft und bereinigt wahlweise Original-Transkripte (inkl. Backup). `deja forget` schließt Sessions dauerhaft aus, `~/.config/deja/exclude` filtert Projekte oder ganze Harnesses (`harness:opencode`). Details in [`docs/SECURITY-MODEL.md`](../SECURITY-MODEL.md).

## CLI & MCP

```text
$ deja "jwt refresh token"
[claude] api        · Jul 8 · 8f31c0a9 — 2 matches
  login started failing after refresh token rotation; jwt kid mismatch in tests
  fixed by reloading jwks cache after rotateKey and adding a clock-skew test
[codex]  web        · Jul 1 · b77d91e2 — 1 match
  refresh token cookie needed SameSite=Lax in local callback flow
```

| Befehl | Zweck |
| --- | --- |
| `deja <query>` | Mehrfachwort-AND und Phrasensuche über alle Stores mit Fallback auf Wortformen/ähnliche Schreibweisen (`code` findet `opencode`). Unterstützt `--sort date`, `--harness`, `--project`, `--since`, `--role`. |
| `deja` | Interaktive TUI-Suche starten. |
| `deja handoff [id]` | Aktiven Aufgaben-Stopppunkt rekonstruieren (`handoff`) oder Übergabepaket zwischen Agenten ausgeben (`--to <harness>`, `--all`). |
| `deja blame <path>[:line\|rev\|range]` | Sessions für eine Datei anzeigen, Zeile per Git-Commit + Edit-Spans zuordnen (`--attribution`, `--json`) oder Commit-Herkunft prüfen. |
| `deja review [rev\|range]` | Frühere Sessions und kuratierte Notizen zu geänderten Dateien im Diff oder Commit-Bereich anzeigen. |
| `deja how <tool>` | Bisher beobachtete Befehlsaufrufe und Flags in dieser Umgebung. |
| `deja fix <error>` | Aufgezeichnete Reparaturkommandos, die nach derselben Fehlermeldung erfolgreich waren (nie destruktiv). |
| `deja team <subcommand>` | Geteiltes Teamwissen über Git (`init`, `join`, `sync`, `status`, `search`, `show`, `verify`, `retract`, `queue`, `leave`). |

<details>
<summary>Session-Inspektion, Kuration, Sync und Diagnose</summary>

| Befehl | Zweck |
| --- | --- |
| `deja ctx <query>` | Markdown-Digest mit geänderten Code-Spans für Prompt-Injektion. |
| `deja recall <words>` | Dieselbe ~4-KB-Snippet-Seite wie im MCP-`recall`-Modus (`DEJA_RECALL_GLOBAL=1` entfernt Projektgewichtung). |
| `deja orient` | Zeigt die letzten Befehle, betroffene Dateien und wiederkehrende Fehler. Mit `--since 7d --json` erhalten Sie die Ergebnisse der letzten sieben Tage mit Verweisen auf die jeweiligen Sessions. |
| `deja resume <id>` | Session im nativen Agenten wieder öffnen (`--app` öffnet Codex Desktop). |
| `deja restore <path>` | Überschriebenen, uncommitteten `old_string`-Edit-Span wiederherstellen, ohne automatisch zu überschreiben. |
| `deja remember "<fact>"` | Dauerhafte lokale Notiz oder Team-Karte speichern (`--scope`, `--kind`, `--topic`, `--tag`, `--project`). |
| `deja sync export\|import\|ssh` | Idempotenter Append-only-Abgleich per Watermark zwischen Rechnern. |
| `deja stats` | Speicher-Telemetrie und Index-Statistiken anzeigen. |
| `deja secrets [--scrub]` | Geheime Muster in Quell-Transkripten melden oder bereinigen. |
| `deja rules [sync\|candidates]` | Dauerregeln aus `~/.config/deja/rules.md` synchronisieren oder Korrektur-Turns prüfen. |
| `deja doctor [--sources\|--secrets\|--json]` | Aufbewahrung, gelöschte Sessions, wiederherstellbare Spans und Hook-/MCP-Verdrahtung prüfen. |
| `deja doctor [--deep]` / `deja mcp` | Store-Parität prüfen und stdio- (`--http` für Streamable HTTP) MCP-Server starten. |

</details>

Referenz: [CLI-Befehle](https://vshulcz.github.io/deja-vu/guide/commands.html) · [JSON-Schema](../json-output.md).

### MCP-Tools

`deja mcp` stellt **ein einziges Tool** `deja` bereit, über `mode` gesteuert (477 Schema-Tokens pro Zug; die früheren sechs Tool-Namen bleiben bei `tools/call` kompatibel). `deja mcp --context-search` liefert das einzelne Tool `context_search` für Qwen Codes External Context MCP Profile v1 ([Details](../registry/qwen.md)).

<details>
<summary>Tool-Schema und Modi</summary>

| Tool | Argumente | Rückgabe |
| --- | --- | --- |
| `deja` | `mode`, `q`, `scope?`, `kind?`, `topic?`, `body?`, `harness?`, `project?`, `since?`, `limit?`, `offset?`, `role?` | Modus-spezifische, größenbegrenzte Nutzlast. |

| Modus | `q` | Weitere Argumente | Rückgabe |
| --- | --- | --- | --- |
| `recall` | 1–3 exakte Begriffe (Pfad, Fehler, Flag, Symbol) | `harness?`, `scope?`, `limit?`, `offset?` | Kompakte Snippets bis max. 4 KB. |
| `context` | Suchbegriffe oder Session-ID | `harness?` | Längenbegrenzte Zusammenfassung mit geänderten Codeabschnitten. |
| `show` | Exakte Session-ID | `harness` (Pflichtfeld), `role?` (`user` / `assistant`), `offset?`, `limit?` | [Indexierter Dialog](../INTEGRATING.md#reading-a-session-over-mcp). `next_offset` als `offset` übergeben, bis der Wert `null` ist. |
| `blame` | Dateipfad (optional `:line`), Commit oder `rev..rev`-Bereich | `harness?`, `project?`, `scope?`, `since?`, `limit?`, `all?` | Sessions, Zeilenzuordnung oder Commit-Herkunft. |
| `fix` | Exakte Fehlermeldung | `scope?`, `limit?` | Erfolgreiche Kommandos nach derselben Fehlermeldung. |
| `how` | Befehls- oder Tool-Name (z. B. `go test`) | `project?`, `scope?`, `limit?` | Hier beobachtete Aufrufe und Flags. |
| `orient` | Leer oder Projektthema | `project?`, `scope?`, `since?`, `limit?` | Häufige Projektbefehle, aktive Dateien und wiederkehrende Fehler. |
| `remember` | Fakt oder Entscheidung | `project?`, `scope?`, `kind?`, `topic?`, `body?`, `tags?` | Speichert eine lokale Notiz oder Team-Karte. |
| `handoff` | Session-ID, Agentenname oder leer für Stopppunkt | `harness?`, `project?`, `scope?` | Strukturiertes Aufgabenpaket oder aktueller Projekt-Stopppunkt. |
| `review` | Arbeitsbaum, Diff oder Revision | `harness?`, `project?`, `scope?`, `limit?` | Frühere Sessions und Notizen zu geänderten Dateien. |

</details>

<a id="supported-harnesses"></a>

## Unterstützte Agenten

Alle 57 unterstützten Coding-Agenten teilen sich denselben Index, dasselbe CLI und denselben MCP-Server (`DEJA_*_ROOT` und Upstream-Umgebungsvariablen werden ausgewertet; [Session-Format-Registry](https://vshulcz.github.io/deja-vu/registry/README.html)). TRAE IDE legt Transkripte in einer verschlüsselten Datenbank ab; `deja install trae-ide` richtet MCP und Skills ein (plus Hooks über `trae-ide-auto` nach Aktivierung in den IDE-Einstellungen), ohne Transkripte zu lesen.

<!-- matrix:start -->
Claude Code &middot; Codex CLI &middot; Cursor &middot; opencode &middot; Gemini CLI &middot; Antigravity &middot; OpenClaw &middot; Hermes &middot; Zed &middot; aider &middot; Amp &middot; Ante &middot; FreeHand &middot; Cherry Studio &middot; Claw Code &middot; Cline &middot; CodeArts Desktop &middot; CodeBuddy Code &middot; CodeWhale &middot; Command Code &middot; Continue &middot; Copilot CLI &middot; VS Code Copilot Chat &middot; Crush &middot; DeepSeek Harness &middot; Devin CLI &middot; Doubao &middot; gajae-code &middot; Goose &middot; Grok Build &middot; JetBrains AI Assistant &middot; Junie &middot; Kilo Code &middot; Kimchi Coding &middot; Kimi Code &middot; Kiro &middot; MiniMax Code &middot; MiMo-Code &middot; Muse Code &middot; TeleAgent &middot; Omnigent &middot; omp (Oh My Pi) &middot; Orca &middot; pi &middot; PI-Desktop &middot; Pi Roam &middot; prime-agent (PrimeIntellect) &middot; Qoder &middot; Qwen Code &middot; GigaCode CLI &middot; Reasonix &middot; Roo Code &middot; Senpi &middot; TRAE CLI &middot; Windsurf / Devin Desktop &middot; ZCode &middot; Zenflow.

<details>
<summary>Was jeder Agent unterstützt</summary>

| Agent | MCP recall | Auto-recall | Skill | Command | Resume | Handoff | Voraussetzung |
| --- | :-: | :-: | :-: | :-: | :-: | :-: | --- |
| aider | ⚠ | ✅ | ✕ | ⚠ | ✕ | ✅ | deja install aider |
| Amp | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | threads from 0.0.1774963753 on live on ampcode.com; deja reads those its plugin has written out, and older local ones |
| Ante | ✅ | ✕ | ✅ | ✅ | ✅ | ✅ | — |
| FreeHand | ✅ | ✅ | ✅ | ✕ | ✕ | einfügen | — |
| Antigravity | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Cherry Studio | ✅ | ✅ | ✅ | ✕ | ✕ | einfügen | import the server once in Settings -> MCP; enable the skill for the agent |
| Claude Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Claw Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Cline | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| CodeArts Desktop | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | einfügen | — |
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
| Doubao | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | einfügen | — |
| Gemini CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| gajae-code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Goose | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | deja install goose |
| Grok Build | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (grok-dev store) |
| Hermes | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| JetBrains AI Assistant | ✅ | ⚠ | ⚠ | ⚠ | ✕ | einfügen | none |
| Junie | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kilo Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI store |
| Kimchi Coding | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kimi Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Kiro | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| MiniMax Code | ✅ | ✅ | ✅ | ✕ | ✅ | ✅ | the MiniMax Code CLI (`mcode`) for `deja resume` and `deja handoff --to mcode --exec`; `sqlite3` for the session's workspace |
| MiMo-Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Muse Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TeleAgent | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | einfügen | sqlite3 |
| Omnigent | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| omp (Oh My Pi) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| OpenClaw | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (2026.8+ store); zstd for .zst archives and compressed events (2026.9.9+) |
| opencode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Orca | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| pi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| PI-Desktop | — | — | — | — | — | einfügen | sqlite3 (project metadata) |
| Pi Roam | — | — | — | — | ✕ | einfügen | sqlite3 |
| prime-agent (PrimeIntellect) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Qoder | ✅ | ✅ | ✅ | — | ✅ | einfügen | none |
| Qwen Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| GigaCode CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Reasonix | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | zstd for 1.x sessions |
| Roo Code | ✅ | ✕ | ✅ | ✅ | ✅ | einfügen | roo CLI (editor tasks reopen in the editor) |
| Senpi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TRAE CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Windsurf / Devin Desktop | ✅ | ⚠ | ✅ | ✅ | ✕ | einfügen | none |
| ZCode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| Zed | ✅ | ✕ | ✅ | ✅ | ✕ | einfügen | sqlite3 + zstd |
| Zenflow | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | einfügen | sqlite3 |

✅ funktioniert &middot; — möglich, noch offen &middot; ✕ kein Mechanismus im Agenten &middot; ⚠ wartet auf Agenten &middot; ? ungeprüft

</details>
<!-- matrix:end -->

<details>
<summary><h3>Agenten mit eigenem Paket</h3></summary>

`deja install --auto` verdrahtet alle Integrationen direkt. Zusätzlich stehen native Ökosystem-Pakete bereit, die ohne doppelte Registrierung koexistieren:

<!-- packages:start -->
| Agent / Client | Paket | Installation |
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

**Optionaler Recall pro Turn für OpenClaw.** OpenClaw 2026.8.1 und neuer verlangen `hooks.allowConversationAccess` für den `before_prompt_build`-Hook des Plugins. Diese Berechtigung lässt deja den aktuellen Prompt mit seinem lokalen Sitzungsindex abgleichen und dem Modell relevanten Verlauf liefern. Recall beim Sitzungsstart funktioniert ohne diese Berechtigung. Zum Aktivieren ausführen:

```sh
openclaw config set plugins.entries.deja-vu.hooks.allowConversationAccess true
```

Eigenständige Agent-Skills (`npx skills add https://github.com/vshulcz/deja-vu --skill deja-search`, `openclaw skills install @vshulcz/deja-search`, `hermes skills install vshulcz/deja-vu/skills/deja-search`) nutzen das installierte `deja`-Binary.

</details>

## Semantische Suche (optional)

Setze `DEJA_EMBED_URL` für `deja embed` auf ein lokales Ollama, LM Studio oder einen OpenAI-kompatiblen Embeddings-Endpunkt, um hybrides Vektor-Reranking über BM25 zu aktivieren. Ohne konfigurierten oder erreichbaren Endpunkt laufen lexikalische Suche und MCP-Recall ganz normal weiter.

<details>
<summary>Endpunkt-Variablen, Präfixe und Sidecar-Speicher</summary>

```sh
export DEJA_EMBED_URL='https://api.openai.com/v1/embeddings'
export DEJA_EMBED_MODEL='text-embedding-3-small'
export OPENAI_API_KEY='sk-...'
deja embed
```

Ist `DEJA_EMBED_URL` nicht gesetzt, prüft `deja embed` `localhost:11434` und `localhost:1234`, sofern nicht `DEJA_EMBED_OFF=1` oder `DEJA_EMBED_URL=off` gesetzt ist. Nutze `DEJA_EMBED_KEY` für eigene Endpunkte (`OPENAI_API_KEY` wird ausschließlich an `https://api.openai.com` gesendet). Modelle mit Instruktionspräfix akzeptieren `DEJA_EMBED_QUERY_PREFIX` und `DEJA_EMBED_PASSAGE_PREFIX`.

Vektoren liegen neben `index.db` in `.vectors.bin`. Float32-Vektoren für ein 1,024-Dimensionen-Modell benötigen ca. 4 MB je 1k Nachrichten. Gesendet wird nur redigierter Text (gekürzt auf ~2k Zeichen).

</details>

## Benchmarks

88.9% hit@1 auf dem bereinigten LongMemEval-S-Set mit 470 Fragen (`88.2% hit@1`, `97.2% R@5` auf allen 500 Fragen), `71.9% hit@1` auf LoCoMo, `58%` weniger Tokens bei wiederholten Repo-Aufgaben und `0.7–0.8 ms` In-Process-Lookups (`go run ./scripts/bench recall`). Reproduzierbare Treiber liegen im Repo ([Benchmark-Guide](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)).

<!-- metrics:start -->
<table align="center">
<tr>
<td align="center" width="33%">Recall<br><b>97.2% R@5</b> (LongMemEval-S)<br><sub>alle 500 Fragen</sub></td>
<td align="center" width="33%">Token-Verbrauch<br><b>58% weniger Tokens</b> bei Wiederholungen<br><sub>53,558 vs 126,222 · 477 Schema-Tokens/Turn · 0 LLM-Aufrufe</sub></td>
<td align="center" width="33%">Geschwindigkeit<br><b>13.6 s</b> für 19,195 Sessions<br><sub>0.7–0.8 ms im Prozess · 26 ms erste Antwort · 97 ms p50</sub></td>
</tr>
</table>
<!-- metrics:end -->

```sh
go run ./scripts/bench recall     # 100-Abfragen bilingualer Ranking-Regressionstest
go run ./scripts/bench context    # 30 feste Aufgabenketten + Negativkontrollen
go run ./scripts/bench block      # Compaction- & Session-Start-Überlebensrate
go run ./scripts/bench prompt     # Per-Prompt-Trigger-Präzision & Fehlalarme
go run ./scripts/bench ingest     # Kosten für Append, Rewrite und Rename
go run ./scripts/bench read       # Skalierungsbenchmark der SQLite-Parser
```

<details>
<summary>Messwerte und Architekturvergleich</summary>

- **LongMemEval-S / LoCoMo:** Eingecheckte JSON-Artefakte unter [`docs/benchmarks/`](../benchmarks/) belegen `88.9% hit@1` (470 Fragen), `88.2% hit@1` / `97.2% R@5` (500 Fragen) sowie LoCoMo `71.9% hit@1`.
- **Token-Kosten (`Bench` A/B):** 53,558 vs 126,222 Tokens ohne Speicher (**`58%` weniger Tokens**); 52,815 vs 103,443 in alternierenden 11-Run-Reihen (**`~49%` weniger Tokens**).
- **Gemessene Store-Latenz (2,419–2,754 Sessions, 179k–358k Nachrichten, 1.9–5.7 GB):** 0.7–0.8 ms Median In-Process-Lookup (~15 ms auf LongMemEval-S-Heuhaufen), `~0.2–0.25 s` CLI End-to-End inkl. Frischeprüfung, `~50 ms` bei unverändertem Store, `4%` Indexgröße (232 MB auf 5.7 GB; 185 MB komprimiert bei 19k Sessions).

| Modell | Historie vor Installation | Capture-Schritt | Laufzeitabhängigkeit | Dateiwiederherstellung |
| --- | --- | --- | --- | --- |
| **deja-vu** (Transkript-Index) | Volle Stores über 57 Harnesses | Keine | Einzelne Go-Binary | `deja restore <path>` |
| Forward-Recording-MCP-Server | Startet leer | Explizite Writes / Observer-Hooks | Hintergrund-Worker / LLM-Calls | Nein |
| Rohes Transkript-Grep | Volle Logs | Keine | Manuelle Suche, viel Rauschen | Nein |

Details in der [Vergleichsmethodik](https://vshulcz.github.io/deja-vu/guide/compare.html).

</details>

## Konfiguration & FAQ

<details>
<summary><b>Konfigurationsdateien unter ~/.config/deja</b></summary>

- `policy.json` (`DEJA_POLICY_FILE`): Aktivierungsregeln nach Herkunft (`local`/`imported` für `search`/`mcp`/`auto`), `ignore`-Pfadglobs, `auto_index`, `search_only`.
- `exclude`: zeilenweise Projektnamen, Pfadmuster oder `harness:<name>` (`DEJA_EXCLUDE_PROJECTS`, `DEJA_EXCLUDE_HARNESSES`).
- `projects`: `<path> = <name>`-Zuordnungen, um mehrere Worktrees zu einem Projekt zusammenzufassen.
- `rules.md`: Dauerregeln, die per `deja rules sync` an installierte Regeldateien verteilt werden.
- Hook-Umfang: `DEJA_RECALL=safe` (Standard, 2 KB / 3 Sessions), `aggressive` (4 KB / 6 Sessions) oder `off`.

</details>

<details>
<summary><b>Multi-Checkout-Projekte & vollständige Deinstallation</b></summary>

Checkouts in `~/.config/deja/projects` bündeln (`~/work/repo = work`) und `deja index --rebuild` ausführen. Zum vollständigen Entfernen aller Daten und Hooks:

```sh
deja uninstall --all
rm -rf ~/.cache/deja ~/.local/share/deja ~/.config/deja
```

</details>

## Dokumentation

- [Erste Schritte](https://vshulcz.github.io/deja-vu/guide/getting-started.html) · [Architektur](../ARCHITECTURE.md) · [CLI- & Konfigurationsreferenz](https://vshulcz.github.io/deja-vu/guide/commands.html)
- [Compaction-Recovery](../compaction.md) · [Sicherheitsmodell](../SECURITY-MODEL.md) · [Session-Format-Registry](https://vshulcz.github.io/deja-vu/registry/README.html)
- [Wo Sessions gespeichert werden](https://vshulcz.github.io/deja-vu/guide/where-sessions-are-stored.html) · [Benchmarks](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)

## Mitwirken & Support

Vor einem Pull Request `make build test lint` ausführen; siehe [CONTRIBUTING.md](../../CONTRIBUTING.md) und [ROADMAP.md](../../ROADMAP.md). Neue Harnesses beginnen bei [`docs/ARCHITECTURE.md#source-parsers`](../ARCHITECTURE.md#source-parsers).

Fehler bitte in [GitHub Issues](https://github.com/vshulcz/deja-vu/issues) melden, Sicherheitslücken über [SECURITY.md](../../SECURITY.md).

MIT © [Vladislav Shulcz](https://github.com/vshulcz)

<!-- source-sha256: fbedb50a27996275 -->
