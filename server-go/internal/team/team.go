// Package team is stage 1 of the Go port of the team route group
// (electron/team/api.ts): the loopback GET routes, answered from the team
// state Node keeps — TeamCore (hosting, channels, drafts, policy), the
// TeamClient (membership, the connection to someone else's host) and the
// team tables — through one bridge read each (nodebridge.TeamRead,
// readTeamForGo in Node).
//
// Node stays the owner of all of it: the host listener's backend on its own
// port (the team-host group) and the member relay. A GET that a member
// answers by relaying to its host (channels, messages, files, search,
// policy, members) defers to Node, and so does every bridge error. The
// write routes (write.go, B38) are Go's; their writes are bridge ops.
package team

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "team"

// ReadFunc is nodebridge.Client.TeamRead.
type ReadFunc func(ctx context.Context, what string, args map[string]string) (*jsonx.Object, error)

// organizerID is svc.ORGANIZER_ID.
const organizerID = "organizer"

const notMember = "Not a member of any team"

type service struct {
	read   ReadFunc
	write  WriteFunc
	begin  SignInFunc
	member MemberFunc
}

// MemberFunc is a member's TeamClient.request('GET', path) in Go (G226):
// the host's JSON (status 200), or the error fail() sends (status, msg).
// An error leaves the route to Node.
type MemberFunc func(ctx context.Context, path string) (data any, status int, msg string, err error)

// SignInFunc begins the relay sign-in for the team host
// (mobilerelay.OAuth.Begin with the team purpose): {url, state}.
type SignInFunc func() *jsonx.Object

// Register adds the group's Go routes (in Express's order). A nil signIn
// leaves the relay sign-in's flow to Node.
func Register(r *router.Registry, read ReadFunc, write WriteFunc, signIn SignInFunc) {
	RegisterMember(r, read, write, signIn, nil)
}

// RegisterMember is Register with a member's relay in Go; a nil member
// leaves a member's GETs to Node.
func RegisterMember(r *router.Registry, read ReadFunc, write WriteFunc, signIn SignInFunc, member MemberFunc) {
	s := &service{read: read, write: write, begin: signIn, member: member}
	r.Handle(http.MethodGet, "/api/team/status", Group, false, s.status)
	r.Handle(http.MethodGet, "/api/team/channels", Group, false, s.relayed("channels", "channels"))
	r.Handle(http.MethodGet, "/api/team/channels/:id/messages", Group, false, s.relayed("messages", "messages"))
	r.Handle(http.MethodGet, "/api/team/files/:name", Group, false, s.file)
	r.Handle(http.MethodGet, "/api/team/search", Group, false, s.relayed("search", "results"))
	r.Handle(http.MethodGet, "/api/team/drafts", Group, false, s.drafts)
	r.Handle(http.MethodGet, "/api/team/policy", Group, false, s.relayed("policy", "policy"))
	r.Handle(http.MethodGet, "/api/team/members", Group, false, s.relayed("members", ""))
	r.Handle(http.MethodGet, "/api/team/host/invites", Group, false, s.hostInvites)
	r.Handle(http.MethodGet, "/api/team/host/members", Group, false, s.hostMembers)
	registerWrites(r, s)
}

func (s *service) call(r *http.Request, what string, args map[string]string) (*jsonx.Object, error) {
	if s.read == nil {
		return nil, httpx.ErrDefer
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	o, err := s.read(ctx, what, args)
	if err != nil {
		return nil, httpx.ErrDefer
	}
	return o, nil
}

// query is Express 5's "simple" (querystring) parser for the keys this port
// reads: ok=false for a repeated key or one url.ParseQuery or UTF-8 would
// read differently.
func query(r *http.Request) (map[string]string, bool) {
	vals, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, false
	}
	out := map[string]string{}
	for k, v := range vals {
		if len(v) != 1 || !utf8.ValidString(k) || !utf8.ValidString(v[0]) {
			return nil, false
		}
		out[k] = v[0]
	}
	return out, true
}

// viewError sends a thrown view as fail() does; ok=false when the answer
// carries none.
func viewError(w http.ResponseWriter, r *http.Request, o *jsonx.Object) (handled bool, err error) {
	ev, has := o.Get("error")
	if !has {
		return false, nil
	}
	e, ok := jsonx.AsObject(ev)
	if !ok {
		return true, httpx.ErrDefer
	}
	status, ok1 := e.Val("status").(float64)
	msg, ok2 := e.Val("message").(string)
	if !ok1 || !ok2 || status != math.Trunc(status) || status < 400 || status > 599 {
		return true, httpx.ErrDefer
	}
	httpx.Error(w, r, int(status), msg)
	return true, nil
}

