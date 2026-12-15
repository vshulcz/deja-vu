# Zenflow

- **ID**: `zenflow`
- **Store**: `~/.local/share/zenflow/db.sqlite` (Linux), `~/Library/Application Support/zenflow/db.sqlite` (macOS), `%LOCALAPPDATA%\zenflow\db.sqlite` (Windows)
- **Read override**: `DEJA_ZENFLOW_DB`, `DEJA_ZENFLOW_ROOT`, `DEJA_ZENFLOW_INCLUDE_REVIEWER`
- **Format**: SQLite (`projects`, `tasks`, `chats`, `execution_processes`, `execution_process_normalized_logs`, `executor_sessions`)
- **Needs**: `sqlite3`

Zenflow (`zencoder.ai/zenflow`) is Zencoder's desktop orchestrator for coding
agents. It stores tasks, chats, execution processes, and streamed RFC 6902
`JsonPatch` normalized logs in `db.sqlite` (WAL mode). Each `main` chat row is
indexed as a session titled from `tasks.title` with workspace attribution from
`projects.git_repo_path` (falling back to `chats.container_ref`).

Each completed `codingagent` row in `execution_processes` contributes a user
turn from `json_extract(executor_action, '$.typ.prompt')` and folds
`execution_process_normalized_logs.logs` line by line into `assistant_message`
replies and compact `tool_use` work records while dropping `thinking` deltas.
Chats with `chat_role = 'reviewer'` are skipped by default (opt in with
`DEJA_ZENFLOW_INCLUDE_REVIEWER=1`), and `executor_sessions.session_id` values
that already match a native Claude Code transcript under `~/.claude/projects`
are filtered in SQL before log materialization.

- **Wiring**: Read-only source (no MCP, hook, skill, or command surface).
- **Resume**: Paste-only handoff (no CLI command to reopen a chat by id).

**Last verified:** 2026-12-15
