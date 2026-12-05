# Installing deja-vu (for AI agents)

deja is a single zero-dependency binary. Pick one install path:

```sh
npm install -g @vshulcz/deja-vu     # or: npx -y @vshulcz/deja-vu
# or: brew install deja-vu
# or: curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh | sh
```

## Wire the MCP server

The stdio server is `deja mcp`. For clients with a JSON MCP config (Cursor,
Cline, Claude Code, etc.) add:

```json
{
  "mcpServers": {
    "deja": {
      "command": "deja",
      "args": ["mcp"]
    }
  }
}
```

If `deja` is not on PATH, use the npx form: `"command": "npx", "args": ["-y", "@vshulcz/deja-vu", "mcp"]`.

deja reads the session files of fifty-three coding agents and wires itself into
most of them — Claude Code, Codex, Cursor, opencode, Gemini CLI, Cline, Roo
Code, Kilo Code, Copilot CLI, aider, Goose, Qwen Code, Kimi Code, Antigravity,
Grok Build, OpenClaw, pi, omp, DeepSeek Harness, Zed, Hermes and the rest that
`deja install --help` lists. For those there is a one-command setup instead:

```sh
deja install --auto   # MCP recall everywhere it finds, plus the hooks and plugins each agent takes
deja install --all    # MCP recall only, no hooks or plugins
```

## Verify

```sh
deja warmup           # builds the local index (about a minute for a few GB; search
                      # answers from the newest sessions while the rest finishes)
deja "test query"     # CLI search works
```

One MCP tool, `deja`, with a `mode` argument (clients wired earlier can still call `recall`, `recall_context`, `blame`, `fix`, `how` and `remember` as tools of their own):

- `recall` — dense results under ~4KB for a query.
- `context` — markdown digest of the best-matching session, with the code it changed (was `recall_context`).
- `blame` — which sessions discussed a file, and what was decided.
- `fix` — what this machine ran after the same error last time.
- `how` — the real invocation for a tool here, with its real flags.
- `orient` — the commands past sessions ran in this project and the files they worked in, before reading the tree.
- `remember` — store one durable decision for a later session to recall.
- `handoff` — another session's state, to continue its work: the goal, standing instructions, latest conclusions and where it stopped.
- `wip` — what the latest session in this project left in progress (goals, edits, decisions).
- `review` — prior sessions and repo notes attached to uncommitted changes or a git revision.
- `origin` — which past agent sessions introduced the current working-tree changes or a git revision.

No API keys and no configuration. Unless semantic search is set up with
`deja embed`, which sends each query to the endpoint you name, indexing, search
and every tool above are local and make no network calls; the other exceptions
are commands somebody runs on purpose — `deja update`, `deja doctor`'s version
check and `deja sync ssh` — and a once-a-day release check
from a command typed at a terminal (`DEJA_OFFLINE=1` turns it off).
SECURITY-MODEL.md lists them.
