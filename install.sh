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

escape_double_quoted() {
  printf '%s' "$1" | sed 's/[\\"$`]/\\&/g'
}

append_path_line() {
  rc_file=$1
  rc_line=$2
  target_dir=$3
  rc_dir=$(dirname "$rc_file")
  mkdir -p "$rc_dir"
  if [ -f "$rc_file" ] && grep -Fqx "$rc_line" "$rc_file"; then
    printf '%s already configured in %s\n' "$target_dir" "$rc_file"
    return 0
  fi
  printf '%s\n' "$rc_line" >> "$rc_file"
  printf 'updated %s\n' "$rc_file"
}

yes=0
install_auto=0
requested_version=${DEJA_INSTALL_VERSION:-}
while [ "$#" -gt 0 ]; do
  case "$1" in
    --yes)
      yes=1
      ;;
    --install-auto)
      install_auto=1
      ;;
    --version)
      [ "$#" -ge 2 ] || fail "missing value for --version"
      shift
      [ -n "$1" ] || fail "missing value for --version"
      requested_version=$1
      ;;
    --version=*)
      requested_version=${1#--version=}
      [ -n "$requested_version" ] || fail "missing value for --version"
      ;;
    *)
      fail "unknown option: $1"
      ;;
  esac
  shift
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

base_url=${DEJA_INSTALL_BASE_URL:-https://github.com}
base_url=${base_url%/}

tag=""
if [ -n "$requested_version" ]; then
  case "$requested_version" in
    v*) tag=$requested_version ;;
    *) tag="v$requested_version" ;;
  esac
else
  latest_url="$base_url/$repo/releases/latest"
  effective=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$latest_url" 2>/dev/null || true)
  case "$effective" in
    */releases/tag/*)
      tag=${effective##*/releases/tag/}
      tag=${tag%%[?#]*}
      tag=${tag%/}
      ;;
  esac
  if [ -z "$tag" ]; then
    if [ -n "${DEJA_INSTALL_API_BASE_URL:-}" ]; then
      api="${DEJA_INSTALL_API_BASE_URL%/}/repos/$repo/releases/latest"
    else
      api="https://api.github.com/repos/$repo/releases/latest"
    fi
    tag=$(curl -fsSL "$api" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | sed -n '1p')
  fi
fi
[ -n "$tag" ] || fail "could not detect latest release tag"
version=${tag#v}

archive="deja-vu_${version}_${os}_${arch}.tar.gz"
base="$base_url/$repo/releases/download/$tag"
tmp=""

cleanup() {
  if [ -n "${tmp:-}" ] && [ -d "$tmp" ]; then
    rm -rf "$tmp"
  fi
}
trap cleanup EXIT HUP INT TERM

if [ -n "${DEJA_INSTALL_TMPDIR:-}" ]; then
  mkdir -p "$DEJA_INSTALL_TMPDIR"
  tmp=$(mktemp -d "${DEJA_INSTALL_TMPDIR%/}/deja-install.XXXXXX")
else
  tmp=$(mktemp -d "${TMPDIR:-/tmp}/deja-install.XXXXXX" 2>/dev/null || mktemp -d -t deja-install)
fi
[ -n "$tmp" ] && [ -d "$tmp" ] || fail "could not create temporary directory"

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
nl='
'
case "$dest_dir" in
  *"$nl"*) fail "install directory must not contain newlines" ;;
esac
escaped_dest=$(escape_double_quoted "$dest_dir")
case ":$PATH:" in
  *":$dest_dir:"*) ;;
  *)
    shell=$(basename "${SHELL:-}")
    case "$shell" in
      zsh)
        rc="$HOME/.zshrc"
        line="export PATH=\"$escaped_dest:\$PATH\""
        ;;
      bash)
        rc="$HOME/.bashrc"
        line="export PATH=\"$escaped_dest:\$PATH\""
        ;;
      fish)
        rc="${XDG_CONFIG_HOME:-$HOME/.config}/fish/config.fish"
        line="fish_add_path \"$escaped_dest\""
        ;;
      *)
        rc="$HOME/.profile"
        line="export PATH=\"$escaped_dest:\$PATH\""
        ;;
    esac
    # stdin is the script itself under the documented `curl … | sh`, so a
    # guard on stdin being a terminal can never be true for anyone following
    # the README. The controlling terminal is still there, and reading the
    # answer from it is what makes the offer reachable at all. No terminal
    # (CI, a Dockerfile) falls through to the message and never blocks.
    if [ -f "$rc" ] && grep -Fqx "$line" "$rc"; then
      printf '%s already configured in %s\n' "$dest_dir" "$rc"
    elif [ "$yes" -eq 1 ]; then
      append_path_line "$rc" "$line" "$dest_dir"
    elif [ -t 1 ] && [ -r /dev/tty ]; then
      printf 'deja install: append %s to %s? [y/N] ' "$line" "$rc"
      read -r answer < /dev/tty
      case "$answer" in
        y|Y|yes|YES)
          append_path_line "$rc" "$line" "$dest_dir"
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
if [ "$install_auto" -eq 1 ]; then
  "$dest_dir/$bin" install --auto
  exit 0
fi

printf '\nnext: %s install --auto\n' "$dest_dir/$bin"
printf '      wires deja into every coding agent found on this machine\n'
