#!/bin/sh
# Run the black-box contract suite (server-go/contract, build tag `contract`)
# against a sandboxed Alma server.
#
#   sh server-go/scripts/contract.sh node   # the Node server (bin/server.mjs)
#   sh server-go/scripts/contract.sh go     # the Go server (server-go/cmd/alma-server)
#                                           # in front of the same Node server
#   sh server-go/scripts/contract.sh go-proxy  # the Go server with every Go
#                                           # route off (ALMA_GO_ROUTES=off):
#                                           # the reverse proxy alone
#
# Run from the repo root, on macOS:
#   sh server-go/scripts/contract.sh node
#
# Environment:
#   CT_RUN        -run pattern for go test (default: all)
#   CT_TIMEOUT    go test -timeout (default 30m: the full suite runs ~15m on WSL)
#   CT_PORT       server port (default 23671)
#   CT_AUTH_PORT  the account services' mock port (default CT_PORT+1): both
#                 servers get ALMA_TEST_AUTH_BASE=http://127.0.0.1:<it>, so
#                 Anthropic/GitHub requests reach the suite's in-process mock
#   CT_VERBOSE=1  go test -v
#   CT_TOOL_APPROVAL  the servers' ALMA_TOOL_APPROVAL (default auto; ask for
#                 the TestCtToolApproval* tests)
#   CT_LOG        copy the server log here when the run ends
#   ALMA_GO_LAZY_NODE=1  (go mode) G19: Node starts on demand (the server's
#                 default; unset here means 0, eager);
#                 with ALMA_CT_LAZY_FRESH=1, TestCtG19LazyNoNode (run alone,
#                 on the fresh server) checks that it stays down
#   CT_CACHE      build cache (default ~/.cache/alma-ct), see below
#   E2E_REBUILD=1 rebuild bin/server.mjs even when the sources look unchanged
#
# Build cache. A remote runner copies only git's files into ~/runs/<name>-<hash> and
# deletes everything else (node_modules, bin/server.mjs) on the next run, so
# a `pnpm install` + `pnpm build:server` would run every time (minutes). This
# script keeps one persistent build tree, $CT_CACHE/tree: it rsyncs the
# server's sources into it, runs `pnpm install` only when package.json /
# pnpm-lock.yaml changed, `pnpm build:server` only when a source file's
# mtime/size changed (rsync keeps mtimes), and starts the server from there.
# A lock ($CT_CACHE/lock) serializes concurrent runs. Delete $CT_CACHE to
# start clean.
set -eu
mode=${1:-node}
root=$(pwd)
[ -f "$root/server-go/go.mod" ] || { echo "run from the repo root"; exit 2; }

case $mode in
node | go | go-proxy) ;;
*)
	echo "usage: contract.sh [node|go|go-proxy]"
	exit 2
	;;
esac

# The goldens carry sent-at headers with the host's zone name and offset:
# one zone everywhere, and one without DST.
export TZ=Asia/Shanghai

cache=${CT_CACHE:-$HOME/.cache/alma-ct}
tree=$cache/tree
mkdir -p "$cache"
# Lock: a stale lock (its pid gone) is taken over.
while ! mkdir "$cache/lock" 2>/dev/null; do
	owner=$(cat "$cache/lock/pid" 2>/dev/null || true)
	if [ -n "$owner" ] && ! kill -0 "$owner" 2>/dev/null; then
		rm -rf "$cache/lock"
		continue
	fi
	echo "waiting for the contract build lock ($owner)"
	sleep 2
done
echo $$ >"$cache/lock/pid"
pid=
sandbox=
cleanup() {
	if [ -n "$pid" ]; then
		# The Go server stops its Node child (its own process group) on
		# SIGTERM; Node's helpers (MCP, bun, terminals) go with their parent.
		kill "$pid" 2>/dev/null || true
		for c in $(pgrep -P "$pid" 2>/dev/null); do pkill -P "$c" 2>/dev/null || true; done
		pkill -P "$pid" 2>/dev/null || true
		wait "$pid" 2>/dev/null || true
	fi
	[ -n "${g51pid:-}" ] && kill "$g51pid" 2>/dev/null
	[ -n "$sandbox" ] && rm -rf "$sandbox"
	rm -rf "$cache/lock"
}
trap cleanup EXIT INT TERM

t0=$(date +%s)
mkdir -p "$tree"
# The server's sources only: the native apps, evals and docs never reach
# bin/server.mjs.
rsync -a --delete \
	--exclude /.git --exclude node_modules --exclude /bin/server.mjs --exclude /out --exclude /dist \
	--exclude /dist-electron --exclude /desktop-native --exclude /ios-native --exclude /android-native \
	--exclude /server-go --exclude /eval --exclude /postmortem --exclude /website --exclude /community-web \
	--exclude "/.*-run-files" \
	"$root/" "$tree/"

