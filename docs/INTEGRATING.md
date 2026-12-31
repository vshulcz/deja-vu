# Building deja into your own tool

This is the page for somebody shipping an agent toolkit, a harness, a dotfiles
installer or a CI job that wants session memory in it, rather than for somebody
installing deja for themselves.

It exists because `pacphi/agentic-kit` added deja as an optional cross-host
session memory on 5 August 2026 and had to work out how on their own — nothing
in this repository told them. This is that missing page.

## What you are integrating

One static binary. No daemon, no service to run, no runtime to install, and
nothing to configure before the first answer — it reads the session files the
agents on the machine have already written. The index lives in
`~/.cache/deja/index.db` (or `$DEJA_INDEX_DIR`) and building it is idempotent.

A bare `deja` opens a full-screen interactive search only when stdin and stdout
are both a terminal. From a subprocess, a pipe or CI it prints a few lines on
what is indexed and which command to run next, and `DEJA_TUI=0` gives the text
brief in a terminal instead, so a wrapper never gets the screen by accident.

Three ways in, in order of how little work they are:

| way | what it gives | cost to you |
|---|---|---|
| `deja install --auto` | wires MCP and session-start recall into every agent found on the machine | one command |
| `deja mcp` | an MCP server on stdio: one tool, ten modes | one config entry |
| `deja <command> --json` | search, blame, fix, how, files, wip, friction, secrets, tests, recap as JSON | a subprocess |

## Detecting it, and installing it if missing

```sh
if ! command -v deja >/dev/null 2>&1; then
  curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh | sh
fi
deja version            # prints the version this machine has
```

For a mirror-friendly path — China, or an air-gapped npm proxy:

```sh
npm i -g @vshulcz/deja-vu --registry=https://registry.npmmirror.com
```

`deja install --auto` wires everything it finds. If your tool owns the agent's
configuration and would rather write one entry at a time, `deja install
<target>` takes named targets — `deja install --help` prints the list, which is
eighty-odd of them — and `--all` wires the MCP entry for every agent found, without the hooks and plugins `--auto` adds (targets already wired with `--auto` keep theirs).

## The MCP server

```sh
deja mcp        # stdio
```

One tool, `deja`, with a `mode` argument: `recall`, `context`, `show`, `blame`, `fix`,
`how`, `orient`, `remember`, `handoff`, `review`. The older per-capability tool names still work, so a client
wired to them keeps working.

Whatever writes the config, **name the server `deja`**. Every manifest we ship
uses that name, so a machine where both your tool and `deja install` have run
collapses to one server rather than listing every tool twice.

A `tools/call` that is still running after 20 seconds is answered with a note.
The note says deja has not finished this call, so this is not its answer, and
that the work is still running; call again with the same arguments within about
ten minutes and the answer comes back once it is ready. Agents rarely do, so a
recall that finishes after its note and found sessions is also put, once, on
top of the next tool reply on the same connection. The 20 second mark sits
under common client limits (opencode gives up at 30 seconds, Codex at 60). Set
`DEJA_MCP_DEADLINE` to change the wait: a number of seconds (`45`, `2.5`), a
Go duration (`1m`, `40s`), or `0` to turn the deadline off. A value that does
not parse, or a negative one, keeps the 20 second default.

A server keeps what it read to answer quickly — the token catalog above all,
about 100 MB on a store of four million words — while calls keep coming. Five
minutes after the last call that reads the index finishes (or after startup
if there are none), the server releases those caches and returns memory to
the system; `ping`, `tools/list`, `prompts/list` and `resources/templates/list`
do not reset the wait. The next call that needs the index reads it from disk
again. Set `DEJA_MCP_IDLE_RELEASE` to change the wait, in seconds (`45`, `2.5`)
or as a Go duration (`10m`), or set it to `0` to disable this release and keep
the index caches. A negative or invalid value keeps the five-minute default.

### Paging recall over MCP

For `mode: "recall"`, use a positive integer `limit` (default 5) and a
nonnegative integer `offset` (default 0). Numeric strings work too. When
the reply gives a next offset, use it with the same query and filters.
The byte budget can end a page before it reaches the requested limit.
An out-of-range or fractional value returns a tool result with `isError: true`.
Correct the arguments and retry on the same connection. The `since` and
`role` fields do not filter recall results.

### Reading a session over MCP

Use `context` for a bounded digest. To read the indexed conversation in order,
call `deja` with the exact session ID in `q` and its `harness`.

```json
{"mode":"show","harness":"codex","q":"<session ID>","limit":50}
```

The recall frame contains JSON. Each row in `messages` has a `role`, `text`,
a `time` when known and the original zero-based `index` in `deja show --json`.
Indices can skip over omitted records. Set `role` to `user` or `assistant`
to read just that side of the conversation. These are indexed roles. Some agents
record automated notices as user messages or progress updates as assistant replies.

Pages hold up to `limit` rows (default 50, maximum 200) within the same byte
budget as `context`. A long message can span pages. Join consecutive fragments
with the same `index` in order. `byte_offset` starts at zero (omitted) and
`more: true` means the next row continues the message.

