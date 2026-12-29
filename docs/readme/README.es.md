<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo-dark.svg">
    <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo.svg" width="240" alt="deja-vu">
  </picture>
</p>

<p align="center"><b>Memoria local instantánea para Claude Code, Codex, Cursor, OpenCode, Gemini CLI (+52 más) — lee los registros de sesión que ya tienes en disco.</b><br>
Traspaso entre agentes &middot; sincronización SSH cifrada entre equipos &middot; <b>0</b> llamadas a LLM, <b>$0</b> costo de API &middot; índice invertido local &middot; binario Go único.</p>

<!-- lang-switcher:start -->
<p align="center"><a href="../../README.md">English</a> | <a href="README.zh.md">简体中文</a> | <a href="README.zh-TW.md">繁體中文</a> | <a href="README.ja.md">日本語</a> | <a href="README.ko.md">한국어</a> | Español | <a href="README.pt.md">Português</a> | <a href="README.fr.md">Français</a> | <a href="README.de.md">Deutsch</a> | <a href="README.ru.md">Русский</a> | <a href="README.tr.md">Türkçe</a> | <a href="README.hi.md">हिन्दी</a></p>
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
  <a href="https://vshulcz.github.io/deja-vu/">Sitio web</a> &middot; <a href="https://vshulcz.github.io/deja-vu/view/">Demo en vivo</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/getting-started.html">Documentación</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/benchmarks.html">Benchmarks</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/compare.html">Comparativa</a> &middot; <a href="../ARCHITECTURE.md">Arquitectura</a>
</p>
<!-- badges:end -->

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif" width="720" alt="deja-vu respondiendo una pregunta desde el historial de sesiones"></p>

<!-- install-hero:start -->
```sh
brew install deja-vu && deja install --auto
npx @vshulcz/deja-vu install --auto                # instalar y conectar los agentes detectados (~10 s)
sh -c 'installer=$(curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh) && sh -c "$installer" install.sh --install-auto'
```

<sub>También vía Homebrew, Scoop/winget y plugins nativos para Claude Code, Codex, Gemini CLI y opencode — consulta <a href="#install">Instalación</a>.</sub>
<!-- install-hero:end -->

```sh
$ deja "jwt refresh token"             # búsqueda léxica y estructural en 57 agentes de programación
$ deja handoff --to codex              # transferir objetivo, decisiones y trabajo pendiente entre agentes
$ deja sync ssh devbox                 # sincroniza sesiones y memoria cifradas entre equipos por SSH
$ deja restore internal/auth/jwt.go    # recuperar ediciones sobrescritas antes de git commit
$ deja blame internal/auth/jwt.go:42   # rastrear qué sesión de agente escribió o reemplazó una línea
```

## Visión general

Los agentes de programación ya guardan sus transcripciones localmente en almacenes JSONL y SQLite (`~/.claude`, `~/.codex`, Cursor `state.vscdb`, OpenCode, Gemini CLI, Hermes y el resto de los clientes compatibles). `deja` indexa esas transcripciones directamente en un índice invertido append-only bajo `~/.cache/deja` y expone la memoria mediante TUI en terminal, CLI, servidor MCP y hooks de ciclo de vida.

