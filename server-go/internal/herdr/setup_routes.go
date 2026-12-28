package herdr

// G148: the setup routes that were Node's alone (index.ts: POST
// /api/herdr/setup/onboard, /agents/install and /agents/dismiss; GET and
// POST /api/herdr/migrate) on the Go runtime. With herdr on Go, Node runs
// no herdr service and answered them 404: a first setup could not install
// Herdr Core with Claude Code, and the old herdr's chats could not move
// into Herdr Core.

import (
	"errors"
	"log"
	"net/http"
	"sync"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

func (s *Service) registerSetupRoutes(r *router.Registry) {
	r.Handle(http.MethodPost, "/api/herdr/setup/onboard", Group, true, s.onboardRoute)
	r.Handle(http.MethodPost, "/api/herdr/agents/install", Group, true, s.agentsInstallRoute)
	r.Handle(http.MethodPost, "/api/herdr/agents/dismiss", Group, true, s.agentsDismissRoute)
	r.Handle(http.MethodGet, "/api/herdr/agents/versions", Group, false, s.agentVersionsRoute)
	r.Handle(http.MethodPost, "/api/herdr/agents/update", Group, true, s.agentsUpdateRoute)
	r.Handle(http.MethodGet, "/api/herdr/migrate", Group, false, s.migrateGet)
	r.Handle(http.MethodPost, "/api/herdr/migrate", Group, true, s.migratePost)
	r.Handle(http.MethodPost, "/api/herdr/move-to-tui", Group, true, s.moveToTuiPost)
}

// Onboard is onboard(agents): Herdr Core installed and started, and the
// coding agents asked for (given false: Claude Code, when the computer has
// none) installed with their own installers, the two at once and the
// agents one after another. True when all of it worked. A second call
// while one runs waits for it.
func (r *Runtime) Onboard(agents []string, given bool) bool {
	r.onboardMu.Lock()
	if c := r.onboarding; c != nil {
		r.onboardMu.Unlock()
		<-c.done
		return c.ok
	}
	c := &setupCall{done: make(chan struct{})}
	r.onboarding = c
	r.onboardMu.Unlock()

	var have []string
	if r.Installed != nil {
		have = r.Installed.Kinds()
	}
	asked := agents
	if !given {
		asked = nil
		if len(have) == 0 {
			asked = []string{DefaultAgent}
		}
	}
	var wanted []string
	for _, k := range asked {
		if !containsString(have, k) && r.AgentSetup != nil && r.AgentSetup.Recipe(k) != nil {
			wanted = append(wanted, k)
		}
	}
	if r.AgentSetup != nil {
		r.AgentSetup.Queue(wanted)
	}
	var wg sync.WaitGroup
	var coreOK bool
	wg.Add(1)
	go func() {
		defer wg.Done()
		switch {
		case r.Hub.Online() || r.Hub.Check():
			coreOK = true
		case r.Setup == nil:
		case r.Setup.Binary() != "":
			coreOK = r.EnsureOnline()
		default:
			coreOK = r.Setup.Install() && r.waitOnline()
		}
	}()
	toolsOK := true
	for _, kind := range wanted {
		ok, err := r.AgentSetup.Install(kind)
		toolsOK = ok && err == nil && toolsOK
	}
	wg.Wait()

	c.ok = coreOK && toolsOK
	r.onboardMu.Lock()
	r.onboarding = nil
	r.onboardMu.Unlock()
	close(c.done)
	return c.ok
}

func containsString(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// kindOf is String(req.body?.kind), empty for none or null.
func kindOf(b *jsonx.Object) string {
	if v := b.Val("kind"); v != nil {
		return jsonx.ToString(v)
	}
	return ""
}

// onboardRoute is POST /api/herdr/setup/onboard {agents?: [kind…]}.
func (s *Service) onboardRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	rt := s.Runtime
	if rt.Setup == nil || rt.AgentSetup == nil {
		unsupported(w, r)
		return nil
	}
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	var agents []string
	raw, given := b.Val("agents").([]any)
	for _, k := range raw {
		if k, ok := k.(string); ok {
			agents = append(agents, k)
		}
	}
	done := rt.Onboard(agents, given)
	out := jsonx.NewObject()
	out.Set("online", rt.Hub.Online())
	st := rt.SetupState()
	for _, k := range st.Keys() {
		out.Set(k, st.Val(k))
	}
	status := http.StatusOK
	if !done {
		status = http.StatusBadGateway
	}
	httpx.JSON(w, r, status, out)
	return nil
}

// agentsInstallRoute is POST /api/herdr/agents/install {kind}: one coding
// agent installed with its vendor's installer.
func (s *Service) agentsInstallRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	setup := s.Runtime.AgentSetup
	if setup == nil {
		unsupported(w, r)
		return nil
	}
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	kind := kindOf(b)
	if setup.Recipe(kind) == nil {
		rpcError(w, r, http.StatusBadRequest, "unsupported", `Alma can't install "`+kind+`" on this computer`)
		return nil
	}
	done, err := setup.Install(kind)
	done = done && err == nil
	out := jsonx.NewObject()
	out.Set("ok", done)
	for _, st := range setup.States() {
		if st.Kind == kind {
			out.Set("agent", structObject(st))
			break
		}
	}
	status := http.StatusOK
	if !done {
		status = http.StatusBadGateway
	}
	httpx.JSON(w, r, status, out)
	return nil
}

