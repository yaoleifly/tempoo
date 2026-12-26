#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

if [[ ! -f .upstream-ref ]]; then
  echo "ERROR: missing .upstream-ref" >&2
  exit 1
fi

# shellcheck disable=SC1091
source .upstream-ref

BASE_REF="${1:-$COMMIT}"
if ! git rev-parse --verify "${BASE_REF}^{commit}" >/dev/null 2>&1; then
  if git rev-parse --verify "${TAG}^{commit}" >/dev/null 2>&1; then
    BASE_REF="$TAG"
  else
    echo "WARN: base ref $BASE_REF not present locally; skipping diff check"
    exit 0
  fi
fi

# Extract declared upstream touchpoints from UPSTREAM_TOUCHPOINTS.md
mapfile_compat() {
  local line
  while IFS= read -r line; do
    [[ -n "$line" ]] && DECLARED+=("$line")
  done < <(awk -F'`' '/^\| `[^`]+` \|/ { print $2 }' UPSTREAM_TOUCHPOINTS.md)
}

DECLARED=()
mapfile_compat

is_declared() {
  local target="$1"
  local item
  for item in "${DECLARED[@]}"; do
    [[ "$item" == "$target" ]] && return 0
  done
  return 1
}

is_tempoo_only() {
  local p="$1"
  case "$p" in
    .upstream-ref|UPSTREAM_TOUCHPOINTS.md|MONK_NOTICE.md|monk/*|.github/workflows/sync-upstream.yml|desktop-native/internal/app/prov_monk_icon*.go|desktop-native/internal/app/monk_*.go|desktop-native/internal/app/tempoo_*.go|desktop-native/internal/app/sidebar_project_cache_test.go|desktop-native/internal/i18n/rebrand*.go|desktop-native/internal/theme/assets/tempoo-icon.png|desktop-native/internal/sidecar/tempoo_isolation_test.go|desktop-native/internal/sidecar/fa6_path_cache_test.go|server-go/internal/turns/monk_headers*.go|server-go/internal/sqlitevec/accelerate_*.go|server-go/internal/sqlitevec/batch*.go|server-go/internal/server/monk_prewarm.go)
      return 0 ;;
    *)
      return 1 ;;
  esac
}

CHANGED="$(git diff --name-only "$BASE_REF"..HEAD)"
# Include uncommitted working tree edits when run locally
WORK_CHANGED="$(git diff --name-only)"
ALL_CHANGED="$(printf '%s\n%s\n' "$CHANGED" "$WORK_CHANGED" | sort -u | sed '/^$/d')"

UNDECLARED=()
TOUCHED_UPSTREAM=()
while IFS= read -r file; do
  [[ -z "$file" ]] && continue
  if is_tempoo_only "$file"; then
    continue
  fi
  if is_declared "$file"; then
    TOUCHED_UPSTREAM+=("$file")
  else
    UNDECLARED+=("$file")
  fi
done <<< "$ALL_CHANGED"

echo "Tempoo touchpoint check against $BASE_REF ($TAG)"
echo "Declared upstream files modified: ${#TOUCHED_UPSTREAM[@]}"
if (( ${#UNDECLARED[@]} > 0 )); then
  echo "UNDECLARED modified upstream files (${#UNDECLARED[@]}):" >&2
  printf '  - %s\n' "${UNDECLARED[@]}" >&2
  echo "Add them to UPSTREAM_TOUCHPOINTS.md or revert unnecessary edits." >&2
  exit 1
fi
echo "OK: all modified upstream files are declared in UPSTREAM_TOUCHPOINTS.md."
