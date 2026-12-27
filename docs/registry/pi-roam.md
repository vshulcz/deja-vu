# Pi Roam

- **ID**: `pi-roam`
- **Store**: `~/.local/share/pi/pis/<name>/workers/<session>/store.sqlite` (Linux, under `$XDG_DATA_HOME` when set), `~/Library/Application Support/Pi/pis/<name>/workers/<session>/store.sqlite` (macOS), `%LOCALAPPDATA%\Pi\pis\<name>\workers\<session>\store.sqlite` (Windows)
- **Read override**: `DEJA_PI_ROAM_ROOT`, the `pis` directory or one Pi's own folder (`pi-roam --dir`)
- **Format**: SQLite (`pi.harness.durable:conversations`, `pi.harness.durable:entries`), one store per session
- **Needs**: `sqlite3`

Pi Roam (`apps/roam` in `earendil-works/pi`) keeps each session in a store of
its own, in WAL mode. pi's JSONL sessions under `~/.pi/agent/sessions` are a
different store, read by the [pi](pi.md) parser. `server/store.sqlite` beside
the `workers` directory holds logins and keys, and deja never opens it.

Both tables carry a JSON `record` and two version columns, `$v` and `record$v`.
deja reads version 1 and reports a store with any other as unreadable.

## Conversations

The main conversation is id 1 and takes the session's id, the name of the
store's directory. A sub-agent (`owner`) or a fork (`parent`) is another row
and becomes a session of its own, `<session>-<id>`, under the one it came from.
A fork's record names its parent's last shared entry; the earlier turns are not
copied into it.

## Entries

An entry's `model` is a list of messages in the shape of pi's.

| `kind` | deja maps to |
| --- | --- |
| `pi.harness.input` from a person, `pi.user`, a sub-agent's task | `user` |
| `pi.harness.input` from a sub-agent, another agent or a plugin | tool output |
| `pi.assistant` | `assistant`, with its tool calls |
| `pi.tool-result` | tool output |
| `pi.compaction`, `pi.reset` | `summary` |
| `pi.system` | not indexed; names the folder |

The first text part of an input is a `<sender>` tag, a digest of people's chat
can follow it (`data.chat`), and the parts mentions expand to close it
(`data.mentions[].blocks`). deja keeps what is between. The turns before a
compaction stay in the store and are indexed.

A codemode script's calls are in the result's `details.calls`, their arguments
as JSON cut at 200 characters. An edit or a command that was cut leaves the
tool's name, and the file where the call names one in `subject.path`.

## Project

The store has no field for the folder. The `machine` section of a `pi.system`
entry says it in words, `Tools run on <machine>, in <folder>.`, and deja reads
it from there when the whole section has exactly that form. That is prompt text
and not a format. Worded otherwise, the session has no folder, and deja takes
the repository most of the touched files are in, or leaves the project unknown.
A session moved to another folder belongs to the last one named.

- **Wiring**: Read-only source (no install target).
- **Resume**: Paste-only handoff (no CLI command that opens a session by id).

**Last verified:** 2026-12-24
