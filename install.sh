#!/bin/sh
set -eu

REPO="${HOK_REPO:-mindmain/hok}"
VERSION="${HOK_VERSION:-latest}"
INSTALL_DIR="${HOK_INSTALL_DIR:-}"
INSTALL_DIR_EXPLICIT=0
if [ -n "${INSTALL_DIR}" ]; then
  INSTALL_DIR_EXPLICIT=1
fi

usage() {
  cat <<EOF
Install hok from GitHub Releases (Linux/macOS, amd64/arm64).

Usage:
  install.sh [options]

Options:
  -v, --version <ver>   Release version to install (default: latest, e.g. v0.1.0)
  -d, --dir <path>      Target directory (default: /usr/local/bin if writable, else ~/.local/bin)
  -h, --help            Show this help message

Environment variables:
  HOK_VERSION           Same as --version
  HOK_INSTALL_DIR       Same as --dir
  HOK_REPO              GitHub repository slug (default: mindmain/hok)
EOF
}

fail() {
  printf 'error: %s\n' "$1" >&2
  exit 1
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    -v|--version)
      [ "$#" -ge 2 ] || fail "missing value for $1"
      VERSION="$2"
      shift 2
      ;;
    -d|--dir)
      [ "$#" -ge 2 ] || fail "missing value for $1"
      INSTALL_DIR="$2"
      INSTALL_DIR_EXPLICIT=1
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      fail "unknown option: $1 (use --help for usage)"
      ;;
  esac
done

command -v curl >/dev/null 2>&1 || fail "curl is required"
command -v tar >/dev/null 2>&1 || fail "tar is required"

if command -v sha256sum >/dev/null 2>&1; then
  SHA_TOOL="sha256sum"
elif command -v shasum >/dev/null 2>&1; then
  SHA_TOOL="shasum"
else
  fail "sha256sum or shasum is required to verify release checksums"
fi

OS_RAW="$(uname -s)"
case "${OS_RAW}" in
  Linux) OS="linux" ;;
  Darwin) OS="darwin" ;;
  *) fail "unsupported OS: ${OS_RAW} (supported: Linux, Darwin)" ;;
esac

ARCH_RAW="$(uname -m)"
case "${ARCH_RAW}" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) fail "unsupported architecture: ${ARCH_RAW} (supported: amd64, arm64)" ;;
esac

if [ "${VERSION}" = "latest" ]; then
  EFFECTIVE_URL="$(curl -fsSL -o /dev/null -w '%{url_effective}' "https://github.com/${REPO}/releases/latest")" || \
    fail "failed to resolve latest release from https://github.com/${REPO}/releases/latest"
  case "${EFFECTIVE_URL}" in
    */releases/tag/*)
      TAG="${EFFECTIVE_URL##*/}"
      ;;
    *)
      fail "no published release found for ${REPO} (resolved to ${EFFECTIVE_URL})"
      ;;
  esac
else
  case "${VERSION}" in
    v*) TAG="${VERSION}" ;;
    *) TAG="v${VERSION}" ;;
  esac
fi

VER_NUM="${TAG#v}"
[ -n "${VER_NUM}" ] || fail "invalid release version: ${VERSION}"

if [ "${INSTALL_DIR_EXPLICIT}" -eq 0 ]; then
  if [ -d "/usr/local/bin" ] && [ -w "/usr/local/bin" ]; then
    INSTALL_DIR="/usr/local/bin"
  else
    [ -n "${HOME:-}" ] || fail "HOME is not set; specify --dir or HOK_INSTALL_DIR"
    INSTALL_DIR="${HOME}/.local/bin"
  fi
fi

mkdir -p "${INSTALL_DIR}" 2>/dev/null || fail "cannot create install directory: ${INSTALL_DIR}"
[ -w "${INSTALL_DIR}" ] || fail "install directory is not writable: ${INSTALL_DIR} (use sudo or set HOK_INSTALL_DIR)"

TMP_DIR="$(mktemp -d)"
cleanup() {
  rm -rf "${TMP_DIR}"
}
trap cleanup EXIT INT TERM

ARCHIVE="hok_${VER_NUM}_${OS}_${ARCH}.tar.gz"
BASE_URL="https://github.com/${REPO}/releases/download/${TAG}"

printf 'Downloading %s (%s/%s)...\n' "${TAG}" "${OS}" "${ARCH}"
curl -fsSL "${BASE_URL}/${ARCHIVE}" -o "${TMP_DIR}/${ARCHIVE}" || \
  fail "failed to download ${BASE_URL}/${ARCHIVE}"
curl -fsSL "${BASE_URL}/checksums.txt" -o "${TMP_DIR}/checksums.txt" || \
  fail "failed to download ${BASE_URL}/checksums.txt"

EXPECTED_SHA="$(awk -v f="${ARCHIVE}" '$2 == f || $2 == "*"f { print $1; exit }' "${TMP_DIR}/checksums.txt")"
[ -n "${EXPECTED_SHA}" ] || fail "checksum entry for ${ARCHIVE} not found in checksums.txt"

if [ "${SHA_TOOL}" = "sha256sum" ]; then
  ACTUAL_SHA="$(sha256sum "${TMP_DIR}/${ARCHIVE}" | awk '{ print $1 }')"
else
  ACTUAL_SHA="$(shasum -a 256 "${TMP_DIR}/${ARCHIVE}" | awk '{ print $1 }')"
fi

[ "${ACTUAL_SHA}" = "${EXPECTED_SHA}" ] || \
  fail "checksum mismatch for ${ARCHIVE}: expected ${EXPECTED_SHA}, got ${ACTUAL_SHA}"

tar -xzf "${TMP_DIR}/${ARCHIVE}" -C "${TMP_DIR}"
EXTRACTED_BIN="${TMP_DIR}/hok_${VER_NUM}_${OS}_${ARCH}/hok"
[ -f "${EXTRACTED_BIN}" ] || fail "expected binary not found in archive: hok_${VER_NUM}_${OS}_${ARCH}/hok"

TARGET="${INSTALL_DIR}/hok"
if command -v install >/dev/null 2>&1; then
  install -m 0755 "${EXTRACTED_BIN}" "${TARGET}"
else
  cp "${EXTRACTED_BIN}" "${TARGET}"
  chmod 0755 "${TARGET}"
fi

printf 'Installed %s\n' "${TARGET}"
"${TARGET}" version

case ":${PATH:-}:" in
  *":${INSTALL_DIR}:"*) ;;
  *)
    printf '\nNote: %s is not in your PATH. Add it with:\n  export PATH="%s:$PATH"\n' "${INSTALL_DIR}" "${INSTALL_DIR}"
    ;;
esac