// agentsDismissRoute is POST /api/herdr/agents/dismiss {kind}: a finished
// or failed install taken off the list.
func (s *Service) agentsDismissRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	setup := s.Runtime.AgentSetup
	if setup == nil {
		unsupported(w, r)
		return nil
	}
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	setup.Dismiss(kindOf(b))
	if u := s.Runtime.AgentUpdates; u != nil {
		u.Dismiss(kindOf(b))
	}
	httpx.JSON(w, r, http.StatusOK, obj("ok", true))
	return nil
}

// agentVersionsRoute is GET /api/herdr/agents/versions[?fresh=1]: the
// coding agents on this computer with their versions and what can be
// updated, and the ones Alma could install.
func (s *Service) agentVersionsRoute(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	u := s.Runtime.AgentUpdates
	if u == nil {
		unsupported(w, r)
		return nil
	}
	s.agentLines(w, r, r.URL.Query().Get("fresh") == "1")
	return nil
}

// agentsUpdateRoute is POST /api/herdr/agents/update {kinds: [kind…]}: the
// installed ones updated with their own update commands, the others
// installed. Answers at once with the list; versions says how it goes.
func (s *Service) agentsUpdateRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	u := s.Runtime.AgentUpdates
	if u == nil {
		unsupported(w, r)
		return nil
	}
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	var kinds []string
	raw, _ := b.Val("kinds").([]any)
	for _, k := range raw {
		if k, ok := k.(string); ok {
			kinds = append(kinds, k)
		}
	}
	if len(kinds) == 0 {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "kinds is required")
		return nil
	}
	u.Start(kinds)
	s.agentLines(w, r, false)
	return nil
}

func (s *Service) agentLines(w http.ResponseWriter, r *http.Request, fresh bool) {
	lines := s.Runtime.AgentUpdates.Lines(r.Context(), fresh)
	out := make([]any, len(lines))
	for i, l := range lines {
		out[i] = structObject(l)
	}
	httpx.JSON(w, r, http.StatusOK, obj("agents", out))
}

// moveToTuiPost is POST /api/herdr/move-to-tui {pane_ids}: Herdr Core
// chats back into the herdr TUI; answers once they moved, with the panes
// that stayed and why. {all: true} moves every one, and answers the
// migrate message once the move has begun (/ws/herdr says how it goes).
func (s *Service) moveToTuiPost(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
	var ids []string
	all := false
	if b, err := jsonx.Parse(body); err == nil {
		all = ccGet(b, "all") == true
		arr, _ := ccGet(b, "pane_ids").([]any)
		for _, v := range arr {
			if id, ok := v.(string); ok && id != "" {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 && !all {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "pane_ids is required")
		return nil
	}
	m := s.Runtime.Migration
	var done MigrateState
	var err error
	if all {
		err = m.AllToTui()
	} else {
		done, err = m.MoveToTui(ids)
	}
	if err != nil {
		code, status := "failed", http.StatusInternalServerError
		var re *RPCError
		if errors.As(err, &re) {
			code = re.Code
			switch code {
			case "not_found":
				status = http.StatusNotFound
			case "busy":
				status = http.StatusConflict
			case "herdr_unavailable":
				status = http.StatusBadGateway
			}
		}
		rpcError(w, r, status, code, errMessage(err))
		return nil
	}
	if all {
		httpx.JSON(w, r, http.StatusOK, m.Message())
		return nil
	}
	js := done.JS()
	httpx.JSON(w, r, http.StatusOK, obj("moved", float64(done.Moved), "skipped", js.Val("skipped")))
	return nil
}

// migrateGet is GET /api/herdr/migrate: where moving the old herdr's chats
// into Herdr Core stands.
func (s *Service) migrateGet(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	httpx.JSON(w, r, http.StatusOK, s.Runtime.Migration.Message())
	return nil
}

// migratePost is POST /api/herdr/migrate: starts the move, which runs on
// (/ws/herdr says how it goes).
func (s *Service) migratePost(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	rt := s.Runtime
	m := rt.Migration
	if m.CoreStatus() == "unsupported" {
		rpcError(w, r, http.StatusBadRequest, "unsupported", "Herdr Core is not available here")
		return nil
	}
	if !rt.Hub.Online() {
		why, _ := rt.Hub.WhyOffline()
		if why == "" {
			why = "herdr is not running"
		}
		rpcError(w, r, http.StatusBadGateway, "herdr_unavailable", why)
		return nil
	}
	m.Begin(func(err error) { log.Printf("[herdr] moving into Herdr Core failed: %v", err) })
	httpx.JSON(w, r, http.StatusOK, m.Message())
	return nil
}
