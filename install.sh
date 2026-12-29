#!/bin/sh
set -eu

REPO="Toxice/ostio-cli"
INSTALL_DIR="${OSTIO_INSTALL_DIR:-$HOME/.local/bin}"
VERSION="${OSTIO_VERSION:-latest}"

OS="$(uname -s)"
ARCH="$(uname -m)"

case "$OS" in
  MINGW*|MSYS*|CYGWIN*)
    printf 'Detected Windows shell (%s). Run the PowerShell installer instead:\n' "$OS" >&2
    printf '  irm https://raw.githubusercontent.com/%s/main/install.ps1 | iex\n' "$REPO" >&2
    exit 1
    ;;
esac

ASSET=""
case "${OS}/${ARCH}" in
  Linux/x86_64|Linux/amd64)
    ASSET="ostio-linux"
    ;;
  Linux/aarch64|Linux/arm64)
    ASSET="ostio-linux-arm64"
    ;;
  Darwin/arm64|Darwin/aarch64)
    ASSET="ostio-darwin-arm64"
    ;;
  Darwin/x86_64|Darwin/amd64)
    ASSET="ostio-darwin-amd64"
    ;;
  *)
    printf 'Unsupported platform: %s/%s\n' "$OS" "$ARCH" >&2
    printf 'You can build from source with Go 1.27 or newer:\n' >&2
    printf '  go install github.com/toxice/ostio-cli/cmd/ostio@latest\n' >&2
    exit 1
    ;;
esac

if [ "$VERSION" = "latest" ]; then
  URL="https://github.com/${REPO}/releases/latest/download/${ASSET}"
else
  case "$VERSION" in
    v*) TAG="$VERSION" ;;
    *)  TAG="v$VERSION" ;;
  esac
  URL="https://github.com/${REPO}/releases/download/${TAG}/${ASSET}"
fi

mkdir -p "$INSTALL_DIR"
TARGET="${INSTALL_DIR}/ostio"
TMP="${INSTALL_DIR}/.ostio.tmp.$$"

cleanup() {
  rm -f "$TMP"
}
trap cleanup EXIT INT TERM

printf 'Downloading %s...\n' "$URL"
DOWNLOAD_OK=0
if command -v curl >/dev/null 2>&1; then
  if curl -fsSL "$URL" -o "$TMP"; then
    DOWNLOAD_OK=1
  fi
elif command -v wget >/dev/null 2>&1; then
  if wget -qO "$TMP" "$URL"; then
    DOWNLOAD_OK=1
  fi
else
  printf 'Error: curl or wget is required to download ostio.\n' >&2
  exit 1
fi

if [ "$DOWNLOAD_OK" -ne 1 ]; then
  printf 'Error: could not download %s for %s/%s.\n' "$ASSET" "$OS" "$ARCH" >&2
  printf 'If a prebuilt binary is not published for your platform in this release,\n' >&2
  printf 'you can build from source with Go 1.27 or newer:\n' >&2
  printf '  go install github.com/toxice/ostio-cli/cmd/ostio@latest\n' >&2
  exit 1
fi

chmod +x "$TMP"
mv -f "$TMP" "$TARGET"
trap - EXIT INT TERM

if VER_OUT="$("$TARGET" version 2>/dev/null)"; then
  printf 'Installed %s to %s\n' "$VER_OUT" "$TARGET"
else
  printf 'Installed ostio to %s\n' "$TARGET"
  if [ "$OS" = "Darwin" ]; then
    printf 'Note: the binary is unsigned, so macOS may warn the first time you run it.\n'
  fi
fi

case ":${PATH}:" in
  *":${INSTALL_DIR}:"*)
    ;;
  *)
    printf '\n%s is not in your PATH. Add it to your shell profile:\n' "$INSTALL_DIR"
    printf '  export PATH="%s:$PATH"\n' "$INSTALL_DIR"
    ;;
esac

printf '\nRun: ostio setup\n'