fingerprint() {
	# mtime + size + name of every file but node_modules and the bundle.
	(cd "$tree" && find . -path ./node_modules -prune -o -path ./bin/server.mjs -prune -o -type f -print |
		LC_ALL=C sort | if stat -c %Y . >/dev/null 2>&1; then xargs stat -c '%Y %s %n'; else xargs stat -f '%m %z %N'; fi | cksum)
}
deps=$(cat "$tree/package.json" "$tree/pnpm-lock.yaml" | cksum)
cd "$tree"
if [ ! -d node_modules ] || [ "$(cat "$cache/deps.stamp" 2>/dev/null)" != "$deps" ]; then
	echo "pnpm install (dependencies changed)"
	rm -f "$cache/deps.stamp" "$cache/build.stamp"
	pnpm install --frozen-lockfile >"$cache/install.log" 2>&1 || echo "pnpm install: postinstall (electron-rebuild) failed; rebuilding natives for node"
	# npm rebuild can run node-pty's prepare (tsc over the whole tree's
	# @types), which fails; its own install step (the prebuilt binary) is
	# all the server needs.
	pnpm rebuild:node >"$cache/rebuild.log" 2>&1 ||
		{ npm rebuild better-sqlite3 && (cd node_modules/node-pty && { node scripts/prebuild.js || npx --no-install node-gyp rebuild; } && node scripts/post-install.js); } >>"$cache/rebuild.log" 2>&1 ||
		{ tail -30 "$cache/rebuild.log"; exit 1; }
	echo "$deps" >"$cache/deps.stamp"
fi
# node-pty's prebuilt spawn-helper comes out of the store without its exec bit.
# The install hooks run this too; keep the cached tree repaired if node_modules
# predates them.
node scripts/fix-node-pty.mjs
src=$(fingerprint)
if [ ! -f bin/server.mjs ] || [ "${E2E_REBUILD:-}" = 1 ] || [ "$(cat "$cache/build.stamp" 2>/dev/null)" != "$src" ]; then
	echo "pnpm build:server (sources changed)"
	rm -f "$cache/build.stamp"
	pnpm build:server >"$cache/build.log" 2>&1 || { tail -30 "$cache/build.log"; exit 1; }
	echo "$src" >"$cache/build.stamp"
fi
if [ "$mode" != node ]; then
	echo "go build alma-server"
	(cd "$root/server-go" && go build -o "$cache/alma-server" ./cmd/alma-server) || exit 1
fi
t1=$(date +%s)

sandbox=$(mktemp -d)
# ptc-stats.json (electron/tools/ptcStats.ts) lives in the platform data dir
# under HOME, not ALMA_DATA_DIR. Seed one before boot, so both servers read
# the same file (Node caches it on first load): TestCtPTCStatsSeeded.
ptcdir=
case $(uname) in
Darwin) ptcdir="$sandbox/Library/Application Support/alma" ;;
Linux) [ -z "${XDG_DATA_HOME:-}" ] && ptcdir="$sandbox/.local/share/alma" ;;
esac
if [ -n "$ptcdir" ]; then
	mkdir -p "$ptcdir"
	printf '%s' '{"totalRuns":3,"totalToolCalls":7,"totalResultTokens":900,"totalStdoutTokens":100,"totalSavedTokens":800,"daily":{"2026-01-02":{"date":"2026-01-02","runs":1,"toolCalls":2,"savedTokens":300},"2026-01-03":{"date":"2026-01-03","runs":2,"toolCalls":5,"savedTokens":500}},"updatedAt":"2026-01-03T00:00:00.000Z","legacy":true}' >"$ptcdir/ptc-stats.json"