// ---- GET /api/team/status -------------------------------------------------

func (s *service) status(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	o, err := s.call(r, "status", nil)
	if err != nil {
		return err
	}
	if o.Has("error") {
		return httpx.ErrDefer // the route has no try/catch
	}
	out, ok := composeStatus(o)
	if !ok {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

// composeStatus builds the status route's answer from the bridge read.
func composeStatus(o *jsonx.Object) (*jsonx.Object, bool) {
	hostSettings, ok1 := jsonx.AsObject(o.Val("hostSettings"))
	hostStatus, ok2 := jsonx.AsObject(o.Val("hostStatus"))
	if !ok1 || !ok2 || !o.Has("lanAddresses") || !o.Has("relay") || !o.Has("client") {
		return nil, false
	}
	mode := "none"
	if o.Val("hosting") == true {
		mode = "host"
	} else if o.Val("member") == true {
		mode = "member"
	}

	// { ...hostSettings, ...hostStatus, port: hostStatus.port ?? hostSettings.port, lanAddresses, relay }
	host := hostSettings.Clone()
	for _, k := range hostStatus.Keys() {
		host.Set(k, hostStatus.Val(k))
	}
	if p, ok := hostStatus.Get("port"); ok && p != nil {
		host.Set("port", p)
	} else if p, ok := hostSettings.Get("port"); ok {
		host.Set("port", p)
	} else {
		host.Delete("port") // port: undefined
	}
	host.Set("lanAddresses", o.Val("lanAddresses"))
	host.Set("relay", o.Val("relay"))

	out := jsonx.NewObject()
	out.Set("mode", mode)
	out.Set("host", host)
	out.Set("client", o.Val("client"))
	switch mode {
	case "host":
		me := jsonx.NewObject()
		me.Set("id", organizerID)
		if v, ok := o.Get("hostName"); ok {
			me.Set("name", v)
		}
		copyKey(me, "email", hostSettings, "email")
		copyKey(me, "avatar", hostSettings, "avatar")
		out.Set("me", me)
	case "member":
		m, ok := jsonx.AsObject(o.Val("membership"))
		if !ok {
			return nil, false
		}
		me := jsonx.NewObject()
		copyKey(me, "id", m, "memberId")
		copyKey(me, "name", m, "name")
		copyKey(me, "email", m, "email")
		copyKey(me, "avatar", m, "avatar")
		out.Set("me", me)
	default:
		out.Set("me", nil)
	}
	return out, true
}

// copyKey is `to[k] = from[fk]`, which JSON drops when from has no fk.
func copyKey(to *jsonx.Object, k string, from *jsonx.Object, fk string) {
	if v, ok := from.Get(fk); ok {
		to.Set(k, v)
	}
}

// ---- relayed GETs ---------------------------------------------------------

// relayed is a GET that a host answers from its core (wrapped in {key}, or
// raw when key is "") and a member relays to its host (Node's turn).
func (s *service) relayed(what, key string) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		args := map[string]string{}
		switch what {
		case "messages":
			args["id"] = router.Param(r, "id")
		case "search":
			q, ok := query(r)
			if !ok {
				return httpx.ErrDefer
			}
			args["q"] = q["q"] // typeof q === 'string' ? q : ''
		}
		o, err := s.call(r, what, args)
		if err != nil {
			return err
		}
		if o.Val("hosting") != true {
			if o.Val("member") == true {
				return s.relay(w, r, memberPath(what, args)) // TeamClient relay
			}
			httpx.Error(w, r, 409, notMember)
			return nil
		}
		if handled, err := viewError(w, r, o); handled {
			return err
		}
		v, ok := o.Get("value")
		if !ok {
			return httpx.ErrDefer
		}
		if key == "" {
			httpx.JSON(w, r, 200, v)
			return nil
		}
		out := jsonx.NewObject()
		out.Set(key, v)
		httpx.JSON(w, r, 200, out)
		return nil
	}
}

// memberPath is the host path a member's route asks for.
func memberPath(what string, args map[string]string) string {
	switch what {
	case "messages":
		return "/api/team/channels/" + EncodeURIComponent(args["id"]) + "/messages"
	case "search":
		return "/api/team/search?q=" + EncodeURIComponent(args["q"])
	}
	return "/api/team/" + what
}

