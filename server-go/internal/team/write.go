package team

// B38: the loopback team write routes. Go reads the body, runs the checks
// Node's route runs before it touches any state, and builds the answer.
// The write itself is one writeTeamForGo op in Node (nodebridge.TeamWrite):
// TeamCore, the TeamClient, the team tables, settings.team.host and the
// threads a channel lives in keep one writer, Node's. An op runs the rest
// of the route in its order — the scope check (hosting, membership), then
// the 4xx Go found (`invalid`), then the write — so a 409 still wins over
// a 400 where the route checks the scope first.
//
// A body Go does not read the way express.json does (a form, invalid JSON,
// an array, a cut name that would split a surrogate pair) defers before
// the op runs, and Node's route answers the whole request.

import (
	"context"
	"math"
	"net/http"
	"strings"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// WriteFunc is nodebridge.Client.TeamWrite.
type WriteFunc func(ctx context.Context, body *jsonx.Object) (*jsonx.Object, error)

// registerWrites adds the write routes (in Express's order).
func registerWrites(r *router.Registry, s *service) {
	r.Handle(http.MethodPut, "/api/team/me", Group, true, s.putMe)
	r.Handle(http.MethodPost, "/api/team/channels/:id/submit", Group, true, s.submit)
	r.Handle(http.MethodPost, "/api/team/drafts", Group, true, s.postDraft)
	r.Handle(http.MethodDelete, "/api/team/drafts", Group, true, s.deleteDraft)
	r.Handle(http.MethodPut, "/api/team/policy", Group, true, s.putPolicy)
	r.Handle(http.MethodPost, "/api/team/join", Group, true, s.join)
	r.Handle(http.MethodPost, "/api/team/leave", Group, true, s.leave)
	r.Handle(http.MethodPost, "/api/team/host/enable", Group, true, s.enable)
	r.Handle(http.MethodPut, "/api/team/host/team-name", Group, true, s.putTeamName)
	r.Handle(http.MethodPost, "/api/team/host/disable", Group, true, s.disable)
	r.Handle(http.MethodPost, "/api/team/host/invites", Group, true, s.createInvite)
	r.Handle(http.MethodPut, "/api/team/host/relay", Group, true, s.putRelay)
	r.Handle(http.MethodPost, "/api/team/host/relay/sign-in", Group, true, s.signIn)
	r.Handle(http.MethodDelete, "/api/team/host/invites/:id", Group, true, s.revokeInvite)
	r.Handle(http.MethodPost, "/api/team/host/members/:id/revoke", Group, true, s.revoke)
	r.Handle(http.MethodPost, "/api/team/host/channels", Group, true, s.createChannel)
	r.Handle(http.MethodPost, "/api/team/host/channels/share", Group, true, s.share)
	r.Handle(http.MethodPut, "/api/team/host/channels/:id/archived", Group, true, s.archive)
	r.Handle(http.MethodDelete, "/api/team/host/channels/:id", Group, true, s.unshare)
}

// reqBody is `req.body ?? {}` after express.json: {} for a request with no
// body, the parsed object for a JSON one; anything else defers.
func reqBody(r *http.Request, body []byte, over bool) (*jsonx.Object, bool) {
	if len(body) == 0 && !over {
		return jsonx.NewObject(), true
	}
	return httpx.JSONBody(r, body, over)
}

// invalid is a 4xx Go found, which the op throws after its scope check.
func invalid(status int, msg string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("status", float64(status))
	o.Set("message", msg)
	return o
}

// op runs one writeTeamForGo op. handled=false means the answer is in
// value; true means the response was written (a thrown error) or err says
// what to do.
func (s *service) op(w http.ResponseWriter, r *http.Request, body *jsonx.Object) (value any, handled bool, err error) {
	if s.write == nil {
		return nil, true, httpx.ErrDefer
	}
	o, err := s.write(r.Context(), body)
	if err != nil {
		// Node could not run the op (it is not up, or team is not
		// initialized): its own route answers.
		return nil, true, httpx.ErrDefer
	}
	if ev, has := o.Get("error"); has {
		return nil, true, sendThrown(w, r, ev)
	}
	return o.Val("value"), false, nil
}

// sendThrown is fail(res, err): res.status(err.status ?? 500).json({error}).
func sendThrown(w http.ResponseWriter, r *http.Request, ev any) error {
	e, ok := jsonx.AsObject(ev)
	if !ok {
		return errBadOp
	}
	status, ok := e.Val("status").(float64)
	// res.status() throws on a code outside 100..999 (Express 5): not
	// reproduced, the op already ran.
	if !ok || status != math.Trunc(status) || status < 100 || status > 999 {
		return errBadOp
	}
	out := jsonx.NewObject()
	if m, has := e.Get("message"); has {
		out.Set("error", m)
	}
	httpx.JSON(w, r, int(status), out)
	return nil
}

type opError string

func (e opError) Error() string { return string(e) }

const errBadOp = opError("team: unexpected answer from writeTeamForGo")

// newOp starts an op body.
func newOp(name string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("op", name)
	return o
}

// copyIf copies k when body has it (an absent key stays undefined).
func copyIf(to *jsonx.Object, k string, from *jsonx.Object) {
	if v, ok := from.Get(k); ok {
		to.Set(k, v)
	}
}

// TrimSlice is v.trim().slice(0, n) (the team-host listener's too).
func TrimSlice(v string, n int) (string, bool) { return trimSlice(v, n) }

// JSSlice is s.slice(0, n) in UTF-16 units (jsSlice, for the team-host listener).
func JSSlice(s string, n int) (string, bool) { return jsSlice(s, n) }

// jsSlice is s.slice(0, n) in UTF-16 units; ok=false when the cut would
// split a surrogate pair (JS keeps the lone half, Go cannot).
func jsSlice(s string, n int) (string, bool) {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s, true
	}
	if utf16.IsSurrogate(rune(u[n-1])) && u[n-1] < 0xDC00 {
		return "", false
	}
	return string(utf16.Decode(u[:n])), true
}