fi
# B35: taskManager loads ~/.config/alma/tasks/tasks.json once, at module
# init, and marks running/created tasks completed; the JSONL logs sit next to
# it. Seed both before boot for TestCtAgentsB35 (ids ct-agent-*). No task has
# a parent thread, so nothing is auto-resumed.
taskdir="$sandbox/.config/alma/tasks"
mkdir -p "$taskdir/logs"
long=$(printf '%2100s' '' | tr ' ' b)
a999=$(printf '%999s' '' | tr ' ' a)
cat >"$taskdir/tasks.json" <<TASKS
[
 {"id":"ct-agent-resumed","description":"Resumed one","prompt":"keep going","subagentType":"Explore","model":"m:1","status":"resumed","createdAt":"2026-01-01T00:00:00.000Z","updatedAt":"2026-01-01T00:05:00.000Z","messages":[{"role":"user","content":"go","timestamp":"2026-01-01T00:00:01.000Z"}]},
 {"id":"ct-agent-running","description":"Cut off","subagentType":"coder","status":"running","createdAt":"2026-01-02T00:00:00.000Z","updatedAt":"2026-01-02T00:00:00.000Z"},
 {"id":"ct-agent-created","description":"Never started","status":"created","createdAt":"2026-01-03T00:00:00.000Z","updatedAt":"2026-01-03T00:00:00.000Z"},
 {"id":"ct-agent-done","description":"Done","prompt":"do it","subagentType":"general-purpose","model":"m:2","status":"completed","result":{"success":true,"result":"ok","completedAt":"2026-01-04T00:10:00.000Z"},"createdAt":"2026-01-04T00:00:00.000Z","updatedAt":"2026-01-04T00:10:00.000Z","messages":[{"role":"user","content":"hi","timestamp":"2026-01-04T00:00:01.000Z"},{"role":"assistant","content":"$long","timestamp":"2026-01-04T00:00:02.000Z"},{"role":"assistant"},7]},
 {"id":"ct-agent-fail","description":"Broke","subagentType":"Plan","status":"failed","result":{"success":false,"result":"","error":"boom","completedAt":"2026-01-05T00:00:00.000Z","failure":{"name":"TypeError","toolCallCount":3}},"createdAt":"2026-01-05T00:00:00.000Z","updatedAt":"2026-01-05T00:00:00.000Z"},
 {"id":"ct-agent-fail2","description":"Odd result","status":"failed","result":"plain","createdAt":"2026-01-04T00:00:00.000Z","updatedAt":"2026-01-04T00:10:00.000Z"},
 {"id":"ct-agent-emoji","description":"Long prompt","prompt":"${a999}😀 tail","status":"completed","createdAt":"2026-01-06T00:00:00.000Z","updatedAt":"2026-01-06T00:00:00.000Z"},
 {"id":"ct-agent-jsonl","description":"Logged","status":"completed","createdAt":"2026-01-07T00:00:00.000Z","updatedAt":"2026-01-07T00:00:00.000Z","messages":[{"role":"user","content":"memory"}]},
 {"id":"ct-agent-badlog","description":"Bad log","status":"failed","createdAt":"2026-01-08T00:00:00.000Z","updatedAt":"2026-01-08T00:00:00.000Z","messages":[{"role":"user","content":"memory wins","timestamp":1}]},
 {"id":"ct-agent-db","description":"In the database","status":"completed","createdAt":"2026-01-09T00:00:00.000Z","updatedAt":"2026-01-09T00:00:00.000Z","messages":[{"role":"user","content":"memory loses"}]},
 {"id":"ct-agent-ctx","description":"Has a parent message only","status":"failed","parentMessageId":"msg-x","createdAt":"2026-01-10T00:00:00.000Z","updatedAt":"2026-01-10T00:00:00.000Z"},
 {"id":"ct-agent-parent","description":"Parent thread gone","status":"failed","parentThreadId":"ct-agent-no-thread","parentMessageId":"msg-x","createdAt":"2026-01-10T00:00:00.000Z","updatedAt":"2026-01-10T00:00:00.000Z"},
 {"id":"ct-agent-odd","description":"Unknown status","status":"paused","createdAt":"2026-01-11T00:00:00.000Z","updatedAt":"2026-01-11T00:00:00.000Z"},
 {"description":"No id: not loaded","status":"completed"}
]
TASKS
cat >"$taskdir/logs/ct-agent-jsonl.jsonl" <<LOG
{"role":"user","content":"from disk","timestamp":"2026-01-07T00:00:01.000Z"}

{"role":"assistant","content":null,"timestamp":2}
"just a string"
[1,2]
{"role":"assistant","content":"$long"}
LOG
printf '%s\n%s\n' '{"role":"user","content":"fine"}' '{broken' >"$taskdir/logs/ct-agent-badlog.jsonl"
# G22: CT_G22_SCHED=1 seeds a cron job and the heartbeat on before boot,
# for TestCtG22Sched (run alone: no other test expects them).
if [ "${CT_G22_SCHED:-}" = 1 ]; then
	mkdir -p "$sandbox/.config/alma/cron" "$sandbox/data"
	printf '%s' '[{"id":"ct-g22-sched","name":"ct g22 sched","scheduleType":"every","schedule":"12h","executionMode":"main","payload":{"agentTurn":"x"},"enabled":true,"createdAt":"2026-01-01T00:00:00.000Z","updatedAt":"2026-01-01T00:00:00.000Z","lastRunAt":null,"lastRunResult":null,"runCount":0}]' >"$sandbox/.config/alma/cron/jobs.json"
	sqlite3 "$sandbox/data/chat_threads.db" "CREATE TABLE IF NOT EXISTS app_settings (id TEXT PRIMARY KEY DEFAULT 'default', settings_data TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL); INSERT INTO app_settings VALUES ('default', '{\"heartbeat\":{\"enabled\":true,\"intervalMinutes\":2}}', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z');"