// relay is res.json(await client.request('GET', path)), fail() on a throw.
func (s *service) relay(w http.ResponseWriter, r *http.Request, path string) error {
	if s.member == nil {
		return httpx.ErrDefer
	}
	data, status, msg, err := s.member(r.Context(), path)
	if err != nil {
		return httpx.ErrDefer
	}
	if status != 200 {
		httpx.Error(w, r, status, msg)
		return nil
	}
	httpx.JSON(w, r, 200, data)
	return nil
}

// EncodeURIComponent is JavaScript's encodeURIComponent for valid UTF-8.
func EncodeURIComponent(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// ---- GET /api/team/files/:name ------------------------------------------

var fileTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
}

// conditional reports a header that makes send answer something other than
// the plain 200.
func conditional(r *http.Request) bool {
	for _, h := range []string{"If-None-Match", "If-Modified-Since", "If-Match", "If-Unmodified-Since", "Range", "If-Range"} {
		if r.Header.Get(h) != "" {
			return true
		}
	}
	return false
}

func (s *service) file(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if FileDeferred(r) {
		return httpx.ErrDefer
	}
	o, err := s.call(r, "file", map[string]string{"name": router.Param(r, "name")})
	if err != nil {
		return err
	}
	if o.Val("hosting") != true {
		if o.Val("member") == true {
			return httpx.ErrDefer
		}
		httpx.Error(w, r, 409, notMember)
		return nil
	}
	if handled, err := viewError(w, r, o); handled {
		return err
	}
	v, ok := o.Get("value")
	if !ok {
		return httpx.ErrDefer
	}
	if v == nil {
		httpx.Error(w, r, 404, "Not found")
		return nil
	}
	file, ok := v.(string)
	if !ok {
		return httpx.ErrDefer
	}
	return SendFile(w, r, file, httpx.Common)
}

// FileDeferred reports a files request whose send() answer is not
// reproduced: validators or ranges under the kill switch (G234:
// sendRegular answers send's 304 and defers the rest itself).
func FileDeferred(r *http.Request) bool {
	return conditional(r) && httpx.ConditionalInNode()
}

// SendFile is res.sendFile(file) behind Cache-Control: private,
// max-age=86400 for an image teamFilePath returned; common sets the app's
// own headers (the loopback app's cors and X-Powered-By, or the member
// listener's). A missing file is 404 Not found (sendFile's error callback);
// anything send() would answer differently is ErrDefer, before a write. The
// data folder may be below a dot folder (~/.local/share/alma), so callers
// check the file's own name, and the path isn't checked here.
func SendFile(w http.ResponseWriter, r *http.Request, file string, common func(http.Header)) error {
	if !filepath.IsAbs(file) {
		return httpx.ErrDefer
	}
	return sendRegular(w, r, file, common, "private, max-age=86400", func() error {
		notFound(w, r, common)
		return nil
	})
}

// Conditional reports a request header that makes send() answer something
// other than the plain 200 (validators and ranges).
func Conditional(r *http.Request) bool { return conditional(r) }

// SendFileCC is res.sendFile(file) with send()'s defaults behind
// Cache-Control cc, for an image file the caller already found. Anything
// send() would answer differently (another type, a file gone
// since the caller looked) is ErrDefer, before a write.
func SendFileCC(w http.ResponseWriter, r *http.Request, file string, common func(http.Header), cc string) error {
	if !filepath.IsAbs(file) || (conditional(r) && httpx.ConditionalInNode()) {
		return httpx.ErrDefer
	}
	return sendRegular(w, r, file, common, cc, func() error { return httpx.ErrDefer })
}

// SendStatic is express.static(root, { maxAge }) serving rel (the decoded
// request path below the mount, "/"-separated) with Cache-Control cc: the
// image types SendFile knows, from a regular file. A dot segment (dotfiles
// 'ignore') or a missing file falls through in Express, so it is ErrDefer
// here, as is everything else send() would answer differently.
func SendStatic(w http.ResponseWriter, r *http.Request, root, rel string, common func(http.Header), cc string) error {
	if root == "" || !filepath.IsAbs(root) || rel == "" {
		return httpx.ErrDefer
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part[0] == '.' || strings.ContainsAny(part, "\\:\x00") {
			return httpx.ErrDefer
		}
	}
	return sendRegular(w, r, filepath.Join(root, filepath.FromSlash(rel)), common, cc, func() error { return httpx.ErrDefer })
}

