package herdr

// The chats' goals and loops on the Go runtime (index.ts ongoingDetails,
// goesOn, agyOngoing, GET /api/herdr/ongoing): keep-going.ts's scan of each
// Claude Code, Codex, pi or omp chat's transcript, and of each agy chat's cron jobs,
// by pane.

import (
	"net/http"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// sessionAgent is p.agent_session?.agent ?? p.agent (else empty), where only a
// string can name claude or codex.
func sessionAgent(p *jsonx.Object) string {
	v := ccGet(p.Val("agent_session"), "agent")
	if v == nil {
		v = p.Val("agent")
	}
	s, _ := v.(string)
	return s
}

// ongoingTranscript is the pane's transcript when its agent is Claude Code,
// Codex, pi or omp and the transcript is in that agent's own format
// (herdrtranscript.OngoingKind, which it returns too).
func (r *Runtime) ongoingTranscript(paneID, agent string) (PaneTranscript, string, bool) {
	kind := herdrtranscript.OngoingKind(agent)
	if kind == "" {
		return PaneTranscript{}, "", false
	}
	r.Transcripts.Prepare(paneID)
	found := r.Transcripts.For(paneID)
	if found.Code != "" || found.Format != kind {
		return PaneTranscript{}, "", false
	}
	return found, kind, true
}

// OngoingDetails is ongoingDetails: the goal and loop of each chat on this
// machine (only one pane's, given one), by pane, for their Goal chips.
func (r *Runtime) OngoingDetails(only string) *jsonx.Object {
	out := jsonx.NewObject()
	for _, v := range asAnyList(ccGet(r.snapshot(), "panes")) {
		p := objOf(v)
		if p == nil {
			continue
		}
		id, _ := p.Val("pane_id").(string)
		if only != "" && id != only || r.Router.remoteAddress(id) != "" {
			continue
		}
		agent := sessionAgent(p)
		if agent == "agy" {
			if l := r.agyOngoing(id, p, false); l != nil {
				d := herdrtranscript.OngoingDetail{Loop: l}
				out.Set(id, d.JS())
			}
			continue
		}
		found, kind, ok := r.ongoingTranscript(id, agent)
		if !ok {
			continue
		}
		if d := r.Ongoing.Detail(kind, found.Path, found.SessionID, r.o.Now()); d != nil {
			out.Set(id, d.JS())
		}
	}
	return out
}

// GoesOn is goesOn: whether the pane's agent has a loop still scheduled or
// a goal not yet reached. A long transcript is read whole first.
func (r *Runtime) GoesOn(paneID string) bool {
	p := r.PaneSession(paneID)
	if p == nil {
		return false
	}
	agent := sessionAgent(p)
	// Quitting agy ends its cron jobs.
	if agent == "agy" {
		return r.agyOngoing(paneID, p, true) != nil
	}
	found, kind, ok := r.ongoingTranscript(paneID, agent)
	if !ok {
		return false
	}
	return r.Ongoing.OfWhole(kind, found.Path, found.SessionID) != ""
}

// agyCronSeen is what an agy task panel last said: how many cron jobs
// run (AgyScreenCrons), read at most every 5 s.
type agyCronSeen struct {
	at    float64
	n     int
	known bool
}

// agyCronScreens is the agy panes' agyCronSeen, by pane.
type agyCronScreens struct {
	mu sync.Mutex
	m  map[string]agyCronSeen
}

// agyOngoing is agyOngoing: an agy chat's cron job that fires next. Its
// transcript says which it started and which ended, its screen how many
// still run. whole: a long transcript is read whole first.
func (r *Runtime) agyOngoing(paneID string, p *jsonx.Object, whole bool) *herdrtranscript.OngoingLoop {
	var session string
	if r.Sources != nil && r.Sources.Agy != nil {
		if f, ok := r.Sources.Agy.Get(paneID); ok {
			session = f.ID
		}
	}
	if session == "" {
		session, _ = routeField(p, "agent_session", "value").(string)
	}
	if session == "" {
		return nil
	}
	file := ""
	if r.Router.remoteAddress(paneID) != "" {
		// On another machine, a WSL distro: the copy of it.
		r.Transcripts.Prepare(paneID)
		if found := r.Transcripts.For(paneID); found.Code == "" {
			file = found.Path
		}
	} else {
		file = herdrtranscript.FindAgyTranscript(session, herdrtranscript.AgyDataDirs(r.o.Home, r.o.Getenv))
	}
	if file == "" {
		return nil
	}
	var crons []herdrtranscript.AgyCron
	if whole {
		crons = r.Ongoing.AgyCronsWhole(file)
	} else {
		crons = r.Ongoing.AgyCrons(file)
	}
	if len(crons) == 0 {
		return nil
	}
	now := r.o.Now()
	screens := &r.agyCrons
	screens.mu.Lock()
	if screens.m == nil {
		screens.m = map[string]agyCronSeen{}
	}
	seen, ok := screens.m[paneID]
	screens.mu.Unlock()
	if !ok || seen.at <= now-5_000 {
		seen = agyCronSeen{at: now}
		if r.Sources != nil && r.Sources.Readers != nil && r.Sources.Readers.Call != nil {
			if res, err := r.Sources.Readers.Call("pane.read", obj("pane_id", paneID, "source", "visible", "format", "text"), 3*time.Second); err == nil {
				if text, ok := paneReadText(res); ok && text != "" {
					seen.n, seen.known = herdrtranscript.AgyScreenCrons(text)
				}
			}
		}
		screens.mu.Lock()
		screens.m[paneID] = seen
		for id, e := range screens.m {
			if e.at <= now-60_000 {
				delete(screens.m, id)
			}
		}
		screens.mu.Unlock()
	}
	return herdrtranscript.AgyLoop(crons, seen.n, seen.known, now)
}

func (s *Service) registerOngoingRoutes(reg *router.Registry) {
	reg.Handle(http.MethodGet, "/api/herdr/ongoing", Group, false, s.ongoingRoute)
}

// ongoingRoute is GET /api/herdr/ongoing[?pane=]: each chat's goal and
// loop, as its agent keeps them, by pane id: the chip in its header and
// the mark on its row.
func (s *Service) ongoingRoute(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	pane := ""
	if vals := r.URL.Query()["pane"]; len(vals) == 1 {
		pane = vals[0]
	}
	rt := s.Runtime
	httpx.JSON(w, r, http.StatusOK, obj("ongoing", rt.OngoingDetails(pane), "now", rt.o.Now()))
	return nil
}