fi
# G23: CT_G23_PLUGINS=1 seeds a disabled plugin before boot (its row, with an installUrl, and
# a denied record of one of its two permissions; loadPlugins grants the
# other), for TestCtPluginsDisabledIdleG23 (run alone).
if [ "${CT_G23_PLUGINS:-}" = 1 ]; then
	pd="$sandbox/.config/alma/plugins/ct-g23-off"
	mkdir -p "$pd" "$sandbox/data"
	printf '%s' '{"id":"ct-g23-off","name":"CT G23 Off","version":"1.2.3","description":"disabled at boot","author":{"name":"CT"},"main":"main.js","engines":{"alma":">=0.1.0"},"type":"tool","permissions":["settings:read","network:fetch"]}' >"$pd/manifest.json"
	printf '%s' 'module.exports = { activate() {} };' >"$pd/main.js"
	sqlite3 "$sandbox/data/chat_threads.db" "CREATE TABLE IF NOT EXISTS plugins (id TEXT PRIMARY KEY, name TEXT NOT NULL, version TEXT NOT NULL, description TEXT NOT NULL, author TEXT NOT NULL, icon TEXT, source TEXT NOT NULL, source_path TEXT NOT NULL, install_url TEXT, manifest TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1, settings TEXT NOT NULL DEFAULT '{}', installed_at TEXT NOT NULL, updated_at TEXT NOT NULL); CREATE TABLE IF NOT EXISTS plugin_permissions (id TEXT PRIMARY KEY, plugin_id TEXT NOT NULL REFERENCES plugins(id) ON DELETE CASCADE, permission TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'pending', granted_at TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE(plugin_id, permission)); INSERT INTO plugins VALUES ('ct-g23-off', 'CT G23 Off', '1.2.3', 'disabled at boot', 'CT', NULL, 'global', '$pd', 'https://github.com/ct/ct-g23-off', '{}', 0, '{\"k\":5}', '2001-02-03T04:05:06.000Z', '2001-02-03T04:05:07.000Z'); INSERT INTO plugin_permissions VALUES ('ct-g23-perm', 'ct-g23-off', 'settings:read', 'denied', NULL, '2001-02-03T04:05:06.000Z', '2001-02-03T04:05:06.000Z');"
fi
# G24: CT_G24_RECORDER=1 is the native app's launch (ALMA_NATIVE_BUNDLE=1:
# the recorder auto-starts) with the recorder's outside world faked, for
# TestCtActivityRecorderG24 (run alone, macOS): a settings section seeded
# before boot; the Swift helpers' compile cache seeded with Node's sources
# and stand-in binaries (contract/g24seed: OCR text and input events come
# from $sandbox/g24, so no swiftc, screen or input device is touched); the
# display shots from contract/fakecu (ALMA_TEST_FAKECU_FRAMES: the frame the
# test writes); the embedder's fake model, passes every 400 ms.
if [ "${CT_G24_RECORDER:-}" = 1 ]; then
	mkdir -p "$sandbox/data" "$sandbox/cu" "$sandbox/g24/frames"
	(cd "$root/server-go" && go build -o "$sandbox/cu/fakecu" ./contract/fakecu && go run ./contract/g24seed "$sandbox/.alma/cache/activity-recorder" "$sandbox/g24") || exit 1
	sqlite3 "$sandbox/data/chat_threads.db" "CREATE TABLE IF NOT EXISTS app_settings (id TEXT PRIMARY KEY DEFAULT 'default', settings_data TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL); INSERT INTO app_settings VALUES ('default', '{\"activityRecorder\":{\"enabled\":true,\"outputDir\":\"$sandbox/g24/records\",\"snapshotDebounceMs\":250,\"heartbeatIntervalMs\":3600000,\"idleThresholdMs\":3600000,\"visualCheckIntervalMs\":0,\"ocrEveryN\":1,\"browserPollIntervalMs\":0,\"sensitiveApps\":[\"com.1password.1password\",\"org.bitwarden.desktop\",\"com.ct.vault\"]}}', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z');"
	export ALMA_NATIVE_BUNDLE=1 ALMA_TEST_FAKECU_FRAMES=$sandbox/g24/frames ALMA_TEST_LOCAL_EMBEDDING=fake ALMA_TEST_ACTIVITY_EMBED_INTERVAL_MS=400
	export ALMA_CT_G24=$sandbox/g24
