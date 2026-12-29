#!/usr/bin/env bash
# Preinstall a specific Tdcle/collie commit binary onto Hub (/root/.local/bin/collie)
# without restarting collie-hub.service.
#
# Usage:
#   bash scripts/hub-preinstall.sh <40-char-SHA>

set -euo pipefail

usage() {
  echo "usage: bash scripts/hub-preinstall.sh <40-char-SHA>" >&2
  exit 2
}

if [[ $# -ne 1 ]]; then
  usage
fi

RAW_SHA="$1"
if [[ ! "$RAW_SHA" =~ ^[0-9a-fA-F]{40}$ ]]; then
  echo "ERROR: SHA must be a 40-character hex commit hash, got: $RAW_SHA" >&2
  exit 2
fi

SHA="$(printf '%s' "$RAW_SHA" | tr '[:upper:]' '[:lower:]')"
SHORT_SHA="${SHA:0:7}"
VERSION="private-${SHORT_SHA}"
TARGET_DIR="/root/.local/bin"
TARGET_BIN="${TARGET_DIR}/collie"

if [[ -x /usr/local/go/bin/go ]]; then
  GO_BIN="/usr/local/go/bin/go"
elif command -v go >/dev/null 2>&1; then
  GO_BIN="$(command -v go)"
else
  echo "ERROR: go binary not found (checked /usr/local/go/bin/go and PATH)" >&2
  exit 1
fi

if [[ ! -d "$TARGET_DIR" ]]; then
  echo "ERROR: target directory does not exist: $TARGET_DIR" >&2
  exit 1
fi

MAIN_PID="$(systemctl show collie-hub.service -p MainPID --value)"
if [[ ! "$MAIN_PID" =~ ^[1-9][0-9]*$ ]] || [[ ! -d "/proc/${MAIN_PID}" ]]; then
  echo "ERROR: collie-hub.service is not running with a valid MainPID (got: ${MAIN_PID:-empty})" >&2
  exit 1
fi

RUNNING_EXE="$(readlink -f "/proc/${MAIN_PID}/exe")"
CLEAN_EXE="${RUNNING_EXE% (deleted)}"
if [[ "$CLEAN_EXE" != "$TARGET_BIN" ]]; then
  echo "ERROR: collie-hub.service exe mismatch: ${RUNNING_EXE} (expected ${TARGET_BIN})" >&2
  exit 1
fi
echo "==> Existing collie-hub.service MainPID=${MAIN_PID} exe=${RUNNING_EXE}"

TMP_ROOT="$(mktemp -d "/tmp/collie-hub-preinstall-${SHORT_SHA}.XXXXXXXX")"
BUILD_DIR="${TMP_ROOT}/repo"
STAGE=""
cleanup() {
  rm -rf "$TMP_ROOT"
  if [[ -n "$STAGE" && -e "$STAGE" ]]; then
    rm -f "$STAGE"
  fi
}
trap cleanup EXIT

SSH_BASE="ssh -i /root/.ssh/id_ed25519 -o IdentitiesOnly=yes -o BatchMode=yes -o ConnectTimeout=15 -o ServerAliveInterval=15 -o ServerAliveCountMax=3"
clone_direct() {
  GIT_TERMINAL_PROMPT=0 GIT_SSH_COMMAND="$SSH_BASE" \
    timeout 120 git clone --depth=5 --branch main git@github.com:Tdcle/collie.git "$BUILD_DIR"
}
clone_proxy() {
  if ! command -v socat >/dev/null 2>&1; then
    echo "ERROR: socat is required for 127.0.0.1:18793 SSH proxy fallback" >&2
    return 1
  fi
  GIT_TERMINAL_PROMPT=0 \
    GIT_SSH_COMMAND="$SSH_BASE -o 'ProxyCommand=socat STDIO PROXY:127.0.0.1:%h:%p,proxyport=18793'" \
    timeout 120 git clone --depth=5 --branch main ssh://git@ssh.github.com:443/Tdcle/collie.git "$BUILD_DIR"
}

if [[ "${HUB_GIT_ROUTE:-direct}" == "ssh-proxy" ]]; then
  echo "==> Cloning via ssh.github.com:443 (127.0.0.1:18793 + socat)..."
  clone_proxy
else
  echo "==> Cloning directly from github.com (--depth=5)..."
  if ! clone_direct; then
    echo "==> Direct clone failed; retrying via 127.0.0.1:18793 + socat -> ssh.github.com:443..." >&2
    rm -rf "$BUILD_DIR"
    clone_proxy
  fi
fi

cd "$BUILD_DIR"
HEAD_SHA="$(git rev-parse HEAD)"
if [[ "$HEAD_SHA" != "$SHA" ]]; then
  echo "ERROR: cloned HEAD mismatch: ${HEAD_SHA} != ${SHA}" >&2
  exit 1
fi
if [[ -n "$(git status --porcelain)" ]]; then
  echo "ERROR: cloned worktree is not clean" >&2
  git status --porcelain >&2
  exit 1
fi

STAGE="$(mktemp "${TARGET_DIR}/.collie-preinstall.${SHORT_SHA}.XXXXXXXX")"
echo "==> Building ${VERSION} to temporary staging file..."
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  "$GO_BIN" build -buildvcs=true -trimpath \
  -ldflags "-s -w -X main.version=${VERSION}" \
  -o "$STAGE" .
chmod 755 "$STAGE"

GOT_VER="$("$STAGE" --version)"
if [[ "$GOT_VER" != "collie ${VERSION}" ]]; then
  echo "ERROR: binary --version mismatch: got '${GOT_VER}', want 'collie ${VERSION}'" >&2
  exit 1
fi

META="$("$GO_BIN" version -m "$STAGE")"
VCS_REV="$(printf '%s\n' "$META" | awk '$1 == "build" && $2 ~ /^vcs\.revision=/ { sub(/^vcs\.revision=/, "", $2); print $2 }')"
VCS_MOD="$(printf '%s\n' "$META" | awk '$1 == "build" && $2 ~ /^vcs\.modified=/ { sub(/^vcs\.modified=/, "", $2); print $2 }')"
if [[ "$VCS_REV" != "$SHA" ]]; then
  echo "ERROR: vcs.revision mismatch: got '${VCS_REV:-empty}', want '${SHA}'" >&2
  exit 1
fi
if [[ "$VCS_MOD" != "false" ]]; then
  echo "ERROR: vcs.modified must be false, got '${VCS_MOD:-empty}'" >&2
  exit 1
fi

BIN_SHA256="$(sha256sum "$STAGE" | awk '{print $1}')"
mv -f "$STAGE" "$TARGET_BIN"
STAGE=""

echo "installed=${TARGET_BIN}"
echo "version=${GOT_VER}"
echo "vcs.revision=${VCS_REV}"
echo "vcs.modified=${VCS_MOD}"
echo "sha256=${BIN_SHA256}"
echo "old_main_pid=${MAIN_PID} (not restarted)"
