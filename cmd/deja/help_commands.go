package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/proc"
)

// helpEntry is one command as `deja help` lists it and as `deja <cmd> --help`
// and `deja help <cmd>` explain it. The page used to be one hand-written block
// of usage lines: eleven commands had no description anywhere, the hook
// commands sat between handoff and view, and a command's own --help was its
// usage line alone (#4626).
type helpEntry struct {
	name string
	// usage is every form the command takes, each starting with "deja ".
	usage []string
	// desc is the one line `deja help` prints beside the name. It is kept
	// short enough that the row fits 80 columns without wrapping.
	desc string
	// more is said under the description on the command's own page.
	more string
	// examples are lines a reader can run as they are.
	examples []string
	// group is the heading the command is listed under.
	group string
	// toolHelp: `deja <cmd> --help` belongs to the program the command starts,
	// so only `deja help <cmd>` answers it.
	toolHelp bool
}

const (
	groupSearch = "Search and read"
	groupAsk    = "Ask about past work"
	groupNotes  = "Notes and rules"
	groupSetup  = "Setup"
	groupAgents = "For agents and hooks (deja install wires these)"
)

var helpGroups = []string{groupSearch, groupAsk, groupNotes, groupSetup, groupAgents}

// helpNameWidth is the name column: the longest command name listed.
const helpNameWidth = 16