- **Funciona desde el primer día sobre el historial existente.** Busca en transcripciones ya guardadas de los [57 agentes](#supported-harnesses) sin daemon de captura en segundo plano ni claves API.
- **Sobrevive a `/compact` y reinicios de contexto.** Extrae trabajo pendiente, decisiones tomadas, archivos tocados y comandos de verificación antes de compactar, e inyecta un paquete de recuperación acotado en el siguiente turno ([detalles](../compaction.md)).
- **Traspaso entre agentes (`deja handoff`).** Transfiere objetivo, reglas persistentes, archivos tocados, validaciones aprobadas y trabajo abierto de un cliente a otro.
- **Sincronización SSH cifrada entre máquinas (`deja sync ssh`).** Intercambia deltas de sesiones cifradas, memorias fijadas y registros eliminados entre estaciones de trabajo y devboxes remotos.
- **Recuperación de código y atribución (`deja restore`, `deja blame`).** Indexa fragmentos editados registrados, archivos leídos y comandos con código de salida para restaurar cambios sin commit sobrescritos y mapear commits o líneas a sus sesiones de origen.
- **Ciclo de vida de decisiones y detección de obsolescencia.** Las tarjetas de equipo por tema se actualizan con `deja remember --scope team --topic <key>` o se retiran con `deja team retract <id>`. La búsqueda avisa si los archivos referenciados cambiaron desde la sesión.
- **Memoria de equipo sobre Git.** `deja remember --scope team` comparte decisiones y callejones sin salida redactados en un repositorio Git dedicado para el equipo sin añadir archivos al código fuente ([detalles](#team-memory)).
- **Indexación incremental y redacción.** Un `records.bin` append-only, capas de buckets de tokens y `manifest.gob` con marca de agua mantienen las comprobaciones repetidas en ~50 ms y el índice en ~4% sobre almacenes de varios GB; los secretos conocidos se enmascaran al indexar ([arquitectura](../ARCHITECTURE.md), [privacidad](#privacy)).

<!-- compare:start -->
### Comparativa

<p align="center">
  <a href="https://vshulcz.github.io/deja-vu/guide/day-zero.html">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison-dark.png">
      <source media="(prefers-color-scheme: light)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png">
      <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png" alt="Day-zero recall, cold index build time, MCP schema overhead, and repeat-task token spend across coding-agent memory tools" width="100%">
    </picture>
  </a>
</p>

| Herramienta | Historial previo (día cero) | Requiere LLM / clave | Impuesto MCP / turno | Indexar 19,195 sesiones | Huella en ejecución |
| --- | --- | --- | --- | --- | --- |
| **deja-vu** | **Sí** — 57 agentes (`36/100` hit@5) | **No** (`$0`) | **477 tokens** (1 herramienta) | **13.6 s** (`97 ms` p50) | **18.6 MB** binario Go, sin demonio |
| [claude-mem](https://github.com/thedotmack/claude-mem) | No — empieza vacío (`0/100`) | Sí (observador con modelo) | 2,307 tokens (15 herramientas) | — (solo hacia adelante) | Worker Bun + SQLite + Chroma |
| [MemPalace](https://github.com/MemPalace/mempalace) | Vía `mine` (`20/100` hit@5) | Embeddings locales | 8,183 tokens (45 herramientas) | ≈3 h (`2.6 s` p50) | 312 MB + modelo 168 MB + Chroma |
| [agentmemory](https://github.com/rohitg00/agentmemory) | Importación JSONL Claude (`34/100`) | Opcional (BM25 sin clave) | 745 tokens (7 herramientas) | 95 s (`145 ms` p50) | 689 MB npm + 28 MB motor, 4 puertos |
| [Mem0](https://github.com/mem0ai/mem0) | No — solo graba en adelante | Sí (`gpt-5-mini` / API) | Cloud / Docker / SDK | — (solo hacia adelante) | API en la nube o servidor Docker |

<sub>Todos los drivers, corpus y el contador de tokens de `tools/list` (`tiktoken o200k_base`) están en este repo — [benchmark día cero](https://vshulcz.github.io/deja-vu/guide/day-zero.html) &middot; [comparativa completa](https://vshulcz.github.io/deja-vu/guide/compare.html) &middot; [LongMemEval y LoCoMo](https://vshulcz.github.io/deja-vu/guide/benchmarks.html).</sub>
<!-- compare:end -->

## Búsqueda interactiva

Ejecutar `deja` sin argumentos abre el buscador de terminal mostrando primero las sesiones vinculadas a cambios sin commit.

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/tui.gif" width="720" alt="Búsqueda interactiva en terminal y traspaso entre agentes"></p>

- **Navegar:** `↑↓` selecciona sesión, `↵` abre en la coincidencia, `/` busca dentro de la transcripción, `]` / `[` salta entre turnos, `^s` alterna relevancia/fecha (`deja search --sort date`).
- **Filtrar:** prefija por agente (`codex:`), rango temporal (`today`, `yesterday`, `week`, `month`) o proyecto (`in:<proyecto>`).
- **Actuar:** `r` reanuda en el cliente nativo; `o` traspasa a otro agente; `tab` cambia entre el proyecto actual, todos los proyectos y **Deleted** (transcripciones conservadas tras borrarse en el cliente origen; `R` restaura, `D` elimina, `?` muestra atajos).

<a id="install"></a>

## Instalación

`install.sh` instala el binario en `~/.local/bin`; `deja install --auto` conecta la recuperación MCP y hooks en los agentes detectados y genera el índice inicial (~10 s).

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/banner.png" width="700" alt="Resumen del primer indexado y consulta de ejemplo"></p>

<details>
<summary><b>Gestores de paquetes, Windows (Scoop / winget), plugins nativos y uso solo binario</b></summary>

Otras vías de instalación: `brew install deja-vu`, `mise use -g aqua:vshulcz/deja-vu`, `nix run github:numtide/llm-agents.nix#deja-vu`, `go install github.com/vshulcz/deja-vu/cmd/deja@latest`, o ejecutar `npx @vshulcz/deja-vu "consulta"` sin instalar nada. Los clientes MCP de escritorio pueden abrir el paquete `.mcpb` firmado desde la [última versión](https://github.com/vshulcz/deja-vu/releases/latest).

Codex CLI, opencode, Claude Code, Gemini CLI, Qwen y OpenClaw también admiten sus registros nativos de plugins (junto con [`cursor-plugin/`](../../cursor-plugin/) para Cursor y [`antigravity-plugin/`](../../antigravity-plugin/) para Antigravity; Copilot CLI instala solo la skill desde el paquete — ejecuta `deja install copilot-auto` para activar hooks y MCP):

```sh
claude plugin marketplace add vshulcz/deja-vu && claude plugin install deja-vu@deja-vu
codex plugin marketplace add https://github.com/vshulcz/deja-vu && codex plugin add deja-vu@deja-vu
gemini extensions install https://github.com/vshulcz/deja-vu
opencode plugin add opencode-deja
```

`install.sh` es solo para macOS y Linux y se detiene en Windows con `unsupported OS`. En Windows instala con Scoop o winget, o descomprime `deja-vu_<version>_windows_amd64.zip` de la [última versión](https://github.com/vshulcz/deja-vu/releases/latest) en tu `PATH`:

```powershell
scoop install deja-vu
winget install vshulcz.deja-vu
```

El binario independiente cubre completamente indexación, búsqueda, `show`, `ctx` y `blame` sin configurar clientes; ejecutar `deja install` para añadir MCP y hooks es opcional (`optional`). Sin configuración previa, `deja doctor` informa `config missing` o `not-wired` en los objetivos MCP detectados. `deja install` escribe `~/.agents/skills/deja-search/SKILL.md` ([`skills/deja-search/SKILL.md`](../../skills/deja-search/SKILL.md)) para clientes basados en skills CLI. `deja install --all` configura MCP sin hooks de inicio de sesión; más detalles en la [guía de agentes](https://vshulcz.github.io/deja-vu/guide/agents.html).

</details>

<details>
<summary>Destinos donde se escriben instrucciones de usuario</summary>

`install` también escribe reglas de uso a nivel de usuario en los agentes detectados: Claude Code, Codex, opencode, Gemini CLI, Antigravity, Qwen, GigaCode CLI, Kimi Code, pi, Senpi, Copilot, VS Code Copilot Chat, Goose, OpenClaw, Hermes, Roo Code, omp, Amp, prime-agent, DeepSeek Harness, Continue, Crush, CodeBuddy Code, WorkBuddy, Zed, TRAE CLI, TRAE IDE, Muse Code, CodeWhale, ZCode y Junie reciben su propio archivo de reglas (o bajo `XDG_CONFIG_HOME`). Las ejecuciones repetidas actualizan solo la skill o el bloque delimitado por deja sin tocar texto propio. Usa `deja install --all --no-guidance` para omitirlo; Grok Build, Devin CLI y Ante leen la skill compartida en `~/.agents/skills` (con `~/.grok/GROK.md` al lado para el CLI homónimo). Cursor carece de archivo global único de instrucciones, así que recibe `~/.agents/skills` y lo carga cuando resulta relevante. Kilo Code, gajae-code, Kimchi, Command Code, Cherry Studio y Reasonix reciben una skill, MiniMax Code se entrega en el plugin y Kiro recibe una skill y un archivo steering en su ruta de instalación.

</details>

<a id="team-memory"></a>

## Memoria de equipo

Para compartir decisiones comprobadas, callejones sin salida y traspasos mediante un repositorio Git dedicado para el equipo sin añadir archivos al árbol del proyecto:

```text
$ deja team init --remote git@git.example.com:acme/team-memory.git
$ deja remember --scope team --kind decision --topic db-pool "Keep max_conns=16 on pgbouncer transaction pooling"
$ deja team sync
```

Los compañeros se conectan con `deja team join <git-url>` en cualquier servidor Git o repositorio bare. Las entradas se limpian antes de escribir (secretos, rutas locales de inicio y hosts privados se redactan o bloquean), se guardan por miembro en JSONL y se cargan con niveles de confianza y comprobación de vigencia mediante hash de blob Git. Consulta la [guía de comandos](https://vshulcz.github.io/deja-vu/guide/commands.html).

En GitHub Actions también se ejecuta sin paso previo de instalación:

```yaml
- uses: vshulcz/deja-vu@main
  with:
    args: doctor --fail-on-secrets
```

<a id="privacy"></a>

## Privacidad

La indexación y la búsqueda corren íntegramente en local, sin inferencia remota. Las únicas peticiones de red ocurren cuando ejecutas explícitamente `deja update`, `deja sync ssh`, la comprobación de versión en `deja doctor`, un endpoint de embeddings configurado con `deja embed` o la verificación diaria de versión (`DEJA_OFFLINE=1` o `DEJA_NO_UPDATE_NOTICE=1` la desactivan).

Los patrones de credenciales conocidos (claves de nube/proveedores, tokens Bearer, JWT, bloques PEM/PGP, credenciales en URL, flags de contraseña en CLI, asignaciones de alta entropía) se reemplazan por `[redacted:<kind>]` al indexar manteniendo buscable el contexto alrededor. `deja secrets [--scrub]` audita y limpia opcionalmente las transcripciones originales (con copia de seguridad). `deja forget` excluye sesiones incluso tras reconstruir; `~/.config/deja/exclude` filtra proyectos o clientes completos (`harness:opencode`). Consulta el [modelo de seguridad](../SECURITY-MODEL.md).

## CLI y MCP

```text
$ deja "jwt refresh token"
[claude] api        · Jul 8 · 8f31c0a9 — 2 matches
  login started failing after refresh token rotation; jwt kid mismatch in tests
  fixed by reloading jwks cache after rotateKey and adding a clock-skew test
[codex]  web        · Jul 1 · b77d91e2 — 1 match
  refresh token cookie needed SameSite=Lax in local callback flow
```

| Comando | Qué hace |
| --- | --- |
| `deja <query>` | Búsqueda AND multipalabra y frases exactas en todos los almacenes con respaldo morfológico/difuso (`code` encuentra `opencode`). Admite `--sort date`, `--harness`, `--project`, `--since`, `--role`. |
| `deja` | Abre la búsqueda interactiva TUI. |
| `deja handoff [id]` | Reconstruye el punto de parada activo (`handoff`) o genera un paquete de traspaso entre agentes (`--to <harness>`, `--all`). |
| `deja blame <path>[:line\|rev\|range]` | Lista sesiones sobre un archivo, atribuye una línea con Git + ediciones grabadas (`--attribution`, `--json`) o traza el origen del commit. |
| `deja review [rev\|range]` | Muestra sesiones previas y notas curadas sobre los archivos modificados en el diff o rango. |
| `deja how <tool>` | Muestra invocaciones reales y flags usados previamente en este entorno. |
| `deja fix <error>` | Muestra comandos de reparación exitosos registrados tras la misma cadena de error (nunca destructivos). |
| `deja team <subcommand>` | Conocimiento compartido del equipo vía Git (`init`, `join`, `sync`, `status`, `search`, `show`, `verify`, `retract`, `queue`, `leave`). |

<details>
<summary>Inspección de sesiones, curación, sincronización y diagnóstico</summary>

| Comando | Qué hace |
| --- | --- |
| `deja ctx <query>` | Digest en Markdown con fragmentos de código cambiados para inyectar en prompts. |
| `deja recall <words>` | La misma página acotada (~4 KB) del modo `recall` de MCP (`DEJA_RECALL_GLOBAL=1` desactiva el sesgo al proyecto actual). |
| `deja orient` | Muestra los comandos recientes, los archivos involucrados y los errores recurrentes. Usa `--since 7d --json` para ver los últimos siete días con referencias a las sesiones. |
| `deja resume <id>` | Reabre la sesión en su cliente nativo (`--app` abre la app de escritorio de Codex). |
| `deja restore <path>` | Recupera el texto `old_string` sobrescrito antes de commit sin sobreescribir el archivo automáticamente. |
| `deja remember "<fact>"` | Guarda una nota local duradera o una tarjeta de equipo (`--scope`, `--kind`, `--topic`, `--tag`, `--project`). |
| `deja sync export\|import\|ssh` | Replicación append-only idempotente por marca de agua entre equipos. |
| `deja stats` | Muestra telemetría de almacenes y estadísticas del índice. |
| `deja secrets [--scrub]` | Reporta o limpia credenciales detectadas en transcripciones originales. |
| `deja rules [sync\|candidates]` | Sincroniza reglas permanentes desde `~/.config/deja/rules.md` o revisa turnos de corrección. |
| `deja doctor [--sources\|--secrets\|--json]` | Revisa retención, sesiones purgadas, ediciones recuperables y configuración de hooks/MCP. |
| `deja doctor [--deep]` / `deja mcp` | Verifica paridad de almacenes e inicia el servidor MCP stdio (`--http` para Streamable HTTP). |

</details>

Referencia: [comandos CLI](https://vshulcz.github.io/deja-vu/guide/commands.html) · [esquema JSON](../json-output.md).

### Herramientas MCP

`deja mcp` registra **una sola herramienta** `deja` enrutada por `mode` (477 tokens de esquema por turno; los seis nombres anteriores siguen aceptándose en `tools/call`). `deja mcp --context-search` expone una sola herramienta `context_search` para Qwen Code External Context MCP Profile v1 ([detalles](../registry/qwen.md)).

<details>
<summary>Esquema de la herramienta y modos</summary>

| Herramienta | Argumentos | Qué devuelve |
| --- | --- | --- |
| `deja` | `mode`, `q`, `scope?`, `kind?`, `topic?`, `body?`, `harness?`, `project?`, `since?`, `limit?`, `offset?`, `role?` | Respuesta acotada específica de cada modo. |

| Modo | `q` | Otros argumentos | Qué devuelve |
| --- | --- | --- | --- |
| `recall` | 1–3 términos exactos (ruta, error, flag, símbolo) | `harness?`, `scope?`, `limit?`, `offset?` | Fragmentos compactos hasta ~4 KB. |
| `context` | Términos o ID de sesión | `harness?` | Resumen de tamaño limitado con fragmentos de código modificados. |
| `show` | ID exacto de sesión | `harness` (obligatorio), `role?` (`user` / `assistant`), `offset?`, `limit?` | [Diálogo indexado](../INTEGRATING.md#reading-a-session-over-mcp). Usa `next_offset` como `offset` hasta que valga `null`. |
| `blame` | Ruta de archivo (`:line`), commit o rango `rev..rev` | `harness?`, `project?`, `scope?`, `since?`, `limit?`, `all?` | Sesiones, atribución de línea u origen de commit. |
| `fix` | Cadena exacta del error | `scope?`, `limit?` | Comandos exitosos tras el mismo fallo. |
| `how` | Nombre de comando o herramienta (ej. `go test`) | `project?`, `scope?`, `limit?` | Invocaciones y flags vistos en este equipo. |
| `orient` | Vacío o tema del proyecto | `project?`, `scope?`, `since?`, `limit?` | Comandos frecuentes del proyecto, archivos activos y errores recurrentes. |
| `remember` | Hecho o decisión | `project?`, `scope?`, `kind?`, `topic?`, `body?`, `tags?` | Guarda una nota local duradera o una tarjeta de equipo. |
| `handoff` | ID de sesión, agente o vacío para el punto de parada | `harness?`, `project?`, `scope?` | Paquete estructurado o punto de parada activo del proyecto. |
| `review` | Árbol de trabajo, diff o revisión | `harness?`, `project?`, `scope?`, `limit?` | Sesiones pasadas y notas de los archivos modificados. |

</details>

<a id="supported-harnesses"></a>

## Agentes compatibles

Los 57 agentes de programación compatibles comparten un único índice, CLI y servidor MCP (`DEJA_*_ROOT` y las variables de entorno originales se respetan; [registro de formatos de sesión](https://vshulcz.github.io/deja-vu/registry/README.html)). TRAE IDE cifra su base de chat, por lo que `deja install trae-ide` configura MCP y skills (además de hooks con `trae-ide-auto` si los activas en el IDE) sin leer las transcripciones.

<!-- matrix:start -->
Claude Code &middot; Codex CLI &middot; Cursor &middot; opencode &middot; Gemini CLI &middot; Antigravity &middot; OpenClaw &middot; Hermes &middot; Zed &middot; aider &middot; Amp &middot; Ante &middot; FreeHand &middot; Cherry Studio &middot; Claw Code &middot; Cline &middot; CodeArts Desktop &middot; CodeBuddy Code &middot; CodeWhale &middot; Command Code &middot; Continue &middot; Copilot CLI &middot; VS Code Copilot Chat &middot; Crush &middot; DeepSeek Harness &middot; Devin CLI &middot; Doubao &middot; gajae-code &middot; Goose &middot; Grok Build &middot; JetBrains AI Assistant &middot; Junie &middot; Kilo Code &middot; Kimchi Coding &middot; Kimi Code &middot; Kiro &middot; MiniMax Code &middot; MiMo-Code &middot; Muse Code &middot; TeleAgent &middot; Omnigent &middot; omp (Oh My Pi) &middot; Orca &middot; pi &middot; PI-Desktop &middot; Pi Roam &middot; prime-agent (PrimeIntellect) &middot; Qoder &middot; Qwen Code &middot; GigaCode CLI &middot; Reasonix &middot; Roo Code &middot; Senpi &middot; TRAE CLI &middot; Windsurf / Devin Desktop &middot; ZCode &middot; Zenflow.

<details>
<summary>Qué soporta cada agente</summary>

| Agente | MCP recall | Auto-recall | Skill | Comando | Reanudar | Handoff | Requisitos |
| --- | :-: | :-: | :-: | :-: | :-: | :-: | --- |
| aider | ⚠ | ✅ | ✕ | ⚠ | ✕ | ✅ | deja install aider |
| Amp | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | threads from 0.0.1774963753 on live on ampcode.com; deja reads those its plugin has written out, and older local ones |
| Ante | ✅ | ✕ | ✅ | ✅ | ✅ | ✅ | — |
| FreeHand | ✅ | ✅ | ✅ | ✕ | ✕ | pegar | — |
| Antigravity | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Cherry Studio | ✅ | ✅ | ✅ | ✕ | ✕ | pegar | import the server once in Settings -> MCP; enable the skill for the agent |
| Claude Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Claw Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Cline | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| CodeArts Desktop | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | pegar | — |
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
| Doubao | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | pegar | — |
| Gemini CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| gajae-code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Goose | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | deja install goose |
| Grok Build | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (grok-dev store) |
| Hermes | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| JetBrains AI Assistant | ✅ | ⚠ | ⚠ | ⚠ | ✕ | pegar | none |
| Junie | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kilo Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI store |
| Kimchi Coding | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kimi Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Kiro | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| MiniMax Code | ✅ | ✅ | ✅ | ✕ | ✅ | ✅ | the MiniMax Code CLI (`mcode`) for `deja resume` and `deja handoff --to mcode --exec`; `sqlite3` for the session's workspace |
| MiMo-Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Muse Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TeleAgent | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | pegar | sqlite3 |
| Omnigent | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| omp (Oh My Pi) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| OpenClaw | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (2026.8+ store); zstd for .zst archives and compressed events (2026.9.9+) |
| opencode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Orca | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| pi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| PI-Desktop | — | — | — | — | — | pegar | sqlite3 (project metadata) |
| Pi Roam | — | — | — | — | ✕ | pegar | sqlite3 |
| prime-agent (PrimeIntellect) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Qoder | ✅ | ✅ | ✅ | — | ✅ | pegar | none |
| Qwen Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| GigaCode CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Reasonix | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | zstd for 1.x sessions |
| Roo Code | ✅ | ✕ | ✅ | ✅ | ✅ | pegar | roo CLI (editor tasks reopen in the editor) |
| Senpi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TRAE CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Windsurf / Devin Desktop | ✅ | ⚠ | ✅ | ✅ | ✕ | pegar | none |
| ZCode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| Zed | ✅ | ✕ | ✅ | ✅ | ✕ | pegar | sqlite3 + zstd |
| Zenflow | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | pegar | sqlite3 |

✅ funciona &middot; — posible, pendiente &middot; ✕ sin mecanismo en el agente &middot; ⚠ esperando al agente &middot; ? sin investigar

</details>
<!-- matrix:end -->

<details>
<summary><h3>Agentes con su propio paquete</h3></summary>

`deja install --auto` deja todas las integraciones configuradas. Quienes prefieran los gestores nativos de cada ecosistema cuentan con paquetes dedicados que coexisten sin registros duplicados:

<!-- packages:start -->
| Agente / Cliente | Paquete | Instalación |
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

**Recuperación opcional por turno para OpenClaw.** OpenClaw 2026.8.1 y posteriores requieren `hooks.allowConversationAccess` para el hook `before_prompt_build` del plugin. Este permiso permite que deja compare el prompt actual con su índice local de sesiones y aporte al modelo el historial relevante. La recuperación al inicio de sesión funciona sin este permiso. Para activarlo, ejecuta

```sh
openclaw config set plugins.entries.deja-vu.hooks.allowConversationAccess true
```

Las skills independientes (`npx skills add https://github.com/vshulcz/deja-vu --skill deja-search`, `openclaw skills install @vshulcz/deja-search`, `hermes skills install vshulcz/deja-vu/skills/deja-search`) invocan el binario `deja` ya instalado.

</details>

## Búsqueda semántica (opcional)

Apunta `DEJA_EMBED_URL` en `deja embed` hacia Ollama local, LM Studio o cualquier endpoint compatible con OpenAI para activar reordenación vectorial híbrida sobre BM25. Sin endpoint configurado o accesible, la búsqueda léxica y la recuperación MCP siguen funcionando con normalidad.

<details>
<summary>Variables de endpoint, prefijos y almacenamiento paralelo</summary>

```sh
export DEJA_EMBED_URL='https://api.openai.com/v1/embeddings'
export DEJA_EMBED_MODEL='text-embedding-3-small'
export OPENAI_API_KEY='sk-...'
deja embed
```

Cuando `DEJA_EMBED_URL` no está definida, `deja embed` prueba `localhost:11434` y `localhost:1234` salvo que `DEJA_EMBED_OFF=1` o `DEJA_EMBED_URL=off`. Usa `DEJA_EMBED_KEY` para endpoints autenticados propios (`OPENAI_API_KEY` solo se envía a `https://api.openai.com`). Los modelos con prefijo de instrucción aceptan `DEJA_EMBED_QUERY_PREFIX` y `DEJA_EMBED_PASSAGE_PREFIX`.

Los vectores viven junto a `index.db` en `.vectors.bin`. Los embeddings float32 de 1,024 dimensiones ocupan unos 4 MB por cada 1k mensajes. Solo se envía texto redactado recortado a ~2k caracteres.

</details>

## Benchmarks

88.9% hit@1 (470 preguntas limpiadas en LongMemEval-S), `88.2% hit@1` y `97.2% R@5` (500 preguntas completas), `71.9% hit@1` en LoCoMo, `58%` menos tokens en tareas repetidas del repositorio y consultas en proceso de `0.7–0.8 ms` (`go run ./scripts/bench recall`). Los scripts reproducibles están incluidos en el repositorio ([guía de benchmarks](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)).

<!-- metrics:start -->
<table align="center">
<tr>
<td align="center" width="33%">Recall<br><b>97.2% R@5</b> (LongMemEval-S)<br><sub>las 500 preguntas</sub></td>
<td align="center" width="33%">Coste en tokens<br><b>58% menos tokens</b> en tareas repetidas<br><sub>53,558 vs 126,222 · 477 tokens de esquema/turno · 0 llamadas LLM</sub></td>
<td align="center" width="33%">Velocidad<br><b>13.6 s</b> para indexar 19,195 sesiones<br><sub>0.7–0.8 ms en proceso · 26 ms primera respuesta · 97 ms p50</sub></td>
</tr>
</table>
<!-- metrics:end -->

```sh
go run ./scripts/bench recall     # puerta bilingüe de regresión de ranking (100 consultas)
go run ./scripts/bench context    # 30 cadenas fijas de tareas y controles negativos
go run ./scripts/bench block      # tasa de supervivencia tras compactación e inicio de sesión
go run ./scripts/bench prompt     # suite de precisión y falsos positivos por turno
go run ./scripts/bench ingest     # costo de append, reescritura y renombrado
go run ./scripts/bench read       # benchmark de escala para lectores SQLite
```

<details>
<summary>Resultados medidos y comparativa arquitectónica</summary>

- **LongMemEval-S / LoCoMo:** los artefactos JSON en [`docs/benchmarks/`](../benchmarks/) registran `88.9% hit@1` (470 preguntas), `88.2% hit@1` / `97.2% R@5` (500 preguntas) y `71.9% hit@1` en LoCoMo.
- **Costo en tokens (`Bench` A/B):** 53,558 vs 126,222 tokens sin memoria (**`58%` menos tokens**); 52,815 vs 103,443 en una serie alternada de 11 ejecuciones (**`~49%` menos tokens**).
- **Latencia medida en almacenes reales (2,419–2,754 sesiones, 179k–358k mensajes, 1.9–5.7 GB):** 0.7–0.8 ms mediana en proceso (~15 ms en el conjunto LongMemEval-S), `~0.2–0.25 s` CLI de extremo a extremo con comprobación de cambios, `~50 ms` sin cambios nuevos, ~`4%` del tamaño original (232 MB sobre 5.7 GB; 185 MB compactado para 19k sesiones).

| Modelo | Historial previo a instalar | Paso de captura | Dependencia en tiempo de ejecución | Recuperación de archivos |
| --- | --- | --- | --- | --- |
| **deja-vu** (índice de transcripciones) | Almacenes completos en 57 clientes | Ninguno | Binario Go único | `deja restore <path>` |
| Servidores MCP de registro futuro | Empiezan vacíos | Escrituras explícitas / hooks observadores | Trabajador en segundo plano / llamadas LLM | No |
| Grep directo sobre transcripciones | Logs completos | Ninguno | Búsqueda manual, mucho ruido | No |

Metodología detallada en [comparativa metodológica](https://vshulcz.github.io/deja-vu/guide/compare.html).

</details>

## Configuración y preguntas frecuentes

<details>
<summary><b>Archivos de configuración bajo ~/.config/deja</b></summary>

- `policy.json` (`DEJA_POLICY_FILE`): activaciones por origen (`local`/`imported` para `search`/`mcp`/`auto`), globs `ignore`, `auto_index`, `search_only`.
- `exclude`: líneas con nombres de proyecto, patrones de ruta o `harness:<name>` (`DEJA_EXCLUDE_PROJECTS`, `DEJA_EXCLUDE_HARNESSES`).
- `projects`: mapeos `<path> = <name>` para agrupar múltiples worktrees bajo un único proyecto.
- `rules.md`: reglas permanentes sincronizadas hacia archivos de instrucciones con `deja rules sync`.
- Alcance de hooks: `DEJA_RECALL=safe` (predeterminado, límite 2 KB / 3 sesiones), `aggressive` (4 KB / 6 sesiones) u `off`.

</details>

<details>
<summary><b>Repositorios multi-checkout y desinstalación completa</b></summary>

Combina checkouts en `~/.config/deja/projects` (`~/work/repo = work`) y ejecuta `deja index --rebuild`. Para eliminar por completo todo el estado y todos los hooks instalados:

```sh
deja uninstall --all
rm -rf ~/.cache/deja ~/.local/share/deja ~/.config/deja
```

</details>

## Documentación

- [Primeros pasos](https://vshulcz.github.io/deja-vu/guide/getting-started.html) · [Arquitectura](../ARCHITECTURE.md) · [Referencia de CLI y configuración](https://vshulcz.github.io/deja-vu/guide/commands.html)
- [Recuperación tras compactación](../compaction.md) · [Modelo de seguridad](../SECURITY-MODEL.md) · [Registro de formatos de sesión](https://vshulcz.github.io/deja-vu/registry/README.html)
- [Dónde se guardan las sesiones](https://vshulcz.github.io/deja-vu/guide/where-sessions-are-stored.html) · [Benchmarks](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)

## Contribuir y soporte

Ejecuta `make build test lint` antes de abrir un PR; consulta [CONTRIBUTING.md](../../CONTRIBUTING.md) y [ROADMAP.md](../../ROADMAP.md). Los parsers nuevos parten de [`docs/ARCHITECTURE.md#source-parsers`](../ARCHITECTURE.md#source-parsers).

Reporta fallos en [GitHub Issues](https://github.com/vshulcz/deja-vu/issues) y problemas de seguridad siguiendo [SECURITY.md](../../SECURITY.md).

MIT © [Vladislav Shulcz](https://github.com/vshulcz)

<!-- source-sha256: fbedb50a27996275 -->
