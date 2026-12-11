# FreeHand session format

- **Last verified:** 2026-12-10

## Store and files

FreeHand (`microsoft/FreeHand`) stores sessions under `${FREEHAND_HOME:-~/.freehand}/sessions/<session-id>/`
and `${FREEHAND_HOME:-~/.freehand}/workspaces/<workspace-id>/` (excluding `trash/`). `DEJA_FREEHAND_ROOT`
replaces the scanned root directory directly. Each session directory contains:

- `transcript.json`: conversation transcript stored as `{"items": [...]}` or a bare JSON array `[...]`.
- `session.json`: session metadata (`id`, `title`, `project`, `cwd`, `created_at`, `updated_at`).
- `.state/meta.json`: optional runtime state metadata sidecar (`cwd`, `project`, `title`, timestamps).

## Records

Items in `transcript.json` carry `role` (`user`, `assistant`, `tool`), `content` (string or array of
`{text}` blocks), optional tool call/result fields, and timestamps. Leading `<context>...</context>`
prefixes on `user` turns are stripped; the first `user` turn seeds the session title (truncated on a
UTF-8 rune boundary to 120 bytes) when metadata omits it.

## Wiring

- **MCP, skills, & rules (`deja install freehand`)**: merges `mcp_servers.deja` into
  `${FREEHAND_HOME:-~/.freehand}/config.json`, writes `${FREEHAND_HOME:-~/.freehand}/skills/deja-history/SKILL.md`,
  and updates `${FREEHAND_HOME:-~/.freehand}/AGENTS.md` (also synced by `deja rules sync`).
- **Hooks (`deja install freehand-auto`)**: wires `on_session_start` (`hook-context`),
  `pre_bash` (`hook-tool`), `post_bash` (`hook-tool-after`), and `post_turn` (`hook-session-end`)
  into `${FREEHAND_HOME:-~/.freehand}/config.json`.

## Synthetic fixture

[`fixtures/registry/freehand/sessions/ses_freehand_01/transcript.json`](../../fixtures/registry/freehand/sessions/ses_freehand_01/transcript.json)
and sibling `session.json` form the synthetic conformance sample with deterministic IDs and timestamps.
