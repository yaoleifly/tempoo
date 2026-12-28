package discord

// go-bridge(b91): the /api/discord/* routes (server-go/PLAN.md "B91").
//
// Go runs what DiscordBridge / DiscordBot do for each route: the body
// checks, the discord.js object-model decisions (channels.fetch,
// messages.fetch, users.fetch + createDM, guilds.fetch, the channel
// capability checks), the REST requests themselves through this package's
// rate-limit buckets (the same REST manager the bot's own requests use),
// the message payloads MessagePayload builds, splitDiscordMessage, the
// multipart body @discordjs/rest + undici send, and the answers.
//
// What only Node has — the discord.js Client's caches, the bot's dedup
// table and its group history — is read and written through one narrow op,
// POST /__alma_go/discord-route (electron/go-b91-bridge.ts):
//
//	{op:'state', route, …ids} → what the caches hold for this route (and,
//	                             for send, the dedup claim)
//	{op:'done', adds, record?, unauthorized?} → the cache _add()s
//	                             discord.js would have made, in order, and
//	                             the bot's bookkeeping for a sent message
//	{op:'release', claim…}     → give back a dedup claim before deferring

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/yetone/alma/server-go/internal/authbase"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// RoutePath is Node's op for the routes (nodebridge.DiscordRoute).
const RoutePath = "/__alma_go/discord-route"

// RouteFunc posts one op to RoutePath and returns Node's JSON answer.
type RouteFunc func(ctx context.Context, body []byte) ([]byte, error)

// Register adds the /api/discord/* routes Go answers.
func (rt *Runtime) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/discord/servers", Group, false, rt.owning(rt.routeServers))
	r.Handle(http.MethodPost, "/api/discord/channels/:channelId/send", Group, true, rt.owning(rt.routeSend))
	r.Handle(http.MethodPost, "/api/discord/channels/:channelId/send-photo", Group, true, rt.owning(rt.routeSendPhoto))
	r.Handle(http.MethodPost, "/api/discord/channels/:channelId/send-file", Group, true, rt.owning(rt.routeSendFile))
	r.Handle(http.MethodPost, "/api/discord/channels/:channelId/sticker", Group, true, rt.owning(rt.routeSticker))
	r.Handle(http.MethodPost, "/api/discord/dm", Group, true, rt.owning(rt.routeDM))
	r.Handle(http.MethodDelete, "/api/discord/channels/:channelId/messages/:messageId", Group, false, rt.owning(rt.routeDelete))
	r.Handle(http.MethodGet, "/api/discord/channels/:channelId/messages", Group, false, rt.owning(rt.routeMessages))
	r.Handle(http.MethodGet, "/api/discord/stickers", Group, false, rt.owning(rt.routeStickers))
	r.Handle(http.MethodPost, "/api/discord/reaction", Group, true, rt.owning(rt.routeReaction))
}

// owning is h, except that a request h hands to Node is answered here
// while the bot is Go's: Node has no bot then, and its answer to anything
// would be "Discord bot not active" about a bot that is online.
func (rt *Runtime) owning(h router.Handler) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
		err := h(w, r, body, over)
		if !errors.Is(err, httpx.ErrDefer) || rt.owned.Load() == nil {
			return err
		}
		rt.cfg.Logf("[discord] %s %s: a request or an answer this server cannot read", r.Method, r.URL.Path)
		httpx.JSON(w, r, http.StatusInternalServerError, errObj("Alma could not read this Discord request or Discord's answer to it"))
		return nil
	}
}

var errDefer = httpx.ErrDefer

// reID is what Go puts in a route path: the ids discord.js interpolates as
// they are (anything else goes to Node, whose URL would differ).
var reID = lazyre.New(`^[0-9A-Za-z_-]+$`)

// --- Node's state ---

type nodeChannel struct {
	Type    json.RawMessage `json:"type"`
	Partial bool            `json:"partial"`
}

type nodeDM struct {
	ID      string `json:"id"`
	Partial bool   `json:"partial"`
}

// An empty RawMessage is undefined, left out as JSON.stringify does (the
// owned client's state is marshalled here: nil would read back as null).
type nodeGuildChannel struct {
	ID   string          `json:"id"`
	Name json.RawMessage `json:"name,omitempty"`
	Type json.RawMessage `json:"type,omitempty"`
}

type nodeGuild struct {
	ID          string             `json:"id"`
	Name        json.RawMessage    `json:"name,omitempty"`
	MemberCount json.RawMessage    `json:"memberCount,omitempty"`
	Channels    []nodeGuildChannel `json:"channels"`
}

// nodeState is op 'state”s answer.
type nodeState struct {
	Inactive   bool         `json:"inactive"`
	NoBot      bool         `json:"noBot"`
	Defer      bool         `json:"defer"`
	Suppressed bool         `json:"suppressed"`
	Claim      *float64     `json:"claim"`
	DedupGo    bool         `json:"dedupGo"` // G20c: the send dedup is this package's (dedup.go)
	RestID     string       `json:"restId"`
	API        string       `json:"api"`
	Version    jsString     `json:"version"`
	Timeout    float64      `json:"timeout"`
	Headers    [][2]string  `json:"headers"`
	GuildIDs   []string     `json:"guildIds"`
	ChannelIDs []string     `json:"channelIds"`
	Channel    *nodeChannel `json:"channel"`
	Message    bool         `json:"message"`
	User       bool         `json:"user"`
	DMChannel  *nodeDM      `json:"dmChannel"`
	Guilds     []nodeGuild  `json:"guilds"`
	Locale     string       `json:"locale"`
}

func (s *nodeState) hasGuild(id string) bool {
	for _, g := range s.GuildIDs {
		if g == id {
			return true
		}
	}
	return false
}

func (s *nodeState) guild(id string) *nodeGuild {
	for i := range s.Guilds {
		if s.Guilds[i].ID == id {
			return &s.Guilds[i]
		}
	}
	return nil
}

func (s *nodeState) hasChannel(id string) bool {
	for _, c := range s.ChannelIDs {
		if c == id {
			return true
		}
	}
	return false
}

func (rt *Runtime) nodeOp(ctx context.Context, op map[string]any) ([]byte, error) {
	if o := rt.owned.Load(); o != nil {
		return o.op(op) // G21b: the bot is Go's (owned.go)
	}
	if rt.cfg.Route == nil {
		return nil, errDefer
	}
	return rt.cfg.Route(ctx, marshal(op))
}

// routeCall is one route's run: Node's state, the cache adds to hand back,
// whether a 401 cleared the token.
type routeCall struct {
	rt           *Runtime
	ctx          context.Context
	st           *nodeState
	route        string
	adds         []map[string]any
	unauthorized bool
	claim        map[string]any // op 'release' when the send must go to Node
	localClaim   bool           // claim is this package's dedup's (dedup.go)
	noAuth       bool           // auth: false (an interaction callback)
}

// begin runs op 'state'. done false: the route already answered (or
// defers, with err).
func (rt *Runtime) begin(w http.ResponseWriter, r *http.Request, route string, fields map[string]any) (c *routeCall, done bool, err error) {
	c, inactive, err := rt.state(r.Context(), route, fields)
	if err != nil {
		return nil, true, err
	}
	if inactive {
		httpx.JSON(w, r, http.StatusBadRequest, errObj("Discord bot not active"))
		return nil, true, nil
	}
	return c, false, nil
}

