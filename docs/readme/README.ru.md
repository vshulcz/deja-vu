<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo-dark.svg">
    <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/logo.svg" width="240" alt="deja-vu">
  </picture>
</p>

<p align="center"><b>Мгновенная локальная память для Claude Code, Codex, Cursor, OpenCode, Gemini CLI (+52 других) — индексирует журналы сессий, которые уже лежат на диске.</b><br>
Передача контекста между агентами &middot; шифрованный SSH-синк между машинами &middot; <b>0</b> вызовов LLM, <b>$0</b> на API &middot; локальный инвертированный индекс &middot; один Go-бинарник.</p>

<!-- lang-switcher:start -->
<p align="center"><a href="../../README.md">English</a> | <a href="README.zh.md">简体中文</a> | <a href="README.zh-TW.md">繁體中文</a> | <a href="README.ja.md">日本語</a> | <a href="README.ko.md">한국어</a> | <a href="README.es.md">Español</a> | <a href="README.pt.md">Português</a> | <a href="README.fr.md">Français</a> | <a href="README.de.md">Deutsch</a> | Русский | <a href="README.tr.md">Türkçe</a> | <a href="README.hi.md">हिन्दी</a></p>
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
  <a href="https://vshulcz.github.io/deja-vu/">Сайт</a> &middot; <a href="https://vshulcz.github.io/deja-vu/view/">Живое демо</a> &middot; <a href="https://vshulcz.github.io/deja-vu/ru/guide/getting-started.html">Документация</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/benchmarks.html">Бенчмарки</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/compare.html">Сравнение</a> &middot; <a href="../ARCHITECTURE.md">Архитектура</a>
</p>
<!-- badges:end -->

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif" width="720" alt="deja-vu отвечает на вопрос по истории прошлых сессий"></p>

<!-- install-hero:start -->
```sh
brew install deja-vu && deja install --auto
npx @vshulcz/deja-vu install --auto                # установить и подключить найденных агентов (~10 с)
sh -c 'installer=$(curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh) && sh -c "$installer" install.sh --install-auto'
```

<sub>Также доступно через Homebrew, Scoop/winget и нативные плагины для Claude Code, Codex, Gemini CLI и opencode — см. <a href="#install">Установка</a>.</sub>
<!-- install-hero:end -->

```sh
$ deja "jwt refresh token"             # лексический и структурный поиск по 57 кодинг-агентам
$ deja handoff --to codex              # передача цели, решений и открытых задач между агентами
$ deja sync ssh devbox                 # шифрованный обмен сессиями и памятью по SSH
$ deja restore internal/auth/jwt.go    # восстановление правки, перезаписанной до git commit
$ deja blame internal/auth/jwt.go:42   # поиск сессии агента, написавшей или изменившей строку
```

## Обзор

Кодинг-агенты уже сохраняют транскрипты в локальные файлы JSONL и SQLite (`~/.claude`, `~/.codex`, Cursor `state.vscdb`, OpenCode, Gemini CLI, Hermes и остальные поддерживаемые инструменты). `deja` индексирует их на месте в append-only инвертированный индекс в `~/.cache/deja` и отдаёт память через терминальный TUI, CLI, MCP-сервер и хуки жизненного цикла.

