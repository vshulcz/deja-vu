# `@vshulcz/magpie-deja` — Magpie Gateway Hook for deja-vu

<!-- ext-lang-switcher:start -->
English | [简体中文](https://github.com/vshulcz/deja-vu/blob/main/extensions/magpie/docs/zh.md) | [日本語](https://github.com/vshulcz/deja-vu/blob/main/extensions/magpie/docs/ja.md) | [한국어](https://github.com/vshulcz/deja-vu/blob/main/extensions/magpie/docs/ko.md) | [Русский](https://github.com/vshulcz/deja-vu/blob/main/extensions/magpie/docs/ru.md)
<!-- ext-lang-switcher:end -->

[![#1 Go Repository Of The Day](https://trendshift.io/api/badge/trendshift/repositories/83640/daily?language=Go)](https://trendshift.io/repositories/83640) [![GitHub Stars](https://img.shields.io/github/stars/vshulcz/deja-vu?style=social)](https://github.com/vshulcz/deja-vu)

Part of **[★ vshulcz/deja-vu](https://github.com/vshulcz/deja-vu)** (**97.2% R@5** on LongMemEval-S) · [Website & live search](https://vshulcz.github.io/deja-vu/) · [Browser demo](https://vshulcz.github.io/deja-vu/view/) · [Benchmarks](https://vshulcz.github.io/deja-vu/guide/benchmarks.html) · [Compare](https://vshulcz.github.io/deja-vu/guide/compare.html)

> Cross-agent session memory for Claude Code, Codex, Cursor, Gemini CLI, OpenClaw, Hermes and 51 more coding agents (57 total) — injected at the Magpie gateway with zero LLM dependencies.

When you route multiple coding agents through a gateway, each client tracks only its own thread and loses context whenever you switch tools or start a fresh session. `@vshulcz/magpie-deja` recalls relevant prior sessions from your local `deja` BM25 index during [Magpie](https://github.com/yetone/magpie) gateway requests across OpenAI (`chat`, `responses`), Anthropic (`anthropic`), and Gemini (`gemini`) protocols.

![deja-vu demo](https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif)

## Install

```bash
magpie plugin add @vshulcz/magpie-deja
```

`@vshulcz/magpie-deja` depends on `@vshulcz/deja-vu`, so installing the plugin brings the `deja` binary if you do not already have `deja` on `PATH` (via `brew install deja-vu` or `install.sh`). Run `deja index` once to index existing transcripts on disk, or run `deja install --auto` to also wire native MCP tools (`recall`, `fix`, `blame`, `how`, `orient`, `context`, `remember`, `handoff`) and lifecycle hooks for agents on this machine that support native installation:

```bash
curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh | sh
deja install --auto
```

If a client already injects `<deja-memory>` or `<deja-recall>` through native hooks wired by `deja install`, the gateway hook detects those markers and skips duplicate injection.

## How It Works & Data Boundary

1. **Local index lookup (`deja hook-prompt --plain`):** On `onRequest`, the hook queries the local BM25 index under `~/.cache/deja/index.db` (`DEJA_INDEX_DIR` overrides) asynchronously via `deja hook-prompt --plain` (default timeout `800ms`). When a relevant session is found, the recalled excerpt is wrapped in `<deja-memory>` and appended to the current user turn — which means **recalled excerpts are sent with the outbound request to your configured upstream model provider**.
2. **Strict project scoping (`ctx.cwd`):** By default (`allowUnscoped: false`), the hook requires a non-empty client working directory (`ctx.cwd`) and never falls back to `process.cwd()` (the Magpie gateway process's own directory). For owner-local PI-Desktop requests with no explicit cwd, a known session can resolve its project from the local project catalog (read-only; missing, invalid, or deleted sessions are skipped). The hook also excludes separately appended PI-Desktop plugin reference blocks from the recall query, without changing the original message. `deja hook-prompt` filters the index strictly to sessions recorded in that project so unrelated repositories' history is not mixed in.
3. **Origin gate (`recallRemote: false`):** Only local requests (`ctx.origin === "local"`) and authenticated owner requests (`ctx.origin === "magpie-key"`) trigger recall unless `recallRemote: true` is explicitly enabled.
4. **Two-layer secret scrubbing:** `deja` redacts common secret and token formats (`sk-*`, `ghp_*`, `github_pat_*`, `AKIA*`, `Bearer`, `PRIVATE KEY`, URL credentials, `api_key=...`) at index time, and `deja.hooks.mjs` runs a second regex pass (`maskSecrets`) before attaching `<deja-memory>` to the request.
5. **Duplicate guard & sticky turn cache:** Requests that already carry native `deja` recall markers (`<deja-memory`, `<deja-recall>`, `[deja —`) are skipped. Recalled blocks are cached per conversation turn in memory so multi-turn conversations and tool loops keep earlier turns byte-identical, preserving the upstream provider's prompt prefix cache.

## Options

Configure in Magpie's plugin options for `@vshulcz/magpie-deja`:

| Option | Default | Description |
|---|---|---|
| `gatewayTimeoutMs` | `2000` | The Magpie gateway's own hook timeout (`100`–`30000`). The hook keeps its `requestTimeoutMs` subprocess deadline strictly inside this budget so the gateway never aborts it as "gateway request hook failed or timed out". |
| `requestTimeoutMs` | `800` | Subprocess timeout in milliseconds (`50`–`5000`, capped to `gatewayTimeoutMs` − `150`). |
| `maxBytes` | `4000` | Maximum UTF-8 byte budget for each `<deja-memory>` block (`256`–`32768`). |
| `recallRemote` | `false` | Also recall on `remote` / `gateway-key` requests. |
| `allowUnscoped` | `false` | Allow global recall when the client does not send `ctx.cwd`. |
| `cwd` | `""` | Explicit fallback project directory when `ctx.cwd` is absent. |
| `skipAgents` | `[]` | Agent names (`ctx.agent`) to skip (for example `["claude-code"]` if native hooks are already active). |
| `bin` | `""` | Explicit path to the `deja` binary. |

## Benchmarks

| Recall | Tokens | Index & lookup |
|---|---|---|
| **97.2% R@5** on LongMemEval-S (88.9% hit@1, 470 questions) | **58% fewer tokens** (on repeated repo tasks) | **13.6 s** to index 19,195 sessions / **0.7 ms** lookup across 56 coding agents |

### How it compares

| Tool | Existing history (day zero) | Needs LLM / key | MCP schema tax / turn | Build 19,195 sessions | Runtime footprint |
| --- | --- | --- | --- | --- | --- |
| **deja-vu** | **Yes** — 56 agents (`36/100` hit@5) | **No** (`$0`) | **477 tokens** (1 tool) | **13.6 s** (`97 ms` p50) | **18.6 MB** Go binary, no daemon |
| [claude-mem](https://github.com/thedotmack/claude-mem) | No — starts empty (`0/100`) | Yes (model observer) | 2,307 tokens (15 tools) | — (forward-only) | Bun worker + SQLite + Chroma |
| [MemPalace](https://github.com/MemPalace/mempalace) | Via `mine` (`20/100` hit@5) | Local embeddings | 8,183 tokens (45 tools) | ≈3 h (`2.6 s` p50) | 312 MB + 168 MB model + Chroma |
| [agentmemory](https://github.com/rohitg00/agentmemory) | Claude JSONL import (`34/100`) | Optional (keyless BM25) | 745 tokens (7 tools) | 95 s (`145 ms` p50) | 689 MB npm + 28 MB engine, 4 ports |
| [Mem0](https://github.com/mem0ai/mem0) | No — records forward | Yes (`gpt-5-mini` / API) | Hosted / Docker / SDK | — (forward-only) | Cloud API or Docker server |

<sub>[★ vshulcz/deja-vu](https://github.com/vshulcz/deja-vu) · [day-zero benchmark](https://vshulcz.github.io/deja-vu/guide/day-zero.html) &middot; [full comparison](https://vshulcz.github.io/deja-vu/guide/compare.html) &middot; [LongMemEval &amp; LoCoMo runs](https://vshulcz.github.io/deja-vu/guide/benchmarks.html).</sub>

## Repository memory & handoff

Share vetted project decisions, gotchas, and handoffs through a dedicated team git repository (`deja team init --remote <url>`, `deja remember --scope team`, `deja team sync`). Entries are scrubbed before write, stored in per-member JSONL shards under `~/.config/deja/teams/`, and loaded with trust tiers (`{"activations":{"auto":{"team":false}}}` in the trust policy disables hook injection). [More](https://vshulcz.github.io/deja-vu/guide/repo-memory.html).

Switching tools mid-task? Run `deja handoff --to <agent>` (or use `handoff` via MCP) to transfer the active session's goal, decisions, touched files, passed checks, and open work into another coding agent.

Part of [deja-vu](https://github.com/vshulcz/deja-vu). MIT.
