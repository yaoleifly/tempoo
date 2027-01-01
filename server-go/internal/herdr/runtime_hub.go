package herdr

// The b88 ops on the Go runtime (electron/go-b88-bridge.ts with
// index.ts herdrB88ForGo): the herdr service's own state for the Go
// routes, answered here instead of by Node's service. Each op answers what
// the bridge would, so a Service whose Hub is RuntimeHub runs its routes
// the same way without Node.

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// errBadBridge is the bridge's 400: an op it doesn't know or bad fields.
var errBadBridge = errors.New("herdr: bad bridge request")

// RuntimeHubOptions are the parts of herdrB88ForGo from outside the herdr
// service: the server's options and this computer's helpers.
type RuntimeHubOptions struct {
	// Host is macDisplayName() (nil: null).
	Host func() any
	// Follows is !!options.onTaskStopped; FollowerOf is options.followerOf
	// (nil, or "" with ok false: null). FollowerMeta, when set, also returns
	// the owning Bot ID and Bot Room thread ID for non-default Bots.
	Follows      bool
	FollowerOf   func(thread string) (string, bool)
	FollowerMeta func(thread string) (follower, botID, roomThreadID string, ok bool)
	// TurnAttachments is options.turnAttachments (nil: has false);
	// message nil is undefined.
	TurnAttachments func(thread string, message *string) (any, error)
	// Windows is the screen helper's window list (nil, or a nil answer:
	// null); ChromeOpen opens a page in Chrome (nil, or ok false: not
	// connected).
	Windows    func() (any, error)
	ChromeOpen func(url string) (tabID any, ok bool, err error)

	// direct sends the calls to herdr as they are (callDirect): one into a
	// sleeping chat wakes nothing.
	direct bool
}

// RuntimeHub is herdrB88ForGo on the Go runtime, as a Service's Hub.
func (r *Runtime) RuntimeHub(o RuntimeHubOptions) Hub {
	return func(_ context.Context, op string, args *jsonx.Object) (*jsonx.Object, bool, error) {
		if args == nil {
			args = jsonx.NewObject()
		}
		out, err := r.hubOp(o, op, args)
		if err != nil {
			return nil, false, err
		}
		return out, true, nil
	}
}

