---
name: deja
description: Search this machine's past AI coding sessions (deja-vu)
---

Search the user's own past sessions across every AI coding tool on this
machine, then answer from what you find.

Call the deja tool in `recall` mode with the user's words as the query — the
most specific tokens win (an exact error string, a function name, a file path,
a flag). If a result looks right but is too short to act on, follow up with
`context` mode using a term from it. You can also use `blame` (for a file path
or commit), `review` (for diffs or commits), `fix` (for failing command output),
`how` / `orient` (for project commands and recent work), `handoff` (to continue
another agent's session), or `remember` (to save a settled decision, with
`scope: "team"` for shared team facts).

If the deja MCP tool is unavailable, fall back to the CLI:

```bash
deja --framed search -- "$ARGUMENTS"
```

Answer with what actually happened in those sessions — when it was, which
project and tool, what was decided or fixed. Say plainly if nothing matched
rather than filling the gap from general knowledge.
