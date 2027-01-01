#!/bin/sh
# alma-server: the Linux package's launcher (scripts/build-server-package.ts
# copies it to bin/alma-server).
#
# It runs the newest copy of the server on this machine: the package's own,
# or one the self-updater (electron/headless/self-update.ts) unpacked into
# <data dir>/server/versions/<version>/. A newer package (a new Docker image,
# a new tarball) wins over older downloaded versions.
#
# `alma-server` (serve) stays in the foreground as the copy's supervisor, so
# it works the same in a terminal, under systemd and as a container's
# command: signals go to the server, and its exit status is the server's.
# When the server exits with 75 (a new version is in place) it starts the
# newest copy again. A downloaded version that exits with an error before it
# was up for 30 s (the updater writes <copy>/.ok then) is marked bad
# (versions/<version>.bad), never picked again, and the previous copy runs.
#
# Run as ALMA_SERVER_SUPERVISED=1, it is one copy's own start: the Go server
# in front of Node, or Node alone with ALMA_GO_SERVER=0.

self=$(readlink -f "$0")
root=$(dirname "$(dirname "$self")")

if [ "${ALMA_SERVER_SUPERVISED:-}" = 1 ]; then
    unset ALMA_SERVER_SUPERVISED
    export ALMA_SERVER_HOME="$root"
    if [ -x "$root/go/alma-server" ] && [ "${ALMA_GO_SERVER:-}" != 0 ]; then
        ALMA_NODE_BIN="$root/runtime/node" ALMA_NODE_SERVER="$root/lib/server.mjs" exec "$root/go/alma-server" "$@"
    fi
    exec "$root/runtime/node" "$root/lib/server.mjs" "$@"
fi

# The command, and the data directory the server will use (cli.ts and
# electron-shim.ts's getDefaultUserDataPath).
command=serve
seen=
data=
expect=
for a in "$@"; do
    if [ -n "$expect" ]; then
        [ "$expect" = data ] && data=$a
        expect=
        continue
    fi
    case $a in
        -h | --help | -v | --version) command=other ;;
        -p | --port | --token | --relay) expect=value ;;
        --data-dir) expect=data ;;
        --data-dir=*) data=${a#--data-dir=} ;;
        -*) ;;
        *)
            if [ -z "$seen" ]; then
                seen=1
                [ "$a" = serve ] || command=other
            fi
            ;;
    esac
done
[ -n "$data" ] || data=${ALMA_DATA_DIR:-}
[ -n "$data" ] || data="${XDG_DATA_HOME:-$HOME/.local/share}/alma"
case $data in /*) ;; *) data="$PWD/$data" ;; esac
versions="$data/server/versions"

is_version() {
    case $1 in
        *[!0-9.]* | *.*.*.* | .* | *. | *..*) return 1 ;;
        [0-9]*.[0-9]*.[0-9]*) return 0 ;;
    esac
    return 1
}

# $1 is a newer X.Y.Z than $2.
newer() {
    [ "$1" = "$2" ] && return 1
    is_version "$2" || return 1
    [ "$(printf '%s\n%s\n' "$1" "$2" | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1)" = "$1" ]
}

# A downloaded copy the launcher may start.
usable() {
    is_version "$2" || return 1
    [ -e "$versions/$2.bad" ] && return 1
    [ -x "$1/bin/alma-server" ] && [ -x "$1/runtime/node" ] && [ -f "$1/lib/server.mjs" ] || return 1
    [ "$(cat "$1/VERSION" 2>/dev/null)" = "$2" ]
}

# best_dir, best_v: the newest copy (the package's own on a tie). When this
# launcher's own copy was removed under it, any downloaded one is better.
pick() {
    best_dir=$root
    best_v=$(cat "$root/VERSION" 2>/dev/null)
    gone=
    [ -x "$root/bin/alma-server" ] || gone=1
    for d in "$versions"/*; do
        v=${d##*/}
        usable "$d" "$v" || continue
        if [ -n "$gone" ] || newer "$v" "$best_v"; then
            gone=
            best_dir=$d
            best_v=$v
        fi
    done
}

pick
if [ "$command" != serve ]; then
    ALMA_SERVER_SUPERVISED=1 exec "$best_dir/bin/alma-server" "$@"
fi

export ALMA_SERVER_VERSIONS="$versions"
child=
stopping=
forward() {
    stopping=1
    [ -n "$child" ] && kill "-$1" "$child" 2>/dev/null
}
trap 'forward TERM' TERM
trap 'forward INT' INT
trap 'forward HUP' HUP

suspect=
while :; do
    [ -n "$stopping" ] && exit 0
    pick
    started=$(date +%s)
    # The explicit <&0: a background job's stdin is /dev/null otherwise.
    ALMA_SERVER_SUPERVISED=1 "$best_dir/bin/alma-server" "$@" <&0 &
    child=$!
    while :; do
        wait "$child"
        code=$?
        # A trapped signal ends wait early; the server is still stopping.
        if [ "$code" -gt 128 ] && kill -0 "$child" 2>/dev/null; then continue; fi
        break
    done
    child=
    [ -n "$stopping" ] && exit "$code"
    quick=
    [ $(($(date +%s) - started)) -lt 60 ] && quick=1

    if [ "$code" -eq 75 ]; then
        suspect=
        # Something restarting at once over and over must not spin.
        [ $(($(date +%s) - started)) -lt 10 ] && sleep 5
        continue
    fi
    if [ "$code" -ne 0 ] && [ "$best_dir" != "$root" ] && [ ! -e "$best_dir/.ok" ]; then
        echo "alma-server: Alma $best_v exited with status $code before it was up; starting the previous version." >&2
        echo "exit status $code at $(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$versions/$best_v.bad"
        suspect=$best_v
        continue
    fi
    # The previous version fails the same way: it's the arguments or the
    # machine, not the new version.
    if [ -n "$suspect" ] && [ "$code" -ne 0 ] && [ -n "$quick" ]; then
        rm -f "$versions/$suspect.bad"
        echo "alma-server: Alma $best_v exited with status $code too; Alma $suspect is not marked bad." >&2
    fi
    exit "$code"
done