fi
# The terminals run a fixed shell that reads no rc file of the machine's user.
port=${CT_PORT:-23671}
authport=${CT_AUTH_PORT:-$((port + 1))}
export ALMA_TEST_AUTH_BASE=http://127.0.0.1:$authport
# Both servers read models.dev from this fixture instead of the network
# (mock-custom matches its llmgateway "custom" entry by substring).
export ALMA_TEST_MODELS_DEV=$root/server-go/contract/testdata/models-dev.json
# Node's plugin update checker (20 s after boot, and GET /api/plugins/updates)
# fetches the marketplace registry from GitHub: point it at a closed port.
export ALMA_TEST_PLUGIN_REGISTRY_URL=http://127.0.0.1:9/registry.json
# The Telegram brain sends a split reply's paragraphs without the human
# 1–2 s pause between them (both servers read it).
export ALMA_TEST_TELEGRAM_SPLIT_DELAY_MS=0
# B29: the generation mirror's `agrees` lines are debug output; the suite
# proves each read with them (TURNS only; nothing reads them otherwise).
# B31: no more ALMA_GEN_MIRROR_DEBUG (every read compared). The sampler runs
# as in production (1 read in 32 per site); TRACE writes the compared reads'
# `agrees` and an `unchecked` line for each read Go answered alone.
# CT_GEN_MIRROR_DEBUG=1 brings the full compare back for a run.
export ALMA_GEN_MIRROR_TRACE=1
if [ "${CT_GEN_MIRROR_DEBUG:-}" = 1 ]; then export ALMA_GEN_MIRROR_DEBUG=1; fi
# B32: a renderer path that is not there, so a preview of an existing .pptx
# fails the same way in both servers instead of starting Node's LibreOffice
# download (an external host): TestCtMediaB32.
export ALMA_PRESENTATION_RENDERER_PATH=$sandbox/no-renderer
# G23: Node writes its route table here (electron/route-table.ts) for
# TestCtNodeRouteTable.
export ALMA_NODE_ROUTE_TABLE=$sandbox/node-routes.json
# B33: the bun both servers resolve is $sandbox/bun/bun, missing until
# TestCtBunB33 writes a fake one (no machine bun runs); a gh that
# TestCtWorkspacesGitHubB33 writes to $sandbox/ghbin comes first on PATH
# (no test reaches GitHub). Both go with the sandbox.
export ALMA_TEST_BUN_PATH=$sandbox/bun/bun
# B69: the computer-use helper both servers resolve is $sandbox/cu/fakecu,
# there only while TestCtComputerUseB69 runs (contract/fakecu answers the
# daemon protocol without touching the desktop).
export ALMA_TEST_COMPUTER_USE_HELPER=$sandbox/cu/fakecu
# herdr-remote: a fixed per-launch token, so TestCtHerdrRemoteGo can send a
# well-formed /api/herdr-remote/<token>/<host>/… path (no tunnel is ever
# configured outside Electron: the answer is Node's unknown_host).
export ALMA_TEST_HERDR_REMOTE_TOKEN=ct-herdr-remote-token_0123456789
# herdr and herdr-core: the servers look for their sockets under
# XDG_RUNTIME_DIR, XDG_STATE_HOME and XDG_CONFIG_HOME (core-client.ts,
# client.ts), not only under HOME. A herdr-core the machine runs (WSL's
# ubuntu-wsl: /run/user/1000/herdr-core) put the hub online, and the
# herdr tests that expect herdr_unavailable got a real answer. The sandbox
# has no herdr.
mkdir -m 700 "$sandbox/run"
export XDG_RUNTIME_DIR=$sandbox/run
unset XDG_STATE_HOME XDG_CONFIG_HOME HERDR_SESSION HERDR_SOCKET_PATH HERDR_SOCKET HC_SOCKET HC_SESSION
mkdir -p "$sandbox/ghbin"
# A Herdr Core on this machine's PATH (~/.local/bin/herdr-core) would make
# herdr look installed: Node starts it at boot (and fails in the sandbox)
# and Go's offer gate (herdr.Availability) counts it. Such a folder is
# replaced by a copy of its links without herdr-core and hc.
np= n=0 oldifs=$IFS
IFS=:
for d in $PATH; do
	if [ -n "$d" ] && [ -e "$d/herdr-core" ]; then
		n=$((n + 1))
		c="$sandbox/pathbin$n"
		rm -rf "$c"
		mkdir -p "$c"
		for f in "$d"/*; do
			case ${f##*/} in herdr-core | hc) continue ;; esac
			ln -s "$f" "$c/${f##*/}"
		done
		d=$c
	fi
	np=${np:+$np:}$d
done
IFS=$oldifs
export PATH="$sandbox/ghbin:$np"
if curl -fs "http://127.0.0.1:$port/api/health" >/dev/null 2>&1; then
	echo "port $port is already serving; set CT_PORT"
	exit 1
fi
# The Go server is lazy by default (G23); the suite's go mode stays eager
# unless ALMA_GO_LAZY_NODE=1 asks for lazy, and the tests read the same value.
export ALMA_GO_LAZY_NODE=${ALMA_GO_LAZY_NODE:-0}
# G23: CT_G23_BOOT=<class> seeds one condition of lazy boot's audit before
# boot, for TestCtG23Boot (run alone, one class per launch): core, secrets
# and image wake Node (image 30 s after boot); resume (G51), hooks (G52),
# herdr (a Herdr Core state folder, nothing listening) and email leave Node
# down.
# resume and image need an existing database (a real one has had Go's schema
# and startup steps run): one lazy boot of the Go server on the empty sandbox
# first, stopped once it has booted; the rows go in after. It runs here, with
# the suite's environment (fixtures, PATH, XDG dirs) already set.
g23bpre() {
	pp=$((${CT_PORT:-23671} + 5))
	mkdir -p "$sandbox/data"
	HOME=$sandbox SHELL=/bin/sh ALMA_DATA_DIR=$sandbox/data ALMA_PORT=$pp ALMA_GO_LAZY_NODE=1 ALMA_NODE_SERVER=$tree/bin/server.mjs \
		"$cache/alma-server" >"$sandbox/preboot.log" 2>&1 &
	ppid=$!
	i=0
	until grep -q "Node not started" "$sandbox/preboot.log" 2>/dev/null; do
		i=$((i + 1))
		if [ $i -gt 300 ] || ! kill -0 $ppid 2>/dev/null; then
			echo "pre-boot did not finish"
			grep "GoLazy" "$sandbox/preboot.log" | head -5
			tail -20 "$sandbox/preboot.log"
			kill $ppid 2>/dev/null
			exit 1
		fi
		sleep 0.2
	done
	${g23bhook:-true} "$pp" || {
		echo "pre-boot hook failed"
		kill $ppid
		exit 1
	}
	kill $ppid
	wait $ppid 2>/dev/null
}
case "${CT_G23_BOOT:-}" in
herdr)
	mkdir -p "$sandbox/.local/state/herdr-core"
	;;
