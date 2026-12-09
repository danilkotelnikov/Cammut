#!/usr/bin/env bash
# Cammut 1.0.0 User-Friendly Installer for Linux VMs (Custom Domain HTTPS or Localhost) and macOS.
# Deploys the exact same generalized, obfuscated cammut and cammut-upstreams release binaries.
#
# Interactive usage:
#   ./install.sh
#
# Non-interactive VM Custom Domain usage:
#   sudo ./install.sh --mode domain --domain cammut.example.org --tls-email ops@example.org --admin-user operator --enable-services -y
#
# Non-interactive Localhost usage:
#   ./install.sh --mode localhost --admin-user operator -y
set -euo pipefail

MODE=""
DOMAIN=""
TLS_EMAIL=""
DATA_DIR=""
BIN_DIR=""
ADMIN_USER=""
TOKEN_LABEL="default-agent"
FROM_DIR=""
DEFAULT_REPO="danilkotelnikov/Cammut" # privacy-scan: allow
REPO="${CAMMUT_RELEASE_REPO:-$DEFAULT_REPO}"
VERSION="${CAMMUT_VERSION:-1.0.0}"
ENABLE_SERVICES=0
NON_INTERACTIVE=0

while [ $# -gt 0 ]; do
  case "$1" in
    --mode) MODE="$2"; shift 2 ;;
    --domain) DOMAIN="$2"; shift 2 ;;
    --tls-email) TLS_EMAIL="$2"; shift 2 ;;
    --dir) DATA_DIR="$2"; shift 2 ;;
    --bin-dir) BIN_DIR="$2"; shift 2 ;;
    --admin-user) ADMIN_USER="$2"; shift 2 ;;
    --token-label) TOKEN_LABEL="$2"; shift 2 ;;
    --from) FROM_DIR="$2"; shift 2 ;;
    --repo) REPO="$2"; shift 2 ;;
    --version) VERSION="$2"; shift 2 ;;
    --enable-services) ENABLE_SERVICES=1; shift ;;
    --non-interactive|-y) NON_INTERACTIVE=1; shift ;;
    --help|-h)
      sed -n '2,14p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      exit 2
      ;;
  esac
done

OS_RAW="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH_RAW="$(uname -m)"
case "$OS_RAW" in
  linux*) GOOS="linux" ;;
  darwin*) GOOS="darwin" ;;
  *) echo "Unsupported operating system: $OS_RAW" >&2; exit 2 ;;
esac
case "$ARCH_RAW" in
  x86_64|amd64) GOARCH="amd64" ;;
  aarch64|arm64) GOARCH="arm64" ;;
  ppc64le) GOARCH="ppc64le" ;;
  *) echo "Unsupported CPU architecture: $ARCH_RAW" >&2; exit 2 ;;
esac

if [ -z "$BIN_DIR" ]; then
  if [ "$(id -u)" -eq 0 ]; then
    BIN_DIR="/usr/local/bin"
  else
    BIN_DIR="$HOME/.local/bin"
  fi
fi
if [ -z "$DATA_DIR" ]; then
  if [ "$(id -u)" -eq 0 ]; then
    DATA_DIR="/var/lib/cammut"
  else
    DATA_DIR="$HOME/.cammut"
  fi
fi

SCRIPT_DIR=""
if [ -n "${BASH_SOURCE[0]:-}" ] && [ -f "${BASH_SOURCE[0]}" ]; then
  SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
fi
if [ -z "$FROM_DIR" ] && [ -n "$SCRIPT_DIR" ]; then
  if [ -x "$SCRIPT_DIR/cammut" ]; then
    FROM_DIR="$SCRIPT_DIR"
  elif [ -x "$SCRIPT_DIR/bin/cammut" ]; then
    FROM_DIR="$SCRIPT_DIR/bin"
  fi
fi

TMP_WORK=""
cleanup() {
  if [ -n "$TMP_WORK" ] && [ -d "$TMP_WORK" ]; then
    rm -rf "$TMP_WORK"
  fi
}
trap cleanup EXIT

verify_sha256() {
  local archive_name="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    grep "  ${archive_name}\$" SHA256SUMS.txt | sha256sum -c -
  elif command -v shasum >/dev/null 2>&1; then
    grep "  ${archive_name}\$" SHA256SUMS.txt | shasum -a 256 -c -
  else
    echo "Neither sha256sum nor shasum is installed; cannot verify release checksum." >&2
    exit 2
  fi
}

