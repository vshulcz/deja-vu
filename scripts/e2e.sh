#!/bin/sh
# End-to-end smoke: build the real binary and exercise the user-facing paths
# against synthetic fixtures. Run from the repo root: sh scripts/e2e.sh
set -eu

fail() { echo "e2e FAIL: $*" >&2; exit 1; }

go build -o /tmp/deja-e2e ./cmd/deja

SOURCE_HOME="$(mktemp -d)"
export HOME="$SOURCE_HOME"
export USERPROFILE="$SOURCE_HOME"
export DEJA_CLAUDE_ROOT="$PWD/fixtures/synthetic/claude"
export DEJA_CODEX_ROOT="$PWD/fixtures/synthetic/codex"
export DEJA_OPENCODE_DB="/tmp/deja-e2e-no.db"
export DEJA_AIDER_ROOTS="$SOURCE_HOME/aider"
export DEJA_GEMINI_ROOT="$SOURCE_HOME/gemini"
export DEJA_CURSOR_ROOT="$SOURCE_HOME/cursor"
export DEJA_CURSOR_CLI_ROOT="$SOURCE_HOME/cursor-cli"
export DEJA_ANTIGRAVITY_ROOT="$SOURCE_HOME/antigravity"
export DEJA_GROK_ROOT="$SOURCE_HOME/grok"
DEJA_INDEX_DIR="$(mktemp -d)/index.db"
export DEJA_INDEX_DIR
export NO_COLOR=1

D=/tmp/deja-e2e

# search finds fixture content
$D frobnicator | grep -q "frobnicator" || fail "search"
# second run must be warm and quiet on stderr
out=$($D frobnicator 2>&1 >/dev/null)
[ -z "$out" ] || fail "second run not warm: $out"
# multi-word AND
$D "frobnicator bug" | grep -q "frobnicator" || fail "multi-word"
# no stray sqlite file created
[ ! -e /tmp/deja-e2e-no.db ] || fail "stray opencode.db created"
# empty result message
$D zzqqxx 2>&1 | grep -q "no matches" || fail "empty-result message"
# last + version + help
$D last 5 | grep -q "claude" || fail "last"
$D version | grep -q "deja" || fail "version"
$D help | grep -q "Usage" || fail "help"
# bare deja into a pipe is a short welcome that points at the full list (#4621)
$D | grep -q "deja help" || fail "bare welcome"
# ctx digest
$D ctx frobnicator | grep -q "deja context" || fail "ctx"
# json output is one envelope on every path, and says which tier answered
$D --json frobnicator | head -1 | grep -q '^{"schema_version"' || fail "json envelope"
$D --json frobnicator | head -1 | grep -q '"tier":"exact"' || fail "json match"
# mcp handshake + tools/list + recall
printf '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"e2e","version":"0"}}}\n{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}\n{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"deja","arguments":{"mode":"recall","q":"frobnicator"}}}\n' \
  | $D mcp > /tmp/deja-e2e-mcp.out
grep -q '"name":"deja"' /tmp/deja-e2e-mcp.out || fail "mcp tools/list"
tail -1 /tmp/deja-e2e-mcp.out | grep -q "frobnicator" || fail "mcp recall"
rm -f /tmp/deja-e2e-mcp.out
# install into a temp HOME is idempotent and non-destructive
H=$(mktemp -d)
mkdir -p "$H/.codex"
printf 'model = "gpt"\n' > "$H/.codex/config.toml"
HOME="$H" USERPROFILE="$H" $D install codex | grep -q "updated" || fail "install"
HOME="$H" USERPROFILE="$H" $D install codex | grep -q "unchanged" || fail "install idempotency"
grep -q 'model = "gpt"' "$H/.codex/config.toml" || fail "install clobbered config"
HOME="$H" USERPROFILE="$H" $D uninstall codex | grep -q "updated" || fail "uninstall"