// state is begin without the HTTP answer: inactive when Node has no
// DiscordBridge (this.discordBridge is null).
func (rt *Runtime) state(ctx context.Context, route string, fields map[string]any) (c *routeCall, inactive bool, err error) {
	if rt.owned.Load() == nil && rt.cfg.NodeNoBridge != nil && rt.cfg.NodeNoBridge() {
		// G23: Node's answer is {inactive:true} (no DiscordBridge there).
		if route != "servers" {
			return nil, true, nil
		}
		st := nodeState{Inactive: true, NoBot: true}
		return &routeCall{rt: rt, ctx: context.WithoutCancel(ctx), st: &st, route: route}, false, nil
	}
	if rt.owned.Load() == nil && rt.systemProxyNode(ctx, "discord.com") {
		return nil, false, errDefer // Chromium's proxy: Node's client sends
	}
	op := map[string]any{"op": "state", "route": route}
	for k, v := range fields {
		op[k] = v
	}
	// The requests outlive a caller that hangs up, as Node's would.
	ctx = context.WithoutCancel(ctx)
	raw, err := rt.nodeOp(ctx, op)
	if err != nil {
		return nil, false, errDefer
	}
	var st nodeState
	if json.Unmarshal(raw, &st) != nil {
		return nil, false, errDefer
	}
	if st.Defer {
		return nil, false, errDefer
	}
	if st.Inactive && route == "servers" {
		st.NoBot = true // this.discordBridge?.listServers() → []
	} else if st.Inactive {
		return nil, true, nil
	}
	c = &routeCall{rt: rt, ctx: ctx, st: &st, route: route}
	if route == "send" && st.DedupGo && !st.NoBot {
		// G20c: Node's bridge sends through this package's dedup.
		text, _ := fields["text"].(string)
		replyTo, _ := fields["replyTo"].(string)
		if claim, ok := rt.ClaimSend(str(fields["channelId"]), text, replyTo); ok {
			st.Claim = &claim
			c.localClaim = true
		} else {
			st.Suppressed = true
		}
	}
	if st.NoBot || st.Suppressed {
		return c, false, nil
	}
	if st.RestID == "" || strings.TrimRight(st.API, "/") != APIBase || st.Version == "" || len(st.Headers) == 0 {
		return nil, false, errDefer
	}
	return c, false, nil
}

// release gives the send's dedup claim back, then defers.
func (c *routeCall) deferRoute() error {
	if c.claim != nil && c.localClaim {
		replyTo, _ := c.claim["replyTo"].(string)
		c.rt.ReleaseSend(str(c.claim["channelId"]), str(c.claim["text"]), replyTo, c.claim["claim"].(float64))
	} else if c.claim != nil {
		op := map[string]any{"op": "release"}
		for k, v := range c.claim {
			op[k] = v
		}
		c.rt.nodeOp(c.ctx, op)
	}
	return errDefer
}

// finish hands the adds and the bookkeeping to Node. extra is what Node
// reads back after the adds (op 'done”s answer).
func (c *routeCall) finish(record map[string]any) ([]byte, error) {
	if len(c.adds) == 0 && record == nil && !c.unauthorized {
		return []byte(`{}`), nil
	}
	op := map[string]any{"op": "done", "route": c.route, "adds": c.adds}
	if c.adds == nil {
		op["adds"] = []any{}
	}
	if record != nil {
		op["record"] = record
	}
	if c.unauthorized {
		op["unauthorized"] = true
	}
	ans, err := c.rt.nodeOp(c.ctx, op)
	if err != nil {
		// The requests were made: answer from them (Node's caches catch up
		// from the gateway; the history line is lost).
		c.rt.cfg.Logf("[discord] %s: Node's bookkeeping failed: %v", c.route, err)
	}
	return ans, err
}

func (c *routeCall) add(a map[string]any) { c.adds = append(c.adds, a) }

func errObj(msg string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("error", msg)
	return o
}

// --- the REST requests ---

// callErr is what discord.js would have thrown: msg is String(err).
// deferred: Go cannot tell exactly (the request was a read, so Node may
// make it again).
type callErr struct {
	msg      string
	deferred bool
	status   int // Discord's 4xx, 0 for anything else
}

func (e *callErr) Error() string { return e.msg }

// settle is err with nothing left to Node while the bot is Go's: Node has
// no bot to make the request again with.
func (c *routeCall) settle(err error) error {
	var ce *callErr
	if c.rt.owned.Load() == nil || !errors.As(err, &ce) || !ce.deferred {
		return err
	}
	msg := ce.msg
	if msg == "" {
		msg = "Error: an answer from Discord that Alma cannot read"
	}
	return &callErr{msg: msg}
}

// unreadable is whether Go would read the JSON raw otherwise than Node. With
// the bot Go's there is no other reading: half a character is U+FFFD.
func (c *routeCall) unreadable(raw []byte) bool {
	return c.rt.owned.Load() == nil && hasLoneSurrogate(raw)
}

func isDeferred(err error) bool {
	var ce *callErr
	return errors.As(err, &ce) && ce.deferred
}

// jsErrString is Error.prototype.toString.
func jsErrString(name, msg string) string {
	if msg == "" {
		return name
	}
	if name == "" {
		return msg
	}
	return name + ": " + msg
}

type wireBody struct {
	json      []byte // a JSON body
	multipart []byte // a FormData body
	boundary  string
}

// request is REST.request through this package's buckets: a 5xx after the
// retries is HTTPError, a 4xx DiscordAPIError (a 401 clears the token).
func (c *routeCall) request(method, route, query string, b wireBody) (*restResult, error) {
	res, err := c.requestOnce(method, route, query, b)
	return res, c.settle(err)
}

func (c *routeCall) requestOnce(method, route, query string, b wireBody) (*restResult, error) {
	var headers [][2]string
	var body []byte
	if b.json != nil {
		headers = append(headers, [2]string{"Content-Type", "application/json"})
		body = b.json
	}
	for _, h := range c.st.Headers {
		if c.noAuth && strings.EqualFold(h[0], "Authorization") {
			continue
		}
		headers = append(headers, h)
	}
	if b.multipart != nil {
		body = b.multipart
		headers = append(headers, [2]string{"Content-Type", "multipart/form-data; boundary=" + b.boundary})
	}
	target := APIBase + "/v" + string(c.st.Version) + route + query
	u, err := url.Parse(target)
	if err != nil {
		return nil, &callErr{deferred: true}
	}
	timeout := 15 * time.Second
	if c.st.Timeout > 0 && c.st.Timeout < 1<<31 {
		timeout = time.Duration(c.st.Timeout) * time.Millisecond
	}
	req := &restRequest{method: method, url: target, headers: headers, body: body, timeout: timeout, fullRoute: fullRoute(u)}
	res, err := c.rt.rest(c.st.RestID).queue(c.ctx, req)
	if err != nil {
		var re *restError
		if errors.As(err, &re) {
			name := "Error"
			if re.kind == "abort" {
				name = "AbortError"
			}
			return nil, &callErr{msg: jsErrString(name, re.msg)}
		}
		return nil, &callErr{msg: jsErrString("Error", err.Error())}
	}
	switch {
	case res.status >= 500 && res.status < 600:
		st := http.StatusText(res.status)
		if st == "" {
			return nil, &callErr{deferred: true} // Node's STATUS_CODES may know it
		}
		return nil, &callErr{msg: jsErrString("HTTPError", st)}
	case res.status >= 400 && res.status < 500:
		if res.status == http.StatusUnauthorized {
			c.unauthorized = true
		}
		err := discordAPIError(res)
		var ce *callErr
		if errors.As(err, &ce) {
			ce.status = res.status
		}
		return nil, err
	}
	return res, nil
}

