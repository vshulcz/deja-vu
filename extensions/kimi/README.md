# deja for Kimi Code

<!-- ext-lang-switcher:start -->
English | [简体中文](https://github.com/vshulcz/deja-vu/blob/main/extensions/kimi/docs/zh.md) | [日本語](https://github.com/vshulcz/deja-vu/blob/main/extensions/kimi/docs/ja.md) | [한국어](https://github.com/vshulcz/deja-vu/blob/main/extensions/kimi/docs/ko.md) | [Русский](https://github.com/vshulcz/deja-vu/blob/main/extensions/kimi/docs/ru.md)
<!-- ext-lang-switcher:end -->

[![#1 Go Repository Of The Day](https://trendshift.io/api/badge/trendshift/repositories/83640/daily?language=Go)](https://trendshift.io/repositories/83640)

Part of **[deja-vu](https://github.com/vshulcz/deja-vu)** (**97.2% R@5** on LongMemEval-S) · [Website & live search](https://vshulcz.github.io/deja-vu/) · [Browser demo](https://vshulcz.github.io/deja-vu/view/)

[deja](https://github.com/vshulcz/deja-vu) indexes the session files coding
agents already write to disk — Claude Code, Codex, Cursor, opencode and
51 more — and answers from them. This plugin brings that index into
Kimi Code: recall arrives with the prompt, and the agent can search history
itself.

![deja-vu demo](https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/demo.gif)

## Install

```
/plugins install https://github.com/vshulcz/deja-vu
/reload
```

That form pins the latest release and records where it came from, which is what
Kimi's update check reads. There is also a `kimi-deja.zip` release asset — about
10 KB instead of the whole repository — for a marketplace entry or an install
that should not pull the whole project.

Install the binary if you do not have it (and optionally wire the other agents on this machine):

```
curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh | sh
deja install --auto
```

Plugins load from the managed copy, so run `/reload` or `/new` after installing.

## Updates

Kimi only notifies about updates for plugins installed from its own
marketplace. For a repository install, `/plugins install` again pulls the
current release, and `deja doctor` says when the copy you have is behind the
one this deja ships:

```
kimi  plugin  ~/.kimi-code/config.toml  (v0.21.2 installed, v0.22.0 ships with this deja — reinstall it in Kimi to update)
```

## What you get

- **The hooks `deja install kimi-auto` writes.** On the first prompt of a
  session, what this project settled (`deja hook-context --once`). On every
  prompt, recall for what was just asked (`deja hook-prompt`); Kimi appends it
  to the turn, and nothing when nothing matches. Before a compaction, the turns
  about to be folded are read from the session, so the next prompt carries what
  the agent was in the middle of (`deja hook-precompact`). At `SessionEnd`, the
  session's live stamp goes (`deja hook-session-end`).
- **Tools.** The plugin declares `deja mcp` as an MCP server: one `deja` tool
  with a mode of `recall`, `context`, `blame`, `fix`, `how`, `orient`, `remember`, `handoff`, `wip`, `review` or `origin`.
- **`/deja:recall <query>`** to search history directly.
- **The `deja-history` skill**, loaded at session start, so the agent knows to
  look before re-debugging something.

## Which binary

In order: `DEJA_BIN`, then the deja you installed yourself (`~/.local/bin`,
`/usr/local/bin`, `/opt/homebrew/bin`, `/usr/bin`), then `deja` on `PATH`. Your
own `deja update` or `brew upgrade deja-vu` wins over anything a plugin release
pinned.

## If you also ran `deja install kimi`

The CLI writes the same MCP server into `~/.kimi-code/mcp.json` and the same
hook into `config.toml`. Kimi runs a plugin's server under its own namespace
(`plugin-deja:deja`), so both would run: every tool listed twice, recall
appended twice.

This plugin checks for the installer's wiring and stands down when it finds it —
the CLI's copy is the one `deja install` keeps current. `deja uninstall kimi`
hands ownership back to the plugin, with no reinstall in between: the check runs
when the hook fires and when the server starts, not once at install time.

`deja doctor` reports `plugin` for kimi when the plugin is what carries the
wiring, so a plugin-only machine does not read as unwired.

Two things it cannot see: an MCP entry you added by hand under a name other than
`deja` (it would run beside this one), and a hook you wrote yourself that calls
deja without the installer's marker comment.

## Benchmarks

| Recall | Tokens | Index & lookup |
|---|---|---|
| **97.2% R@5** on LongMemEval-S (88.9% hit@1, 470 questions) | **58% fewer tokens** (on repeated repo tasks) | **13.6 s** to index 19,195 sessions / **0.7 ms** lookup across 53 coding agents |

## Repository memory & handoff

Share vetted project decisions, gotchas, and handoffs through a dedicated team git repository (`deja team init --remote <url>`, `deja remember --scope team`, `deja team sync`). Entries are scrubbed before write, stored in per-member JSONL shards under `~/.config/deja/teams/`, and loaded with trust tiers (`{"activations":{"auto":{"team":false}}}` in the trust policy disables hook injection). [More](https://vshulcz.github.io/deja-vu/guide/repo-memory.html).

Switching tools mid-task? Run `deja handoff --to <agent>` (or use `handoff` via MCP) to transfer the active session's goal, decisions, touched files, passed checks, and open work into another coding agent.

## License

MIT

Part of [deja-vu](https://github.com/vshulcz/deja-vu). MIT.
