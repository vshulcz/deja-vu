# Qoder session format

## Store and files

Qoder — Alibaba's AI IDE and CLI — writes CLI sessions below
`${DEJA_QODER_ROOT:-~/.qoder}/projects/<encoded-project>/<session-uuid>.jsonl`.
The project directory uses the same slash-and-hyphen encoding as Claude Code
(`-Users-x-code-app`). Unlike Qwen Code there is no `chats/` level: the
transcript sits directly in the project directory. Lines carry an
`isSidechain` flag, the field Claude Code uses to mark sub-agent turns inside
the session file itself.

The Qoder configuration directory remains `~/.qoder` for the CLI's own
settings (`agents/`, `commands/`, hooks, ...). `DEJA_QODER_ROOT` relocates
session reads only.

The Qoder **IDE** (a VS Code fork) keeps its chats elsewhere: as
`aicoding-chat-<uuid>` entries in
`~/Library/Application Support/Qoder/User/globalStorage/state.vscdb` plus an
`aicoding.aicoding-agent` global-storage directory. That store is not parsed
today; this entry covers the CLI's transcripts only.

## Records

Each line is Claude Code-shaped JSON: `type` (`user`, `assistant`,
`progress`, ...), `sessionId`, `uuid`, `parentUuid`, `timestamp`, `cwd`,
`version`, `isSidechain`, `permissionMode`, and a `message` object whose
`content` is a string or a list of content blocks. Observed on Qoder CLI
transcripts written from 2026-04 onward.

```json
{"type":"user","sessionId":"3f2b7c1e-0a5d-4b62-9e84-1c2d3e4f5a6b","cwd":"/workspace/demo","timestamp":"2026-07-17T09:00:00Z","uuid":"a0000000-0000-4000-8000-000000000001","parentUuid":null,"isSidechain":false,"version":"1.0.0","message":{"role":"user","content":"..."}}
```

The Claude decoder reads these lines, so role mapping, timestamp handling,
tool records and side-chain behaviour are exactly as described in
[claude-code.md](claude-code.md); only the harness attribution differs —
sessions are indexed as `qoder`, never as `claude`. `progress` lines (hook
events such as `SessionStart`) carry no message and are skipped like their
Claude counterparts.

## Wiring

Verified on `@qoder-ai/qodercli` `1.1.110` (`deja install qoder` writes the MCP entry, `deja install qoder-auto` adds the hooks; `deja rules` and the history skill use the paths below; the config directory is always `~/.qoder`, with no environment override):

- **MCP (`mcp`):** `qodercli mcp add -s user <name> <command> [args...]` registers a `stdio` server (or `http` / `sse` / `ws` via `-t`) under `"mcpServers"` in `~/.qoder/settings.json`; `-s project` writes `<project>/.mcp.json` and `-s local` writes `<project>/.qoder/settings.local.json`. `qodercli mcp list` and `qodercli mcp get deja` verified a live `stdio` connection to `deja mcp`. `--mcp-config <config>` and `--strict-mcp-config` are also available.
- **Hooks (`auto`):** `qodercli hooks migrate --from-claude` migrates `SessionStart`, `UserPromptSubmit`, `PreToolUse`, and `PostToolUse` verbatim from `.claude/settings.json` into `.qoder/settings.json` under `"hooks"` (`matcher` + `hooks: [{"type": "command", "command": "..."}]`); `Stop`, `SubagentStop`, `Notification`, and `PreCompact` are also present in the CLI, and `--settings <json>` accepts hook configs. `deja install qoder-auto` writes `SessionStart`, `UserPromptSubmit`, `PostToolUse` (`Bash`), `PreCompact` and `Stop` into `~/.qoder/settings.json` next to the MCP entry; `PreToolUse` is not wired because what Qoder does with its output is not checked. Live hook firing during a model turn requires authentication (`Not logged in · Please run /login`).
- **Rules:** global rules load from `~/.qoder/AGENTS.md`, where `deja rules` keeps a marked block.
- **Skills (`skill`):** `qodercli skills list` discovers `SKILL.md` files under `~/.qoder/skills/<name>/SKILL.md` (user scope), `<project>/.qoder/skills/<name>/SKILL.md` (project/workspace scope), and `~/.agents/skills/<name>/SKILL.md`.
- **Commands (`command`):** `qodercli skills list` also discovers custom slash-command markdown files under `~/.qoder/commands/<name>.md` and `<project>/.qoder/commands/<name>.md`.

## Resume

`qodercli --help` exposes `-r, --resume [id]`, `-c, --continue`, `--fork-session`, `--list-sessions`, and `-p, --print` for non-interactive output (`qodercli -r <uuid> -p` accepts the flags and reaches the auth check). `deja resume` prints `qodercli -r <uuid>`, run from the directory the transcript records when it still exists; a sub-agent turn (a sidechain with a parent) is refused and points at the parent session. No `qodercli` entry that starts a session from a first prompt is verified, so `deja handoff` still falls back to paste.

**Last verified:** 2026-12-11
