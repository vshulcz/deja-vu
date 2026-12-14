#!/bin/sh
# Bridges Antigravity's hooks to the deja binary.
#
# The plugin can be installed before deja itself is, so a missing binary must
# not look like a broken hook: we stay silent and exit 0 so the hook never
# interrupts the user.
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

# `deja install antigravity-auto` writes the same hooks into
# ~/.gemini/config/plugins/deja/hooks.json. If the user has both, the plugin
# must stand down or every invocation gets the digest twice. This plugin can
# itself be installed at that path, so its own `./scripts/deja.sh` entries are
# not the installer's: only a command naming deja-hook or a deja binary is.
HOOKS="$HOME/.gemini/config/plugins/deja/hooks.json"
if [ -f "$HOOKS" ] &&
	grep -E 'deja.*hook-(antigravity|session-end)' "$HOOKS" 2>/dev/null |
	grep -qv 'scripts/deja\.sh'; then
	cat >/dev/null 2>&1 || true
	exit 0
fi

DEJA=$(find_deja)

if [ -z "${DEJA:-}" ]; then
	# Drain stdin so the caller never blocks on the pipe.
	cat >/dev/null 2>&1 || true
	printf '{}\n'
	exit 0
fi

exec "$DEJA" "$@"