// trimSlice is v.trim().slice(0, n) for a string v.
func trimSlice(v string, n int) (string, bool) {
	return jsSlice(jsonx.TrimJS(v), n)
}

// ---- PUT /api/team/me -------------------------------------------------------

func (s *service) putMe(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := reqBody(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	patch := jsonx.NewObject()
	if name, isStr := b.Val("name").(string); isStr && jsonx.TrimJS(name) != "" {
		v, ok := trimSlice(name, 64)
		if !ok {
			return httpx.ErrDefer
		}
		patch.Set("name", v)
	}
	if email, isStr := b.Val("email").(string); isStr {
		v, ok := trimSlice(email, 254)
		if !ok {
			return httpx.ErrDefer
		}
		patch.Set("email", v)
	}
	in := newOp("me")
	in.Set("patch", patch)
	v, handled, err := s.op(w, r, in)
	if handled {
		return err
	}
	httpx.JSON(w, r, 200, v)
	return nil
}

// ---- POST /api/team/channels/:id/submit ---------------------------------------

// submit is the route's whole body in Node: a host's submission decides
// whether the team's Alma answers and starts that turn there; a member's
// goes to its host with the gallery images inlined.
func (s *service) submit(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := reqBody(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	in := newOp("submit")
	in.Set("id", router.Param(r, "id"))
	in.Set("body", b)
	v, handled, err := s.op(w, r, in)
	if handled {
		return err
	}
	httpx.JSON(w, r, 200, v)
	return nil
}

// ---- drafts -------------------------------------------------------------------

func (s *service) postDraft(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := reqBody(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	threadID, isStr := b.Val("threadId").(string)
	if !isStr || threadID == "" {
		httpx.Error(w, r, 400, "threadId required")
		return nil
	}
	in := newOp("draft")
	in.Set("threadId", threadID)
	copyIf(in, "text", b)
	copyIf(in, "replyToSlotId", b)
	v, handled, err := s.op(w, r, in)
	if handled {
		return err
	}
	out := jsonx.NewObject()
	out.Set("draft", v)
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *service) deleteDraft(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	if _, ok := reqBody(r, raw, over); !ok {
		return httpx.ErrDefer
	}
	if _, handled, err := s.op(w, r, newOp("draft-clear")); handled {
		return err
	}
	out := jsonx.NewObject()
	out.Set("draft", nil)
	httpx.JSON(w, r, 200, out)
	return nil
}

// ---- PUT /api/team/policy ---------------------------------------------------

// policyModes is svc.TEAM_ALMA_MODES.
var policyModes = []string{"silent", "on_mention", "topics"}

// policyPatch is the route's checks of the body, in its order: the patch,
// or the first 400.
func policyPatch(b *jsonx.Object) (*jsonx.Object, *jsonx.Object) {
	patch := jsonx.NewObject()
	if mode, has := b.Get("mode"); has {
		m, isStr := mode.(string)
		known := false
		for _, x := range policyModes {
			known = known || (isStr && m == x)
		}
		if !known {
			return nil, invalid(400, "mode must be one of "+strings.Join(policyModes, ", "))
		}
		patch.Set("mode", m)
	}
	if topics, has := b.Get("topics"); has {
		list, isArr := topics.([]any)
		if !isArr {
			return nil, invalid(400, "topics must be an array of strings")
		}
		kept := []any{}
		for _, t := range list {
			if _, isStr := t.(string); isStr {
				kept = append(kept, t)
			}
		}
		patch.Set("topics", kept)
	}
	if rate, has := b.Get("rate"); has {
		if !jsonx.IsJSObject(rate) {
			return nil, invalid(400, "rate must be an object")
		}
		patch.Set("rate", rate)
	}
	return patch, nil
}

func (s *service) putPolicy(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := reqBody(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	in := newOp("policy")
	patch, bad := policyPatch(b)
	if bad != nil {
		in.Set("invalid", bad)
	} else {
		in.Set("patch", patch)
	}
	v, handled, err := s.op(w, r, in)
	if handled {
		return err
	}
	out := jsonx.NewObject()
	out.Set("policy", v)
	httpx.JSON(w, r, 200, out)
	return nil
}

// ---- POST /api/team/join, /api/team/leave ------------------------------------

// inviteHintsInLink is INVITE_HINTS_IN_LINK (shared/lib/teamInvite.ts).
const inviteHintsInLink = 3

// jsSpaceClass is JS `\s` inside a character class.
const jsSpaceClass = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

// inviteLink is teamInvite's LINK.
var inviteLink = lazyre.New(`(https?://[^` + jsSpaceClass + `#,，]+)#([A-Za-z0-9_-]+)((?:[` + jsSpaceClass + `]*,[` + jsSpaceClass + `]*[A-Za-z0-9.-]+:\d{1,5})*)`)

var fullWidth = strings.NewReplacer("，", ",", "：", ":", "＃", "#", "．", ".", "／", "/")

type parsedInvite struct {
	hostURL, code string
	lan           []any
}

// parseInviteLink is teamInvite's parseInviteLink.
func parseInviteLink(raw string) *parsedInvite {
	m := inviteLink.FindStringSubmatch(fullWidth.Replace(raw))
	if m == nil {
		return nil
	}
	lan := []any{}
	for _, hp := range strings.Split(m[3], ",") {
		if hp = jsonx.TrimJS(hp); hp != "" {
			lan = append(lan, "http://"+hp)
		}
	}
	return &parsedInvite{hostURL: m[1], code: m[2], lan: lan}
}

var (
	schemePrefix  = lazyre.New(`^https?://`)
	trailingSlash = lazyre.New(`/+$`)
)

// buildInviteLink is teamInvite's buildInviteLink (nil for null).
func buildInviteLink(hostURLs []string, code string) any {
	if len(hostURLs) == 0 || hostURLs[0] == "" {
		return nil
	}
	var hints []string
	for _, u := range hostURLs[1:] {
		if len(hints) == inviteHintsInLink {
			break
		}
		hints = append(hints, trailingSlash.ReplaceAllString(schemePrefix.ReplaceAllString(u, ""), ""))
	}
	link := hostURLs[0] + "#" + code
	if h := strings.Join(hints, ","); h != "" {
		link += "," + h
	}
	return link
}

func (s *service) join(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := reqBody(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	// (body.name ?? username).trim() throws a TypeError for any other
	// name; Node's route answers that.
	if n, has := b.Get("name"); has && n != nil {
		if _, isStr := n.(string); !isStr {
			return httpx.ErrDefer
		}
	}
	invite, inviteIsStr := b.Val("invite").(string)
	var parsed *parsedInvite
	if inviteIsStr {
		parsed = parseInviteLink(invite)
	} else if hu, isStr := b.Val("hostUrl").(string); isStr && !jsonx.Truthy(b.Val("code")) {
		parsed = parseInviteLink(hu)
	}
	hostURL, code := b.Val("hostUrl"), b.Val("code")
	var lan []any
	if parsed != nil {
		hostURL, code, lan = parsed.hostURL, parsed.code, parsed.lan
	}
	in := newOp("join")
	hu, ok1 := hostURL.(string)
	c, ok2 := code.(string)
	if !ok1 || !ok2 || jsonx.TrimJS(c) == "" {
		msg := "hostUrl and code required"
		if inviteIsStr {
			msg = "Invite link not recognized"
		}
		in.Set("invalid", invalid(400, msg))
	} else {
		in.Set("hostUrl", hu)
		in.Set("code", jsonx.TrimJS(c))
		copyIf(in, "name", b)
		if e, isStr := b.Val("email").(string); isStr {
			in.Set("email", e)
		}
		if lan == nil {
			lan = []any{}
		}
		in.Set("lan", lan)
	}
	v, handled, err := s.op(w, r, in)
	if handled {
		return err
	}
	httpx.JSON(w, r, 200, v)
	return nil
}

func (s *service) leave(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	if _, ok := reqBody(r, raw, over); !ok {
		return httpx.ErrDefer
	}
	v, handled, err := s.op(w, r, newOp("leave"))
	if handled {
		return err
	}
	httpx.JSON(w, r, 200, v)
	return nil
}

// ---- organizer ----------------------------------------------------------------

// hostAnswer is `{ ...hostSettings, ...hostStatus[, lanAddresses, relay] }`
// from the op's parts.
func hostAnswer(v any, withRelay bool) (*jsonx.Object, bool) {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, false
	}
	hs, ok1 := jsonx.AsObject(o.Val("hostSettings"))
	st, ok2 := jsonx.AsObject(o.Val("hostStatus"))
	if !ok1 || !ok2 {
		return nil, false
	}
	out := hs.Clone()
	for _, k := range st.Keys() {
		out.Set(k, st.Val(k))
	}
	if withRelay {
		if !o.Has("lanAddresses") || !o.Has("relay") {
			return nil, false
		}
		out.Set("lanAddresses", o.Val("lanAddresses"))
		out.Set("relay", o.Val("relay"))
	}
	return out, true
}

func (s *service) sendHost(w http.ResponseWriter, r *http.Request, in *jsonx.Object, withRelay bool) error {
	v, handled, err := s.op(w, r, in)
	if handled {
		return err
	}
	out, ok := hostAnswer(v, withRelay)
	if !ok {
		return errBadOp
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *service) enable(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := reqBody(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	patch := jsonx.NewObject()
	patch.Set("enabled", true)
	if port, isNum := b.Val("port").(float64); isNum && port > 0 && port < 65536 {
		patch.Set("port", math.Floor(port))
	}
	if name, isStr := b.Val("name").(string); isStr && jsonx.TrimJS(name) != "" {
		v, ok := trimSlice(name, 64)
		if !ok {
			return httpx.ErrDefer
		}
		patch.Set("name", v)
	}
	if teamName, isStr := b.Val("teamName").(string); isStr {
		v, ok := trimSlice(teamName, 64)
		if !ok {
			return httpx.ErrDefer
		}
		patch.Set("teamName", v)
	}
	if email, isStr := b.Val("email").(string); isStr {
		v, ok := trimSlice(email, 254)
		if !ok {
			return httpx.ErrDefer
		}
		patch.Set("email", v)
	}
	if relay, isBool := b.Val("relay").(bool); isBool {
		patch.Set("relay", relay)
	}
	in := newOp("enable")
	in.Set("patch", patch)
	return s.sendHost(w, r, in, true)
}

// putTeamName is PUT /api/team/host/team-name: the name members see for
// the team; an empty one falls back to the organizer's name.
func (s *service) putTeamName(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := reqBody(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	name, isStr := b.Val("teamName").(string)
	if !isStr {
		httpx.Error(w, r, 400, "teamName must be a string")
		return nil
	}
	v, ok := trimSlice(name, 64)
	if !ok {
		return httpx.ErrDefer
	}
	in := newOp("team-name")
	in.Set("teamName", v)
	return s.sendHost(w, r, in, false)
}

func (s *service) disable(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	if _, ok := reqBody(r, raw, over); !ok {
		return httpx.ErrDefer
	}
	return s.sendHost(w, r, newOp("disable"), false)
}

func (s *service) putRelay(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := reqBody(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	enabled, isBool := b.Val("enabled").(bool)
	if !isBool {
		httpx.Error(w, r, 400, "enabled must be a boolean")
		return nil
	}
	in := newOp("relay")
	in.Set("enabled", enabled)
	return s.sendHost(w, r, in, true)
}

func (s *service) signIn(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	if _, ok := reqBody(r, raw, over); !ok {
		return httpx.ErrDefer
	}
	if s.begin != nil { // B80: the flow is Go's
		httpx.JSON(w, r, 200, s.begin())
		return nil
	}
	o, err := s.writeRaw(r, newOp("sign-in"))
	if err != nil || o.Has("error") {
		// The route has no try/catch: a throw is Express's 500 page, and
		// beginRelaySignIn changed nothing before it threw.
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, 200, o.Val("value"))
	return nil
}

func (s *service) writeRaw(r *http.Request, in *jsonx.Object) (*jsonx.Object, error) {
	if s.write == nil {
		return nil, httpx.ErrDefer
	}
	return s.write(r.Context(), in)
}

// createInvite mints the code in Node and builds the link here.
func (s *service) createInvite(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := reqBody(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	in := newOp("invite")
	if name, isStr := b.Val("name").(string); isStr {
		v, ok := trimSlice(name, 64)
		if !ok {
			return httpx.ErrDefer
		}
		in.Set("name", v)
	}
	v, handled, err := s.op(w, r, in)
	if handled {
		return err
	}
	out, ok := composeInvite(v)
	if !ok {
		return errBadOp
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

// composeInvite is the route's answer from the op's parts: the invite,
// the listener's port, the relay status and the LAN addresses.
func composeInvite(v any) (*jsonx.Object, bool) {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, false
	}
	invite, ok1 := jsonx.AsObject(o.Val("invite"))
	relay, ok2 := jsonx.AsObject(o.Val("relay"))
	lan, ok3 := o.Val("lanAddresses").([]any)
	code, ok4 := invite.Val("code").(string)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return nil, false
	}
	port := jsonx.ToString(o.Val("port"))
	var hostURLs []string
	relayURL := relay.Val("url")
	if jsonx.Truthy(relayURL) {
		u, isStr := relayURL.(string)
		if !isStr {
			return nil, false
		}
		hostURLs = append(hostURLs, u)
	}
	for _, ip := range lan {
		hostURLs = append(hostURLs, "http://"+jsonx.ToString(ip)+":"+port)
	}
	var reason any
	switch {
	case jsonx.Truthy(relayURL):
		reason = nil
	case !jsonx.Truthy(relay.Val("enabled")):
		reason = "relay_off"
	case !jsonx.Truthy(relay.Val("signedIn")):
		reason = "sign_in"
	case relay.Val("state") == "error":
		reason = "error"
	default:
		reason = "connecting"
	}
	out := invite.Clone()
	list := make([]any, len(hostURLs))
	for i, u := range hostURLs {
		list[i] = u
	}
	out.Set("hostUrls", list)
	out.Set("link", buildInviteLink(hostURLs, code))
	out.Set("viaRelay", jsonx.Truthy(relayURL))
	out.Set("reason", reason)
	if le, has := relay.Get("lastError"); has {
		out.Set("relayError", le)
	} else {
		out.Delete("relayError")
	}
	return out, true
}

func (s *service) revoke(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	if _, ok := reqBody(r, raw, over); !ok {
		return httpx.ErrDefer
	}
	in := newOp("revoke")
	in.Set("id", router.Param(r, "id"))
	v, handled, err := s.op(w, r, in)
	if handled {
		return err
	}
	out := jsonx.NewObject()
	out.Set("member", v)
	httpx.JSON(w, r, 200, out)
	return nil
}

// revokeInvite takes back an open invite: its link stops working.
func (s *service) revokeInvite(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	if _, ok := reqBody(r, raw, over); !ok {
		return httpx.ErrDefer
	}
	in := newOp("invite-revoke")
	in.Set("id", router.Param(r, "id"))
	if _, handled, err := s.op(w, r, in); handled {
		return err
	}
	out := jsonx.NewObject()
	out.Set("ok", true)
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *service) createChannel(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := reqBody(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	name, isStr := b.Val("name").(string)
	if !isStr || jsonx.TrimJS(name) == "" {
		httpx.Error(w, r, 400, "name required")
		return nil
	}
	in := newOp("channel")
	in.Set("name", name)
	if ws, isStr := b.Val("workspaceId").(string); isStr {
		in.Set("workspaceId", ws)
	}
	return s.sendChannel(w, r, in)
}

func (s *service) sendChannel(w http.ResponseWriter, r *http.Request, in *jsonx.Object) error {
	v, handled, err := s.op(w, r, in)
	if handled {
		return err
	}
	out := jsonx.NewObject()
	out.Set("channel", v)
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *service) share(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := reqBody(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	threadID, isStr := b.Val("threadId").(string)
	if !isStr || jsonx.TrimJS(threadID) == "" {
		httpx.Error(w, r, 400, "threadId required")
		return nil
	}
	in := newOp("share")
	in.Set("threadId", jsonx.TrimJS(threadID))
	return s.sendChannel(w, r, in)
}

func (s *service) archive(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := reqBody(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	in := newOp("archive")
	in.Set("id", router.Param(r, "id"))
	if archived, isBool := b.Val("archived").(bool); isBool {
		in.Set("archived", archived)
	} else {
		in.Set("invalid", invalid(400, "archived required"))
	}
	return s.sendChannel(w, r, in)
}

func (s *service) unshare(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	if _, ok := reqBody(r, raw, over); !ok {
		return httpx.ErrDefer
	}
	in := newOp("unshare")
	in.Set("id", router.Param(r, "id"))
	if _, handled, err := s.op(w, r, in); handled {
		return err
	}
	out := jsonx.NewObject()
	out.Set("ok", true)
	httpx.JSON(w, r, 200, out)
	return nil
}