func isJSONResponse(res *restResult) bool {
	return strings.HasPrefix(res.header.Get("Content-Type"), "application/json")
}

// discordAPIError is String(new DiscordAPIError(parseResponse(res), …)).
func discordAPIError(res *restResult) error {
	if !isJSONResponse(res) {
		// An ArrayBuffer: no code, no error_description.
		return &callErr{msg: jsErrString("DiscordAPIError[undefined]", "No Description")}
	}
	v, err := jsonx.Parse(res.body)
	if err != nil || hasLoneSurrogate(res.body) {
		return &callErr{deferred: true}
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return &callErr{deferred: true}
	}
	var code any = authbase.Undefined
	if o.Has("code") {
		code = o.Val("code")
	} else if o.Has("error") {
		code = o.Val("error")
	}
	codeStr, ok := jsTemplate(code)
	if !ok {
		return &callErr{deferred: true}
	}
	var msg string
	if o.Has("code") {
		if authbase.Truthy(o.Val("errors")) {
			// flattenDiscordError
			m, _ := o.Val("message").(string)
			return &callErr{msg: jsErrString("DiscordAPIError["+codeStr+"]", m), deferred: true}
		}
		m := o.Val("message")
		if authbase.Truthy(m) {
			s, isStr := m.(string)
			if !isStr {
				return &callErr{deferred: true}
			}
			msg = s
		} else {
			msg = "Unknown Error"
		}
	} else {
		d, has := o.Get("error_description")
		switch {
		case !has || d == nil:
			msg = "No Description"
		default:
			s, isStr := d.(string)
			if !isStr {
				return &callErr{deferred: true}
			}
			msg = s
		}
	}
	return &callErr{msg: jsErrString("DiscordAPIError["+codeStr+"]", msg)}
}

// jsTemplate is `${v}` for the values Go can print as JS does.
func jsTemplate(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case float64:
		return jsonx.FormatNumber(x), true
	case bool:
		return strconv.FormatBool(x), true
	case nil:
		return "null", true
	}
	if authbase.IsUndef(v) {
		return "undefined", true
	}
	return "", false
}

// getJSON is a request whose answer discord.js parses: a JSON body, raw
// for Node and parsed for Go. A non-JSON success is an ArrayBuffer Go does
// not model.
func (c *routeCall) getJSON(method, route, query string, b wireBody) ([]byte, any, error) {
	res, err := c.request(method, route, query, b)
	if err != nil {
		return nil, nil, err
	}
	if !isJSONResponse(res) {
		return nil, nil, c.settle(&callErr{msg: "Error: the response was not JSON", deferred: method == http.MethodGet})
	}
	v, perr := jsonx.Parse(res.body)
	if perr != nil {
		return nil, nil, c.settle(&callErr{msg: "SyntaxError: " + perr.Error(), deferred: method == http.MethodGet})
	}
	return res.body, v, nil
}

// --- discord.js's object model ---

// Channel capabilities by class: 'send' in channel and 'messages' in
// channel are the same for every class discord.js makes.
const (
	capNone = iota
	capText
)

// channelCap is the class of a cached channel of type t: capText for the
// text-based ones, capNone for the rest, ok false for a class Go does not
// model (a PartialGroupDMChannel, an unknown type).
func channelCap(t int) (int, bool) {
	switch t {
	case 0, 1, 2, 5, 10, 11, 12, 13:
		return capText, true
	case 4, 14, 15, 16:
		return capNone, true
	}
	return 0, false
}

// jsInt reads a JSON value as the integer it holds (data.type === n).
func jsInt(v any) (int, bool) {
	f, ok := v.(float64)
	if !ok || f != float64(int(f)) {
		return 0, false
	}
	return int(f), true
}

func rawInt(raw json.RawMessage) (int, bool) {
	v, err := jsonx.Parse(raw)
	if err != nil {
		return 0, false
	}
	return jsInt(v)
}

// fetchChannel is client.channels.fetch(id): text reports whether the
// channel discord.js returns has send/messages (false also for null).
func (c *routeCall) fetchChannel(id string) (text bool, err error) {
	if ch := c.st.Channel; ch != nil && !ch.Partial {
		t, ok := rawInt(ch.Type)
		if !ok {
			return false, errDefer
		}
		k, ok := channelCap(t)
		if !ok {
			return false, errDefer
		}
		return k == capText, nil
	}
	raw, v, err := c.getJSON(http.MethodGet, "/channels/"+id, "", wireBody{})
	if err != nil {
		if isDeferred(err) {
			return false, errDefer
		}
		return false, err
	}
	o, ok := jsonx.AsObject(v)
	if !ok || o.Val("id") != id {
		return false, errDefer
	}
	if ch := c.st.Channel; ch != nil {
		// The cached (partial) channel is patched and returned.
		t, ok := rawInt(ch.Type)
		if !ok {
			return false, errDefer
		}
		k, ok := channelCap(t)
		if !ok {
			return false, errDefer
		}
		c.add(map[string]any{"t": "channel", "data": json.RawMessage(raw)})
		return k == capText, nil
	}
	k, known, ok := createChannelCap(o, c.st, "")
	if !ok {
		return false, errDefer
	}
	c.add(map[string]any{"t": "channel", "data": json.RawMessage(raw)})
	return known && k == capText, nil
}

// createChannelCap is createChannel(client, data, guild): known false when
// it makes nothing (null). guildID is the guild passed in ("" for none).
// ok false: a class Go does not model.
func createChannelCap(o *jsonx.Object, st *nodeState, guildID string) (k int, known, ok bool) {
	t, isInt := jsInt(o.Val("type"))
	if guildID == "" && !authbase.Truthy(field(o, "guild_id")) {
		switch {
		case isInt && t == 3:
			return 0, false, false // PartialGroupDMChannel
		case authbase.Truthy(field(o, "recipients")) || (isInt && t == 1):
			return capText, true, true // DMChannel
		}
		return 0, false, true
	}
	if guildID == "" {
		gid, isStr := o.Val("guild_id").(string)
		if !isStr || !st.hasGuild(gid) {
			return 0, false, true
		}
	}
	if !isInt || t == 1 || t == 3 {
		return 0, false, true
	}
	k, known = channelCap(t)
	return k, known, true
}

func field(o *jsonx.Object, k string) any {
	if v, ok := o.Get(k); ok {
		return v
	}
	return authbase.Undefined
}