if [ -z "$FROM_DIR" ]; then
  if [ -z "$REPO" ]; then
    echo "Release binaries not found next to install.sh; pass --from <folder> or set CAMMUT_RELEASE_REPO=<owner/repo>." >&2
    exit 2
  fi
  TMP_WORK="$(mktemp -d)"
  ARCHIVE="cammut-${VERSION}-${GOOS}-${GOARCH}.tar.gz"
  URL="https://github.com/${REPO}/releases/download/v${VERSION}/${ARCHIVE}"
  SUMS_URL="https://github.com/${REPO}/releases/download/v${VERSION}/SHA256SUMS.txt"
  echo "[1/4] Downloading ${ARCHIVE} and SHA256SUMS.txt ..."
  curl -fsSL "$URL" -o "$TMP_WORK/$ARCHIVE"
  curl -fsSL "$SUMS_URL" -o "$TMP_WORK/SHA256SUMS.txt"
  (cd "$TMP_WORK" && verify_sha256 "$ARCHIVE")
  tar -xzf "$TMP_WORK/$ARCHIVE" -C "$TMP_WORK"
  FROM_DIR="$(find "$TMP_WORK" -type f -name cammut -exec dirname {} \; | head -n 1)"
fi

mkdir -p "$BIN_DIR"
install -m 0755 "$FROM_DIR/cammut" "$BIN_DIR/cammut"
if [ -f "$FROM_DIR/cammut-upstreams" ]; then
  install -m 0755 "$FROM_DIR/cammut-upstreams" "$BIN_DIR/cammut-upstreams"
fi
echo "[2/4] Installed generalized obfuscated binaries into $BIN_DIR"

SETUP_ARGS=("setup" "-dir" "$DATA_DIR" "-bin-dir" "$BIN_DIR")
if [ -n "$MODE" ]; then
  SETUP_ARGS+=("-mode" "$MODE")
fi
if [ -n "$DOMAIN" ]; then
  SETUP_ARGS+=("-domain" "$DOMAIN")
fi
if [ -n "$TLS_EMAIL" ]; then
  SETUP_ARGS+=("-tls-email" "$TLS_EMAIL")
fi
if [ -n "$ADMIN_USER" ]; then
  SETUP_ARGS+=("-admin-user" "$ADMIN_USER")
fi
if [ -n "$TOKEN_LABEL" ]; then
  SETUP_ARGS+=("-token-label" "$TOKEN_LABEL")
fi
if [ "$NON_INTERACTIVE" -eq 1 ]; then
  SETUP_ARGS+=("-non-interactive")
fi

echo "[3/4] Running Cammut configuration wizard ..."
"$BIN_DIR/cammut" "${SETUP_ARGS[@]}"

if [ "$ENABLE_SERVICES" -eq 1 ] && [ "$GOOS" = "linux" ] && [ "$(id -u)" -eq 0 ] && command -v systemctl >/dev/null 2>&1; then
  echo "[4/4] Enabling systemd units ..."
  if [ -d "$DATA_DIR/systemd" ]; then
    install -m 0644 "$DATA_DIR/systemd/cammut-upstreams.service" /etc/systemd/system/cammut-upstreams.service
    install -m 0644 "$DATA_DIR/systemd/cammut.service" /etc/systemd/system/cammut.service
    systemctl daemon-reload
    systemctl enable --now cammut-upstreams.service cammut.service
  fi
  if [ -f "$DATA_DIR/Caddyfile" ] && command -v caddy >/dev/null 2>&1; then
    mkdir -p /etc/caddy/conf.d
    install -m 0644 "$DATA_DIR/Caddyfile" /etc/caddy/conf.d/cammut.caddy
    if [ -f /etc/caddy/Caddyfile ] && ! grep -q '/etc/caddy/conf.d/\*\.caddy' /etc/caddy/Caddyfile; then
      printf '\nimport /etc/caddy/conf.d/*.caddy\n' >> /etc/caddy/Caddyfile
    fi
    systemctl reload caddy 2>/dev/null || systemctl restart caddy 2>/dev/null || true
  fi
else
  echo "[4/4] Ready. Start Cammut anytime with: $DATA_DIR/start-cammut.sh"
fi
if [ -f "$DATA_DIR/initial-credentials.txt" ]; then
  echo "      Initial bootstrap credentials saved (0600) at: $DATA_DIR/initial-credentials.txt"
fi