func (r *Runtime) hubOp(o RuntimeHubOptions, op string, b *jsonx.Object) (*jsonx.Object, error) {
	found := func(kv ...any) *jsonx.Object { return obj(append([]any{"found", true}, kv...)...) }
	str := func(k string) (string, bool) { s, ok := b.Val(k).(string); return s, ok }
	switch op {
	case "state":
		out := found("online", r.Hub.Online(), "why", r.whyOffline())
		if b.Val("snapshot") == true {
			out.Set("snapshot", jsonText(r.snapshot()))
		}
		if b.Val("followed") == true {
			ids := []any{}
			for _, w := range r.Watches.All() {
				ids = append(ids, w.Val("paneId"))
			}
			out.Set("followed", ids)
		}
		if b.Val("host") == true {
			var host any
			if o.Host != nil {
				host = o.Host()
			}
			out.Set("host", host)
		}
		return out, nil
	case "snapshot":
		return found("snapshot", jsonText(r.snapshot())), nil
	case "call":
		method, _ := str("method")
		if method == "" {
			return nil, errBadBridge
		}
		timeout := archiveCallTimeout // svc.call's timeoutMs = 10_000
		if ms, ok := b.Val("timeoutMs").(float64); ok {
			timeout = time.Duration(ms * float64(time.Millisecond))
		}
		params, _ := b.Get("params")
		call := r.Calls.Call
		if o.direct {
			call = r.Calls.callDirect
		}
		result, err := call(method, params, timeout)
		if err != nil {
			e := obj("rpc", false, "code", nil, "message", err.Error(), "text", "Error: "+err.Error())
			var re *RPCError
			if errors.As(err, &re) {
				e = obj("rpc", true, "code", re.Code, "message", re.Message, "text", "Error: "+re.Message)
			}
			return found("error", e), nil
		}
		// A reply without a result is undefined: no result field.
		if result == nil {
			return found(), nil
		}
		return found("result", jsonText(result)), nil
	case "kick":
		r.Hub.Kick()
		return found(), nil
	case "restarting":
		pane, ok := str("pane")
		on, isBool := b.Val("on").(bool)
		if !ok || !isBool {
			return nil, errBadBridge
		}
		r.setRestarting(pane, on)
		return found(), nil
	case "watch":
		w := objOf(b.Val("watch"))
		if w == nil {
			return nil, errBadBridge
		}
		watch := jsonx.NewObject()
		for _, k := range []string{"paneId", "threadId", "task", "workspace", "workspaceId", "agent"} {
			s, ok := w.Val(k).(string)
			if !ok {
				return nil, errBadBridge
			}
			watch.Set(k, s)
		}
		// G141: followOptions', when the follow gave them, plus bot/room/account metadata.
		for _, k := range []string{"nudgeMs", "maxNudges", "projectId", "botId", "roomThreadId", "account"} {
			v, has := w.Get(k)
			if !has {
				continue
			}
			_, isNum := v.(float64)
			_, isStr := v.(string)
			isStrKey := k == "projectId" || k == "botId" || k == "roomThreadId" || k == "account"
			if (isStrKey && !isStr) || (!isStrKey && !isNum) {
				return nil, errBadBridge
			}
			watch.Set(k, v)
		}
		r.Watches.Watch(watch)
		return found(), nil
	case "unwatch":
		pane, ok := str("pane")
		if !ok {
			return nil, errBadBridge
		}
		r.Watches.Unwatch(pane)
		return found(), nil
	case "follower":
		thread, ok := str("thread")
		if !ok {
			return nil, errBadBridge
		}
		var follower any
		var botID, roomThreadID string
		if thread != "" && o.Follows {
			if o.FollowerMeta != nil {
				if f, bID, rID, ok := o.FollowerMeta(thread); ok {
					follower, botID, roomThreadID = f, bID, rID
				}
			} else if o.FollowerOf != nil {
				if f, ok := o.FollowerOf(thread); ok {
					follower = f
				}
			}
		}
		out := found("stops", o.Follows, "follower", follower)
		if botID != "" {
			out.Set("botId", botID)
		}
		if roomThreadID != "" {
			out.Set("roomThreadId", roomThreadID)
		}
		return out, nil
	case "attachments":
		thread, ok := str("thread")
		var message *string
		if m, has := b.Get("message"); has {
			s, isStr := m.(string)
			if !isStr {
				return nil, errBadBridge
			}
			message = &s
		}
		if !ok {
			return nil, errBadBridge
		}
		if o.TurnAttachments == nil {
			return found("has", false), nil
		}
		got, err := o.TurnAttachments(thread, message)
		if err != nil {
			return found("has", true, "error", err.Error()), nil
		}
		return found("has", true, "attachments", got), nil
	case "activity":
		token, ok := str("token")
		env := b.Val("environment")
		if !ok || (env != "development" && env != "production") {
			return nil, errBadBridge
		}
		r.Activity.Register(obj("token", token, "environment", env), r.snapshot())
		r.NameActivityTurns()
		return found(), nil
	case "activity-off":
		token := ""
		if v, has := b.Get("token"); has {
			s, ok := v.(string)
			if !ok {
				return nil, errBadBridge
			}
			token = s
		}
		r.Activity.Unregister(token)
		return found(), nil
	case "setup":
		action := b.Val("action")
		if action != "state" && action != "install" && action != "start" {
			return nil, errBadBridge
		}
		if r.Setup == nil {
			return found("has", false), nil
		}
		out := found("has", true)
		switch action {
		case "install":
			out.Set("ok", r.Setup.Install() && r.waitOnline())
		case "start":
			out.Set("ok", r.EnsureOnline())
		}
		out.Set("online", r.Hub.Online())
		out.Set("state", jsonText(r.SetupState()))
		return out, nil
	case "windows":
		var rows any
		if o.Windows != nil {
			if got, err := o.Windows(); err == nil {
				rows = got
			}
		}
		return found("rows", rows), nil
	case "local-panes":
		return found("panes", r.localPaneCwds()), nil
	case "local-cwd":
		pane, ok := str("pane")
		if !ok {
			return nil, errBadBridge
		}
		var cwd any
		if r.Router.remoteAddress(pane) == "" {
			if p := r.PaneSession(pane); p != nil && jsonx.Truthy(p.Val("cwd")) {
				cwd = p.Val("cwd")
			}
		}
		return found("cwd", cwd), nil
	case "chrome-open":
		url, ok := str("url")
		if !ok {
			return nil, errBadBridge
		}
		if o.ChromeOpen == nil {
			return found("connected", false), nil
		}
		tab, connected, err := o.ChromeOpen(url)
		if err != nil {
			return found("error", err.Error()), nil
		}
		if !connected {
			return found("connected", false), nil
		}
		return found("connected", true, "tabId", tab), nil
	}
	return nil, errBadBridge
}

