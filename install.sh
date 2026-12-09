#!/bin/sh
# Install gorus from GitHub Releases (macOS and Linux, amd64 and arm64).
# Usage: curl -fsSL https://raw.githubusercontent.com/chadixearth/gorus/main/install.sh | sh
# Optional env vars:
#   GORUS_VERSION     specific tag or version (e.g. v0.1.2 or 0.1.2); defaults to latest
#   GORUS_INSTALL_DIR destination directory; defaults to $HOME/.local/bin

set -eu

REPO="chadixearth/gorus"
INSTALL_DIR="${GORUS_INSTALL_DIR:-$HOME/.local/bin}"

fail() {
  printf 'gorus install: %s\n' "$1" >&2
  exit 1
}

need() {
  command -v "$1" >/dev/null 2>&1 || fail "required command not found: $1"
}

need curl
need tar

OS_RAW="$(uname -s)"
case "$OS_RAW" in
  Darwin) OS="darwin" ;;
  Linux)  OS="linux" ;;
  *)      fail "unsupported OS: $OS_RAW (use install.ps1 on Windows)" ;;
esac

ARCH_RAW="$(uname -m)"
case "$ARCH_RAW" in
  x86_64|amd64)  ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *)             fail "unsupported architecture: $ARCH_RAW" ;;
esac

if [ -n "${GORUS_VERSION:-}" ]; then
  TAG="$GORUS_VERSION"
  case "$TAG" in
    v*) ;;
    *)  TAG="v$TAG" ;;
  esac
else
  FINAL_URL="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest")" || fail "could not resolve latest release"
  TAG="${FINAL_URL##*/}"
  [ -n "$TAG" ] && [ "$TAG" != "latest" ] || fail "could not determine latest release tag"
fi

VER="${TAG#v}"
NAME="gorus_${VER}_${OS}_${ARCH}"
ARCHIVE="${NAME}.tar.gz"
BASE_URL="https://github.com/$REPO/releases/download/$TAG"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT INT TERM

printf 'Downloading %s (%s/%s)...\n' "$TAG" "$OS" "$ARCH"
curl -fsSL "$BASE_URL/$ARCHIVE" -o "$TMP/$ARCHIVE" || fail "download failed: $BASE_URL/$ARCHIVE"
curl -fsSL "$BASE_URL/checksums.txt" -o "$TMP/checksums.txt" || fail "could not download checksums.txt"

EXPECTED="$(awk -v f="$ARCHIVE" '$2 == f { print $1 }' "$TMP/checksums.txt")"
[ -n "$EXPECTED" ] || fail "checksum for $ARCHIVE not found in checksums.txt"

if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL="$(sha256sum "$TMP/$ARCHIVE" | awk '{ print $1 }')"
elif command -v shasum >/dev/null 2>&1; then
  ACTUAL="$(shasum -a 256 "$TMP/$ARCHIVE" | awk '{ print $1 }')"
else
  fail "neither sha256sum nor shasum found to verify download"
fi

[ "$ACTUAL" = "$EXPECTED" ] || fail "checksum mismatch for $ARCHIVE (expected $EXPECTED, got $ACTUAL)"

tar -xzf "$TMP/$ARCHIVE" -C "$TMP"
mkdir -p "$INSTALL_DIR"
install -m 0755 "$TMP/$NAME/gorus" "$INSTALL_DIR/gorus" 2>/dev/null || {
  cp "$TMP/$NAME/gorus" "$INSTALL_DIR/gorus"
  chmod 0755 "$INSTALL_DIR/gorus"
}

printf 'Installed %s to %s/gorus\n' "$("$INSTALL_DIR/gorus" version)" "$INSTALL_DIR"

case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *)
    printf '\nAdd %s to your PATH:\n' "$INSTALL_DIR"
    printf '  export PATH="%s:$PATH"\n' "$INSTALL_DIR"
    ;;
esac

printf '\nNext steps:\n'
printf '  gorus model pull minishlab/potion-base-8M    # optional 7.6 MiB semantic model (recommended)\n'
printf '  Claude Code: /plugin marketplace add chadixearth/gorus, then /plugin install gorus@gorus\n'
printf '  Other MCP clients run "gorus mcp": https://chadixearth.github.io/gorus/mcp-memory-server/\n'