// fetchMessage is channel.messages.fetch(id) for a text channel: false
// when discord.js's message would not be this one (Go defers).
func (c *routeCall) fetchMessage(channelID, id string) error {
	if c.st.Message {
		return nil
	}
	raw, v, err := c.getJSON(http.MethodGet, "/channels/"+channelID+"/messages/"+id, "", wireBody{})
	if err != nil {
		if isDeferred(err) {
			return errDefer
		}
		return err
	}
	o, ok := jsonx.AsObject(v)
	// msg.channel is channels.resolve(data.channel_id); msg.id is data.id.
	if !ok || o.Val("id") != id || o.Val("channel_id") != channelID {
		return errDefer
	}
	c.add(map[string]any{"t": "message", "channelId": channelID, "data": json.RawMessage(raw)})
	return nil
}

// sendPayload is TextBasedChannel.send: POST the message, then
// messages.cache.get(d.id) ?? messages._add(d). It returns sent.id.
func (c *routeCall) sendPayload(channelID string, b wireBody) (any, error) {
	raw, v, err := c.getJSON(http.MethodPost, "/channels/"+channelID+"/messages", "", b)
	if err != nil {
		return nil, err
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, &callErr{msg: "TypeError: the message is not an object"}
	}
	c.add(map[string]any{"t": "sent", "channelId": channelID, "data": json.RawMessage(raw)})
	return field(o, "id"), nil
}

// messageBody is MessagePayload.resolveBody's body for the options the
// bot sends (no allowedMentions, enforceNonce or failIfNotExists set).
func messageBody(content *string, replyTo string, attachments int, stickers []string) []byte {
	o := jsonx.NewObject()
	if content != nil {
		o.Set("content", *content)
	}
	o.Set("tts", false)
	o.Set("enforce_nonce", false)
	if replyTo != "" {
		ref := jsonx.NewObject()
		ref.Set("message_id", replyTo)
		ref.Set("fail_if_not_exists", true)
		o.Set("message_reference", ref)
	}
	if attachments > 0 {
		list := make([]any, attachments)
		for i := range list {
			a := jsonx.NewObject()
			a.Set("id", strconv.Itoa(i))
			list[i] = a
		}
		o.Set("attachments", list)
	}
	if stickers != nil {
		list := make([]any, len(stickers))
		for i, s := range stickers {
			list[i] = s
		}
		o.Set("sticker_ids", list)
	}
	return jsonx.Marshal(o)
}

// formBody is the FormData @discordjs/rest builds for one file plus
// payload_json, as undici serializes it.
func (rt *Runtime) formBody(name, contentType string, data, payload []byte) wireBody {
	boundary := fmt.Sprintf("----formdata-undici-0%011d", int64(rt.cfg.Rand()*1e11))
	esc := strings.NewReplacer("\n", "%0A", "\r", "%0D", `"`, "%22")
	var b []byte
	b = append(b, "--"+boundary+"\r\nContent-Disposition: form-data; name=\"files[0]\""...)
	if name != "" {
		b = append(b, "; filename=\""+esc.Replace(name)+"\""...)
	}
	b = append(b, "\r\nContent-Type: "+contentType+"\r\n\r\n"...)
	b = append(b, data...)
	b = append(b, "\r\n"...)
	b = append(b, "--"+boundary+"\r\nContent-Disposition: form-data; name=\"payload_json\"\r\n\r\n"...)
	b = append(b, normalizeLinefeeds(string(payload))...)
	b = append(b, "\r\n--"+boundary+"--\r\n"...)
	return wireBody{multipart: b, boundary: boundary}
}

func normalizeLinefeeds(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.ReplaceAll(s, "\n", "\r\n")
}

// --- the request body ---

// body reads the JSON body as req.body; ok false defers (Express would
// answer otherwise, or a string Go would read differently).
func body(r *http.Request, b []byte, over bool) (*jsonx.Object, bool) {
	in, ok := httpx.JSONBody(r, b, over)
	if !ok || hasLoneSurrogate(b) {
		return nil, false
	}
	return in, true
}

// hasLoneSurrogate is whether the JSON b has a \uXXXX escape of half a
// character, which jsonx reads as U+FFFD and Node keeps. An emoji written
// as \ud83d\ude00 is a pair: both read it the same.
func hasLoneSurrogate(b []byte) bool {
	unit := func(i int) (rune, bool) {
		if i+6 > len(b) || b[i] != '\\' || b[i+1] != 'u' {
			return 0, false
		}
		n, err := strconv.ParseUint(string(b[i+2:i+6]), 16, 16)
		return rune(n), err == nil
	}
	for i := 0; i < len(b); i++ {
		if b[i] != '\\' {
			continue
		}
		r, ok := unit(i)
		if !ok || !utf16.IsSurrogate(r) {
			i++ // the escaped character, a backslash too
			continue
		}
		low, _ := unit(i + 6)
		if utf16.DecodeRune(r, low) == utf8.RuneError {
			return true
		}
		i += 11
	}
	return false
}

// id is a body field used as a snowflake: ok false defers.
func idField(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok && reID.MatchString(s)
}

func pathID(r *http.Request, name string) (string, bool) {
	s := router.Param(r, name)
	return s, reID.MatchString(s)
}

// --- the routes ---