`offset` counts rows after role filtering, including fragments. For an unchanged
index, repeat the same request with the returned `next_offset` as `offset`
until `next_offset` is null. Keep the session and role filter unchanged.
Start over if the session changes during a read. Each request checks the current
access policy. A response with `prompt_log: true` comes from a prompts-only
source. `clipping_recorded: true` means indexing shortened text in this session.

## The JSON surfaces

`deja search`, `blame`, `fix`, `how`, `files`, `wip`, `last`, `show`, `stats`,
`log`, `doctor`, `friction`, `secrets`, `tests`, `recap` and `rules candidates` all take `--json`. The envelope carries `schema_version`, and
`docs/json-output.md` is the contract: within a version, changes are additive.

The smallest useful integration is two lines — what was decided about this file
before your agent edits it:

```sh
deja blame "$path:$line" --json |
  jq -r '.[0].snippets[0] // empty'
```

And the one that earns its place in a wrapper: what this machine ran after the
error your tool just caught.

```sh
deja fix "$stderr_line" --json | jq -r '.fixes[0].command // empty'
```

## The hook contracts

If your harness has hooks, deja is designed to be called from them and to
answer on stdout, which is the channel harnesses feed back to the model.
The commands are `deja hook-context` (session start, once per session),
`deja hook-prompt` (per prompt), `deja hook-tool` (before a Bash, Edit or
plan-exit call), `deja hook-tool-after` (after one failed) and `deja hook-plan`
(before a plan is accepted). `deja install` wires the first four wherever the
harness has the event, including `ExitPlanMode` through `hook-tool` on Claude
Code and Grok (`hook-antigravity` handles `exit_plan_mode` on the next
invocation). Standalone `deja hook-plan` supports `--plain`, `--crush`,
`--copilot` and `--mcode` alongside Claude's `PreToolUse` envelope and reads
`planFilePath` (`<= 64 KB`) when inline plan text is omitted. Each reads its
harness's JSON event on stdin and writes at most a bounded block on stdout —
1,536 bytes for a prompt, 480 before a tool call, 420 after a failed one and
2,048 for a plan check; the one-time compaction packet is 4 KB.
There is one harness-shaped exception, `deja hook-antigravity`, because
Antigravity fires a single PreInvocation event and nothing else; if your hook
model does not fit the five above, that is the shape to copy.
`docs/compaction.md` covers the compaction half, which is the one with a payoff
nobody expects.

## What is a contract and what is not

**Stable:** the `--json` surfaces under their `schema_version`, the MCP tool
names and their arguments, the exit codes, and the `DEJA_*` variables documented
in the format registry and on this page.

**Not stable, do not read:** `index.db` and everything in it — `manifest.gob`,
`sessions.gob`, `records.bin`, the buckets, the sidecars. The format has moved
over a hundred times and will keep moving; that is why the version lives in the
manifest. If you find yourself wanting to read it, the surface you want is
probably missing and worth an issue.

## Global recall

MCP recall, `deja recall`, and `deja mcp --context-search` prefer the current
project by default. Set `DEJA_RECALL_GLOBAL=1` in their process environment to
rank across all available projects without that preference. Only the exact
value `1` enables this option. Explicit recall project and harness filters,
exclusions, and trust policy still apply. Installed launchers preserve the
setting as an environment fallback. The TUI and automatic hook recall keep
their existing scope.

## Isolating deja in your tests

Your CI must not read the history of whoever runs it, and a test that indexes
the developer's own store is slow and unrepeatable. Name the stores you want
and nothing else is read:

```sh
export DEJA_INDEX_DIR="$tmp/index.db"
export DEJA_STORES=claude                  # the store you are exercising
export DEJA_CLAUDE_ROOT="$tmp/claude"      # your fixtures
```

`DEJA_STORES` takes a comma-separated list of store names — the names `deja
sources` prints, with `notes` for deja's own promoted notes. Every other store
resolves to nothing: no path, no `1 path could not be read`, and no row in
`deja doctor`. A name that is not a store is refused before the command runs,
because a typo would otherwise silence everything and read as a machine with no
history.

It is an environment variable rather than a flag because hooks and the MCP
server are started by somebody else's process, and there is no command line of
yours to put a flag on.

The recipe before this was a loop over the 75 `DEJA_*` store variables
in the published registry, and it leaked twice: the notes store is not in that
registry, because it is not a harness, so the loop left it pointing at the
developer's own notes — and `deja doctor --json` is no help either, since its
`stores[].paths` are resolved paths rather than the variables behind them.

`fixtures/registry/<harness>/` in this repository holds a small, publishable
transcript for every format deja reads — take one rather than writing your own,
and your test then breaks when the format does.

## If you integrate it

Open an issue or a pull request saying so. A
toolkit that wires deja for its users is the most useful thing that happens to
this project, and it should be visible from the front page rather than
discovered by reading commits.
