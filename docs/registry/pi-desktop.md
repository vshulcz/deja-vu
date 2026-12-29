# PI-Desktop (vastsa/PI-Desktop)

**Last verified:** 2026-12-29

The reader follows the public [0.25.2 storage specification](https://github.com/vastsa/PI-Desktop/blob/v0.25.2/docs/spec/03-runtime/04-data-storage.md#21-transcript-files-d119). Tests use synthetic fixtures rather than a live user profile. PI-Desktop is distinct from the Pi CLI.

## Discovery

The packaged application stores live transcripts as `~/.pi-desktop/sessions/<sessionId>.jsonl` on all platforms. Set `PI_DESKTOP_DATA_DIR` to a relocated or development data directory or `DEJA_PI_DESKTOP_ROOT` directly to its sessions directory. Only live JSONL files directly under the session directory are read, not inflight, layout, scratch or attachment files.

The first record of format 2 contains `sessionId` and `createdAt`; later message records have top-level roles and `blocks`. User/assistant text, tool-call records, outputs and compaction summaries are indexed. Thinking, provider replay, system-state and compaction retained tails are not indexed. Duplicate message ids keep the last row. Opaque binary storage is not dereferenced.

The sibling `pi.sqlite` provides title and project directory with a read-only SQLite query cached by database/WAL metadata. If SQLite is unavailable, transcript text remains discoverable but no project metadata is invented. Changed transcripts are parsed whole: regenerate, delete and import can rewrite existing rows. Unchanged transcripts follow the ordinary index cache; a change to one session title/project does not invalidate the others.

Native MCP installation, lifecycle hooks, and resume are not implemented by this reader. Use normal gateway recall or paste a handoff manually.
