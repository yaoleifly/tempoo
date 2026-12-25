#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

export TEMPOO_APP_NAME="${TEMPOO_APP_NAME:-Tempoo}"
export TEMPOO_APP_SLUG="${TEMPOO_APP_SLUG:-tempoo}"
export ALMA_NATIVE_IDENTIFIER="${ALMA_NATIVE_IDENTIFIER:-party.monk.tempoo}"
export ALMA_UPDATE_URL="${ALMA_UPDATE_URL:-https://github.com/yaoleifly/tempoo/releases/latest/download/}"

# IMPORTANT: If your keychain holds multiple Developer ID Application certs with the
# same team/name, pass the exact SHA-1 fingerprint via CODESIGN_IDENTITY (or
# ALMA_MAC_SIGN_IDENTITY) to avoid codesign ambiguous-identity errors.
if [[ -n "${CODESIGN_IDENTITY:-}" && -z "${ALMA_MAC_SIGN_IDENTITY:-}" ]]; then
  export ALMA_MAC_SIGN_IDENTITY="$CODESIGN_IDENTITY"
fi

echo "Building Tempoo macOS bundle (identifier=$ALMA_NATIVE_IDENTIFIER)"
echo "Note: packaging uses Node 22 per desktop-native/PACKAGING.md (macOS 12 floor)."

# Ensure server bundle exists before packaging
if [[ ! -f bin/server.mjs ]]; then
  pnpm build:server
fi

cd desktop-native
exec bash scripts/package.sh -dmg -fetch-node 22.22.0 "$@"