core)
	# herdr P1c (TestCtHerdrCoreStart): an installed Herdr Core, not
	# running, which is started at boot: a stub that logs its arguments to
	# core-start.log, takes a second and starts nothing.
	mkdir -p "$sandbox/.local/bin"
	printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/core-start.log"\nsleep 1\n' "$sandbox" >"$sandbox/.local/bin/herdr-core"
	chmod +x "$sandbox/.local/bin/herdr-core"
	;;
skills)
	# herdr P1 (TestCtHerdrSkillsBoot): agents' folders for the boot's skill
	# installs; pi holds the user's own alma-swarm, omp an old managed copy.
	mkdir -p "$sandbox/.claude" "$sandbox/.agents" "$sandbox/.pi/agent/skills/alma-swarm" "$sandbox/.omp/agent/skills/alma-send-file"
	printf 'my swarm\n' >"$sandbox/.pi/agent/skills/alma-swarm/SKILL.md"
	printf 'old\n<!-- alma-managed-skill: Alma keeps this file up to date. Edit a copy under another name to keep your changes. -->\n' >"$sandbox/.omp/agent/skills/alma-send-file/SKILL.md"
	;;
skills-off)
	# herdr P1 drift (TestCtHerdrSkillsSetting): the skills seed with
	# Settings → General → "Install Alma's skills for coding agents" off.
	# The go pre-boot runs first, before the agents' folders exist, so it
	# installs nothing.
	mkdir -p "$sandbox/data"
	[ "$mode" = node ] || g23bpre
	mkdir -p "$sandbox/.claude" "$sandbox/.agents" "$sandbox/.pi/agent/skills/alma-swarm" "$sandbox/.omp/agent/skills/alma-send-file"
	printf 'my swarm\n' >"$sandbox/.pi/agent/skills/alma-swarm/SKILL.md"
	printf 'old\n<!-- alma-managed-skill: Alma keeps this file up to date. Edit a copy under another name to keep your changes. -->\n' >"$sandbox/.omp/agent/skills/alma-send-file/SKILL.md"
	sqlite3 "$sandbox/data/chat_threads.db" "CREATE TABLE IF NOT EXISTS app_settings (id TEXT PRIMARY KEY DEFAULT 'default', settings_data TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL); INSERT OR REPLACE INTO app_settings (id, settings_data, created_at, updated_at) VALUES ('default', '{\"general\":{\"installAgentSkills\":false}}', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z');"
	;;
resume)
	mkdir -p "$sandbox/data"
	[ "$mode" = node ] || g23bpre
	sqlite3 "$sandbox/data/chat_threads.db" "CREATE TABLE IF NOT EXISTS chat_threads (id TEXT PRIMARY KEY, title TEXT NOT NULL, model TEXT, is_generating BOOLEAN DEFAULT FALSE, reasoning_effort TEXT DEFAULT 'medium', metadata TEXT DEFAULT '{}', created_at TEXT NOT NULL, updated_at TEXT NOT NULL); CREATE TABLE IF NOT EXISTS chat_messages (id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, parent_id TEXT, slot_id TEXT, depth INTEGER NOT NULL DEFAULT 0, message TEXT NOT NULL, timestamp TEXT NOT NULL, metadata TEXT DEFAULT '{}', created_at TEXT NOT NULL, updated_at TEXT NOT NULL, FOREIGN KEY (thread_id) REFERENCES chat_threads(id) ON DELETE CASCADE); INSERT INTO chat_threads (id, title, created_at, updated_at) VALUES ('ct-g23b-resume', 'ct g23b', strftime('%Y-%m-%dT%H:%M:%fZ','now'), strftime('%Y-%m-%dT%H:%M:%fZ','now')); INSERT INTO chat_messages (id, thread_id, depth, message, timestamp, created_at, updated_at) VALUES ('ct-g23b-m1', 'ct-g23b-resume', 0, '{\"id\":\"ct-g23b-m1\",\"role\":\"assistant\",\"parts\":[{\"type\":\"tool-bash\",\"toolCallId\":\"c1\",\"state\":\"input-available\",\"input\":{}}]}', strftime('%Y-%m-%dT%H:%M:%fZ','now'), strftime('%Y-%m-%dT%H:%M:%fZ','now'), strftime('%Y-%m-%dT%H:%M:%fZ','now'));"
	;;
secrets)
	mkdir -p "$sandbox/data"
	export ALMA_SAFE_STORAGE_KEY=Y3QtZzI0LXRlc3Qta2V5LW5vdC1hLXJlYWwtb25lISE=
	sqlite3 "$sandbox/data/chat_threads.db" "CREATE TABLE IF NOT EXISTS secrets (name TEXT PRIMARY KEY, encrypted_value TEXT NOT NULL, note TEXT, env INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL, updated_at TEXT NOT NULL); INSERT INTO secrets VALUES ('CT_G23', 'plain:Y3Q=', NULL, 1, '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z');"
	;;
hooks)
	mkdir -p "$sandbox/.config/alma"
	printf '%s' '{"hooks":{"app.ready":[{"hooks":[{"type":"command","command":"true"}]}]}}' >"$sandbox/.config/alma/hooks.json"
	;;