func (rt *Runtime) routeSend(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	channelID, ok := pathID(r, "channelId")
	if !ok {
		return errDefer
	}
	in, ok := body(r, b, over)
	if !ok {
		return errDefer
	}
	msg := field(in, "message")
	if !authbase.Truthy(msg) {
		httpx.JSON(w, r, http.StatusBadRequest, errObj("Message required"))
		return nil
	}
	text, isStr := msg.(string)
	if !isStr {
		return errDefer
	}
	replyTo := ""
	fields := map[string]any{"channelId": channelID, "text": text}
	switch v := field(in, "replyTo").(type) {
	case string:
		replyTo = v
		fields["replyTo"] = v
		if v != "" && !reID.MatchString(v) {
			return errDefer
		}
	case nil:
		fields["replyTo"] = nil
	default:
		if !authbase.IsUndef(v) {
			return errDefer
		}
	}
	c, done, err := rt.begin(w, r, "send", fields)
	if done {
		return err
	}
	fail := func() error {
		c.finish(nil)
		httpx.JSON(w, r, http.StatusInternalServerError, errObj("Failed to send message to channel"))
		return nil
	}
	if c.st.NoBot || c.st.Suppressed {
		return fail()
	}
	if c.st.Claim != nil {
		c.claim = map[string]any{"channelId": channelID, "text": text, "replyTo": fields["replyTo"], "claim": *c.st.Claim}
	}
	textCh, err := c.fetchChannel(channelID)
	if err == errDefer {
		return c.deferRoute()
	}
	if err != nil || !textCh {
		return fail()
	}
	var ids []any
	for i, part := range splitDiscordMessage(text) {
		ref := ""
		if i == 0 {
			ref = replyTo
		}
		p := part
		id, err := c.sendPayload(channelID, wireBody{json: messageBody(&p, ref, 0, nil)})
		if err != nil {
			return fail()
		}
		if authbase.IsUndef(id) {
			id = nil // sent.id undefined: [undefined] stringifies as [null]
		}
		ids = append(ids, id)
	}
	c.finish(map[string]any{"kind": "send", "channelId": channelID, "text": text, "ids": ids})
	o := jsonx.NewObject()
	o.Set("ok", true)
	if ids[0] != nil {
		o.Set("messageId", ids[0])
	}
	o.Set("messageIds", ids)
	o.Set("parts", float64(len(ids)))
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func (rt *Runtime) routeSendPhoto(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	return rt.sendAttachment(w, r, b, over, "photo")
}

func (rt *Runtime) routeSendFile(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	return rt.sendAttachment(w, r, b, over, "file")
}

// sendAttachment is sendPhoto / sendFile: an AttachmentBuilder(filePath)
// with the caption as content.
func (rt *Runtime) sendAttachment(w http.ResponseWriter, r *http.Request, b []byte, over bool, kind string) error {
	channelID, ok := pathID(r, "channelId")
	if !ok {
		return errDefer
	}
	in, ok := body(r, b, over)
	if !ok {
		return errDefer
	}
	fp := field(in, "filePath")
	if !authbase.Truthy(fp) {
		httpx.JSON(w, r, http.StatusBadRequest, errObj("filePath required"))
		return nil
	}
	path, isStr := fp.(string)
	// resolveFile fetches an http(s) URL and resolves a relative path
	// against Node's cwd (and, on Windows, a rooted one against its drive).
	if !isStr || strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") || !filepath.IsAbs(path) {
		return errDefer
	}
	var caption *string
	if cv := field(in, "caption"); authbase.Truthy(cv) {
		s, isStr := cv.(string)
		if !isStr {
			return errDefer
		}
		caption = &s
	}
	c, done, err := rt.begin(w, r, kind, map[string]any{"channelId": channelID})
	if done {
		return err
	}
	fail := func() error {
		c.finish(nil)
		httpx.JSON(w, r, http.StatusInternalServerError, errObj("Failed to send "+kind+" to channel"))
		return nil
	}
	if c.st.NoBot {
		return fail()
	}
	textCh, err := c.fetchChannel(channelID)
	if err == errDefer {
		return errDefer
	}
	if err != nil || !textCh {
		return fail()
	}
	// resolveFile: path.resolve, fs.stat (a non-file throws), readFile.
	clean := filepath.Clean(path)
	fi, err := os.Stat(clean)
	if err != nil || !fi.Mode().IsRegular() {
		return fail()
	}
	data, err := os.ReadFile(clean)
	if err != nil {
		return fail()
	}
	payload := messageBody(caption, "", 1, nil)
	id, err := c.sendPayload(channelID, rt.formBody(nodeBasename(path), fileContentType(data), data, payload))
	if err != nil {
		return fail()
	}
	label := "[" + kind + "]"
	if caption != nil {
		label = *caption
	}
	c.finish(map[string]any{"kind": kind, "channelId": channelID, "text": label})
	if !authbase.Truthy(id) {
		httpx.JSON(w, r, http.StatusInternalServerError, errObj("Failed to send "+kind+" to channel"))
		return nil
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	o.Set("messageId", id)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// nodeBasename is path.basename: path.win32's on Windows (either
// separator, a drive letter in front skipped), else path.posix's.
func nodeBasename(p string) string {
	if runtime.GOOS == "windows" {
		if len(p) >= 2 && p[1] == ':' && (p[0]|0x20) >= 'a' && (p[0]|0x20) <= 'z' {
			p = p[2:]
		}
		p = strings.TrimRight(p, `/\`)
		return p[strings.LastIndexAny(p, `/\`)+1:]
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return ""
	}
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

func (rt *Runtime) routeSticker(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	channelID, ok := pathID(r, "channelId")
	if !ok {
		return errDefer
	}
	in, ok := body(r, b, over)
	if !ok {
		return errDefer
	}
	sv := field(in, "stickerId")
	if !authbase.Truthy(sv) {
		httpx.JSON(w, r, http.StatusBadRequest, errObj("stickerId required"))
		return nil
	}
	stickerID, isStr := sv.(string)
	if !isStr {
		return errDefer
	}
	c, done, err := rt.begin(w, r, "sticker", map[string]any{"channelId": channelID})
	if done {
		return err
	}
	fail := func() error {
		c.finish(nil)
		httpx.JSON(w, r, http.StatusInternalServerError, errObj("Failed to send sticker to channel"))
		return nil
	}
	if c.st.NoBot {
		return fail()
	}
	textCh, err := c.fetchChannel(channelID)
	if err == errDefer {
		return errDefer
	}
	if err != nil || !textCh {
		return fail()
	}
	id, err := c.sendPayload(channelID, wireBody{json: messageBody(nil, "", 0, []string{stickerID})})
	if err != nil {
		return fail()
	}
	c.finish(map[string]any{"kind": "sticker", "channelId": channelID, "text": "[sticker]"})
	if !authbase.Truthy(id) {
		httpx.JSON(w, r, http.StatusInternalServerError, errObj("Failed to send sticker to channel"))
		return nil
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	o.Set("messageId", id)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func (rt *Runtime) routeDM(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	in, ok := body(r, b, over)
	if !ok {
		return errDefer
	}
	uv, mv := field(in, "userId"), field(in, "message")
	if !authbase.Truthy(uv) {
		httpx.JSON(w, r, http.StatusBadRequest, errObj("userId required"))
		return nil
	}
	if !authbase.Truthy(mv) {
		httpx.JSON(w, r, http.StatusBadRequest, errObj("Message required"))
		return nil
	}
	userID, ok := idField(uv)
	text, isStr := mv.(string)
	if !ok || !isStr {
		return errDefer
	}
	c, done, err := rt.begin(w, r, "dm", map[string]any{"userId": userID})
	if done {
		return err
	}
	fail := func() error {
		c.finish(nil)
		httpx.JSON(w, r, http.StatusInternalServerError, errObj("Failed to send DM — user may not share a server with the bot or has DMs disabled"))
		return nil
	}
	if c.st.NoBot {
		return fail()
	}
	// users.fetch(userId)
	if !c.st.User {
		raw, v, err := c.getJSON(http.MethodGet, "/users/"+userID, "", wireBody{})
		if err != nil {
			if isDeferred(err) {
				return errDefer
			}
			return fail()
		}
		o, ok := jsonx.AsObject(v)
		if !ok || o.Val("id") != userID {
			return errDefer
		}
		c.add(map[string]any{"t": "user", "data": json.RawMessage(raw)})
	}
	// user.createDM()
	dmID := ""
	if dm := c.st.DMChannel; dm != nil && !dm.Partial {
		dmID = dm.ID
	} else {
		raw, v, err := c.getJSON(http.MethodPost, "/users/@me/channels", "", wireBody{json: jsonx.Marshal(recipient(userID))})
		if err != nil {
			return fail()
		}
		o, ok := jsonx.AsObject(v)
		if !ok {
			return fail()
		}
		id, _ := o.Val("id").(string)
		t, _ := jsInt(o.Val("type"))
		switch {
		case !reID.MatchString(id):
			return errDefer
		case dm != nil && id == dm.ID:
			// The cached DM channel is patched and returned.
		case c.st.hasChannel(id) || t != 1 || authbase.Truthy(field(o, "guild_id")):
			return errDefer // a channel Go does not model; createDM is idempotent
		}
		c.add(map[string]any{"t": "channel", "data": json.RawMessage(raw)})
		dmID = id
	}
	var first any = authbase.Undefined
	sentAny := false
	for _, part := range splitDiscordMessage(text) {
		p := part
		id, err := c.sendPayload(dmID, wireBody{json: messageBody(&p, "", 0, nil)})
		if err != nil {
			return fail()
		}
		if !sentAny { // sent ??= message
			first, sentAny = id, true
		}
	}
	if authbase.IsUndef(first) {
		first = nil // sent.id undefined: falsy either way
	}
	c.finish(map[string]any{"kind": "dm", "channelId": dmID, "userId": userID, "text": text, "ids": []any{first}})
	if !authbase.Truthy(first) {
		return fail()
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	o.Set("messageId", first)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func recipient(id string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("recipient_id", id)
	return o
}

func (rt *Runtime) routeDelete(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	channelID, ok1 := pathID(r, "channelId")
	messageID, ok2 := pathID(r, "messageId")
	if !ok1 || !ok2 {
		return errDefer
	}
	c, done, err := rt.begin(w, r, "delete", map[string]any{"channelId": channelID, "messageId": messageID})
	if done {
		return err
	}
	fail := func() error {
		c.finish(nil)
		httpx.JSON(w, r, http.StatusInternalServerError, errObj("Failed to delete message"))
		return nil
	}
	if c.st.NoBot {
		return fail()
	}
	textCh, err := c.fetchChannel(channelID)
	if err == errDefer {
		return errDefer
	}
	if err != nil || !textCh {
		return fail()
	}
	if err := c.fetchMessage(channelID, messageID); err != nil {
		if err == errDefer {
			return errDefer
		}
		return fail()
	}
	if _, err := c.request(http.MethodDelete, "/channels/"+channelID+"/messages/"+messageID, "", wireBody{}); err != nil {
		return fail()
	}
	c.finish(nil)
	o := jsonx.NewObject()
	o.Set("ok", true)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func (rt *Runtime) routeReaction(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	in, ok := body(r, b, over)
	if !ok {
		return errDefer
	}
	cv, mv, ev := field(in, "channelId"), field(in, "messageId"), field(in, "emoji")
	if !authbase.Truthy(cv) || !authbase.Truthy(mv) || !authbase.Truthy(ev) {
		httpx.JSON(w, r, http.StatusBadRequest, errObj("channelId, messageId, emoji required"))
		return nil
	}
	channelID, ok1 := idField(cv)
	messageID, ok2 := idField(mv)
	emoji, ok3 := ev.(string)
	if !ok1 || !ok2 || !ok3 {
		return errDefer
	}
	c, done, err := rt.begin(w, r, "reaction", map[string]any{"channelId": channelID, "messageId": messageID})
	if done {
		return err
	}
	answer := func(okv bool) error {
		c.finish(nil)
		o := jsonx.NewObject()
		o.Set("ok", okv)
		httpx.JSON(w, r, http.StatusOK, o)
		return nil
	}
	if c.st.NoBot {
		return answer(false)
	}
	textCh, err := c.fetchChannel(channelID)
	if err == errDefer {
		return errDefer
	}
	if err != nil || !textCh {
		return answer(false)
	}
	if err := c.fetchMessage(channelID, messageID); err != nil {
		if err == errDefer {
			return errDefer
		}
		return answer(false)
	}
	emojiID, ok := reactionEmoji(emoji)
	if !ok {
		return answer(false) // resolvePartialEmoji gave null, or a URIError
	}
	emojiID = routeArg(emojiID)
	if _, err := c.request(http.MethodPut, "/channels/"+channelID+"/messages/"+messageID+"/reactions/"+emojiID+"/@me", "", wireBody{}); err != nil {
		return answer(false)
	}
	// msg.react's MessageReactionAdd.handle, on Node's cached message.
	c.add(map[string]any{"t": "react", "channelId": channelID, "messageId": messageID, "emoji": emoji})
	return answer(true)
}

var reEmoji = lazyre.New(`<?(?:(a):)?(\w{2,32}):(\d{17,19})?>?`)
var reEmojiID = lazyre.New(`^\d{17,19}$`)

// reactionEmoji is MessageManager.react's emojiId for a string emoji:
// resolvePartialEmoji, then `${a:}name:id` or encodeURIComponent(name).
// ok false: null (EmojiType) or a URIError.
func reactionEmoji(s string) (string, bool) {
	if reEmojiID.MatchString(s) {
		return "undefined:" + s, true // {id} has no name
	}
	text := s
	if strings.Contains(s, "%") {
		d, ok := decodeURIComponent(s)
		if !ok {
			return "", false
		}
		text = d
	}
	if !strings.Contains(text, ":") {
		return encodeURIComponent(text)
	}
	m := reEmoji.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	if m[3] != "" {
		prefix := ""
		if m[1] != "" {
			prefix = "a:"
		}
		return prefix + m[2] + ":" + m[3], true
	}
	return encodeURIComponent(m[2])
}

var reURLSafe = lazyre.New(`^[0-9%A-Za-z_-]+$`)

// routeArg is what discord-api-types' Routes do to each argument: one
// that is not URL-safe (digits, letters, %, - and _) goes through
// encodeURIComponent — so name:id becomes name%3Aid, and an encoded name
// with ( or ! in it is encoded a second time.
func routeArg(s string) string {
	if s == "" || reURLSafe.MatchString(s) {
		return s
	}
	e, _ := encodeURIComponent(s)
	return e
}

// decodeURIComponent: ok false is a URIError. Each run of %XX escapes
// must decode to whole UTF-8 characters by itself (no surrogates).
func decodeURIComponent(s string) (string, bool) {
	var out, run []byte
	flush := func() bool {
		if !utf8.Valid(run) {
			return false
		}
		out = append(out, run...)
		run = run[:0]
		return true
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			if !flush() {
				return "", false
			}
			out = append(out, s[i])
			continue
		}
		if i+2 >= len(s) || !isHex(s[i+1]) || !isHex(s[i+2]) {
			return "", false
		}
		v, _ := strconv.ParseUint(s[i+1:i+3], 16, 8)
		run = append(run, byte(v))
		i += 2
	}
	if !flush() {
		return "", false
	}
	return string(out), true
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// encodeURIComponent; ok false (a lone surrogate) cannot happen for a
// valid Go string, but U+FFFD from invalid input would differ: refuse it.
func encodeURIComponent(s string) (string, bool) {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String(), utf8.ValidString(s)
}

// --- the reads ---

func (rt *Runtime) routeMessages(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	channelID, ok := pathID(r, "channelId")
	if !ok {
		return errDefer
	}
	q, ok := query(r.URL.RawQuery)
	if !ok {
		return errDefer
	}
	limit := 20.0
	if lv, has := q["limit"]; has {
		if len(lv) != 1 {
			return errDefer
		}
		n, ok, sure := jsParseInt(lv[0])
		if !sure {
			return errDefer
		}
		if ok && n != 0 {
			limit = n
		}
	}
	around := ""
	if av, has := q["around"]; has {
		if len(av) != 1 || (av[0] != "" && !reID.MatchString(av[0])) {
			return errDefer
		}
		around = av[0]
	}
	c, done, err := rt.begin(w, r, "messages", map[string]any{"channelId": channelID})
	if done {
		return err
	}
	answer := func(list []any) error {
		o := jsonx.NewObject()
		o.Set("ok", true)
		o.Set("messages", list)
		httpx.JSON(w, r, http.StatusOK, o)
		return nil
	}
	empty := func() error {
		c.finish(nil)
		return answer([]any{})
	}
	if c.st.NoBot {
		return answer([]any{})
	}
	textCh, err := c.fetchChannel(channelID)
	if err == errDefer {
		return errDefer
	}
	if err != nil || !textCh {
		return empty()
	}
	qs := "?limit=" + url.QueryEscape(jsonx.FormatNumber(limit))
	if around != "" {
		qs += "&around=" + url.QueryEscape(around)
	}
	raw, v, err := c.getJSON(http.MethodGet, "/channels/"+channelID+"/messages", qs, wireBody{})
	if err != nil {
		if isDeferred(err) {
			return errDefer
		}
		return empty()
	}
	list, ok := v.([]any)
	if !ok || c.unreadable(raw) {
		return errDefer
	}
	type row struct {
		id          string
		content     any
		attachments []any
	}
	rows := make([]row, 0, len(list))
	seen := map[string]bool{}
	for _, it := range list {
		m, ok := jsonx.AsObject(it)
		if !ok {
			return errDefer
		}
		id, _ := m.Val("id").(string)
		au, _ := jsonx.AsObject(m.Val("author"))
		content, hasContent := m.Get("content")
		atts, attsOK := m.Val("attachments").([]any)
		if seen[id] || !snowflakeDigits(id) || au == nil || !hasContent || (!attsOK && m.Val("attachments") != nil) || !m.Has("attachments") {
			return errDefer // a shape whose patched message Go cannot read
		}
		seen[id] = true
		var urls []any
		attSeen := map[string]bool{}
		for _, a := range atts {
			ao, ok := jsonx.AsObject(a)
			aid, isStr := ao.Val("id").(string)
			if !ok || !isStr || attSeen[aid] {
				return errDefer
			}
			attSeen[aid] = true
			u, has := ao.Get("url")
			if !has {
				u = nil // JSON.stringify writes undefined in an array as null
			}
			urls = append(urls, u)
		}
		if urls == nil {
			urls = []any{}
		}
		rows = append(rows, row{id, content, urls})
	}
	c.add(map[string]any{"t": "messages", "channelId": channelID, "data": json.RawMessage(raw)})
	ans, err := c.finish(nil)
	if err != nil {
		return errDefer
	}
	// Node reads each message's author back from its users cache, which the
	// adds just patched (m.author).
	var back struct {
		Authors []struct {
			ID         json.RawMessage `json:"id"`
			Username   json.RawMessage `json:"username"`
			GlobalName json.RawMessage `json:"globalName"`
		} `json:"authors"`
	}
	if json.Unmarshal(ans, &back) != nil || len(back.Authors) != len(rows) {
		return errDefer
	}
	out := make([]any, len(rows))
	for i, rw := range rows {
		a := back.Authors[i]
		username, _ := rawValue(a.Username)
		global, _ := rawValue(a.GlobalName)
		authorID, _ := rawValue(a.ID)
		display := global
		if display == nil || authbase.IsUndef(display) {
			display = username // globalName ?? username
		}
		if !authbase.Truthy(display) {
			display = username
		}
		o := jsonx.NewObject()
		o.Set("id", rw.id)
		authbase.Set(o, "author", display)
		authbase.Set(o, "authorId", authorID)
		authbase.Set(o, "content", rw.content)
		ts, ok := snowflakeISO(rw.id)
		if !ok {
			return errDefer
		}
		o.Set("timestamp", ts)
		o.Set("attachments", rw.attachments)
		out[len(rows)-1-i] = o
	}
	return answer(out)
}

// rawValue parses a value Node sent; absent is undefined.
func rawValue(raw json.RawMessage) (any, bool) {
	if len(raw) == 0 {
		return authbase.Undefined, true
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		return authbase.Undefined, false
	}
	return v, true
}

func snowflakeDigits(id string) bool {
	if id == "" || len(id) > 19 {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
	}
	return true
}

// snowflakeISO is message.createdAt.toISOString().
func snowflakeISO(id string) (string, bool) {
	n, err := strconv.ParseUint(id, 10, 64)
	if err != nil {
		return "", false
	}
	ms := int64(n>>22) + discordEpoch
	t := time.UnixMilli(ms).UTC()
	if t.Year() > 9999 {
		return "", false
	}
	return t.Format("2006-01-02T15:04:05.000Z"), true
}

// jsParseInt is parseInt(s) where Go reads it as JS does: sure false for a
// "0x" prefix (hex) or more digits than a double holds exactly.
func jsParseInt(s string) (n float64, ok, sure bool) {
	s = strings.TrimLeftFunc(s, jsonx.IsJSSpace)
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	if len(s) > 1 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X') {
		return 0, false, false
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, false, true
	}
	if i > 15 {
		return 0, false, false
	}
	f, _ := strconv.ParseFloat(s[:i], 64)
	if neg {
		f = -f
	}
	return f, true, true
}

func query(raw string) (url.Values, bool) {
	if strings.Count(raw, "&") >= 999 || strings.Contains(raw, ";") {
		return nil, false
	}
	v, err := url.ParseQuery(raw)
	if err != nil {
		return nil, false
	}
	for k, vs := range v {
		// qs reads a[b] / a[] as objects and arrays.
		if !utf8.ValidString(k) || strings.ContainsAny(k, "[]") {
			return nil, false
		}
		for _, s := range vs {
			if !utf8.ValidString(s) {
				return nil, false
			}
		}
	}
	return v, true
}

// oauthGuilds is guilds.fetch(): GET /users/@me/guilds as a Collection of
// OAuth2Guild ids, in order.
func (c *routeCall) oauthGuilds() ([]string, error) {
	raw, v, err := c.getJSON(http.MethodGet, "/users/@me/guilds", "", wireBody{})
	if err != nil {
		if isDeferred(err) {
			return nil, errDefer
		}
		return nil, err
	}
	list, ok := v.([]any)
	if !ok || c.unreadable(raw) {
		return nil, errDefer
	}
	var ids []string
	seen := map[string]bool{}
	for _, it := range list {
		o, ok := jsonx.AsObject(it)
		if !ok {
			return nil, errDefer
		}
		id, _ := o.Val("id").(string)
		if !reID.MatchString(id) {
			return nil, errDefer
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// fetchedGuild is a Guild made from GET /guilds/:id?with_counts=true.
type fetchedGuild struct {
	id          string
	name        any
	memberCount any
}

// fetchGuild is BaseGuild.fetch / guilds.fetch(id) for a guild not cached.
func (c *routeCall) fetchGuild(id string, shardID bool) (*fetchedGuild, error) {
	raw, v, err := c.getJSON(http.MethodGet, "/guilds/"+id, "?with_counts=true", wireBody{})
	if err != nil {
		if isDeferred(err) {
			return nil, errDefer
		}
		return nil, err
	}
	o, ok := jsonx.AsObject(v)
	// An unavailable guild skips _patch; data.channels fills its cache.
	if !ok || o.Val("id") != id || c.unreadable(raw) || authbase.Truthy(field(o, "unavailable")) || o.Has("channels") {
		return nil, errDefer
	}
	c.add(map[string]any{"t": "guild", "data": json.RawMessage(raw), "shardId": shardID})
	g := &fetchedGuild{id: id, name: field(o, "name"), memberCount: authbase.Undefined}
	if o.Has("member_count") {
		g.memberCount = o.Val("member_count")
	}
	return g, nil
}

type serverChannel struct {
	id   string
	name any
	typ  int
}

func (rt *Runtime) routeServers(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	c, done, err := rt.begin(w, r, "servers", nil)
	if done {
		return err
	}
	answer := func(list []any) error {
		o := jsonx.NewObject()
		o.Set("servers", list)
		httpx.JSON(w, r, http.StatusOK, o)
		return nil
	}
	if c.st.NoBot {
		return answer([]any{})
	}
	failed := func(err error) error {
		if _, ferr := c.finish(nil); ferr != nil {
			return errDefer
		}
		httpx.JSON(w, r, http.StatusInternalServerError, errObj(err.Error()))
		return nil
	}
	ids, err := c.oauthGuilds()
	if err == errDefer {
		return errDefer
	}
	if err != nil {
		return failed(err)
	}
	type guild struct {
		id                string
		name, memberCount any
		cached            *nodeGuild
	}
	var guilds []guild
	for _, id := range ids {
		if g := c.st.guild(id); g != nil {
			name, ok1 := rawValue(g.Name)
			mc, ok2 := rawValue(g.MemberCount)
			if !ok1 || !ok2 {
				return errDefer
			}
			guilds = append(guilds, guild{id, name, mc, g})
			continue
		}
		g, err := c.fetchGuild(id, false)
		if err == errDefer {
			return errDefer
		}
		if err != nil {
			return failed(err)
		}
		guilds = append(guilds, guild{g.id, g.name, g.memberCount, nil})
	}
	coll := collate.New(language.Und)
	if c.st.Locale != "" {
		if tag, err := language.Parse(c.st.Locale); err == nil {
			coll = collate.New(tag)
		}
	}
	results := []any{}
	for _, g := range guilds {
		var chans []serverChannel
		if g.cached != nil && len(g.cached.Channels) > 0 {
			for _, ch := range g.cached.Channels {
				t, ok := rawInt(ch.Type)
				name, ok2 := rawValue(ch.Name)
				if !ok || !ok2 {
					return errDefer
				}
				chans = append(chans, serverChannel{ch.ID, name, t})
			}
		} else {
			// guild.channels.fetch(): each one through channels._add(ch, guild).
			raw, v, err := c.getJSON(http.MethodGet, "/guilds/"+g.id+"/channels", "", wireBody{})
			if err != nil {
				if isDeferred(err) {
					return errDefer
				}
				continue // logged, the guild left out
			}
			list, ok := v.([]any)
			if !ok || c.unreadable(raw) {
				return errDefer
			}
			seen := map[string]bool{}
			for _, it := range list {
				o, ok := jsonx.AsObject(it)
				if !ok {
					return errDefer
				}
				id, _ := o.Val("id").(string)
				if id == "" || seen[id] || c.st.hasChannel(id) {
					return errDefer // a cached channel is patched, not created
				}
				seen[id] = true
				k, known, ok := createChannelCap(o, c.st, g.id)
				if !ok {
					return errDefer
				}
				_ = k
				if known {
					t, _ := jsInt(o.Val("type"))
					chans = append(chans, serverChannel{id, field(o, "name"), t})
				}
			}
			c.add(map[string]any{"t": "guildChannels", "guildId": g.id, "data": json.RawMessage(raw)})
		}
		// isTextBased() && !isThread()
		var picked []serverChannel
		for _, ch := range chans {
			switch ch.typ {
			case 0, 2, 5, 13:
				picked = append(picked, ch)
			}
		}
		if len(picked) > 1 {
			for _, ch := range picked {
				if _, isStr := ch.name.(string); !isStr {
					return errDefer // the comparator's TypeError depends on the sort's pairs
				}
			}
			sort.SliceStable(picked, func(i, j int) bool {
				return coll.CompareString(picked[i].name.(string), picked[j].name.(string)) < 0
			})
		}
		list := make([]any, 0, len(picked))
		for _, ch := range picked {
			o := jsonx.NewObject()
			o.Set("id", ch.id)
			authbase.Set(o, "name", ch.name)
			switch ch.typ {
			case 0:
				o.Set("type", "text")
			case 2:
				o.Set("type", "voice")
			default:
				o.Set("type", strconv.Itoa(ch.typ))
			}
			list = append(list, o)
		}
		o := jsonx.NewObject()
		o.Set("id", g.id)
		authbase.Set(o, "name", g.name)
		authbase.Set(o, "memberCount", g.memberCount)
		o.Set("channels", list)
		results = append(results, o)
	}
	c.finish(nil)
	return answer(results)
}

func (rt *Runtime) routeStickers(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, ok := query(r.URL.RawQuery)
	if !ok {
		return errDefer
	}
	guildID := ""
	if gv, has := q["guildId"]; has {
		if len(gv) != 1 || (gv[0] != "" && !reID.MatchString(gv[0])) {
			return errDefer
		}
		guildID = gv[0]
	}
	c, done, err := rt.begin(w, r, "stickers", nil)
	if done {
		return err
	}
	results := []any{}
	answer := func() error {
		c.finish(nil)
		o := jsonx.NewObject()
		o.Set("ok", true)
		o.Set("stickers", results)
		httpx.JSON(w, r, http.StatusOK, o)
		return nil
	}
	if c.st.NoBot {
		return answer()
	}
	type guild struct {
		id   string
		name any
	}
	var guilds []guild
	if guildID != "" {
		if g := c.st.guild(guildID); g != nil {
			name, ok := rawValue(g.Name)
			if !ok {
				return errDefer
			}
			guilds = append(guilds, guild{g.ID, name})
		} else {
			g, err := c.fetchGuild(guildID, true)
			if err == errDefer {
				return errDefer
			}
			if err != nil {
				return answer()
			}
			guilds = append(guilds, guild{g.id, g.name})
		}
	} else {
		ids, err := c.oauthGuilds()
		if err == errDefer {
			return errDefer
		}
		if err != nil {
			return answer()
		}
		for _, id := range ids {
			if g := c.st.guild(id); g != nil { // uncached ones are filtered out
				name, ok := rawValue(g.Name)
				if !ok {
					return errDefer
				}
				guilds = append(guilds, guild{g.ID, name})
			}
		}
	}
	for _, g := range guilds {
		raw, v, err := c.getJSON(http.MethodGet, "/guilds/"+g.id+"/stickers", "", wireBody{})
		if err != nil {
			if isDeferred(err) {
				return errDefer
			}
			return answer() // the first failure ends the listing
		}
		list, ok := v.([]any)
		if !ok || c.unreadable(raw) {
			return errDefer
		}
		seen := map[string]bool{}
		var rows []any
		for _, it := range list {
			o, ok := jsonx.AsObject(it)
			if !ok {
				return errDefer
			}
			id, isStr := o.Val("id").(string)
			if !isStr || seen[id] || !o.Has("name") {
				return errDefer
			}
			seen[id] = true
			s := jsonx.NewObject()
			s.Set("id", id)
			s.Set("name", o.Val("name"))
			s.Set("guildId", g.id)
			authbase.Set(s, "guildName", g.name)
			rows = append(rows, s)
		}
		c.add(map[string]any{"t": "stickers", "guildId": g.id, "data": json.RawMessage(raw)})
		results = append(results, rows...)
	}
	return answer()
}