var helpEntries = []helpEntry{
	{name: "search", group: groupSearch,
		usage:    []string{"deja search [flags] <query>"},
		desc:     "same as deja <query>, for a query that starts with -",
		examples: []string{`deja search -- "--force-with-lease"`, `deja search --harness codex --since 30d "stale connection"`, `deja search --sort date "pgx pool"`}},
	{name: "show", group: groupSearch,
		usage:    []string{"deja show <id-prefix> [--json] [--harness name] [--offset n] [--limit n]"},
		desc:     "read one session, message by message",
		more:     "The id is the one a search hit, deja last or deja log prints; a unique prefix is enough. --harness picks one when the prefix matches sessions from two agents. --offset and --limit (default 50, max 200) slice a long session instead of reading all messages.",
		examples: []string{"deja show 01a00feb", "deja show 01a00feb --offset 40 --limit 20"}},
	{name: "last", group: groupSearch,
		usage:    []string{"deja last [n] [--json] [--project name] [--harness name] [--from machine|local] [--since duration] [--role user|assistant|tool|files|command|edit|summary]"},
		desc:     "recent sessions, newest first",
		more:     "--from names a machine the sessions were synced from, or local for this one.",
		examples: []string{"deja last 20 --harness codex", "deja last --since 7d --role user"}},
	{name: "ctx", group: groupSearch,
		usage:    []string{"deja ctx <query|id-prefix>"},
		desc:     "a context digest to paste or pipe into an agent",
		more:     "A query prints the best-matching session's digest, an id that session's; then the code the session changed, each edit as the lines it removed and added.",
		examples: []string{`deja ctx "schema migration rollback" > deja-context.md`, "deja ctx 01a00feb"}},
	{name: "recall", group: groupSearch,
		usage:    []string{"deja recall <words> [--project name] [--harness name] [--limit n] [--offset n]"},
		desc:     "the page the MCP recall tool gives an agent",
		more:     "About 4 KB, this project first; DEJA_RECALL_GLOBAL=1 ranks every project the same. For skills and scripts that reach deja through the shell rather than MCP.",
		examples: []string{`deja recall "pgbouncer prepared statements"`}},
	{name: "share", group: groupSearch,
		usage:    []string{"deja share <id-prefix>"},
		desc:     "a redacted digest of one session, to paste elsewhere",
		examples: []string{"deja share 01a00feb > session.md"}},
	{name: "log", group: groupSearch,
		usage:    []string{"deja log [n] [--last] [--json | --jsonl]"},
		desc:     "what deja recalled and injected, newest first",
		more:     "--last prints the most recent injected digest exactly as the agent got it. --jsonl writes one compact JSON object per line, for shippers.",
		examples: []string{"deja log 20", "deja log --last"}},
	{name: "view", group: groupSearch,
		usage:    []string{"deja view [--no-open] [--out path]"},
		desc:     "browse sessions, recalls and notes in one HTML page",
		more:     "The page is written locally and opened in the browser; nothing leaves the machine.",
		examples: []string{"deja view", "deja view --no-open"}},
	{name: "brief", group: groupSearch,
		usage:    []string{"deja brief"},
		desc:     "recent sessions and what deja served, as text",
		more:     "Today's sessions, what deja served, recent work and a search to try. Bare deja at a terminal opens the interactive screen instead; DEJA_TUI=0 brings this back there.",
		examples: []string{"deja brief | less"}},

	{name: "blame", group: groupAsk,
		usage: []string{
			"deja blame <path>[:line] [--all] [--all-projects] [--json] [--project name] [--harness name] [--since 30d]",
			"deja blame <path>:<line> --attribution [--json] [--git-note]",
		},
		desc:     "the sessions behind a file, or behind one line of it",
		more:     "With a line: the commit that last changed it and the session whose edit wrote it. --attribution prints that answer alone; --git-note stores it as a git note.",
		examples: []string{"deja blame src/server.go", "deja blame src/server.go:42 --attribution"}},
	{name: "origin", group: groupAsk,
		usage:    []string{"deja origin [rev|range] [--harness name] [--project name] [--limit n] [--json]"},
		desc:     "which session and user turn produced a commit or range",
		more:     "Matches the lines a commit removed and added against recorded edits. Reports uncertain when two sessions overlap or the write was more than a week before the commit.",
		examples: []string{"deja origin HEAD", "deja origin main~10..main --json"}},
	{name: "review", group: groupAsk,
		usage:    []string{"deja review [rev|range] [--harness name] [--project name] [--limit n] [--json]"},
		desc:     "prior sessions and settled notes for a diff or commit",
		more:     "With no revision, inspects uncommitted changes (or HEAD when the working tree is clean). Lists settled notes and prior sessions that touched the changed files.",
		examples: []string{"deja review", "deja review main..HEAD --json"}},
	{name: "files", group: groupAsk,
		usage:    []string{"deja files <topic> [--project name] [--all-projects] [--limit n] [--json]"},
		desc:     "files opened or edited while a topic was worked on",
		more:     "Answers from the project of the working directory; --all-projects asks the whole machine.",
		examples: []string{`deja files "rate limiter"`, "deja files auth --all-projects"}},
	{name: "trail", group: groupAsk,
		usage:    []string{"deja trail <path> [--project name] [--all-projects] [--harness name] [--limit n] [--json]"},
		desc:     "sessions that touched or discussed a file, in order",
		more:     "Lists matching sessions oldest to newest. Answers from the current project unless --all-projects is set.",
		examples: []string{"deja trail cmd/deja/main.go", "deja trail internal/redact/redact.go --all-projects --json"}},
	{name: "how", group: groupAsk,
		usage:    []string{"deja how <what> [--project name] [--all-projects] [--limit n] [--json]"},
		desc:     "the commands this project actually ran for something",
		more:     "Ordered by how many sessions ran each one. Answers from the project of the working directory; --all-projects asks the whole machine.",
		examples: []string{`deja how "go test"`, "deja how docker compose --all-projects"}},
	{name: "fix", group: groupAsk,
		usage:    []string{`deja fix "<error text>" [--limit n] [--json]`},
		desc:     "what was run after this error before",
		more:     "Paste the error or pipe the failing output in. This is what your own history did, not a guaranteed fix.",
		examples: []string{`deja fix "connection refused"`, "go test ./... 2>&1 | deja fix"}},
	{name: "friction", group: groupAsk,
		usage:    []string{"deja friction [--limit n] [--json]", "deja friction --settle <id> | --unsettle <id>"},
		desc:     "errors that keep coming back across sessions",
		more:     "--settle marks a wall fixed by the id its row prints, and the session-start block stops naming it until a newer session hits it again. --unsettle takes that back.",
		examples: []string{"deja friction", "deja friction --limit 5", "deja friction --settle 3f9a01c2"}},
	{name: "tests", group: groupAsk,
		usage:    []string{"deja tests [--limit n] [--json]"},
		desc:     "your build and test runs, week by week",
		more:     "Then the tests that failed on more than one day. --limit shows 8 tests by default; --limit 0 shows them all.",
		examples: []string{"deja tests", "deja tests --json"}},
	{name: "recap", group: groupAsk,
		usage:    []string{"deja recap [--since 7d] [--limit n] [--json]"},
		desc:     "what the week settled, with the session behind it",
		more:     "Quoted from the sessions and grouped by project. Every line goes through a second redaction pass, since it is written to be pasted. --limit shows 12 sessions by default; --limit 0 shows them all.",
		examples: []string{"deja recap", "deja recap --since 30d"}},
	{name: "wip", group: groupAsk,
		usage:    []string{"deja wip [--json]"},
		desc:     "what the last session in this project was doing",
		more:     "The task, what it settled, the files in flight and the last command, read from the transcript.",
		examples: []string{"deja wip", "deja wip --json"}},
	{name: "handoff", group: groupAsk,
		usage:    []string{"deja handoff [--to <agent>] [--project name] [--harness name] [id-prefix] [--exec]"},
		desc:     "what the next agent needs to carry on",
		more:     "The problem, what was tried, what was settled and where it stopped. --to phrases it for one agent; --project and --harness narrow which session is handed off; --exec opens it there.",
		examples: []string{"deja handoff", "deja handoff --project deja-vu --harness claude --to codex", "deja handoff --to codex --exec"}},
	{name: "resume", group: groupAsk,
		usage:    []string{"deja resume <id-prefix> [--write-back] [--exec] [--app]"},
		desc:     "the command that reopens a session in its agent",
		more:     "--exec runs it. --write-back first restores a transcript the agent has since deleted. --app opens a Codex session in the ChatGPT app.",
		examples: []string{"deja resume 01a00feb", "deja resume 01a00feb --exec"}},
	{name: "restore", group: groupAsk,
		usage:    []string{"deja restore <path> [--span n] [-o|--out file] [--force] [--all]"},
		desc:     "text an agent replaced in a file, to get it back",
		more:     "Lists the newest 30 replaced spans, --all every one; --span prints one and -o writes it. An existing file is kept unless --force.",
		examples: []string{"deja restore src/server.go", "deja restore src/server.go --span 2 -o server.go.old"}},
	{name: "secrets", group: groupAsk,
		usage:    []string{"deja secrets [--limit n] [--json] [--scrub [--dry-run]]"},
		desc:     "credentials your agent transcripts are carrying",
		more:     "Never the value: deja's copy is redacted. --scrub rewrites the transcripts that still hold one and keeps the original beside each file. --limit shows 10 sessions by default; --limit 0 shows them all.",
		examples: []string{"deja secrets", "deja secrets --scrub --dry-run"}},
	{name: "stats", group: groupAsk,
		usage: []string{
			"deja stats [--json] [--impact] [--year] [--redaction] [--no-index]",
			"    [--card [path]] [--html [path]] [--project name] [--harness name]",
			"    [--since 30d] [--role name]",
		},
		desc:     "totals, projects and activity, as text, card or page",
		examples: []string{"deja stats", "deja stats --since 30d --card", "deja stats --no-index --card"}},

	{name: "remember", group: groupNotes,
		usage:    []string{`deja remember "text" [--project name] [--tag name] [--repo]`},
		desc:     "store a note that recall ranks above transcripts",
		more:     "--repo writes to <repo>/.deja/notes.jsonl instead of your personal store, with paths made repo-relative and secrets redacted.",
		examples: []string{`deja remember "staging deploys need the VPN" --project api --tag deploy`}},
	{name: "promote", group: groupNotes,
		usage:    []string{`deja promote <id-prefix> [--state accepted|rejected|superseded|stale] [--note "text"] [--tag name] [--to path] [--repo]`},
		desc:     "turn a session into a curated note with its evidence",
		more:     "--to also appends the note to a Markdown file in the repo; --repo writes to <repo>/.deja/notes.jsonl for the team.",
		examples: []string{`deja promote 01a00feb --state accepted --note "pgx v5 fixed the pool leak"`}},
	{name: "delete", group: groupNotes,
		usage:    []string{"deja delete [<id-prefix>...] [--session <id-prefix>]... [--sessions-from <file|->] [--dry-run] [--yes] [--defer-rebuild] [--json]"},
		desc:     "erase sessions from their agent and from deja",
		more:     "Removes each session's files from its agent, then forgets them in deja in one rebuild. Asks first; there is no undo. --dry-run lists the files. --defer-rebuild writes tombstones now and leaves index records on disk until the next rebuild. To drop only deja's copy, use forget.",
		examples: []string{"deja delete 01a00feb --dry-run", "deja delete 01a00feb 02b11cfa --yes", "deja delete --sessions-from ids.txt --yes --defer-rebuild"}},
	{name: "forget", group: groupNotes,
		usage: []string{
			"deja forget [--session <id-prefix>]... [--sessions-from <file|->] [--project <substring>] [--before <duration|date>] [--dry-run] [--all-matches] [--defer-rebuild] [--json]",
			"deja forget --list | --unforget <id>",
		},
		desc:     "remove sessions from the index",
		more:     "Give at least one of --session (repeatable), --sessions-from, --project or --before; together they narrow each other. --defer-rebuild writes tombstones (keeping sessions out of search and recall) and leaves index records on disk until the next rebuild.",
		examples: []string{"deja forget --session 01a00feb --dry-run", "deja forget --session 01a00feb --session 02b11cfa", "deja forget --project billing --before 90d --dry-run", "deja forget --list"}},
	{name: "rules", group: groupNotes,
		usage: []string{
			"deja rules [sync]",
			"deja rules candidates [--json] [--limit n] [--since 90d] [--project name] [--repo]",
		},
		desc:     "one rules file, copied into every agent's rules",
		more:     "The file is ~/.config/deja/rules.md. sync writes it into each agent's global rules file as a marked block. candidates lists the turns where you corrected an agent, for your agent to group into rules.",
		examples: []string{"deja rules", "deja rules sync", "deja rules candidates --since 180d"}},
	{name: "repo", group: groupNotes,
		usage: []string{
			"deja repo [--json]",
			"deja repo candidates [--json] [--limit n] [--since 90d]",
			`deja repo add <id>... | --kind decision|rejected|gotcha "text"`,
		},
		desc:     "project memory committed in the repository's .deja/",
		more:     "The file is .deja/memory.jsonl in the repository root, sorted by content hash with a merge=union attribute so additions merge cleanly. candidates proposes decisions and dropped approaches from this project's history; add redacts and writes the ones you pick, and never commits.",
		examples: []string{"deja repo candidates", "deja repo add 9c41e0a2b7", `deja repo add --kind rejected "retry with jitter broke idempotency"`}},

	{name: "install", group: groupSetup,
		usage:    []string{"deja install <target>... | --all | --auto [--no-guidance] [--no-index] [--no-mcp] [--force]"},
		desc:     "wire recall, hooks and guidance into your agents",
		more:     "--all wires MCP recall into every agent found on this machine; --auto adds the hooks and plugins each one takes; --no-mcp skips the MCP server entry.",
		examples: []string{"deja install --auto", "deja install claude-code codex"}},
	{name: "uninstall", group: groupSetup,
		usage:    []string{"deja uninstall <target>... | --all | --auto"},
		desc:     "remove deja's wiring from an agent",
		examples: []string{"deja uninstall claude-code", "deja uninstall --all"}},
	{name: "doctor", group: groupSetup,
		usage:    []string{"deja doctor [--json] [--deep] [--offline] [--all]"},
		desc:     "check stores, wiring, index and version",
		more:     "--deep re-reads a sample of the sources to prove the index against them and exits non-zero on drift.",
		examples: []string{"deja doctor", "deja doctor --deep"}},
	{name: "audit", group: groupSetup,
		usage:    []string{"deja audit [--secrets] [--fail-on-secrets] [--json]"},
		desc:     "check stores, cleanup risk, wiring, and raw secrets",
		more:     "Read-only check across detected agent stores: counts sessions on disk, checks Claude Code cleanupPeriodDays auto-deletion risk, reports whether recall is wired, and optionally scans raw transcripts for unredacted credentials without building an index.",
		examples: []string{"deja audit", "deja audit --secrets", "deja audit --fail-on-secrets --json"}},
	{name: "status", group: groupSetup,
		usage:    []string{"deja status [--harness name] [--json]"},
		desc:     "check hook and MCP wiring for this workspace",
		more:     "Read-only check of hook and MCP wiring, active harness detection, and local index state without creating or mutating any files.",
		examples: []string{"deja status", "deja status --harness claude --json"}},
	{name: "sources", group: groupSetup,
		usage:    []string{"deja sources"},
		desc:     "where deja looks for each agent's history",
		examples: []string{"deja sources"}},
	{name: "index", group: groupSetup,
		usage:    []string{"deja index [--rebuild] [--quiet] [--allow-partial]"},
		desc:     "read new agent history into the index",
		more:     "--rebuild reads everything again; --quiet says nothing unless something failed. Exits 3 when the index was written but part of the input was not read; --allow-partial keeps warnings on stderr and exits 0.",
		examples: []string{"deja index", "deja index --rebuild"}},
	{name: "warmup", group: groupSetup,
		usage:    []string{"deja warmup"},
		desc:     "build or refresh the index without searching",
		more:     "For a shell profile or a provisioning script.",
		examples: []string{"deja warmup"}},
	{name: "embed", group: groupSetup,
		usage:    []string{"deja embed"},
		desc:     "build the semantic search sidecar from an endpoint",
		more:     "DEJA_EMBED_URL names the embedding endpoint and DEJA_EMBED_MODEL the model. Set DEJA_EMBED_ASYNC_BATCH=1 (or [embed].async_batch = true) to queue indexing via /v1/batches while keeping search queries synchronous. This sends session text to that endpoint.",
		examples: []string{"DEJA_EMBED_URL=http://localhost:11434/v1/embeddings deja embed"}},
	{name: "sync", group: groupSetup,
		usage: []string{
			"deja sync [--full]",
			"deja sync export <dir> [--full] [--include-imported] [--peer name]",
			"    [--defer-watermark]",
			"deja sync ack <dir>",
			"deja sync import <dir>",
			"deja sync ssh <host> [--pull] [--both] [--full]",
			"deja sync forget <host>",
		},
		desc:     "move redacted memory between machines",
		more:     "Bare deja sync exchanges with every machine deja knows, both ways. --defer-watermark writes an export receipt so deja sync ack <dir> advances the watermark only after transfer.",
		examples: []string{"deja sync ssh laptop --both", "deja sync export /Volumes/usb/deja"}},
	{name: "update", group: groupSetup,
		usage:    []string{"deja update [--force] [--refresh-plugins]"},
		desc:     "update a standalone install",
		more:     "Homebrew and npm installs update through their package manager. --force writes over a binary a package manager owns. --refresh-plugins re-applies agent plugins using the updated binary.",
		examples: []string{"deja update"}},
	{name: "completion", group: groupSetup,
		usage:    []string{"deja completion <bash|zsh|fish|powershell>"},
		desc:     "print a completion script for your shell",
		examples: []string{"source <(deja completion bash)", "deja completion fish > ~/.config/fish/completions/deja.fish"}},
	{name: "shell", group: groupSetup,
		usage: []string{
			"deja shell <bash|zsh|fish>",
			"deja shell -c <command>",
			"deja shell --verify [--json]",
		},
		desc:     "recall at the shell layer, without a harness",
		more:     "Prints preexec/postexec hooks for your shell, runs one command with pre- and post-failure recall (-c, for SHELL=deja), or verifies live MCP call-through across wired harnesses (--verify).",
		examples: []string{"eval \"$(deja shell zsh)\"", "deja shell -c \"go test ./...\"", "deja shell --verify"}},
	{name: "version", group: groupSetup,
		usage:    []string{"deja version"},
		desc:     "print the version",
		examples: []string{"deja version"}},
	{name: "bench", group: groupSetup,
		usage: []string{
			"deja bench recall|context|prompt|block|ingest|read [--json] [--seed n]",
			"deja bench experience|blame|how|fix [--json] [--seed n]",
			"deja bench live [--delivery] [--json]",
		},
		desc:     "benchmarks of recall, indexing, and live coverage",
		examples: []string{"deja bench recall", "deja bench live", "deja bench ingest --json"}},
	{name: "aider", group: groupSetup, toolHelp: true,
		usage:    []string{"deja aider [aider flags]"},
		desc:     "start aider with this project's history as context",
		more:     "Everything after aider is aider's own, --help included.",
		examples: []string{"deja aider --model sonnet"}},
	{name: "goose", group: groupSetup, toolHelp: true,
		usage:    []string{"deja goose [goose flags]"},
		desc:     "start Goose with recall re-read every turn",
		more:     "Everything after goose is Goose's own, --help included.",
		examples: []string{"deja goose session"}},
	{name: "init", group: groupSetup,
		usage:    []string{"deja init --encrypted [--passphrase-stdin] [--auto-lock <d>]"},
		desc:     "encrypt the memory store and personal notes at rest",
		more:     "Generates a data key wrapped by passphrase and stores it in the OS keyring when available.",
		examples: []string{"deja init --encrypted --auto-lock 30m"}},
	{name: "lock", group: groupSetup,
		usage:    []string{"deja lock [--passphrase-stdin]"},
		desc:     "seal the index archive and evict the encryption key",
		more:     "Seals derived store files into the encrypted .vault archive and wipes plaintext copies.",
		examples: []string{"deja lock"}},
	{name: "unlock", group: groupSetup,
		usage:    []string{"deja unlock [--passphrase-stdin]"},
		desc:     "decrypt the index archive and load the key",
		more:     "Unpacks the encrypted .vault archive and restores access until lock or auto-lock.",
		examples: []string{"deja unlock"}},

	{name: "help",
		usage:    []string{"deja help [--all | command]"},
		desc:     "core commands, all commands (--all), or one command's help",
		more:     "deja help lists core commands; deja help --all prints the full reference. deja <command> --help says the same, except after aider and goose, where it is that tool's own help.",
		examples: []string{"deja help", "deja help --all", "deja help blame", "deja blame --help"}},

	{name: "mcp", group: groupAgents,
		usage:    []string{"deja mcp [--context-search] [--http <addr> | --unix-socket <path>]", "deja mcp --connect <path>"},
		desc:     "the MCP server, on stdio, HTTP, or Unix socket",
		more:     "deja install wires it into each agent on stdio; --http <addr> serves Streamable HTTP on <addr> (non-loopback addresses require DEJA_MCP_TOKEN); --unix-socket <path> serves raw JSON-RPC, Content-Length framing, and Streamable HTTP over a 0600 Unix domain socket. --connect <path> forwards stdio to an existing Unix socket service without loading another index, and preserves the client's working directory. Start the service first; reconnect clients after a service restart. Set DEJA_MCP_TOKEN on both sides if the listener requires it. --context-search serves only context_search, Qwen Code's External Context MCP Profile v1. A tool call still running after 20 s is answered with a note; DEJA_MCP_DEADLINE sets that in seconds or as a Go duration, 0 turns it off. After 5 minutes without a call that reads the index the server releases the index caches and returns memory to the system. ping, tools/list, prompts/list and resources/templates/list do not reset the wait. DEJA_MCP_IDLE_RELEASE sets the wait in seconds or as a Go duration; 0 keeps the index caches.",
		examples: []string{"deja mcp < requests.jsonl", "deja mcp --http 127.0.0.1:8788", "deja mcp --unix-socket ~/.deja/mcp.sock", "deja mcp --connect ~/.deja/mcp.sock"}},
	{name: "statusline", group: groupAgents,
		usage:    []string{"deja statusline"},
		desc:     "one line for an agent's status bar",
		more:     "Today's sessions and what deja served; with the host's session payload on stdin, also what earlier sessions decided about the file in hand.",
		examples: []string{"deja install statusline"}},
	{name: "check", group: groupAgents,
		usage:    []string{"deja check -"},
		desc:     "repeated errors on the things a plan from stdin names",
		examples: []string{"deja check - < plan.md"}},
	{name: "hook-prompt", group: groupAgents,
		usage:    []string{"deja hook-prompt [--plain] [--copilot] [--strict] [--junie] [--mcode]"},
		desc:     "per prompt: recall for what was asked",
		examples: []string{"deja hook-prompt --plain < payload.json"}},
	{name: "hook-context", group: groupAgents,
		usage:    []string{"deja hook-context [--plain] [--once] [--strict] [--copilot] [--notes] [--junie] [--mcode]"},
		desc:     "session start: the project digest, once",
		examples: []string{"deja hook-context --plain < payload.json"}},
	{name: "hook-antigravity", group: groupAgents,
		usage:    []string{"deja hook-antigravity"},
		desc:     "Antigravity: the digest on the first turn",
		examples: []string{"deja hook-antigravity < payload.json"}},
	{name: "hook-plan", group: groupAgents,
		usage:    []string{"deja hook-plan"},
		desc:     "before a plan runs: what history says about it",
		examples: []string{"deja hook-plan < payload.json"}},
	{name: "hook-tool", group: groupAgents,
		usage:    []string{"deja hook-tool [--plain] [--copilot] [--crush] [--junie] [--mcode]"},
		desc:     "before a command or edit: what it already has",
		examples: []string{"deja hook-tool --plain < payload.json"}},
	{name: "hook-tool-after", group: groupAgents,
		usage:    []string{"deja hook-tool-after [--plain] [--copilot] [--mcode]"},
		desc:     "after a failed command: what followed it before",
		examples: []string{"deja hook-tool-after --plain < payload.json"}},
	{name: "hook-ext", group: groupAgents,
		usage:    []string{"deja hook-ext [--host <name>] --op <op>"},
		desc:     "JSON envelope bridge for runtime extensions",
		more:     "Reads an extension request from stdin and writes one JSON response line for OpenCode, OpenClaw, DSH, or Hermes.",
		examples: []string{"deja hook-ext --host opencode --op status < payload.json"}},
}

