#!/usr/bin/env bash
# Read-only upstream inspection helper for Tdcle/collie.
# Fetches upstream tags/refs (never merges or touches the working tree),
# filters commits since the recorded baseline tag using whitelist/blacklist
# patterns, and prints the CHANGELOG.md delta.
#
# Usage:
#   ./scripts/check-upstream.sh [--since v0.3.35] [--no-fetch]

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$REPO_ROOT"

SINCE_TAG=""
DO_FETCH=1

while [ $# -gt 0 ]; do
  case "$1" in
    --since)
      SINCE_TAG="${2:-}"
      shift 2
      ;;
    --no-fetch)
      DO_FETCH=0
      shift
      ;;
    -h|--help)
      sed -n '2,9p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "Unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

if ! git remote get-url upstream >/dev/null 2>&1; then
  echo "ERROR: remote 'upstream' is not configured." >&2
  echo "Run: git remote add upstream https://github.com/lihuanyu0w0/collie.git" >&2
  exit 1
fi

if [ -z "$SINCE_TAG" ] && [ -f docs/UPSTREAM_SYNC.md ]; then
  SINCE_TAG="$(sed -n 's/.*当前基线 Tag.*`\([^`]*\)`.*/\1/p' docs/UPSTREAM_SYNC.md | head -n 1)"
fi
SINCE_TAG="${SINCE_TAG:-v0.3.35}"

if [ "$DO_FETCH" -eq 1 ]; then
  echo "==> Fetching upstream tags and refs (read-only)..."
  git fetch upstream --tags --quiet
fi

if ! git rev-parse --verify "${SINCE_TAG}^{commit}" >/dev/null 2>&1; then
  echo "ERROR: baseline ref '$SINCE_TAG' not found in local git history." >&2
  exit 1
fi

UPSTREAM_HEAD="$(git rev-parse --short upstream/main)"
LATEST_TAG="$(git describe --tags --abbrev=0 upstream/main 2>/dev/null || echo 'none')"

echo "================================================================"
echo "Upstream Inspection Report (READ-ONLY)"
echo "  Baseline : $SINCE_TAG"
echo "  Upstream : upstream/main @ $UPSTREAM_HEAD (latest tag: $LATEST_TAG)"
echo "================================================================"
echo

NEW_TAGS="$(git tag --list 'v*' --sort=v:refname --merged upstream/main | awk -v base="$SINCE_TAG" 'found { print } $0 == base { found = 1 }')"
if [ -n "$NEW_TAGS" ]; then
  echo "## New Upstream Tags Since $SINCE_TAG"
  echo "$NEW_TAGS"
  echo
else
  echo "## New Upstream Tags Since $SINCE_TAG"
  echo "(none)"
  echo
fi

TOTAL_COMMITS="$(git rev-list --count --no-merges "${SINCE_TAG}..upstream/main")"
echo "## Commit Summary ($TOTAL_COMMITS non-merge commits since $SINCE_TAG)"
if [ "$TOTAL_COMMITS" -eq 0 ]; then
  echo "Up to date with baseline $SINCE_TAG."
  exit 0
fi

# Whitelist: core orchestration, worker reliability, quota, memory/dream, lark, bundle
WHITELIST_RE='(^|/)(super[^/]*\.go|worker_[^/]*\.go|background\.go|session_guard\.go|smart_pending\.go|dup_opts\.go|quota[^/]*\.go|dream\.go|memory\.go|chat\.go|agy[^/]*\.go|desktop\.go|lark\.go|feishu_card_sanitize\.go|bundle\.go)$'

# Blacklist: permanent red-line modules (web terminal, feishu WS, router_fallback, pals, plugins, bridges, i18n, vendor, bloat)
BLACKLIST_RE='(^|/)(peer[^/]*|local_plugin[^/]*|agent_plugin[^/]*|cli_plugin[^/]*|[^/]*_bridge\.go|feishu_ws[^/]*|router_fallback[^/]*|gitforge[^/]*|okr\.go|notebook\.go|briefing\.go|identity[^/]*|custom_css\.go|tcc_guard\.go|external_tmux\.go|doubao_term_[^/]*|i18n\.js|08-peers\.js|xterm[^/]*)|^web/vendor/'

echo
echo "### [HIGH-SIGNAL] Whitelist Matches (excluding blacklisted paths)"
HIGH_COUNT=0
while IFS=$'\t' read -r hash subject; do
  files="$(git diff-tree --no-commit-id --name-only -r "$hash")"
  matched="$(printf '%s\n' "$files" | grep -E "$WHITELIST_RE" | grep -Ev "$BLACKLIST_RE" || true)"
  if [ -n "$matched" ]; then
    HIGH_COUNT=$((HIGH_COUNT + 1))
    short_files="$(printf '%s\n' "$matched" | tr '\n' ',' | sed 's/,$//')"
    printf "  %s  %s  [%s]\n" "$hash" "$subject" "$short_files"
  fi
done < <(git log --no-merges --format='%h%x09%s' "${SINCE_TAG}..upstream/main")
if [ "$HIGH_COUNT" -eq 0 ]; then
  echo "  (none)"
fi

echo
echo "### [SKIPPED] Blacklist-Only Commits"
SKIP_COUNT=0
while IFS=$'\t' read -r hash subject; do
  files="$(git diff-tree --no-commit-id --name-only -r "$hash")"
  non_black="$(printf '%s\n' "$files" | grep -Ev "$BLACKLIST_RE" || true)"
  if [ -z "$non_black" ]; then
    SKIP_COUNT=$((SKIP_COUNT + 1))
  fi
done < <(git log --no-merges --format='%h%x09%s' "${SINCE_TAG}..upstream/main")
echo "  Filtered out $SKIP_COUNT commits touching only blacklisted/red-line modules."

echo
echo "## CHANGELOG.md Delta ($SINCE_TAG..upstream/main)"
if git diff "${SINCE_TAG}..upstream/main" -- CHANGELOG.md | grep -q '^+'; then
  git diff --unified=0 "${SINCE_TAG}..upstream/main" -- CHANGELOG.md | grep -E '^\+[^+]' | sed 's/^+//' | head -n 120
else
  echo "(no CHANGELOG.md additions)"
fi