# the per-prompt hook, from a directory named like the fixture's project so
# auto-recall is in scope. This is the path that carries memory without anyone
# asking, and nothing here exercised it: the MCP handshake above proves the
# tool answers when called, not that anything calls it.
WORK="$(mktemp -d)/project"
mkdir -p "$WORK"
( cd "$WORK" && printf '%s\n' '{"prompt":"the frobnicator parser bug again","session_id":"e2e-1"}' | $D hook-prompt ) \
  | grep -q 'frobnicator' || fail "hook-prompt returned no recall for a prompt about indexed work"
( cd "$WORK" && printf '%s\n' '{"prompt":"the frobnicator parser bug again","conversation_id":"e2e-agy-1","workspace":"'"$WORK"'"}' | $D hook-antigravity ) \
  | grep -q 'frobnicator' || fail "hook-antigravity returned no recall for a prompt about indexed work"

# --auto wires whatever it finds, and doctor agrees with it afterwards. The two
# disagreeing is the failure a user cannot see: doctor is the command they run
# when memory is not working.
A="$(mktemp -d)"
mkdir -p "$A/.claude"
printf '{}\n' > "$A/.claude/settings.json"
HOME="$A" USERPROFILE="$A" $D install --auto >/dev/null 2>&1 || fail "install --auto"
HOME="$A" USERPROFILE="$A" $D doctor | grep -q "claude-code  wired" || fail "doctor disagrees with install --auto"

# team memory: init --bare, remember --scope team, sync, recall --scope team, status
TEAM_TMP="$(mktemp -d)"
TEAM_HOME="$TEAM_TMP/home"
TEAM_REPO="$TEAM_TMP/repo"
TEAM_BARE="$TEAM_TMP/team.git"
mkdir -p "$TEAM_HOME/.config/deja" "$TEAM_HOME/.local/share/deja/teams" "$TEAM_HOME/.cache" "$TEAM_REPO"
git -C "$TEAM_REPO" init >/dev/null 2>&1
git -C "$TEAM_REPO" config user.name "Alice Tester"
git -C "$TEAM_REPO" config user.email "alice@example.com"
git -C "$TEAM_REPO" remote add origin "https://git.example.com/acme/e2e.git"
printf 'package e2e\n' > "$TEAM_REPO/main.go"
git -C "$TEAM_REPO" add main.go
git -C "$TEAM_REPO" commit -m "chore: init" >/dev/null
(
  cd "$TEAM_REPO"
  export HOME="$TEAM_HOME" USERPROFILE="$TEAM_HOME" \
    XDG_CONFIG_HOME="$TEAM_HOME/.config" XDG_DATA_HOME="$TEAM_HOME/.local/share" XDG_CACHE_HOME="$TEAM_HOME/.cache" \
    DEJA_INDEX_DIR="$TEAM_TMP/index.db" \
    DEJA_NOTES_FILE="$TEAM_TMP/notes.jsonl" \
    DEJA_TEAMS_FILE="$TEAM_HOME/.config/deja/teams.json" \
    DEJA_TEAMS_DIR="$TEAM_HOME/.local/share/deja/teams" \
    DEJA_TEAM_STATE_DIR="$TEAM_HOME/.local/share/deja/teams/.state" \
    GIT_TERMINAL_PROMPT=0 \
    GIT_AUTHOR_NAME="Alice Tester" GIT_AUTHOR_EMAIL="alice@example.com" \
    GIT_COMMITTER_NAME="Alice Tester" GIT_COMMITTER_EMAIL="alice@example.com"
  $D team init --bare "$TEAM_BARE" --team e2e-eng --member alice --json | grep -q '"id": "e2e-eng"' || fail "team init"
  $D remember --scope team --kind decision --topic db-pool "cap pg pool at 20" | grep -q 'remembered team decision card team:' || fail "remember team"
  $D team sync | grep -q 'synced team e2e-eng' || fail "team sync"
  $D recall --scope team "pg pool" | grep -q 'cap pg pool at 20' || fail "recall team"
  $D team status | grep -q 'team e2e-eng' || fail "team status"
) || fail "team e2e"
rm -rf "$TEAM_TMP"

echo "e2e OK"
