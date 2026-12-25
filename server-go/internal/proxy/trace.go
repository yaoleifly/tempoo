package proxy

import (
	"log"
	"net/http"
	"os"
	"runtime"
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// traceOn is ALMA_GO_BRIDGE_TRACE=1: each request Go hands to Node is
// logged (G18's tally of what still reaches the Node server unmatched).
var traceOn = os.Getenv("ALMA_GO_BRIDGE_TRACE") == "1"

var idSegment = lazyre.New(`^[A-Za-z0-9_.:%-]*[0-9][A-Za-z0-9_.:%-]*$`)

// TracePath is the URL path with each segment holding a digit (ids, dates,
// ports) written ":id", so one route counts once.
func TracePath(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		if len(s) >= 6 && idSegment.MatchString(s) {
			segs[i] = ":id"
		}
	}
	return strings.Join(segs, "/")
}

// Trace logs "[GoProxy] <why> <METHOD> <path>" when tracing is on; why is
// unmatched (no Go route), defer (a Go route handed it back) or ws.
func Trace(why string, r *http.Request) {
	if !traceOn {
		return
	}
	log.Printf("[GoProxy] %s %s %s", why, r.Method, TracePath(r.URL.Path))
}

// TraceBridge logs "[GoBridge] <call> <- <caller>" when tracing is on: one
// nodebridge call into Node (G18d's tally of what a Go route still reaches
// Node for). call is the outermost nodebridge function on the stack, caller
// the function that called it. It is called from the bridge's address
// lookup (server.nodeAddr).
func TraceBridge() {
	if !traceOn {
		return
	}
	call, caller := bridgeCall(4) // runtime.Callers, bridgeCall, TraceBridge, nodeAddr
	log.Printf("[GoBridge] %s <- %s", call, caller)
}

// BridgeCall names the nodebridge call on the stack, as TraceBridge logs
// it ("nodebridge.(*Client).Get <- settings.(*Service).Put"), for a caller
// one frame below the bridge's address lookup (G19's wake reasons).
func BridgeCall() string {
	call, caller := bridgeCall(4) // runtime.Callers, bridgeCall, BridgeCall, nodeAddr
	return call + " <- " + caller
}

func bridgeCall(skip int) (call, caller string) {
	pcs := make([]uintptr, 32)
	n := runtime.Callers(skip, pcs)
	frames := runtime.CallersFrames(pcs[:n])
	// G435: with no nodebridge function on the stack (the address asked
	// for outside the bridge), the first two frames past the server's own
	// address lookup name it, where the reason said only "bridge <-".
	var outside []string
	for {
		f, more := frames.Next()
		if strings.Contains(f.Function, "/internal/nodebridge.") {
			call = strings.TrimSuffix(shortFunc(f.Function), "-fm")
		} else if call != "" {
			caller = shortFunc(f.Function)
			if !bridgeWrappers[strings.TrimSuffix(caller, "-fm")] {
				break
			}
		} else if fn := strings.TrimSuffix(shortFunc(f.Function), "-fm"); fn != "" && !bridgeLookups[fn] && len(outside) < 2 {
			outside = append(outside, fn)
		}
		if !more {
			break
		}
	}
	if call == "" && len(outside) > 0 {
		call = outside[0]
		if len(outside) > 1 {
			caller = outside[1]
		}
	}
	return call, caller
}

// bridgeLookups are the server's address lookup the bridge calls, below
// the bridge's own frames (bridgeCall skips the ones under them).
var bridgeLookups = map[string]bool{
	"server.(*Server).nodeAddrWhy":  true,
	"server.(*Server).nodeAddr":     true,
	"server.(*Server).nodeAddrFor":  true,
	"server.(*Server).bridgeDemand": true,
}

// bridgeWrappers pass every op of one Node host through (G350): the wake
// reason names the function that called them instead, as "ThreadsRT <-
// threadsRT" said nothing of which thread op woke Node.
var bridgeWrappers = map[string]bool{
	"threadshttp.(*Service).threadsRT":     true,
	"threadshttp.(*Service).threadsRTLong": true,
	"server.(*Server).pluginsHost":         true,
	"plugins.(*Service).op":                true,
	// G352: the personal agent's host ops (feed calls Call itself).
	"personal.(*NodeHost).op":    true,
	"personal.(*NodeHost).quick": true,
	"personal.(*NodeHost).str":   true,
}

// shortFunc drops the import path: "nodebridge.(*Client).Get".
func shortFunc(fn string) string {
	if i := strings.LastIndex(fn, "/"); i >= 0 {
		fn = fn[i+1:]
	}
	return fn
}
