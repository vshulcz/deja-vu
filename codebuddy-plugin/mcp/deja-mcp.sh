#!/bin/sh
# Starts the deja MCP server for harnesses that take MCP servers from a plugin.
#
# Unlike the hook bridge this does not stand down when deja is also installed
# locally: clients key MCP servers by name, so the plugin entry and a local one
# collapse into a single "deja" rather than running twice.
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

DEJA=$(find_deja)
if [ -n "$DEJA" ]; then
	exec "$DEJA" mcp
fi

# No binary: fail loudly here rather than silently registering a server that
# answers nothing. The client reports it as one server that would not start.
echo "deja binary not found — install it with: brew install deja-vu" >&2
exit 1
