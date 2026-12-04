#!/bin/sh
set -eu

repo="vshulcz/deja-vu"
bin="deja"

fail() {
  printf '%s\n' "deja install: $*" >&2
  exit 1
}

need() {
  command -v "$1" >/dev/null 2>&1 || fail "missing required command: $1"
}

yes=0
for arg in "$@"; do
  if [ "$arg" = "--yes" ]; then
    yes=1
  else
    fail "unknown option: $arg"
  fi
done

need curl

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
  darwin|linux) ;;
  *) fail "unsupported OS: $os" ;;
esac

arch=$(uname -m)
case "$arch" in
  x86_64|amd64) arch="amd64" ;;
  arm64|aarch64) arch="arm64" ;;
  *) fail "unsupported arch: $arch" ;;
esac

latest_url="https://github.com/$repo/releases/latest"
tag=""
effective=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$latest_url" 2>/dev/null || true)
case "$effective" in
  */releases/tag/*)
    tag=${effective##*/releases/tag/}
    tag=${tag%%[?#]*}
    tag=${tag%/}
    ;;
esac
if [ -z "$tag" ]; then
  api="https://api.github.com/repos/$repo/releases/latest"
  tag=$(curl -fsSL "$api" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | sed -n '1p')
fi
[ -n "$tag" ] || fail "could not detect latest release tag"
version=${tag#v}

archive="deja-vu_${version}_${os}_${arch}.tar.gz"
base="https://github.com/$repo/releases/download/$tag"
if [ -n "${DEJA_INSTALL_TMPDIR:-}" ]; then
  tmp=$DEJA_INSTALL_TMPDIR
else
  tmp=$(mktemp -d)
fi

cleanup() {
  rm -rf "$tmp"
}
trap cleanup EXIT HUP INT TERM
mkdir -p "$tmp"

curl -fsSL "$base/$archive" -o "$tmp/$archive"
curl -fsSL "$base/checksums.txt" -o "$tmp/checksums.txt"

sum=$(awk -v f="$archive" '$2 == f {print $1}' "$tmp/checksums.txt")
[ -n "$sum" ] || fail "checksum entry not found for $archive"

if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "$tmp/$archive" | awk '{print $1}')
elif command -v shasum >/dev/null 2>&1; then
  actual=$(shasum -a 256 "$tmp/$archive" | awk '{print $1}')
else
  fail "missing sha256sum or shasum"
fi
[ "$actual" = "$sum" ] || fail "checksum mismatch"

tar -xzf "$tmp/$archive" -C "$tmp"
[ -x "$tmp/$bin" ] || fail "archive did not contain executable $bin"

dest_dir=${DEJA_INSTALL_DIR:-$HOME/.local/bin}
if [ ! -d "$dest_dir" ]; then
  if mkdir -p "$dest_dir" 2>/dev/null; then
    :
  else
    dest_dir=/usr/local/bin
  fi
fi

if [ -w "$dest_dir" ]; then
  install -m 0755 "$tmp/$bin" "$dest_dir/$bin"
else
  need sudo
  sudo install -m 0755 "$tmp/$bin" "$dest_dir/$bin"
fi

printf 'installed %s %s to %s/%s\n' "$bin" "$tag" "$dest_dir" "$bin"

# shellcheck disable=SC2016  # $PATH is intentionally literal in the hint
case ":$PATH:" in
  *":$dest_dir:"*) ;;
  *)
    shell=$(basename "${SHELL:-}")
    case "$shell" in
      zsh) rc="$HOME/.zshrc" ;;
      bash) rc="$HOME/.bashrc" ;;
      *) rc="$HOME/.profile" ;;
    esac
    line="export PATH=\"$dest_dir:\$PATH\""
    # stdin is the script itself under the documented `curl … | sh`, so a
    # guard on stdin being a terminal can never be true for anyone following
    # the README. The controlling terminal is still there, and reading the
    # answer from it is what makes the offer reachable at all. No terminal
    # (CI, a Dockerfile) falls through to the message and never blocks.
    if [ "$yes" -eq 0 ] && [ -t 1 ] && [ -r /dev/tty ]; then
      printf 'deja install: append %s to %s? [y/N] ' "$line" "$rc"
      read -r answer < /dev/tty
      case "$answer" in
        y|Y|yes|YES)
          printf '%s\n' "$line" >> "$rc"
          printf 'updated %s\n' "$rc"
          ;;
        *) printf 'PATH unchanged. Add this line to %s:\n  %s\n' "$rc" "$line" ;;
      esac
    else
      printf 'ACTION REQUIRED: add this line to %s:\n  %s\n' "$rc" "$line"
    fi
    ;;
esac

# What actually makes memory arrive. Everything above this line puts a binary on
# the disk; nothing has been wired into an agent yet, and a reader who stops
# here has installed a search tool by accident.
printf '\nnext: %s install --auto\n' "$dest_dir/$bin"
printf '      wires deja into every coding agent found on this machine\n'