- **Работает ретроактивно с первого дня.** Вся существующая история по всем [57 агентам](#supported-harnesses) доступна для поиска сразу, без фоновых демонов и API-ключей.
- **Переживает `/compact` и сброс контекста.** До сжатия фиксирует текущую задачу, принятые решения, файлы и команды проверки и вбрасывает компактный пакет восстановления на следующем ходе ([подробнее](../compaction.md)).
- **Межагентная передача (`deja handoff`).** Переносит цель, действующие правила, изменённые файлы, пройденные проверки и незавершённую работу в другой агент.
- **Шифрованный SSH-синк между машинами (`deja sync ssh`).** Синхронизирует зашифрованные дельты сессий, закреплённые заметки и метки удаления между локальной машиной и удалённым сервером по SSH.
- **Восстановление и атрибуция кода (`deja restore`, `deja blame`).** Индексирует фрагменты правок, открытые файлы и команды с кодами возврата, чтобы вернуть затёртые незакоммиченные изменения и привязать коммиты и строки к сессиям.
- **Жизненный цикл решений и контроль актуальности.** Темы командной памяти можно обновлять через `deja remember --scope team --topic <key>` или отзывать через `deja team retract <id>`. Поиск предупреждает, если затронутые файлы изменились после сессии.
- **Командная память через Git.** `deja remember --scope team` сохраняет обезличенные решения и тупики в выделенный git-репозиторий команды без служебных файлов в коде ([подробнее](#team-memory)).
- **Инкрементальное индексирование и редактирование секретов.** Append-only `records.bin`, оверлеи токен-корзин и `manifest.gob` с водяными знаками держат повторную проверку свежести около ~50 ms при размере индекса ~4% на многогигабайтных хранилищах; ключи вырезаются при индексации ([архитектура](../ARCHITECTURE.md), [приватность](#privacy)).

<!-- compare:start -->
### Сравнение

<p align="center">
  <a href="https://vshulcz.github.io/deja-vu/guide/day-zero.html">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison-dark.png">
      <source media="(prefers-color-scheme: light)" srcset="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png">
      <img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png" alt="Day-zero recall, cold index build time, MCP schema overhead, and repeat-task token spend across coding-agent memory tools" width="100%">
    </picture>
  </a>
</p>

| Инструмент | Прошлая история (сразу) | Нужен LLM / ключ | Налог схемы MCP / ход | Индекс 19,195 сессий | Размер в рантайме |
| --- | --- | --- | --- | --- | --- |
| **deja-vu** | **Да** — 57 агента (`36/100` hit@5) | **Нет** (`$0`) | **477 токенов** (1 инструмент) | **13.6 с** (`97 ms` p50) | **18.6 MB** Go-бинарник, без демона |
| [claude-mem](https://github.com/thedotmack/claude-mem) | Нет — стартует пустым (`0/100`) | Да (модель-наблюдатель) | 2,307 токенов (15 инструментов) | — (только вперёд) | Bun-воркер + SQLite + Chroma |
| [MemPalace](https://github.com/MemPalace/mempalace) | Через `mine` (`20/100` hit@5) | Локальные эмбеддинги | 8,183 токена (45 инструментов) | ≈3 ч (`2.6 s` p50) | 312 MB + модель 168 MB + Chroma |
| [agentmemory](https://github.com/rohitg00/agentmemory) | Импорт Claude JSONL (`34/100`) | Опционально (BM25 без ключа) | 745 токенов (7 инструментов) | 95 с (`145 ms` p50) | 689 MB npm + движок 28 MB, 4 порта |
| [Mem0](https://github.com/mem0ai/mem0) | Нет — запись только вперёд | Да (`gpt-5-mini` / API) | Облако / Docker / SDK | — (только вперёд) | Облачный API или Docker-сервер |

<sub>97.2% R@5 — LongMemEval-S (все 500 вопросов); 36/100 hit@5 — более жёсткий day-zero прогон по 100 сырым запросам без предподготовки. Все драйверы, корпуса и счётчик токенов `tools/list` (`tiktoken o200k_base`) лежат в этом репозитории — [day-zero бенчмарк](https://vshulcz.github.io/deja-vu/guide/day-zero.html) &middot; [полное сравнение](https://vshulcz.github.io/deja-vu/guide/compare.html) &middot; [прогоны LongMemEval и LoCoMo](https://vshulcz.github.io/deja-vu/guide/benchmarks.html).</sub>
<!-- compare:end -->

## Интерактивный поиск

Запуск `deja` без аргументов открывает терминальный поиск с приоритетом сессий по незакоммиченным изменениям и истории проекта.

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/tui.gif" width="720" alt="Интерактивный терминальный поиск и передача контекста между агентами"></p>

- **Навигация:** `↑↓` выбирает сессию, `↵` открывает в месте совпадения, `/` ищет внутри транскрипта, `]` / `[` перелистывают ходы, `^s` переключает сортировку по релевантности/дате (`deja search --sort date`).
- **Фильтры:** префикс агента (`codex:`), время (`today`, `yesterday`, `week`, `month`) или проект (`in:<project>`).
- **Действия:** `r` возобновляет в исходном агенте; `o` передаёт в другой агент; `tab` переключает между текущим проектом, всеми проектами и **Deleted** (транскриптами, удалёнными агентом, но сохранёнными в индексе; `R` восстанавливает, `D` удаляет, `?` показывает клавиши).

<a id="install"></a>

## Установка

`install.sh` ставит бинарник в `~/.local/bin`; `deja install --auto` подключает MCP-поиск и хуки к найденным агентам и строит первичный индекс (~10 с).

<p align="center"><img src="https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/banner.png" width="700" alt="Сводка первого запуска и пример запроса"></p>

<details>
<summary><b>Пакетные менеджеры, Windows (Scoop / winget), нативные плагины и запуск без настройки</b></summary>

Альтернативные способы установки: `brew install deja-vu`, `mise use -g aqua:vshulcz/deja-vu`, `nix run github:numtide/llm-agents.nix#deja-vu`, `go install github.com/vshulcz/deja-vu/cmd/deja@latest` или `npx @vshulcz/deja-vu "query"` без установки. Десктопные MCP-клиенты могут открыть подписанный `.mcpb`-бандл из [последнего релиза](https://github.com/vshulcz/deja-vu/releases/latest).

Codex CLI, opencode, Claude Code, Gemini CLI, Qwen и OpenClaw также поддерживают установку из своих маркетплейсов/реестров (наряду с [`cursor-plugin/`](../../cursor-plugin/) для Cursor и [`antigravity-plugin/`](../../antigravity-plugin/) для Antigravity; Copilot CLI ставит из бандла только skill — выполните `deja install copilot-auto` для хуков и MCP):

```sh
claude plugin marketplace add vshulcz/deja-vu && claude plugin install deja-vu@deja-vu
codex plugin marketplace add https://github.com/vshulcz/deja-vu && codex plugin add deja-vu@deja-vu
gemini extensions install https://github.com/vshulcz/deja-vu
opencode plugin add opencode-deja
```

`install.sh` рассчитан на macOS и Linux и завершается с `unsupported OS` в Windows. На Windows устанавливайте через Scoop или winget либо распакуйте `deja-vu_<version>_windows_amd64.zip` из [последнего релиза](https://github.com/vshulcz/deja-vu/releases/latest) в `PATH`:

```powershell
scoop install deja-vu
winget install vshulcz.deja-vu
```

Сам бинарник полностью достаточен для индексации, поиска, `show`, `ctx` и `blame` без привязки агентов; запуск `deja install` для подключения MCP и хуков опционален. Без него `deja doctor` покажет у обнаруженных MCP-целей `config missing` или `not-wired`. Для агентов, использующих CLI-навыки вместо MCP, `deja install` ставит `~/.agents/skills/deja-search/SKILL.md` ([`skills/deja-search/SKILL.md`](../../skills/deja-search/SKILL.md)). `deja install --all` подключает MCP без хуков старта сессии; подробнее в [руководстве по агентам](https://vshulcz.github.io/deja-vu/ru/guide/agents.html).

</details>

<details>
<summary>Пользовательские файлы инструкций</summary>

`install` также записывает пользовательские инструкции для обнаруженных агентов: Claude Code, Codex, opencode, Gemini CLI, Antigravity, Qwen, GigaCode CLI, Kimi Code, pi, Senpi, Copilot, VS Code Copilot Chat, Goose, OpenClaw, Hermes, Roo Code, omp, Amp, prime-agent, DeepSeek Harness, Continue, Crush, CodeBuddy Code, WorkBuddy, Zed, TRAE CLI, TRAE IDE, Muse Code, CodeWhale, ZCode и Junie получают их в собственный файл правил (или с учётом `XDG_CONFIG_HOME`). Повторный запуск обновляет только skill или размеченный блок deja, не затрагивая остальные правила. Флаг `deja install --all --no-guidance` отключает запись правил; Grok Build, Devin CLI и Ante читают общий skill из `~/.agents/skills` (рядом лежащий `~/.grok/GROK.md` предназначен для стороннего CLI сообщества). У Cursor нет единого пользовательского файла инструкций, поэтому он получает общий skill в `~/.agents/skills`, подключаемый только при релевантности. Kilo Code, gajae-code, Kimchi, Command Code, Cherry Studio и Reasonix получают skill, MiniMax Code — внутри плагина, а Kiro получает и skill, и steering-файл из своего пакета установки.

</details>

<a id="team-memory"></a>

## Командная память

Чтобы делиться проверенными решениями, тупиками и передачей задач через отдельный git-репозиторий команды без добавления файлов в рабочее дерево проекта:

```text
$ deja team init --remote git@git.example.com:acme/team-memory.git
$ deja remember --scope team --kind decision --topic db-pool "Keep max_conns=16 on pgbouncer transaction pooling"
$ deja team sync
```

Коллеги подключаются командой `deja team join <git-url>` с любым Git-сервером или bare-репозиторием. Записи перед сохранением очищаются от секретов, локальных домашних путей и приватных хостов, хранятся по шард-файлам участников в JSONL и загружаются с уровнями доверия и проверкой устаревания по git blob hash. Подробнее в [справочнике команд](https://vshulcz.github.io/deja-vu/guide/commands.html).

В GitHub Actions `deja` можно запускать напрямую без отдельного шага установки:

```yaml
- uses: vshulcz/deja-vu@main
  with:
    args: doctor --fail-on-secrets
```

<a id="privacy"></a>

## Приватность

Индексация и поиск работают полностью локально без удалённого инференса. Сетевые обращения происходят только при явных `deja update` / `deja sync ssh`, проверке версии в `deja doctor`, настроенной точке `deja embed` и ежедневной проверке релиза (`DEJA_OFFLINE=1` или `DEJA_NO_UPDATE_NOTICE=1` отключают её).

Известные форматы учётных данных (облачные и провайдерские ключи, bearer-токены, JWT, блоки PEM/PGP, URL с паролями, флаги паролей CLI, высокоэнтропийные присваивания) при индексации заменяются на `[redacted:<kind>]`, сохраняя окружающий текст для поиска. `deja secrets [--scrub]` проверяет и при необходимости очищает секреты в исходных транскриптах (с резервной копией). `deja forget` навсегда исключает сессии даже после пересборки, а `~/.config/deja/exclude` фильтрует проекты или целых агентов (`harness:opencode`). Подробнее в [`docs/SECURITY-MODEL.md`](../SECURITY-MODEL.md).

## CLI и MCP

```text
$ deja "jwt refresh token"
[claude] api        · Jul 8 · 8f31c0a9 — 2 matches
  login started failing after refresh token rotation; jwt kid mismatch in tests
  fixed by reloading jwks cache after rotateKey and adding a clock-skew test
[codex]  web        · Jul 1 · b77d91e2 — 1 match
  refresh token cookie needed SameSite=Lax in local callback flow
```

| Команда | Назначение |
| --- | --- |
| `deja <query>` | Многословный AND и точный фразовый поиск по всем хранилищам с фолбэком на словоформы и близкое написание (`code` находит `opencode`). Поддерживает `--sort date`, `--harness`, `--project`, `--since`, `--role`. |
| `deja` | Интерактивный TUI-поиск. |
| `deja handoff [id]` | Восстановление активной точки остановки (`handoff`) или пакет передачи между агентами (`--to <harness>`, `--all`). |
| `deja blame <path>[:line\|rev\|range]` | Сессии по файлу, атрибуция строки по git-коммиту и правкам (`--attribution`, `--json`) или источник коммита. |
| `deja review [rev\|range]` | Прошлые сессии и отобранные заметки для файлов из diff рабочего дерева или диапазона коммитов. |
| `deja how <tool>` | Наблюдавшиеся ранее вызовы команд и их флаги в этом окружении. |
| `deja fix <error>` | Команды исправления, сработавшие после такой же ошибки (без деструктивных действий). |
| `deja team <subcommand>` | Командная память через Git (`init`, `join`, `sync`, `status`, `search`, `show`, `verify`, `retract`, `queue`, `leave`). |

<details>
<summary>Инспекция сессий, курация, синхронизация и диагностика</summary>

| Команда | Назначение |
| --- | --- |
| `deja ctx <query>` | Markdown-дайджест с фрагментами изменённого кода для подстановки в промпт. |
| `deja recall <words>` | Те же ~4 KB ограниченных сниппетов, что возвращает MCP `recall` (`DEJA_RECALL_GLOBAL=1` убирает приоритет проекта). |
| `deja orient` | Показывает недавние команды, затронутые файлы и повторяющиеся ошибки. Используйте `--since 7d --json`, чтобы получить данные за последние семь дней со ссылками на сессии. |
| `deja resume <id>` | Повторное открытие сессии в исходном агенте (`--app` открывает Codex Desktop). |
| `deja restore <path>` | Восстановление незакоммиченного фрагмента `old_string`, затёртого агентом (без автоматической перезаписи файла). |
| `deja remember "<fact>"` | Сохранение локальной или командной заметки (`--scope`, `--kind`, `--topic`, `--tag`, `--project`). |
| `deja sync export\|import\|ssh` | Идемпотентная append-only синхронизация между машинами по водяным знакам. |
| `deja stats` | Телеметрия хранилищ и статистика индекса. |
| `deja secrets [--scrub]` | Поиск и очистка совпадений с секретами в исходных транскриптах. |
| `deja rules [sync\|candidates]` | Синхронизация постоянных правил из `~/.config/deja/rules.md` и поиск кандидатов из правок. |
| `deja doctor [--sources\|--secrets\|--json]` | Проверка сроков хранения, очищенных сессий, восстанавливаемых правок и интеграции хуков/MCP. |
| `deja doctor [--deep]` / `deja mcp` | Проверка хранилищ и запуск MCP-сервера по stdio (`--http` для Streamable HTTP). |

</details>

Справочник: [CLI-команды](https://vshulcz.github.io/deja-vu/guide/commands.html) · [JSON-схема](../json-output.md).

### Инструменты MCP

`deja mcp` публикует **один инструмент** `deja`, маршрутизируемый по `mode` (477 токенов схемы на ход; прежние 6 имён инструментов также принимаются в `tools/call` для старых конфигов). `deja mcp --context-search` отдаёт один инструмент `context_search` для Qwen Code External Context MCP Profile v1 ([подробнее](../registry/qwen.md)).

<details>
<summary>Схема инструмента и режимы</summary>

| Инструмент | Аргументы | Возвращает |
| --- | --- | --- |
| `deja` | `mode`, `q`, `scope?`, `kind?`, `topic?`, `body?`, `harness?`, `project?`, `since?`, `limit?`, `offset?`, `role?` | Ограниченный по объёму ответ согласно режиму ниже. |

| Режим | `q` | Другие аргументы | Возвращает |
| --- | --- | --- | --- |
| `recall` | 1–3 точных термина (путь, ошибка, флаг, символ) | `harness?`, `scope?`, `limit?`, `offset?` | Компактные сниппеты до 4 KB. |
| `context` | Поисковые термины или ID сессии | `harness?` | Сводка ограниченного объёма с изменёнными фрагментами кода. |
| `show` | Точный ID сессии | `harness` (обязательно), `role?` (`user` / `assistant`), `offset?`, `limit?` | [Проиндексированный диалог](../INTEGRATING.md#reading-a-session-over-mcp). Передавайте `next_offset` в `offset`, пока не получите `null`. |
| `blame` | Путь к файлу (`:line`), коммит или диапазон `rev..rev` | `harness?`, `project?`, `scope?`, `since?`, `limit?`, `all?` | Сессии, атрибуция строк и источник коммитов. |
| `fix` | Дословный текст ошибки | `scope?`, `limit?` | Команды, сработавшие после такой же ошибки. |
| `how` | Имя команды или инструмента (напр. `go test`) | `project?`, `scope?`, `limit?` | Наблюдавшиеся в этой среде вызовы и флаги. |
| `orient` | Пусто или тема проекта | `project?`, `scope?`, `since?`, `limit?` | Часто используемые команды проекта, активные файлы и повторяющиеся ошибки. |
| `remember` | Факт или решение | `project?`, `scope?`, `kind?`, `topic?`, `body?`, `tags?` | Сохраняет локальную заметку или карточку команды. |
| `handoff` | ID сессии, имя агента или пусто для точки остановки | `harness?`, `project?`, `scope?` | Структурированный пакет задачи или активная точка остановки. |
| `review` | Рабочее дерево, diff или ревизия | `harness?`, `project?`, `scope?`, `limit?` | Прошлые сессии и заметки по изменённым файлам. |

</details>

<a id="supported-harnesses"></a>

## Поддерживаемые агенты

Все 57 поддерживаемых кодинг-агентов работают поверх общего индекса, CLI и MCP-сервера (учитываются переменные `DEJA_*_ROOT` и штатные переменные окружения инструментов; [реестр форматов сессий](https://vshulcz.github.io/deja-vu/registry/README.html)). Транскрипты TRAE IDE хранятся в зашифрованной БД, поэтому `deja install trae-ide` подключает MCP и skills (плюс хуки `trae-ide-auto` при включении в настройках IDE) без чтения истории чатов.

<!-- matrix:start -->
Claude Code &middot; Codex CLI &middot; Cursor &middot; opencode &middot; Gemini CLI &middot; Antigravity &middot; OpenClaw &middot; Hermes &middot; Zed &middot; aider &middot; Amp &middot; Ante &middot; FreeHand &middot; Cherry Studio &middot; Claw Code &middot; Cline &middot; CodeArts Desktop &middot; CodeBuddy Code &middot; CodeWhale &middot; Command Code &middot; Continue &middot; Copilot CLI &middot; VS Code Copilot Chat &middot; Crush &middot; DeepSeek Harness &middot; Devin CLI &middot; Doubao &middot; gajae-code &middot; Goose &middot; Grok Build &middot; JetBrains AI Assistant &middot; Junie &middot; Kilo Code &middot; Kimchi Coding &middot; Kimi Code &middot; Kiro &middot; MiniMax Code &middot; MiMo-Code &middot; Muse Code &middot; TeleAgent &middot; Omnigent &middot; omp (Oh My Pi) &middot; Orca &middot; pi &middot; PI-Desktop &middot; Pi Roam &middot; prime-agent (PrimeIntellect) &middot; Qoder &middot; Qwen Code &middot; GigaCode CLI &middot; Reasonix &middot; Roo Code &middot; Senpi &middot; TRAE CLI &middot; Windsurf / Devin Desktop &middot; ZCode &middot; Zenflow.

<details>
<summary>Что поддерживает каждый агент</summary>

| Агент | MCP recall | Авто-поиск | Skill | Команда | Resume | Handoff | Зависимости |
| --- | :-: | :-: | :-: | :-: | :-: | :-: | --- |
| aider | ⚠ | ✅ | ✕ | ⚠ | ✕ | ✅ | deja install aider |
| Amp | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | threads from 0.0.1774963753 on live on ampcode.com; deja reads those its plugin has written out, and older local ones |
| Ante | ✅ | ✕ | ✅ | ✅ | ✅ | ✅ | — |
| FreeHand | ✅ | ✅ | ✅ | ✕ | ✕ | вставка | — |
| Antigravity | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Cherry Studio | ✅ | ✅ | ✅ | ✕ | ✕ | вставка | import the server once in Settings -> MCP; enable the skill for the agent |
| Claude Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Claw Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Cline | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| CodeArts Desktop | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | вставка | — |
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
| Doubao | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | вставка | — |
| Gemini CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| gajae-code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Goose | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | deja install goose |
| Grok Build | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (grok-dev store) |
| Hermes | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| JetBrains AI Assistant | ✅ | ⚠ | ⚠ | ⚠ | ✕ | вставка | none |
| Junie | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kilo Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI store |
| Kimchi Coding | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Kimi Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Kiro | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| MiniMax Code | ✅ | ✅ | ✅ | ✕ | ✅ | ✅ | the MiniMax Code CLI (`mcode`) for `deja resume` and `deja handoff --to mcode --exec`; `sqlite3` for the session's workspace |
| MiMo-Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Muse Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TeleAgent | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | вставка | sqlite3 |
| Omnigent | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| omp (Oh My Pi) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| OpenClaw | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 (2026.8+ store); zstd for .zst archives and compressed events (2026.9.9+) |
| opencode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| Orca | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 |
| pi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| PI-Desktop | — | — | — | — | — | вставка | sqlite3 (project metadata) |
| Pi Roam | — | — | — | — | ✕ | вставка | sqlite3 |
| prime-agent (PrimeIntellect) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Qoder | ✅ | ✅ | ✅ | — | ✅ | вставка | none |
| Qwen Code | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| GigaCode CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Reasonix | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | zstd for 1.x sessions |
| Roo Code | ✅ | ✕ | ✅ | ✅ | ✅ | вставка | roo CLI (editor tasks reopen in the editor) |
| Senpi | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| TRAE CLI | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | none |
| Windsurf / Devin Desktop | ✅ | ⚠ | ✅ | ✅ | ✕ | вставка | none |
| ZCode | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | sqlite3 for the CLI database |
| Zed | ✅ | ✕ | ✅ | ✅ | ✕ | вставка | sqlite3 + zstd |
| Zenflow | ⚠ | ⚠ | ⚠ | ⚠ | ✕ | вставка | sqlite3 |

✅ работает &middot; — возможно, пока не сделано &middot; ✕ у агента нет механизма &middot; ⚠ ждём сам агент &middot; ? не проверено

</details>
<!-- matrix:end -->

<details>
<summary><h3>Агенты с отдельными пакетами</h3></summary>

`deja install --auto` подключает все интеграции напрямую. Также опубликованы нативные пакеты экосистем, совместимые без дублирования регистрации:

<!-- packages:start -->
| Агент / Клиент | Пакет | Установка |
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

**Необязательный recall на каждом ходе для OpenClaw.** OpenClaw 2026.8.1 и новее требуют `hooks.allowConversationAccess` для хука плагина `before_prompt_build`. Это разрешение позволяет deja сопоставлять текущий промпт со своим локальным индексом сессий и передавать модели релевантную историю. Recall при старте сессии работает и без этого разрешения. Чтобы включить, выполните

```sh
openclaw config set plugins.entries.deja-vu.hooks.allowConversationAccess true
```

Автономные навыки (`npx skills add https://github.com/vshulcz/deja-vu --skill deja-search`, `openclaw skills install @vshulcz/deja-search`, `hermes skills install vshulcz/deja-vu/skills/deja-search`) используют уже установленный бинарник `deja`.

</details>

## Семантический поиск (опционально)

Направьте `deja embed` на локальный Ollama, LM Studio или OpenAI-совместимый API эмбеддингов через `DEJA_EMBED_URL`, чтобы включить гибридное векторное переранжирование поверх BM25. Если endpoint не настроен или недоступен, лексический поиск и MCP работают в обычном режиме.

<details>
<summary>Переменные окружения, префиксы инструкций и хранение векторов</summary>

```sh
export DEJA_EMBED_URL='https://api.openai.com/v1/embeddings'
export DEJA_EMBED_MODEL='text-embedding-3-small'
export OPENAI_API_KEY='sk-...'
deja embed
```

Когда `DEJA_EMBED_URL` не задана, `deja embed` опрашивает `localhost:11434` и `localhost:1234`, если не выставлены `DEJA_EMBED_OFF=1` или `DEJA_EMBED_URL=off`. Для собственных защищённых endpoint используйте `DEJA_EMBED_KEY` (`OPENAI_API_KEY` отправляется только на `https://api.openai.com`). Модели с префиксами принимают `DEJA_EMBED_QUERY_PREFIX` и `DEJA_EMBED_PASSAGE_PREFIX`.

Векторы хранятся рядом с `index.db` в `.vectors.bin`. Для модели размерностью 1,024 float32-векторы занимают около 4 MB на 1k сообщений. На эмбеддинг отправляется только очищенный от секретов текст (усечённый до ~2k символов).

</details>

## Бенчмарки

88.9% hit@1 на очищенном наборе LongMemEval-S из 470 вопросов (`88.2% hit@1`, `97.2% R@5` на всех 500 вопросах), `71.9% hit@1` на LoCoMo, экономия `58%` токенов на повторных задачах и `0.7–0.8 ms` поиск в процессе (`go run ./scripts/bench recall`). Воспроизводимые драйверы включены в репозиторий ([руководство по бенчмаркам](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)).

<!-- metrics:start -->
<table align="center">
<tr>
<td align="center" width="33%">Полнота<br><b>97.2% R@5</b> (LongMemEval-S)<br><sub>все 500 вопросов</sub></td>
<td align="center" width="33%">Расход токенов<br><b>на 58% меньше токенов</b> на повторных задачах<br><sub>53,558 vs 126,222 · 477 токенов схемы/ход · 0 вызовов LLM</sub></td>
<td align="center" width="33%">Скорость<br><b>13.6 с</b> на индексацию 19,195 сессий<br><sub>0.7–0.8 мс в процессе · 26 мс первый ответ · 97 мс p50</sub></td>
</tr>
</table>
<!-- metrics:end -->

```sh
go run ./scripts/bench recall     # 100-запросный двуязычный регрессионный прогон ранжирования
go run ./scripts/bench context    # 30 цепочек задач и негативные контроли
go run ./scripts/bench block      # выживаемость выводов после compaction и старта сессии
go run ./scripts/bench prompt     # точность авто-триггера и доля ложных срабатываний
go run ./scripts/bench ingest     # стоимость дозаписи, перезаписи и переименования
go run ./scripts/bench read       # масштабирование парсеров SQLite-хранилищ
```

<details>
<summary>Замеры и архитектурное сравнение</summary>

- **LongMemEval-S / LoCoMo:** зафиксированные в [`docs/benchmarks/`](../benchmarks/) JSON-артефакты показывают `88.9% hit@1` (470 вопросов), `88.2% hit@1` / `97.2% R@5` (500 вопросов) и LoCoMo `71.9% hit@1`.
- **Стоимость токенов (`Bench` A/B):** 53,558 против 126,222 токенов без памяти (**на `58%` меньше токенов**); 52,815 против 103,443 в чередующихся сериях из 11 запусков (**на `~49%` меньше токенов**).
- **Задержка на реальном хранилище (2,419–2,754 сессий, 179k–358k сообщений, 1.9–5.7 GB):** медиана 0.7–0.8 ms в процессе (~15 ms на полных сессиях LongMemEval-S), `~0.2–0.25 s` CLI end-to-end с проверкой свежести, `~50 ms` холостая проверка свежести, `4%` объёма исходников (232 MB на 5.7 GB; 185 MB в сжатии на 19k сессий).

| Модель | История до установки | Этап захвата | Зависимость в рантайме | Восстановление файлов |
| --- | --- | --- | --- | --- |
| **deja-vu** (индекс транскриптов) | Полные хранилища по 57 агентам | Не требуется | Один Go-бинарник | `deja restore <path>` |
| Серверы записи вперёд | Стартуют пустыми | Явная запись / хук-наблюдатель | Фоновый процесс / вызовы LLM | Нет |
| Grep по сырым логам | Полные логи | Не требуется | Ручной поиск, много шума | Нет |

Подробности в [методике сравнения](https://vshulcz.github.io/deja-vu/guide/compare.html).

</details>

## Конфигурация и FAQ

<details>
<summary><b>Файлы конфигурации в ~/.config/deja</b></summary>

- `policy.json` (`DEJA_POLICY_FILE`): правила активации источников (`activations` для `search`/`mcp`/`auto` по `local`/`imported`), маски `ignore`, `auto_index`, `search_only`.
- `exclude`: имена проектов, паттерны путей или целые агенты (`harness:<name>`) построчно (`DEJA_EXCLUDE_PROJECTS`, `DEJA_EXCLUDE_HARNESSES`).
- `projects`: соответствия `<path> = <name>`, объединяющие несколько worktree в один проект.
- `rules.md`: постоянные инструкции, рассылаемые по файлам правил агентов через `deja rules sync`.
- Подробность хуков: `DEJA_RECALL=safe` (по умолчанию, 2 KB / 3 сессии), `aggressive` (4 KB / 6 сессий) или `off`.

</details>

<details>
<summary><b>Несколько копий одного проекта и полное удаление</b></summary>

Сгруппируйте рабочие копии в `~/.config/deja/projects` (`~/work/repo = work`) и выполните `deja index --rebuild`. Чтобы полностью удалить все данные и хуки:

```sh
deja uninstall --all
rm -rf ~/.cache/deja ~/.local/share/deja ~/.config/deja
```

</details>

## Документация

- [Быстрый старт](https://vshulcz.github.io/deja-vu/ru/guide/getting-started.html) · [Архитектура](../ARCHITECTURE.md) · [Справочник CLI и конфигурации](https://vshulcz.github.io/deja-vu/guide/commands.html)
- [Восстановление после compaction](../compaction.md) · [Модель безопасности](../SECURITY-MODEL.md) · [Реестр форматов сессий](https://vshulcz.github.io/deja-vu/registry/README.html)
- [Где хранятся сессии](https://vshulcz.github.io/deja-vu/guide/where-sessions-are-stored.html) · [Бенчмарки](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)

## Участие и поддержка

Перед открытием pull request запустите `make build test lint`; см. [CONTRIBUTING.md](../../CONTRIBUTING.md) и [ROADMAP.md](../../ROADMAP.md). Добавление парсера нового агента описано в [`docs/ARCHITECTURE.md#source-parsers`](../ARCHITECTURE.md#source-parsers).

Об ошибках сообщайте в [GitHub Issues](https://github.com/vshulcz/deja-vu/issues), об уязвимостях — согласно [SECURITY.md](../../SECURITY.md).

MIT © [Vladislav Shulcz](https://github.com/vshulcz)

<!-- source-sha256: fbedb50a27996275 -->
