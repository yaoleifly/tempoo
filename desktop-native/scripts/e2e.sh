#!/bin/sh
# End-to-end test of the native app against a real headless alma-server.
# Run from the repo root (it builds the server): on macOS,
#   sh desktop-native/scripts/e2e.sh
# E2E_SERVER=go runs the same suite against server-go's alma-server, which
# starts bin/server.mjs as its child (ALMA_GO_ROUTES passes through).
set -eu
root=$(pwd)
if [ ! -f bin/server.mjs ] || [ "${E2E_REBUILD:-}" = 1 ]; then
	pnpm install --frozen-lockfile >/tmp/alma-e2e-install.log 2>&1 || echo "pnpm install: postinstall (electron-rebuild) failed; rebuilding natives for node"
	pnpm rebuild:node >/tmp/alma-e2e-rebuild.log 2>&1 || { tail -30 /tmp/alma-e2e-rebuild.log; exit 1; }
	pnpm build:server >/tmp/alma-e2e-build.log 2>&1 || { tail -30 /tmp/alma-e2e-build.log; exit 1; }
fi
# node-pty's prebuilt spawn-helper comes out of the package store without
# its exec bit; postinstall/rebuild:node run this too, and calling it here
# also repairs a node_modules that predates that hook. Every terminal fails
# with "posix_spawnp failed" without it.
node scripts/fix-node-pty.mjs
sandbox=$(mktemp -d)
port=${E2E_PORT:-23571}
shots=${ALMA_E2E_SHOTS:-$HOME/alma-e2e-shots}
mkdir -p "$shots"
# The plugin fixtures (TestE2EBrPl*, f2) load from the sandbox's plugin dir
# when the server starts.
mkdir -p "$sandbox/.config/alma/plugins"
cp -R "$root/desktop-native/internal/app/testdata/plugins/." "$sandbox/.config/alma/plugins/"
case ${E2E_SERVER:-node} in
node)
	HOME=$sandbox ALMA_DATA_DIR=$sandbox/data ALMA_PORT=$port node bin/server.mjs >"$sandbox/server.log" 2>&1 &
	;;
go)
	(cd server-go && go build -o "$sandbox/alma-server" ./cmd/alma-server) || exit 1
	HOME=$sandbox ALMA_DATA_DIR=$sandbox/data ALMA_PORT=$port ALMA_NODE_SERVER=$root/bin/server.mjs \
		ALMA_GO_ROUTES=${ALMA_GO_ROUTES:-all} "$sandbox/alma-server" >"$sandbox/server.log" 2>&1 &
	;;
*)
	echo "E2E_SERVER: node or go"; exit 2
	;;
esac
pid=$!
# The server ends itself with SIGKILL on macOS (electron/headless/hard-exit.ts),
# so wait reports 137; under set -e that would replace the suite's status.
trap 'kill $pid 2>/dev/null; wait $pid 2>/dev/null || true; rm -rf "$sandbox"' EXIT
i=0
until curl -fs "http://127.0.0.1:$port/api/health" >/dev/null 2>&1; do
	i=$((i + 1))
	if [ $i -gt 300 ] || ! kill -0 $pid 2>/dev/null; then
		echo "server did not start"; tail -40 "$sandbox/server.log"; exit 1
	fi
	sleep 0.2
done
cd "$root/desktop-native"
status=0
ALMA_E2E_URL=http://127.0.0.1:$port ALMA_E2E_SHOTS=$shots go test -tags "${E2E_TAGS:-e2e}" -run "${E2E_RUN:-TestE2E}" -timeout "${E2E_TIMEOUT:-10m}" -count=1 -v ./internal/app || status=$?
if [ $status -ne 0 ]; then echo "--- server log tail"; tail -60 "$sandbox/server.log"; fi
echo "shots: $shots"
exit $status