func helpEntryFor(name string) (helpEntry, bool) {
	for _, e := range helpEntries {
		if e.name == name {
			return e, true
		}
	}
	return helpEntry{}, false
}

// usageError is what a command says when it is run without the argument it
// needs. It is the command's first usage line from its help entry: how,
// restore and files each kept their own copy, and two had drifted from what
// `deja help` prints (#5641).
func usageError(name string) error {
	e, ok := helpEntryFor(name)
	if !ok || len(e.usage) == 0 {
		return errors.New("usage: deja " + name)
	}
	return errors.New("usage: " + e.usage[0])
}

// toolOwnsHelp reports whether `deja <name> --help` belongs to the program the
// command starts rather than to deja.
func toolOwnsHelp(name string) bool {
	e, ok := helpEntryFor(name)
	return ok && e.toolHelp
}

// runToolHelp hands a help request to the tool itself, the command name being
// the binary's. Without the recall a real run prepares: a help page starts no
// session, so nothing is written for one.
func runToolHelp(name string, rest []string) error {
	bin, err := exec.LookPath(name)
	if err != nil {
		return fmt.Errorf("%s is not on PATH: %w — `deja help %s` is deja's page for it", name, err, name)
	}
	cmd := proc.InteractiveCommandContext(context.Background(), bin, rest...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// searchFlagRows are the flags of the bare query, in the same column as the
// command descriptions.
var searchFlagRows = [][2]string{
	{"--harness <name>", "only sessions from one agent (claude, codex, ...)"},
	{"--project <name>", "only sessions from one project"},
	{"--since <duration>", "only sessions newer than e.g. 30d, 12h"},
	{"--role <name>", "only turns from one role: user, assistant, tool"},
	{"", "(tool output), files, command, edit, summary"},
	{"--session <id>", "only one session, by the id a hit prints"},
	{"--limit <1-100>", "max sessions to return (default 15)"},
	{"--sort <order>", "relevance (default), or date: newest first"},
	{"--all", "every match, no cap"},
	{"--re", "treat the query as a regular expression"},
	{"--json", "machine-readable output"},
	{"--no-embed", "skip the semantic (embedding) tier"},
	{"--rebuild", "read every session again before searching"},
}

// helpRow lays out one name and its description on the shared column.
func helpRow(name, desc string) string {
	return strings.TrimRight(fmt.Sprintf("  %-*s  %s", helpNameWidth+5, name, desc), " ")
}

func searchFlagsBlock() string {
	var b strings.Builder
	for _, r := range searchFlagRows {
		b.WriteString(helpRow(r[0], r[1]) + "\n")
	}
	return b.String()
}

var coreHelpCommands = []string{
	"search", "brief", "wip", "blame", "restore",
	"handoff", "install", "doctor", "stats", "forget",
}

// compactUsageText is the short overview printed by `deja help` and `--help`.
func compactUsageText() string {
	var b strings.Builder
	b.WriteString("deja - persistent memory for coding agents\n\n")
	b.WriteString("Usage:\n")
	b.WriteString(helpRow("deja <query>", "search your past agent sessions") + "\n")
	b.WriteString(helpRow("deja <command>", "one of the core commands below") + "\n")
	b.WriteString(helpRow("deja help <command>", "a command's flags and examples") + "\n")
	b.WriteString(helpRow("deja help --all", "every command, search flag, and internal hook") + "\n")
	b.WriteString("\nCore commands:\n")
	for _, name := range coreHelpCommands {
		if e, ok := helpEntryFor(name); ok {
			b.WriteString(helpRow("deja "+e.name, e.desc) + "\n")
		}
	}
	b.WriteString(`
Examples:
  deja "jwt refresh token bug"
  deja '"connection pool exhausted"'
  deja --harness claude --since 30d "panic in indexer"
  deja last 20 --harness codex
  deja install --auto

Run ` + "`deja help --all`" + ` for all commands, search flags, and internal hooks.
`)
	return b.String()
}

// usageText is the page `deja help --all` prints.
func usageText() string {
	var b strings.Builder
	b.WriteString("deja - persistent memory for coding agents\n\n")
	b.WriteString("Usage:\n")
	b.WriteString(helpRow("deja <query>", "search your past agent sessions") + "\n")
	b.WriteString(helpRow("deja <command>", "one of the commands below") + "\n")
	b.WriteString(helpRow("deja help <command>", "a command's flags and examples") + "\n")
	b.WriteString(helpRow("deja --framed <cmd>", "its output framed as reference data, for agents") + "\n")
	for _, g := range helpGroups {
		b.WriteString("\n" + g + ":\n")
		for _, e := range helpEntries {
			if e.group == g {
				b.WriteString(helpRow("deja "+e.name, e.desc) + "\n")
			}
		}
	}
	b.WriteString("\nSearch flags (deja [flags] <query>):\n")
	b.WriteString(searchFlagsBlock())
	b.WriteString(`
Examples:
  deja "jwt refresh token bug"
  deja '"connection pool exhausted"'
  deja --harness claude --since 30d "panic in indexer"
  deja --all "connection pool"
  deja last 20 --harness codex
  deja install --auto
`)
	return b.String()
}

// bareDejaPointer is what a bare deja prints when stdout is not a terminal:
// what the index holds, read from its manifest without building anything, and
// where to go next (#4621).
func bareDejaPointer(dir string) string {
	held := "nothing indexed yet"
	if ov, err := index.OverviewServable(dir); err == nil && ov.Sessions > 0 {
		held = fmt.Sprintf("%d session%s indexed across %d agent%s", ov.Sessions, pluralS(ov.Sessions), ov.Harnesses, pluralS(ov.Harnesses))
	}
	return "deja - persistent memory for coding agents\n" + held + "\n\n" +
		helpRow("deja <query>", "search your past agent sessions") + "\n" +
		helpRow("deja brief", "recent sessions and what deja served, as text") + "\n" +
		helpRow("deja help", "core commands (deja help --all for every command)") + "\n"
}

// helpForCommand answers `deja <cmd> --help` and `deja help <cmd>`: the usage,
// what the command is for, and examples. Every command rejected `--help` as an
// unknown flag once, and a couple did worse: `deja statusline --help` printed a
// statusline and `deja mcp --help` started the server and hung the terminal
// (#1111). An empty answer means the word is not a command.
func helpForCommand(name string) string {
	e, ok := helpEntryFor(name)
	if !ok {
		return ""
	}
	var b strings.Builder
	b.WriteString("Usage:\n")
	for _, u := range e.usage {
		b.WriteString("  " + u + "\n")
	}
	if name == "install" || name == "uninstall" {
		b.WriteString("    targets:\n" + wrapTargets(installTargetNames(), "      ", usageWidth()) + "\n")
	}
	b.WriteString("\n" + wrapProse(sentence(e.desc)+" "+e.more, proseWidth()) + "\n")
	if name == "handoff" {
		b.WriteString("\n" + wrapProse("--to takes: "+strings.Join(handoffTargets(), ", "), proseWidth()) + "\n")
	}
	if name == "delete" {
		b.WriteString("\nErases a session from:\n" + wrapTargets(deleteTakes(), "  ", proseWidth()) + "\n")
	}
	if name == "search" {
		b.WriteString("\nFlags:\n" + searchFlagsBlock())
	}
	if len(e.examples) > 0 {
		b.WriteString("\nExamples:\n")
		for _, x := range e.examples {
			b.WriteString("  " + x + "\n")
		}
	}
	return b.String()
}

// sentence turns a help row's description into the opening of a paragraph.
func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	r := []rune(s)
	if r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 'a' - 'A'
	}
	s = string(r)
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

// proseWidth is the terminal's width up to 80: a paragraph is easier to read
// at that measure however wide the window is.
func proseWidth() int {
	return min(usageWidth(), 80)
}

// wrapProse fills words into lines no wider than width, never breaking a word.
func wrapProse(s string, width int) string {
	var lines []string
	cur := ""
	for w := range strings.FieldsSeq(s) {
		if cur != "" && len([]rune(cur))+1+len([]rune(w)) > width {
			lines = append(lines, cur)
			cur = w
			continue
		}
		if cur != "" {
			cur += " "
		}
		cur += w
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return strings.Join(lines, "\n")
}

// cmdHelp is `deja help [--all | command]`.
func cmdHelp(_ string, rest []string) error {
	if len(rest) == 0 {
		printUsage()
		return nil
	}
	if rest[0] == "--all" || rest[0] == "-all" {
		if len(rest) > 1 {
			return fmt.Errorf("help: --all takes no arguments — got %q", rest[1])
		}
		printFullUsage()
		return nil
	}
	h := helpForCommand(rest[0])
	if h == "" {
		return fmt.Errorf("help: %q is not a command — `deja help` lists them", rest[0])
	}
	fmt.Print(wrapUsage(h, printableWidth(os.Stdout)))
	return nil
}