image)
	mkdir -p "$sandbox/data"
	[ "$mode" = node ] || g23bpre
	sqlite3 "$sandbox/data/chat_threads.db" "CREATE TABLE IF NOT EXISTS chat_threads (id TEXT PRIMARY KEY, title TEXT NOT NULL, model TEXT, is_generating BOOLEAN DEFAULT FALSE, reasoning_effort TEXT DEFAULT 'medium', metadata TEXT DEFAULT '{}', created_at TEXT NOT NULL, updated_at TEXT NOT NULL); CREATE TABLE IF NOT EXISTS chat_messages (id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, parent_id TEXT, slot_id TEXT, depth INTEGER NOT NULL DEFAULT 0, message TEXT NOT NULL, timestamp TEXT NOT NULL, metadata TEXT DEFAULT '{}', created_at TEXT NOT NULL, updated_at TEXT NOT NULL, FOREIGN KEY (thread_id) REFERENCES chat_threads(id) ON DELETE CASCADE); INSERT INTO chat_threads (id, title, created_at, updated_at) VALUES ('ct-g23b-image', 'ct g23b', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z'); INSERT INTO chat_messages (id, thread_id, depth, message, timestamp, created_at, updated_at) VALUES ('ct-g23b-i1', 'ct-g23b-image', 0, '{\"id\":\"ct-g23b-i1\",\"role\":\"user\",\"parts\":[{\"type\":\"file\",\"mediaType\":\"image/png\",\"url\":\"data:image/png;base64,iVBORw0KGgo=\"}]}', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z');"
	;;
email)
	mkdir -p "$sandbox/data"
	sqlite3 "$sandbox/data/chat_threads.db" "CREATE TABLE IF NOT EXISTS email_accounts (id TEXT PRIMARY KEY, name TEXT NOT NULL, email TEXT NOT NULL, imap_host TEXT NOT NULL, imap_port INTEGER NOT NULL DEFAULT 993, imap_secure INTEGER NOT NULL DEFAULT 1, smtp_host TEXT NOT NULL, smtp_port INTEGER NOT NULL DEFAULT 465, smtp_secure INTEGER NOT NULL DEFAULT 1, username TEXT NOT NULL, password TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1, notify INTEGER NOT NULL DEFAULT 1, last_uid INTEGER NOT NULL DEFAULT 0, uid_validity TEXT, last_checked_at TEXT, status TEXT NOT NULL DEFAULT 'unknown', status_error TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL); INSERT INTO email_accounts (id, name, email, imap_host, imap_port, imap_secure, smtp_host, smtp_port, smtp_secure, username, password, created_at, updated_at) VALUES ('ct-g23b-mail', 'ct', 'ct@example.invalid', '127.0.0.1', 9, 0, '127.0.0.1', 9, 0, 'ct', 'ct', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z');"
	;;
esac
# G51: CT_G51_RECOVERY=1 (go mode) seeds two threads a quit cut off, for
# TestCtG51Recovery: ct-g51-gen was generating (its last message the
# user's), ct-g51-tool has an interrupted tool call. Their provider, made
# through the pre-boot's API, reaches a mock (contract/g51llm) on a fixed
# port, which is up before the server boots.
g51seed() {
	curl -fsS -X POST -H 'Content-Type: application/json' "http://127.0.0.1:$1/api/providers" \
		-d "{\"id\":\"ct-g51\",\"name\":\"CT g51\",\"type\":\"custom\",\"apiKey\":\"ct-key\",\"baseURL\":\"http://127.0.0.1:$g51port/v1\",\"enabled\":true,\"models\":[\"mock-custom\"],\"apiFormat\":\"openai-chat\"}" >/dev/null
}
if [ "${CT_G51_RECOVERY:-}" = 1 ]; then
	[ "$mode" = node ] && { echo "CT_G51_RECOVERY: go mode only"; exit 1; }
	g51port=$((${CT_PORT:-23671} + 6))
	(cd "$root/server-go" && go build -o "$sandbox/g51llm" ./contract/g51llm) || exit 1
	"$sandbox/g51llm" "127.0.0.1:$g51port" >"$sandbox/g51llm.log" 2>&1 &
	g51pid=$!
	mkdir -p "$sandbox/data"
	g23bhook=g51seed g23bpre
	ts="strftime('%Y-%m-%dT%H:%M:%fZ','now','-2 minutes')"
	ts2="strftime('%Y-%m-%dT%H:%M:%fZ','now','-1 minutes')"
	sqlite3 "$sandbox/data/chat_threads.db" "INSERT INTO chat_threads (id, title, model, is_generating, metadata, created_at, updated_at) VALUES
 ('ct-g51-gen', 'ct g51 gen', 'ct-g51:mock-custom', 1, '{\"activePath\":[\"ct-g51-g1\"]}', $ts, $ts2),
 ('ct-g51-tool', 'ct g51 tool', 'ct-g51:mock-custom', 0, '{\"activePath\":[\"ct-g51-t1\",\"ct-g51-t2\"]}', $ts, $ts2);