// sendRegular answers a regular image file with send()'s headers; missing
// runs when the file does not exist.
func sendRegular(w http.ResponseWriter, r *http.Request, file string, common func(http.Header), cc string, missing func() error) error {
	typ, ok := fileTypes[strings.ToLower(filepath.Ext(file))]
	if !ok || filepath.Ext(file) != strings.ToLower(filepath.Ext(file)) {
		return httpx.ErrDefer
	}
	st, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return missing()
	}
	if err != nil || !st.Mode().IsRegular() {
		return httpx.ErrDefer
	}
	f, err := os.Open(file)
	if err != nil {
		return httpx.ErrDefer
	}
	defer f.Close()
	if st, err = f.Stat(); err != nil || !st.Mode().IsRegular() {
		return httpx.ErrDefer
	}
	ms := statMs(st.ModTime())
	lastModified := time.UnixMilli(ms).UTC().Format(http.TimeFormat)
	etag := `W/"` + strconv.FormatInt(st.Size(), 16) + "-" + strconv.FormatInt(ms, 16) + `"`
	// G234: send's conditional GET (its 304) in Go; a precondition or a
	// range it would answer otherwise stays Node's.
	fresh, ok := httpx.FileFresh(r, etag, lastModified)
	if !ok || (conditional(r) && httpx.ConditionalInNode()) {
		return httpx.ErrDefer
	}
	h := w.Header()
	common(h)
	h.Set("Cache-Control", cc)
	h.Set("Accept-Ranges", "bytes")
	h.Set("Last-Modified", lastModified)
	h.Set("ETag", etag)
	if fresh {
		httpx.NotModified(w)
		return nil
	}
	h.Set("Content-Type", typ)
	h.Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.CopyN(w, f, st.Size())
	return nil
}

// notFound is res.status(404).json({ error: 'Not found' }) after common's
// headers (as the loopback route always answered it).
func notFound(w http.ResponseWriter, r *http.Request, common func(http.Header)) {
	common(w.Header())
	o := jsonx.NewObject()
	o.Set("error", "Not found")
	body := jsonx.Marshal(o)
	SendBody(w, r, 404, "application/json; charset=utf-8", body)
}

// SendBody is res.send(body) after the app's headers are set: the weak
// ETag, the freshness check, Content-Type and Content-Length.
func SendBody(w http.ResponseWriter, r *http.Request, status int, contentType string, body []byte) {
	h := w.Header()
	etag := httpx.ETag(body)
	h.Set("ETag", etag)
	if httpx.Fresh(r, status, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", contentType)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func statMs(t time.Time) int64 {
	ms := float64(t.Unix())*1e3 + float64(t.Nanosecond())/1e6
	return int64(math.Floor(ms + 0.5))
}

// ---- loopback-only reads ----------------------------------------------------

func (s *service) drafts(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	o, err := s.call(r, "drafts", nil)
	if err != nil {
		return err
	}
	if o.Has("error") {
		return httpx.ErrDefer
	}
	out := jsonx.NewObject()
	copyKey(out, "draft", o, "value")
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *service) hostInvites(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	o, err := s.call(r, "host-invites", nil)
	if err != nil {
		return err
	}
	if o.Has("error") {
		return httpx.ErrDefer
	}
	out := jsonx.NewObject()
	copyKey(out, "invites", o, "value")
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *service) hostMembers(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	o, err := s.call(r, "host-members", nil)
	if err != nil {
		return err
	}
	if o.Has("error") {
		return httpx.ErrDefer
	}
	members, ok := composeHostMembers(o)
	if !ok {
		return httpx.ErrDefer
	}
	out := jsonx.NewObject()
	out.Set("members", members)
	httpx.JSON(w, r, 200, out)
	return nil
}

// composeHostMembers is listMembers().map(m => ({ ...m, online })).
func composeHostMembers(o *jsonx.Object) ([]any, bool) {
	list, ok1 := o.Val("value").([]any)
	connected, ok2 := o.Val("connected").([]any)
	if !ok1 || !ok2 {
		return nil, false
	}
	online := map[string]bool{}
	for _, c := range connected {
		if id, ok := c.(string); ok {
			online[id] = true
		}
	}
	out := make([]any, 0, len(list))
	for _, item := range list {
		m, ok := jsonx.AsObject(item)
		if !ok {
			return nil, false
		}
		id, isStr := m.Val("id").(string)
		if !isStr && m.Has("id") {
			return nil, false // Set.has on a non-string id: not reproduced
		}
		c := m.Clone()
		c.Set("online", isStr && online[id])
		out = append(out, c)
	}
	return out, true
}