// whyOffline is whyOffline() ?? null.
func (r *Runtime) whyOffline() any {
	if why, ok := r.Hub.WhyOffline(); ok {
		return why
	}
	return nil
}

// localPaneCwds is localPaneCwds: this computer's panes with a folder.
func (r *Runtime) localPaneCwds() []any {
	out := []any{}
	seen := map[string]bool{}
	for _, v := range asAnyList(ccGet(r.snapshot(), "panes")) {
		p := objOf(v)
		if p == nil || !jsonx.Truthy(p.Val("cwd")) {
			continue
		}
		id := jsonx.ToString(p.Val("pane_id"))
		if r.Router.remoteAddress(id) != "" {
			continue
		}
		o := obj("pane", p.Val("pane_id"), "cwd", p.Val("cwd"))
		// When the chat last moved, as Node's localPaneCwds gives it: GET
		// /api/herdr/landed counts a shared folder's uncommitted changes
		// only on the chats that ran when they were written.
		if active := jsonx.ToNumber(p.Val("last_active")); active > 0 {
			o.Set("active", active)
		}
		if since := r.sessionStart(id, p); since > 0 {
			o.Set("since", since)
		}
		out = append(out, o)
		seen[id] = true
	}
	r.sessionStarts.Range(func(k, _ any) bool {
		if !seen[k.(string)] {
			r.sessionStarts.Delete(k)
		}
		return true
	})
	return out
}

// sessionStart is sessionStart: when the chat in a pane began, its
// session file's birth, for the agents whose file is their own (Claude
// Code, Codex, pi; not a copy Alma made). Looked up once a session.
func (r *Runtime) sessionStart(id string, p *jsonx.Object) float64 {
	s, _ := sessionOf(p)
	if s.value == "" || r.Transcripts == nil {
		return 0
	}
	key := s.agent + ":" + s.value
	type start struct {
		key string
		at  float64
	}
	if v, ok := r.sessionStarts.Load(id); ok && v.(start).key == key {
		return v.(start).at
	}
	at := 0.0
	if s.agent == "claude" || s.agent == "codex" || herdrtranscript.IsPiAgent(s.agent) {
		f := r.Transcripts.For(id)
		if f.Code != "" || f.Path == "" {
			return 0 // no file yet: looked for again next time
		}
		at = math.Floor(herdrtranscript.FileBirthMs(f.Path))
	}
	r.sessionStarts.Store(id, start{key, at})
	return at
}

// SetupState is setupState(): Herdr Core's setup with the agents being
// installed.
func (r *Runtime) SetupState() *jsonx.Object {
	st := obj("phase", "unsupported")
	if r.Setup != nil {
		st = structObject(r.Setup.State())
	}
	if r.AgentSetup == nil {
		return st
	}
	if agents := r.AgentSetup.States(); len(agents) > 0 {
		l := make([]any, 0, len(agents))
		for _, a := range agents {
			l = append(l, structObject(a))
		}
		st.Set("agents", l)
	}
	kinds := []any{}
	for _, k := range r.AgentSetup.Installable() {
		kinds = append(kinds, k)
	}
	st.Set("installable", kinds)
	return st
}

// EnsureOnline is ensureOnline: whether herdr answers, starting Herdr Core
// first when it is installed but not running, and waiting for it.
func (r *Runtime) EnsureOnline() bool {
	if r.Hub.Online() || r.Hub.Check() {
		return true
	}
	if r.Setup == nil || r.Setup.Binary() == "" {
		return false
	}
	if !r.Setup.Start() {
		return false
	}
	return r.waitOnline()
}

// waitOnline is waitOnline: herdr checked every half second, for 15s.
func (r *Runtime) waitOnline() bool {
	for range 30 {
		if r.Hub.Check() {
			return true
		}
		r.Calls.pause(500)
	}
	return false
}

// jsonText is JSON.stringify(v ?? null).
func jsonText(v any) string {
	if v == nil {
		return "null"
	}
	return string(jsonx.Marshal(v))
}

// structObject is a tagged struct as the JSON object it marshals to.
func structObject(v any) *jsonx.Object {
	raw, err := json.Marshal(v)
	if err != nil {
		return jsonx.NewObject()
	}
	parsed, err := jsonx.Parse(raw)
	if err != nil {
		return jsonx.NewObject()
	}
	o, ok := jsonx.AsObject(parsed)
	if !ok {
		return jsonx.NewObject()
	}
	return o
}