INSERT INTO chat_messages (id, thread_id, parent_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES
 ('ct-g51-g1', 'ct-g51-gen', NULL, 0, '{\"id\":\"ct-g51-g1\",\"role\":\"user\",\"parts\":[{\"type\":\"text\",\"text\":\"ct-g51 start the task\"}]}', $ts, '{}', $ts, $ts),
 ('ct-g51-t1', 'ct-g51-tool', NULL, 0, '{\"id\":\"ct-g51-t1\",\"role\":\"user\",\"parts\":[{\"type\":\"text\",\"text\":\"ct-g51 list files\"}]}', $ts, '{}', $ts, $ts),
 ('ct-g51-t2', 'ct-g51-tool', 'ct-g51-t1', 1, '{\"id\":\"ct-g51-t2\",\"role\":\"assistant\",\"parts\":[{\"type\":\"text\",\"text\":\"ct-g51 working\"},{\"type\":\"tool-bash\",\"toolCallId\":\"c1\",\"state\":\"input-available\",\"input\":{\"command\":\"ls\"}}]}', $ts2, '{}', $ts2, $ts2);" || exit 1
fi
# G52: CT_G52_APPREADY=1 seeds hooks.json with app.ready rules for
# TestCtG52AppReady: a rule whose second command exits 2 (its third never
# runs), one matching "" and one that does not. Each run command appends
# to $HOME/ct-g52.log; the first saves its stdin.
if [ "${CT_G52_APPREADY:-}" = 1 ]; then
	mkdir -p "$sandbox/.config/alma"
	cat >"$sandbox/.config/alma/hooks.json" <<'G52EOF'
{"hooks":{"app.ready":[
 {"hooks":[
  {"type":"command","command":"cat >\"$HOME/ct-g52.in\"; echo \"a $ALMA_HOOK\" >>\"$HOME/ct-g52.log\""},
  {"type":"command","command":"echo off >>\"$HOME/ct-g52.log\"","enabled":false},
  {"type":"command","command":"echo ct-g52 stderr >&2; exit 2"},
  {"type":"command","command":"echo c >>\"$HOME/ct-g52.log\""}]},
 {"matcher":"^$","hooks":[{"type":"command","command":"echo r2 >>\"$HOME/ct-g52.log\"","timeout":5000}]},
 {"matcher":"x","hooks":[{"type":"command","command":"echo r3 >>\"$HOME/ct-g52.log\""}]}
],"tool.before":[{"matcher":"Bash","hooks":[{"type":"command","command":"true"}]}]}}
G52EOF
fi
approval=${CT_TOOL_APPROVAL:-auto}
case $mode in
node)
	HOME=$sandbox SHELL=/bin/sh ALMA_DATA_DIR=$sandbox/data ALMA_PORT=$port ALMA_TOOL_APPROVAL=$approval ALMA_SERVER_BROWSER=${ALMA_SERVER_BROWSER:-0} ALMA_TEST_AZURE_HTTP=1 \
		ALMA_CT_FINISH_HOLD_MS=1500 node bin/server.mjs >"$sandbox/server.log" 2>&1 &
	;;
go | go-proxy)
	routes=${ALMA_GO_ROUTES:-all}
	[ "$mode" = go-proxy ] && routes=off
	HOME=$sandbox SHELL=/bin/sh ALMA_DATA_DIR=$sandbox/data ALMA_PORT=$port ALMA_TOOL_APPROVAL=$approval ALMA_SERVER_BROWSER=${ALMA_SERVER_BROWSER:-0} ALMA_TEST_AZURE_HTTP=1 \
		ALMA_NODE_SERVER=$tree/bin/server.mjs ALMA_GO_ROUTES=$routes ALMA_CT_ROW_HOLD_MS=1500 ALMA_CT_FINISH_HOLD_MS=1500 ALMA_CT_SHADOW_READS=1 \
		"$cache/alma-server" >"$sandbox/server.log" 2>&1 &
	;;
esac
pid=$!
i=0
until curl -fs "http://127.0.0.1:$port/api/health" >/dev/null 2>&1; do
	i=$((i + 1))
	if [ $i -gt 300 ] || ! kill -0 $pid 2>/dev/null; then
		echo "server did not start"
		tail -40 "$sandbox/server.log"
		exit 1
	fi
	sleep 0.2
done
t2=$(date +%s)

cd "$root/server-go"
status=0
v=
[ "${CT_VERBOSE:-}" = 1 ] && v=-v
ALMA_CT_URL=http://127.0.0.1:$port ALMA_CT_AUTH_PORT=$authport ALMA_CT_SERVER=$mode ALMA_CT_TOOL_APPROVAL=$approval ALMA_CT_DATA=$sandbox/data ALMA_CT_SERVER_LOG=$sandbox/server.log go test -tags contract -count=1 $v \
	-run "${CT_RUN:-.}" -timeout "${CT_TIMEOUT:-30m}" ./contract/... || status=$?
t3=$(date +%s)
if [ $status -ne 0 ]; then
	echo "--- server log tail"
	tail -80 "$sandbox/server.log"
fi
echo "contract: build $((t1 - t0))s, boot $((t2 - t1))s, tests $((t3 - t2))s"
[ -n "${CT_LOG:-}" ] && cp "$sandbox/server.log" "$CT_LOG"
exit $status
