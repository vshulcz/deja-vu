# deja-memory для Hermes

<!-- ext-lang-switcher:start -->
[English](../README.md) | [简体中文](zh.md) | [日本語](ja.md) | [한국어](ko.md) | Русский
<!-- ext-lang-switcher:end -->

[![#1 Go Repository Of The Day](https://trendshift.io/api/badge/trendshift/repositories/83640/daily?language=Go)](https://trendshift.io/repositories/83640)

Часть **[deja-vu](https://github.com/vshulcz/deja-vu)** (**97.2% R@5** на LongMemEval-S) · [Документация](https://vshulcz.github.io/deja-vu/guide/getting-started.html) · [Живое демо](https://vshulcz.github.io/deja-vu/view/) · [Бенчмарки](https://vshulcz.github.io/deja-vu/guide/benchmarks.html)

Провайдер памяти для Hermes, который отвечает по сессиям разработки, уже лежащим на этой машине: Claude Code, Codex, Cursor, сам Hermes и остальные агенты, которые читает deja — включая месяцы до установки каких-либо инструментов. Никакой модели, API-ключа или фонового сервера: историю локально индексирует единый Go-бинарник [deja](https://github.com/vshulcz/deja-vu).

![Демонстрация deja-vu](https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif)

## Установка

Сначала установите `deja`. Провайдер ищет бинарник в `DEJA_BIN`, затем в `PATH`, затем в стандартных путях установки:

```bash
brew install deja-vu        # или: curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh | sh
deja install --auto         # подключает Hermes и всех поддерживаемых агентов на машине
hermes plugins install deja-memory   # или с GitHub: hermes plugins install vshulcz/deja-vu/extensions/hermes
hermes config set memory.provider deja-memory
```

или выберите `deja-memory` в `hermes memory setup` — мастер проверит наличие бинарника перед включением провайдера.

## Что он делает

- **Перед первым ходом сессии**: передаёт Hermes ту же сводку по проекту, которую хуки deja дают Claude Code и Codex — недавнюю работу и принятые решения. Дальше подключается только тогда, когда текущий вопрос перекликается с прошлым опытом; в большинстве ходов ничего лишнего не добавляется.
- **Прозрачность источника**: строки, которые deja выводит в Claude Code (квитанция с указанием агента-источника, сводка старта сессии, заметки о сборке и недельные заметки), идут через строку отклика Hermes `🧠 deja · …` в интерактивной CLI и `hermes chat -q`. Текст ответа модели не меняется. В Hermes 0.17 нет строки отклика, `hermes -z` и `hermes chat -Q` ничего не печатают, TUI лишь мелькает ею в строке состояния, а шлюзовый чат может оказаться группой с другими участниками — поэтому там deja придерживает заметки до подходящей сессии.
- **Без автоподсказок в `cron`**: когда Hermes сообщает платформу `cron`, провайдер сам ничего не добавляет, но при прямом вызове инструментов deja из задачи они отвечают как обычно.
- **Три инструмента**: `deja_recall` ищет по прошлым сессиям, `deja_fix` показывает, что запускали после такой же ошибки в прошлый раз, а `deja_blame` перечисляет сессии, правившие файл.
- **Приоритет заметок**: записи, добавленные Hermes в `MEMORY.md` или `USER.md`, также сохраняются как заметки deja и ранжируются выше соседних сессий.
- **Сжатие контекста**: при компакции сохраняет, на чём остановилась сессия, для следующего хода, а в конце сессии снимает её активную метку.

Одну вещь провайдер памяти сделать сам не может: подставить прошлое исправление прямо рядом со свежей ошибкой команды. Это работает через плагин-хук `transform_tool_result`, тогда как Hermes отдаёт провайдеру памяти контекст, в котором `register_hook` ничего не делает (`plugins/memory/__init__.py`, 0.17.0). Команда `deja install hermes-auto` ставит плагин с этим хуком.

Он никуда не дублирует ходы Hermes: Hermes сам пишет их на диск, а deja считывает при следующем обновлении индекса.

## Бенчмарки

| Полнота (Recall) | Расход токенов | Индексация и поиск |
|---|---|---|
| **97.2% R@5** на LongMemEval-S (88.9% hit@1 на 470 вопросах) | **на 58% меньше токенов** (на повторных задачах) | **13.6 с** на индекс 19,195 сессий / **0.7 мс** на поиск по 53 кодинг-агентам |

## Память в репозитории и передача сессии (`handoff`)

Делитесь проверенными решениями, ловушками и передачами задач через отдельный командный Git-репозиторий (`deja team init --remote <url>`, `deja remember --scope team`, `deja team sync`). Записи очищаются перед записью и хранятся в шардах JSONL по участникам в `~/.config/deja/teams/` (`{"activations":{"auto":{"team":false}}}` в политике доверия отключает подстановку через хуки). [Подробнее](https://vshulcz.github.io/deja-vu/guide/repo-memory.html).

Переключаетесь между инструментами посреди задачи? Выполните `deja handoff --to <agent>` (или вызовите `handoff` через MCP), чтобы передать цель сессии, принятые решения, затронутые файлы, пройденные проверки и оставшуюся работу другому агенту.

## Один код с `deja install`

`deja install hermes-auto` записывает этот провайдер в `~/.hermes/plugins/deja-memory` вместе с MCP-сервером и хук-плагином `pre_llm_call`. Файлы здесь сгенерированы из того же исходника (`cmd/deja/install_hermes_memory.go`); единственное отличие — эта копия ищет `deja` сама, а не жёстко зашивает путь. Тест `TestHermesExtensionIsTheProviderInstallWrites` падает при любом расхождении.

Часть [deja-vu](https://github.com/vshulcz/deja-vu). Лицензия MIT.

<!-- source-sha256: 655a503417c32388 -->
