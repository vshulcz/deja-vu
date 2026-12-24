# Orca

- **ID**: `orca`
- **Store**: `~/Library/Application Support/orca/agent-session-domain.db`, `~/.config/orca/agent-session-domain.db`, `%APPDATA%/orca/agent-session-domain.db` (legacy: `agent-session-journal.db`)
- **Read override**: `DEJA_ORCA_DB` or `DEJA_ORCA_ROOT`
- **Format**: SQLite (`agent_session_records`, `journal_chat_state`, `journal_items`, `journal_text_tail`, `journal_events`; legacy `journal_sessions`, `journal_rows`)
- **Needs**: `sqlite3`

Orca (`stablyai/orca`) is a desktop workspace manager for coding agents that
records session activity in `agent-session-domain.db` (and dev builds under
`orca-dev`). Each recorded session has a metadata row in `agent_session_records`
(`session_id`, `record_json` with `launchDirectory`, `location.workspaceId`,
`conversationName`, `createdAt`, `updatedAt`), head state in
`journal_chat_state` (`epoch`, `workspace_id`, `last_activity_at`), and settled
items in `journal_items` (`payload_json`) with streamed assistant text tails in
`journal_text_tail`. Forgotten chats in `agent_session_store_meta` and
tombstoned or hidden items are skipped.

Older builds wrote `agent-session-journal.db` with `journal_sessions` and
`journal_rows` (`row_json`). deja reads both stores and prefers
`agent-session-domain.db` when the same `session_id` appears in both. Message
blocks accept `"type"` (domain) and `"kind"` (legacy), along with `tool-call`,
`tool-result`, and `diff` bodies.

- **Wiring**: `deja install orca` writes the `mcpServers.deja` block into
  `<OrcaRoot>/mcp.json`, installs the skill at
  `<OrcaRoot>/skills/deja-history/SKILL.md`, and writes the `/deja` command to
  `<OrcaRoot>/commands/deja.md`.
- **Auto-recall**: `deja install orca-auto` adds lifecycle hooks (`SessionStart`,
  `UserPromptSubmit`, `PreToolUse`, `PostToolUse`, `PreCompact`, `SessionEnd`) and
  `statusLine` into `<OrcaRoot>/settings.json`.
- **Resume**: `orca --resume <id>` in the session's recorded directory.

**Last verified:** 2026-12-24
