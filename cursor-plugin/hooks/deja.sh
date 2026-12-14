#!/bin/sh
# Bridges Cursor's hooks to the deja binary.
#
# The plugin can be installed before deja itself is, so a missing binary must
# not look like a broken hook: the bridge prints nothing and exits 0. The
# README says how to install deja.
set -u

find_deja() {
	if [ -n "${DEJA_BIN:-}" ] && [ -f "$DEJA_BIN" ] && [ -x "$DEJA_BIN" ]; then
		printf '%s' "$DEJA_BIN"
		return
	fi
	if command -v deja >/dev/null 2>&1; then
		command -v deja
		return
	fi
	# Windows locations are only probed when Git Bash or MSYS2 exports the
	# variable; an empty one would otherwise turn into a path under /.
	for candidate in \
		"$HOME/.local/bin/deja" \
		"/opt/homebrew/bin/deja" \
		"/usr/local/bin/deja" \
		"$HOME/go/bin/deja" \
		"$HOME/.cargo/bin/deja" \
		"/home/linuxbrew/.linuxbrew/bin/deja" \
		${LOCALAPPDATA:+"$LOCALAPPDATA/Programs/deja/deja.exe"} \
		${LOCALAPPDATA:+"$LOCALAPPDATA/Microsoft/WinGet/Links/deja.exe"} \
		${SCOOP:+"$SCOOP/shims/deja.exe"} \
		"$HOME/scoop/shims/deja.exe"; do
		if [ -f "$candidate" ] && [ -x "$candidate" ]; then
			printf '%s' "$candidate"
			return
		fi
	done
}

# `deja install cursor-auto` writes the same hooks into Cursor's hooks.json,
# and Cursor runs both, so the plugin stands down there. Cursor also runs the
# hooks `deja install claude-auto` writes into ~/.claude/settings.json and only
# dedupes identical command strings, which this bridge never is. The installer
# writes the launcher (`.../deja-hook hook-context`), so match the subcommand
# rather than a bare `deja hook-`.
for HOOKS in "${CURSOR_CONFIG_DIR:-$HOME/.cursor}/hooks.json" "${CLAUDE_CONFIG_DIR:-$HOME/.claude}/settings.json"; do
	if [ -f "$HOOKS" ] && grep -qE 'deja[^"]*hook-(context|prompt|precompact|tool)' "$HOOKS" 2>/dev/null; then
		cat >/dev/null 2>&1 || true
		exit 0
	fi
done

DEJA=$(find_deja)

if [ -z "${DEJA:-}" ]; then
	# Drain stdin so Cursor never blocks on the pipe.
	cat >/dev/null 2>&1 || true
	exit 0
fi

exec "$DEJA" "$@"
