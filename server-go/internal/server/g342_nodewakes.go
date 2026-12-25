package server

// G342: what still wakes Node, as the app's analytics see it. Each wake
// of the lazy Node child ("[GoLazy] wake <reason>") is kept in a short
// ring with its reason cleaned of anything a user typed or owns (ids,
// file paths, addresses, error text), and GET /api/server/node-wakes
// hands the ring to the native app, which sends each as the
// server_node_woke event when its analytics are on. The log line stays
// as it was; a user's log only showed the wakes of one machine.
// Kill switch ALMA_GO_NODE_WAKES=0 (the route answers 404; the app
// stops asking).

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodechild"
	"github.com/yetone/alma/server-go/internal/router"
)

// wakeRingMax is how many wakes the ring keeps (oldest dropped).
const wakeRingMax = 64

// wakeRec is one wake as the route gives it.
type wakeRec struct {
	Seq    int    `json:"seq"`
	At     int64  `json:"at"` // unix ms
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
}

// wakeRing is the wakes of this server's run. run names the run, so an
// app that kept a seq from an earlier server starts over.
type wakeRing struct {
	mu   sync.Mutex
	run  string
	seq  int
	list []wakeRec
	now  func() time.Time
}

func newWakeRing() *wakeRing {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return &wakeRing{run: hex.EncodeToString(b), now: time.Now}
}

func (w *wakeRing) add(reason string) {
	kind, clean := cleanWakeReason(reason)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seq++
	w.list = append(w.list, wakeRec{Seq: w.seq, At: w.now().UnixMilli(), Kind: kind, Reason: clean})
	if len(w.list) > wakeRingMax {
		w.list = append([]wakeRec(nil), w.list[len(w.list)-wakeRingMax:]...)
	}
}

// since is the wakes after seq after (every kept one when run is not
// this run's).
func (w *wakeRing) since(run string, after int) (string, int, []wakeRec) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if run != w.run {
		after = 0
	}
	out := []wakeRec{}
	for _, r := range w.list {
		if r.Seq > after {
			out = append(out, r)
		}
	}
	return w.run, w.seq, out
}

// wireNodeWakes hooks the ring into the child's config (nil when off).
func (s *Server) wireNodeWakes(c *nodechild.Config) *wakeRing {
	if os.Getenv("ALMA_GO_NODE_WAKES") == "0" {
		return nil
	}
	w := newWakeRing()
	prev := c.OnWake
	c.OnWake = func(reason string) {
		w.add(reason)
		if prev != nil {
			prev(reason)
		}
	}
	return w
}

func (s *Server) registerNodeWakes(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/server/node-wakes", "node-wakes", false, s.nodeWakesRoute)
}

// nodeWakesRoute is GET /api/server/node-wakes?run=&after=:
// {run, seq, wakes:[{seq, at, kind, reason}]}.
func (s *Server) nodeWakesRoute(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.nodeWakes == nil { // off: answered here, as asking Node would wake it
		httpx.JSON(w, r, http.StatusNotFound, map[string]any{"error": "node wakes are off"})
		return nil
	}
	q := r.URL.Query()
	after, _ := strconv.Atoi(q.Get("after"))
	run, seq, list := s.nodeWakes.since(q.Get("run"), after)
	httpx.JSON(w, r, http.StatusOK, map[string]any{"run": run, "seq": seq, "wakes": list})
	return nil
}

// wakeCut: reasons whose tail is error text or a value of the user's.
var wakeCut = []string{"boot: team tables", "team host", "remote host report", "startup recovery unreadable", "scheduled sends unreadable", "thread loops unreadable"}

var (
	wakeUUID   = lazyre.New(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	wakeIP     = lazyre.New(`[0-9]{1,3}(\.[0-9]{1,3}){3}(:[0-9]+)?`)
	wakeLongID = lazyre.New(`[A-Za-z0-9_-]*[0-9][A-Za-z0-9_-]{11,}`)
	wakeHost   = lazyre.New(`[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+`)
	// wakeFiles are Alma's own file names a reason may give.
	wakeFiles = map[string]bool{"hooks.json": true, "jobs.json": true, "mcp.json": true, "settings.json": true, "package.json": true, "go-plugin-live.json": true, "go-plugin-lists.json": true, "tasks.json": true}
)

// cleanWakeReason is the reason as the event carries it: the kind is its
// first word ("boot", "route", "proxy", "bridge", "ws", ...), and the
// reason keeps only code-given words.
func cleanWakeReason(reason string) (kind, clean string) {
	r := strings.TrimSpace(reason)
	for _, p := range wakeCut {
		if strings.HasPrefix(r, p) {
			r = p
			break
		}
	}
	fields := strings.Fields(r)
	for i, f := range fields {
		switch {
		case strings.HasPrefix(f, "/api/") || strings.HasPrefix(f, "/ws/") || f == "/api" || f == "/ws":
			fields[i] = cleanWakePath(f)
		case strings.ContainsAny(f, `/\`) || strings.Contains(f, "@"):
			fields[i] = ":path"
		}
	}
	r = strings.Join(fields, " ")
	r = wakeUUID.ReplaceAllString(r, ":id")
	r = wakeIP.ReplaceAllString(r, ":addr")
	if !strings.HasPrefix(r, "bridge ") { // a bridge reason is Go's own func names
		r = wakeHost.ReplaceAllStringFunc(r, func(h string) string {
			if wakeFiles[h] {
				return h // Alma's own file name, not a host
			}
			return ":host"
		})
	}
	r = wakeLongID.ReplaceAllString(r, ":id")
	if len(r) > 160 {
		cut := 160
		for cut > 0 && !utf8.RuneStart(r[cut]) {
			cut--
		}
		r = r[:cut]
	}
	if len(fields) > 0 {
		kind = strings.TrimSuffix(fields[0], ":")
	}
	if kind == ":path" || kind == "" {
		kind = "other"
	}
	return kind, r
}

// cleanWakePath keeps a route's own words (routeWords, from Node's
// routes): any other segment (an id, a name) is ":x", a workspace file's
// path is cut, and the path stops after six segments.
func cleanWakePath(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		if i == 0 || s == ":id" {
			continue
		}
		if !routeWords[s] {
			segs[i] = ":x"
			continue
		}
		// /api/workspaces/:id/files/{*filePath}: the rest is the file.
		if (s == "files" || s == "files-binary") && i >= 2 && strings.HasPrefix(segs[i-1], ":") && i+1 < len(segs) {
			segs = append(segs[:i+1], "…")
			break
		}
	}
	if len(segs) > 7 {
		segs = append(segs[:7], "…")
	}
	return strings.Join(segs, "/")
}
