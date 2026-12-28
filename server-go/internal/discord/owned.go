package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/authbase"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// G21b: the Discord bot Go owns. With the bot in Go, Node makes no
// discord.js Client: this file is the Client's part the bot uses — the
// login (GET /gateway/bot, then the shards of gateway.go with the events
// kept in process), the caches discord.js fills from the gateway (the bot
// user, guilds, channels, users, each channel's last 200 messages), the
// ready gate (READY's guilds, waitGuildTimeout, the queued packets), the
// presence, and op 'state' / 'done' / 'release' of the /api/discord
// routes, answered here instead of by go-b91-bridge.ts. The bot's sends
// go out through the same routeCall machinery the routes use.

// OwnedID is the strategy and REST id of the bot Go owns.
const OwnedID = "go-discord"

// OwnHooks is what the bot (internal/discordbridge) hears from its client.
type OwnHooks struct {
	// Ready is the client's 'ready' (once per login).
	Ready func()
	// Message is 'messageCreate' (deduped by id, as DiscordBot's
	// seenMessages; the bridge filters the bot's own).
	Message func(m *jsonx.Object)
	// Edit is 'messageUpdate': old is nil when the message was not cached.
	Edit func(old, cur *jsonx.Object)
	// Interaction is 'interactionCreate' (the raw interaction).
	Interaction func(d *jsonx.Object)
	// Record is go-b91-bridge done()'s recordGoSend (+ recordDmInThread):
	// the /api/discord sends' history.
	Record func(kind, channelID, text, firstID, userID string)
}

type ownChannel struct {
	id        string
	typ       json.RawMessage
	guildID   string
	name      json.RawMessage
	partial   bool
	recipient string
	// parent is a thread's parent_id: the channel its starter message is in.
	parent string
	msgIDs []string
	msgs   map[string]*jsonx.Object
}

type ownGuild struct {
	id          string
	name        json.RawMessage
	memberCount json.RawMessage
	unavailable bool
	botRoles    map[string]bool
}

type ownShard struct {
	expected  map[string]bool
	ready     bool
	timer     *time.Timer
	lastSeq   float64
	closeSeq  float64
	hasClosed bool
}

// Owned is the bot's client.
type Owned struct {
	rt    *Runtime
	hooks OwnHooks
	logf  func(string, ...any)

	proc sync.Mutex // one event (or the queue's flush) at a time

	mu        sync.Mutex
	token     string
	stopped   bool
	ready     bool
	readyOnce bool
	user      *jsonx.Object
	guilds    map[string]*ownGuild
	guildIDs  []string
	channels  map[string]*ownChannel
	chanIDs   []string
	users     map[string]*jsonx.Object
	shards    map[int]*ownShard
	queue     [][]byte
	seen      *seenSet
}

var reBotPrefix = lazyre.New(`(?i)^(Bot|Bearer)\s*`)

// NewOwned makes the client for token (login has not happened).
func (rt *Runtime) NewOwned(token string, hooks OwnHooks) *Owned {
	return &Owned{
		rt: rt, hooks: hooks, logf: rt.cfg.Logf,
		token:    reBotPrefix.ReplaceAllString(token, ""),
		guilds:   map[string]*ownGuild{},
		channels: map[string]*ownChannel{},
		users:    map[string]*jsonx.Object{},
		shards:   map[int]*ownShard{},
		seen:     newSeenSet(5000),
	}
}

// Owned is the bot Go owns (nil: none, or Node's).
func (rt *Runtime) Owned() *Owned { return rt.owned.Load() }

// --- login and stop ---

// Start is client.login(token): the REST token, GET /gateway/bot, the
// shards. The client answers the /api/discord routes from here on.
func (o *Owned) Start(ctx context.Context) error {
	o.rt.owned.Store(o)
	c := o.call(ctx, "login")
	if c == nil {
		return errors.New("An invalid token was provided.")
	}
	_, v, err := c.getJSON(http.MethodGet, "/gateway/bot", "", wireBody{})
	if c.unauthorized {
		o.clearToken()
	}
	if err != nil {
		return err
	}
	g, ok := jsonx.AsObject(v)
	if !ok {
		return errors.New("bad /gateway/bot answer")
	}
	shards, _ := jsInt(g.Val("shards"))
	if shards <= 0 {
		shards = 1
	}
	maxC := 1
	if lim, ok := jsonx.AsObject(g.Val("session_start_limit")); ok {
		if n, ok := jsInt(lim.Val("max_concurrency")); ok && n > 0 {
			maxC = n
		}
	}
	u, _ := g.Val("url").(string)
	ids := make([]int, shards)
	for i := range ids {
		ids[i] = i
	}
	o.mu.Lock()
	if o.stopped {
		o.mu.Unlock()
		return errors.New("stopped")
	}
	for _, id := range ids {
		o.shards[id] = &ownShard{}
	}
	token := o.token
	o.mu.Unlock()
	opts := startOpts{
		Token:              token,
		Intents:            json.RawMessage(`38401`),
		LargeThreshold:     json.RawMessage(`50`),
		InitialPresence:    json.RawMessage(`{"activities":[],"afk":false,"since":null,"status":"online"}`),
		IdentifyProperties: json.RawMessage(`{"browser":"@discordjs/ws 1.2.3","device":"@discordjs/ws 1.2.3","os":` + string(marshal(nodePlatform())) + `}`),
		Version:            "10",
		Encoding:           "json",
		URL:                u,
		ShardCount:         shards,
		ShardIDs:           ids,
		MaxConcurrency:     maxC,
	}
	return o.rt.startWith(OwnedID, opts, o.onEvents)
}

// Stop is client.destroy().
func (o *Owned) Stop() {
	o.mu.Lock()
	o.stopped = true
	o.ready = false
	for _, s := range o.shards {
		if s.timer != nil {
			s.timer.Stop()
		}
	}
	o.mu.Unlock()
	o.rt.owned.CompareAndSwap(o, nil)
	o.rt.Destroy(OwnedID, 1000, "")
	o.rt.ForgetRest(OwnedID)
}

// IsReady is client.isReady().
func (o *Owned) IsReady() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.ready && !o.stopped
}

// BotID is client.user.id ("" before READY).
func (o *Owned) BotID() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.user == nil {
		return ""
	}
	return str(o.user.Val("id"))
}

// BotUsername is client.user.username.
func (o *Owned) BotUsername() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.user == nil {
		return ""
	}
	return str(o.user.Val("username"))
}

func (o *Owned) clearToken() {
	o.mu.Lock()
	o.token = ""
	o.mu.Unlock()
}

func nodePlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// userTag is User#tag.
func userTag(u *jsonx.Object) string {
	if u == nil {
		return "undefined"
	}
	name := jsonx.ToString(u.Val("username"))
	d := str(u.Val("discriminator"))
	if d == "" || d == "0" {
		return name
	}
	return name + "#" + d
}

// --- the gateway events ---

// onEvents is the strategy's event stream (outbox order).
func (o *Owned) onEvents(batch [][]byte) {
	o.proc.Lock()
	defer o.proc.Unlock()
	for _, raw := range batch {
		o.event(raw)
	}
}

type shardEvent struct {
	ShardID int             `json:"shardId"`
	T       string          `json:"t"`
	Data    json.RawMessage `json:"data"`
	Code    int             `json:"code"`
	Message string          `json:"message"`
}

func (o *Owned) event(raw []byte) {
	var ev shardEvent
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	o.mu.Lock()
	if o.stopped {
		o.mu.Unlock()
		return
	}
	sh := o.shards[ev.ShardID]
	if sh == nil {
		sh = &ownShard{}
		o.shards[ev.ShardID] = sh
	}
	o.mu.Unlock()
	switch ev.T {
	case "hello":
		o.mu.Lock()
		sh.closeSeq = sh.lastSeq
		o.mu.Unlock()
	case "ready":
		o.onReady(ev.ShardID, ev.Data)
	case "closed":
		if unrecoverable(ev.Code) {
			o.logf("[DiscordBot] Shard %d disconnected (code %d). Will auto-reconnect.", ev.ShardID, ev.Code)
		} else {
			o.logf("[DiscordBot] Shard %d reconnecting...", ev.ShardID)
		}
	case "error":
		o.logf("[DiscordBot] Shard %d error: %s", ev.ShardID, ev.Message)
	case "dispatch":
		o.dispatch(ev.ShardID, ev.Data, raw)
	}
}

func unrecoverable(code int) bool {
	switch code {
	case 4004, 4010, 4011, 4012, 4013, 4014:
		return true
	}
	return false
}

type gwPacket struct {
	T string          `json:"t"`
	S *float64        `json:"s"`
	D json.RawMessage `json:"d"`
}

var beforeReady = map[string]bool{"READY": true, "RESUMED": true, "GUILD_CREATE": true, "GUILD_DELETE": true, "GUILD_MEMBERS_CHUNK": true, "GUILD_MEMBER_ADD": true, "GUILD_MEMBER_REMOVE": true}

func (o *Owned) dispatch(shardID int, data json.RawMessage, raw []byte) {
	var p gwPacket
	if json.Unmarshal(data, &p) != nil {
		return
	}
	o.mu.Lock()
	sh := o.shards[shardID]
	if p.S != nil && sh != nil {
		sh.lastSeq = *p.S
	}
	if !o.readyOnce && !beforeReady[p.T] {
		o.queue = append(o.queue, raw)
		o.mu.Unlock()
		return
	}
	o.mu.Unlock()
	o.handle(shardID, p)
}

func (o *Owned) handle(shardID int, p gwPacket) {
	if p.T == "READY" {
		return // the 'ready' event did it
	}
	if p.T == "RESUMED" {
		o.mu.Lock()
		replayed := 0.0
		if sh := o.shards[shardID]; sh != nil && p.S != nil {
			replayed = *p.S - sh.closeSeq
		}
		o.mu.Unlock()
		o.logf("[DiscordBot] Shard %d resumed (replayed %s events)", shardID, jsonx.FormatNumber(replayed))
		return
	}
	v, err := jsonx.Parse(p.D)
	if err != nil {
		return
	}
	d, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	switch p.T {
	case "GUILD_CREATE":
		o.guildCreate(d)
		o.gotGuild(shardID, str(d.Val("id")))
	case "GUILD_UPDATE":
		o.mu.Lock()
		if g := o.guilds[str(d.Val("id"))]; g != nil {
			o.patchGuild(g, d)
		}
		o.mu.Unlock()
	case "GUILD_DELETE":
		o.guildDelete(d)
		o.gotGuild(shardID, str(d.Val("id")))
	case "CHANNEL_CREATE", "CHANNEL_UPDATE", "THREAD_CREATE", "THREAD_UPDATE":
		o.mu.Lock()
		o.addChannel(d, str(d.Val("guild_id")))
		o.mu.Unlock()
	case "CHANNEL_DELETE", "THREAD_DELETE":
		o.mu.Lock()
		o.dropChannel(str(d.Val("id")))
		o.mu.Unlock()
	case "MESSAGE_CREATE":
		o.messageCreate(d)
	case "MESSAGE_UPDATE":
		o.messageUpdate(d)
	case "MESSAGE_DELETE":
		o.mu.Lock()
		if ch := o.channels[str(d.Val("channel_id"))]; ch != nil {
			ch.dropMessage(str(d.Val("id")))
		}
		o.mu.Unlock()
	case "INTERACTION_CREATE":
		if o.hooks.Interaction != nil {
			o.hooks.Interaction(d)
		}
	}
}

// onReady is the shard's READY: the bot user, the guilds (unavailable
// until their GUILD_CREATE), then waiting for them.
func (o *Owned) onReady(shardID int, data json.RawMessage) {
	v, err := jsonx.Parse(data)
	if err != nil {
		return
	}
	d, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	o.mu.Lock()
	if u, ok := jsonx.AsObject(d.Val("user")); ok {
		o.user = u
		o.users[str(u.Val("id"))] = u
	}
	sh := o.shards[shardID]
	sh.ready = false
	sh.expected = map[string]bool{}
	gs, _ := d.Val("guilds").([]any)
	for _, gv := range gs {
		g, ok := jsonx.AsObject(gv)
		if !ok {
			continue
		}
		id := str(g.Val("id"))
		if o.guilds[id] == nil {
			o.guilds[id] = &ownGuild{id: id, unavailable: true}
			o.guildIDs = append(o.guildIDs, id)
		}
		sh.expected[id] = true
	}
	o.mu.Unlock()
	o.checkShard(shardID)
}

func (o *Owned) gotGuild(shardID int, id string) {
	o.mu.Lock()
	sh := o.shards[shardID]
	pending := sh != nil && !sh.ready && sh.expected[id]
	if pending {
		delete(sh.expected, id)
	}
	o.mu.Unlock()
	if pending {
		o.checkShard(shardID)
	}
}

// waitGuildTimeout is ClientOptions.waitGuildTimeout.
var waitGuildTimeout = 15 * time.Second

// checkShard is WebSocketShard.checkReady: ready with no guild pending, or
// when waitGuildTimeout passes without one arriving.
func (o *Owned) checkShard(shardID int) {
	o.mu.Lock()
	sh := o.shards[shardID]
	if sh == nil || o.stopped {
		o.mu.Unlock()
		return
	}
	if sh.timer != nil {
		sh.timer.Stop()
		sh.timer = nil
	}
	if len(sh.expected) > 0 {
		sh.timer = time.AfterFunc(waitGuildTimeout, func() {
			o.proc.Lock()
			defer o.proc.Unlock()
			o.mu.Lock()
			if o.shards[shardID] != sh {
				o.mu.Unlock()
				return
			}
			sh.expected = map[string]bool{}
			sh.timer = nil
			o.mu.Unlock()
			o.checkShard(shardID)
		})
		o.mu.Unlock()
		return
	}
	sh.ready = true
	all := true
	for _, s := range o.shards {
		if !s.ready {
			all = false
		}
	}
	first := all && !o.readyOnce
	if all {
		o.ready = true
		o.readyOnce = true
	}
	o.mu.Unlock()
	if first {
		o.triggerReady()
	}
}

// triggerReady is triggerClientReady: 'ready', then the queued packets.
func (o *Owned) triggerReady() {
	o.mu.Lock()
	tag, id := userTag(o.user), ""
	if o.user != nil {
		id = str(o.user.Val("id"))
	}
	shardIDs := make([]int, 0, len(o.shards))
	for sid := range o.shards {
		shardIDs = append(shardIDs, sid)
	}
	o.mu.Unlock()
	o.logf("[DiscordBot] Logged in as %s (ID: %s)", tag, id)
	// user.setPresence: every shard.
	for _, sid := range shardIDs {
		_ = o.rt.Send(OwnedID, sid, json.RawMessage(`{"op":3,"d":{"activities":[{"type":0,"name":"Alma"}],"afk":false,"since":null,"status":"online"}}`))
	}
	if o.hooks.Ready != nil {
		o.hooks.Ready()
	}
	for {
		o.mu.Lock()
		q := o.queue
		o.queue = nil
		o.mu.Unlock()
		if len(q) == 0 {
			return
		}
		for _, raw := range q {
			var ev shardEvent
			if json.Unmarshal(raw, &ev) != nil {
				continue
			}
			var p gwPacket
			if json.Unmarshal(ev.Data, &p) == nil {
				o.handle(ev.ShardID, p)
			}
		}
	}
}

// --- the caches (o.mu held) ---

func (o *Owned) patchGuild(g *ownGuild, d *jsonx.Object) {
	if v, ok := d.Get("name"); ok {
		g.name = jsonx.Marshal(v)
	}
	if v, ok := d.Get("member_count"); ok {
		g.memberCount = jsonx.Marshal(v)
	}
}

func (o *Owned) guildCreate(d *jsonx.Object) {
	id := str(d.Val("id"))
	o.mu.Lock()
	defer o.mu.Unlock()
	g := o.guilds[id]
	if g == nil {
		g = &ownGuild{id: id}
		o.guilds[id] = g
		o.guildIDs = append(o.guildIDs, id)
	}
	if d.Val("unavailable") == true {
		g.unavailable = true
		return
	}
	g.unavailable = false
	o.patchGuild(g, d)
	for _, k := range []string{"channels", "threads"} {
		list, _ := d.Val(k).([]any)
		for _, cv := range list {
			if c, ok := jsonx.AsObject(cv); ok {
				o.addChannel(c, id)
			}
		}
	}
	botID := ""
	if o.user != nil {
		botID = str(o.user.Val("id"))
	}
	members, _ := d.Val("members").([]any)
	for _, mv := range members {
		m, _ := jsonx.AsObject(mv)
		if m == nil || botID == "" || get(m, "user", "id") != botID {
			continue
		}
		g.botRoles = map[string]bool{}
		roles, _ := m.Val("roles").([]any)
		for _, r := range roles {
			g.botRoles[str(r)] = true
		}
	}
}

func (o *Owned) guildDelete(d *jsonx.Object) {
	id := str(d.Val("id"))
	o.mu.Lock()
	defer o.mu.Unlock()
	g := o.guilds[id]
	if g == nil {
		return
	}
	if d.Val("unavailable") == true {
		g.unavailable = true
		return
	}
	for _, cid := range append([]string{}, o.chanIDs...) {
		if ch := o.channels[cid]; ch != nil && ch.guildID == id {
			o.dropChannel(cid)
		}
	}
	delete(o.guilds, id)
	o.guildIDs = without(o.guildIDs, id)
}

func without(list []string, id string) []string {
	for i, v := range list {
		if v == id {
			return append(list[:i:i], list[i+1:]...)
		}
	}
	return list
}

// addChannel is channels._add(data, guild): a new entry, or the cached
// one patched.
func (o *Owned) addChannel(d *jsonx.Object, guildID string) *ownChannel {
	id := str(d.Val("id"))
	if id == "" {
		return nil
	}
	ch := o.channels[id]
	created := ch == nil
	if created {
		ch = &ownChannel{id: id, msgs: map[string]*jsonx.Object{}}
		o.channels[id] = ch
		o.chanIDs = append(o.chanIDs, id)
	}
	if gid := str(d.Val("guild_id")); gid != "" {
		guildID = gid
	}
	if guildID != "" {
		ch.guildID = guildID
	}
	if v, ok := d.Get("type"); ok {
		ch.typ = jsonx.Marshal(v)
	}
	if v, ok := d.Get("name"); ok {
		ch.name = jsonx.Marshal(v)
	}
	if p := str(d.Val("parent_id")); p != "" {
		ch.parent = p
	}
	if rs, ok := d.Val("recipients").([]any); ok && len(rs) > 0 {
		if r, ok := jsonx.AsObject(rs[0]); ok {
			ch.recipient = str(r.Val("id"))
			if _, has := r.Get("username"); has {
				o.addUser(r)
			}
		}
	}
	if ch.guildID == "" {
		if len(ch.typ) == 0 {
			ch.typ = json.RawMessage(`1`) // DMChannel: ChannelType.DM
		}
		// DMChannel#partial: lastMessageId === undefined (once set, it
		// stays set).
		if _, ok := d.Get("last_message_id"); ok {
			ch.partial = false
		} else if created {
			ch.partial = true
		}
	} else {
		ch.partial = false
	}
	return ch
}

func (o *Owned) dropChannel(id string) {
	if o.channels[id] == nil {
		return
	}
	delete(o.channels, id)
	o.chanIDs = without(o.chanIDs, id)
}

func (o *Owned) addUser(u *jsonx.Object) {
	id := str(u.Val("id"))
	if id == "" {
		return
	}
	if old := o.users[id]; old != nil {
		for _, k := range u.Keys() {
			old.Set(k, u.Val(k))
		}
		return
	}
	o.users[id] = u.Clone()
}

// messageCacheSize is MessageManager's default cache limit.
const messageCacheSize = 200

// addMessage is messages._add(data): the cached one patched, or a new one.
func (ch *ownChannel) addMessage(d *jsonx.Object) *jsonx.Object {
	id := str(d.Val("id"))
	if id == "" {
		return d
	}
	if m := ch.msgs[id]; m != nil {
		for _, k := range d.Keys() {
			m.Set(k, d.Val(k))
		}
		return m
	}
	m := d.Clone()
	ch.msgs[id] = m
	ch.msgIDs = append(ch.msgIDs, id)
	for len(ch.msgIDs) > messageCacheSize {
		delete(ch.msgs, ch.msgIDs[0])
		ch.msgIDs = ch.msgIDs[1:]
	}
	return m
}

func (ch *ownChannel) dropMessage(id string) {
	if ch.msgs[id] == nil {
		return
	}
	delete(ch.msgs, id)
	ch.msgIDs = without(ch.msgIDs, id)
}

func (o *Owned) cacheMessageUsers(d *jsonx.Object) {
	if a, ok := jsonx.AsObject(d.Val("author")); ok {
		o.addUser(a)
	}
	ms, _ := d.Val("mentions").([]any)
	for _, mv := range ms {
		if m, ok := jsonx.AsObject(mv); ok {
			o.addUser(m)
		}
	}
}

// messageCreate is MessageCreateAction.handle, then DiscordBot's
// seenMessages.
func (o *Owned) messageCreate(d *jsonx.Object) {
	id := str(d.Val("id"))
	chID := str(d.Val("channel_id"))
	o.mu.Lock()
	ch := o.channels[chID]
	if ch == nil {
		gid := str(d.Val("guild_id"))
		if gid != "" {
			o.mu.Unlock()
			return // no channel object without its type
		}
		// getChannel: a partial DMChannel, the author as recipient.
		ch = &ownChannel{id: chID, typ: json.RawMessage(`1`), partial: true, msgs: map[string]*jsonx.Object{}}
		if a, ok := jsonx.AsObject(d.Val("author")); ok && o.user != nil && str(a.Val("id")) != str(o.user.Val("id")) {
			ch.recipient = str(a.Val("id"))
		}
		o.channels[chID] = ch
		o.chanIDs = append(o.chanIDs, chID)
	}
	t, _ := rawInt(ch.typ)
	if k, ok := channelCap(t); !ok || k != capText {
		o.mu.Unlock()
		return
	}
	botID := ""
	if o.user != nil {
		botID = str(o.user.Val("id"))
	}
	if existing := ch.msgs[id]; existing != nil && get(existing, "author", "id") != botID {
		o.mu.Unlock()
		return
	}
	o.cacheMessageUsers(d)
	if ref, ok := jsonx.AsObject(d.Val("referenced_message")); ok {
		ch.addMessage(ref)
	}
	m := ch.addMessage(d)
	if ch.guildID == "" {
		ch.partial = false // lastMessageId set
	}
	msg := jsonx.DeepClone(m).(*jsonx.Object)
	o.mu.Unlock()
	if o.seen.checkAndMark(id) {
		return
	}
	if o.hooks.Message != nil {
		o.hooks.Message(msg)
	}
}

// messageUpdate is MessageUpdateAction: the cached message's copy before
// and after the patch (a partial from the data when it was not cached).
func (o *Owned) messageUpdate(d *jsonx.Object) {
	id := str(d.Val("id"))
	o.mu.Lock()
	ch := o.channels[str(d.Val("channel_id"))]
	if ch == nil {
		o.mu.Unlock()
		return
	}
	var old *jsonx.Object
	if m := ch.msgs[id]; m != nil {
		old = jsonx.DeepClone(m).(*jsonx.Object)
	}
	o.cacheMessageUsers(d)
	cur := jsonx.DeepClone(ch.addMessage(d)).(*jsonx.Object)
	o.mu.Unlock()
	if o.hooks.Edit != nil {
		o.hooks.Edit(old, cur)
	}
}

// MessagePartial is Message#partial.
func MessagePartial(m *jsonx.Object) bool {
	_, isStr := m.Val("content").(string)
	_, hasAuthor := jsonx.AsObject(m.Val("author"))
	return !isStr || !hasAuthor
}

// Mentions is message.mentions.has(client.user).
func (o *Owned) Mentions(m *jsonx.Object) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.user == nil {
		return false
	}
	botID := str(o.user.Val("id"))
	if m.Val("mention_everyone") == true {
		return true
	}
	ms, _ := m.Val("mentions").([]any)
	for _, u := range ms {
		if get(u, "id") == botID {
			return true
		}
	}
	if g := o.guilds[str(m.Val("guild_id"))]; g != nil && len(g.botRoles) > 0 {
		rs, _ := m.Val("mention_roles").([]any)
		for _, r := range rs {
			if g.botRoles[str(r)] {
				return true
			}
		}
	}
	return false
}

// IsGuild is !!msg.guild: the message's guild is cached.
func (o *Owned) IsGuild(m *jsonx.Object) bool {
	gid := str(m.Val("guild_id"))
	if gid == "" {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.guilds[gid] != nil
}

// ChannelType is the cached channel's type (-1: not cached).
func (o *Owned) ChannelType(id string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	if ch := o.channels[id]; ch != nil {
		if t, ok := rawInt(ch.typ); ok {
			return t
		}
	}
	return -1
}

// ThreadParent is the parent channel of a cached thread (types 10, 11 and
// 12), "" for any other channel.
func (o *Owned) ThreadParent(id string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	ch := o.channels[id]
	if ch == nil {
		return ""
	}
	switch t, _ := rawInt(ch.typ); t {
	case 10, 11, 12:
		return ch.parent
	}
	return ""
}

func get(v any, keys ...string) any {
	for _, k := range keys {
		o, ok := jsonx.AsObject(v)
		if !ok {
			return nil
		}
		v = o.Val(k)
	}
	return v
}

// --- the routes' ops, answered in process ---

// op is go-b91-bridge's /__alma_go/discord-route for this client.
func (o *Owned) op(op map[string]any) ([]byte, error) {
	switch op["op"] {
	case "state":
		return marshal(o.state(op)), nil
	case "done":
		return marshal(o.done(op)), nil
	case "release":
		if claim, ok := op["claim"].(float64); ok {
			replyTo, _ := op["replyTo"].(string)
			o.rt.ReleaseSend(str(op["channelId"]), str(op["text"]), replyTo, claim)
		}
		return []byte(`{}`), nil
	}
	return nil, errors.New("unknown op")
}

// UserAgent is @discordjs/rest's for the discord.js and Node this bot
// stands in for.
const UserAgent = "DiscordBot (https://discord.js.org, 2.6.0) discord.js/14.25.1 Node.js/v22.22.0"

func (o *Owned) state(op map[string]any) *nodeState {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.token == "" || o.stopped {
		return &nodeState{NoBot: true}
	}
	st := &nodeState{
		RestID:   OwnedID,
		API:      APIBase,
		Version:  "10",
		Timeout:  15000,
		Headers:  [][2]string{{"User-Agent", UserAgent}, {"Authorization", "Bot " + o.token}},
		GuildIDs: append([]string{}, o.guildIDs...),
	}
	route := str(op["route"])
	if chID, ok := op["channelId"].(string); ok {
		ch := o.channels[chID]
		if ch != nil {
			st.Channel = &nodeChannel{Type: ch.typ, Partial: ch.partial}
			if len(ch.typ) == 0 {
				st.Channel.Type = json.RawMessage(`null`)
			}
		}
		if mID, ok := op["messageId"].(string); ok && ch != nil {
			m := ch.msgs[mID]
			st.Message = m != nil && !MessagePartial(m)
		}
	}
	if route == "dm" {
		uid := str(op["userId"])
		if u := o.users[uid]; u != nil {
			_, st.User = u.Val("username").(string)
		}
		for _, id := range o.chanIDs {
			ch := o.channels[id]
			if t, _ := rawInt(ch.typ); t == 1 && ch.guildID == "" && ch.recipient == uid {
				st.DMChannel = &nodeDM{ID: id, Partial: ch.partial}
				break
			}
		}
		st.ChannelIDs = append([]string{}, o.chanIDs...)
	}
	if route == "servers" || route == "stickers" {
		st.Guilds = []nodeGuild{}
		for _, gid := range o.guildIDs {
			g := o.guilds[gid]
			ng := nodeGuild{ID: gid, Name: g.name, MemberCount: g.memberCount, Channels: []nodeGuildChannel{}}
			if route == "servers" {
				for _, cid := range o.chanIDs {
					if ch := o.channels[cid]; ch.guildID == gid {
						ng.Channels = append(ng.Channels, nodeGuildChannel{ID: cid, Name: ch.name, Type: ch.typ})
					}
				}
			}
			st.Guilds = append(st.Guilds, ng)
		}
		if route == "servers" {
			st.ChannelIDs = append([]string{}, o.chanIDs...)
			st.Locale = defaultLocale()
		}
	}
	if route == "send" {
		st.DedupGo = true
	}
	return st
}

// defaultLocale is new Intl.Collator().resolvedOptions().locale: ICU's
// default locale, from LC_ALL / LC_MESSAGES / LANG.
func defaultLocale() string {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		v := os.Getenv(k)
		if v == "" {
			continue
		}
		if i := strings.IndexAny(v, ".@"); i >= 0 {
			v = v[:i]
		}
		if v == "C" || v == "POSIX" || v == "" {
			return "en-US"
		}
		return strings.ReplaceAll(v, "_", "-")
	}
	return "en-US"
}

func (o *Owned) done(op map[string]any) map[string]any {
	out := map[string]any{}
	var adds []map[string]any
	switch a := op["adds"].(type) {
	case []map[string]any:
		adds = a
	}
	o.mu.Lock()
	for _, a := range adds {
		o.applyAdd(a, out)
	}
	o.mu.Unlock()
	if r, ok := op["record"].(map[string]any); ok && o.hooks.Record != nil {
		first := ""
		if ids, ok := r["ids"].([]any); ok && len(ids) > 0 {
			first = jsonx.ToString(ids[0])
			if ids[0] == nil || authbase.IsUndef(ids[0]) {
				first = ""
			}
		}
		o.hooks.Record(str(r["kind"]), str(r["channelId"]), str(r["text"]), first, str(r["userId"]))
	}
	if op["unauthorized"] == true {
		o.clearToken()
	}
	return out
}

func rawObject(v any) (*jsonx.Object, bool) {
	raw, ok := v.(json.RawMessage)
	if !ok {
		return nil, false
	}
	p, err := jsonx.Parse(raw)
	if err != nil {
		return nil, false
	}
	return jsonx.AsObject(p)
}

func rawList(v any) []*jsonx.Object {
	raw, ok := v.(json.RawMessage)
	if !ok {
		return nil
	}
	p, err := jsonx.Parse(raw)
	if err != nil {
		return nil
	}
	list, _ := p.([]any)
	var out []*jsonx.Object
	for _, x := range list {
		if o, ok := jsonx.AsObject(x); ok {
			out = append(out, o)
		}
	}
	return out
}

// applyAdd is go-b91-bridge applyAdd (o.mu held).
func (o *Owned) applyAdd(a map[string]any, out map[string]any) {
	switch a["t"] {
	case "channel":
		if d, ok := rawObject(a["data"]); ok {
			o.addChannel(d, "")
		}
	case "guildChannels":
		gid := str(a["guildId"])
		for _, d := range rawList(a["data"]) {
			o.addChannel(d, gid)
		}
	case "message", "sent":
		d, ok := rawObject(a["data"])
		ch := o.channels[str(a["channelId"])]
		if !ok || ch == nil {
			return
		}
		if a["t"] == "sent" && ch.msgs[str(d.Val("id"))] != nil {
			return
		}
		o.cacheMessageUsers(d)
		ch.addMessage(d)
	case "messages":
		ch := o.channels[str(a["channelId"])]
		authors := []any{}
		for _, d := range rawList(a["data"]) {
			if ch == nil {
				authors = append(authors, map[string]any{})
				continue
			}
			o.cacheMessageUsers(d)
			m := ch.addMessage(d)
			au, _ := jsonx.AsObject(m.Val("author"))
			entry := map[string]any{}
			if au != nil {
				entry["id"] = au.Val("id")
				entry["username"] = au.Val("username")
				gn := au.Val("global_name")
				if authbase.IsUndef(gn) {
					gn = nil
				}
				entry["globalName"] = gn
			}
			authors = append(authors, entry)
		}
		out["authors"] = authors
	case "user":
		if d, ok := rawObject(a["data"]); ok {
			o.addUser(d)
		}
	case "guild":
		if d, ok := rawObject(a["data"]); ok {
			id := str(d.Val("id"))
			g := o.guilds[id]
			if g == nil {
				g = &ownGuild{id: id}
				o.guilds[id] = g
				o.guildIDs = append(o.guildIDs, id)
			}
			g.unavailable = false
			o.patchGuild(g, d)
		}
	}
}

// --- the bot's own requests ---

// call is a routeCall for the bot's own requests (nil: no token).
func (o *Owned) call(ctx context.Context, route string) *routeCall {
	st := o.state(map[string]any{"route": route})
	if st.NoBot {
		return nil
	}
	return &routeCall{rt: o.rt, ctx: context.WithoutCancel(ctx), st: st, route: route}
}

// channelCall is call with the channel's cache entry, then
// channels.fetch(channelId): nil when the channel has no send.
func (o *Owned) channelCall(ctx context.Context, channelID string, fields map[string]any) (*routeCall, error) {
	if !reID.MatchString(channelID) {
		return nil, fmt.Errorf("DiscordAPIError[50035]: Invalid Form Body")
	}
	op := map[string]any{"route": "bot", "channelId": channelID}
	for k, v := range fields {
		op[k] = v
	}
	st := o.state(op)
	if st.NoBot {
		return nil, errors.New("Expected token to be set for this request, but none was present")
	}
	c := &routeCall{rt: o.rt, ctx: context.WithoutCancel(ctx), st: st, route: "bot"}
	text, err := c.fetchChannel(channelID)
	if err == errDefer {
		err = errors.New("the channel could not be read")
	}
	if err != nil {
		o.settle(c)
		return nil, err
	}
	if !text {
		o.settle(c)
		return nil, nil
	}
	return c, nil
}

// settle applies the call's cache adds and a 401's token drop.
func (o *Owned) settle(c *routeCall) {
	if c == nil {
		return
	}
	if len(c.adds) > 0 || c.unauthorized {
		op := map[string]any{"op": "done", "route": c.route, "adds": c.adds}
		if c.unauthorized {
			op["unauthorized"] = true
		}
		o.done(op)
	}
	c.adds = nil
}

func errText(err error) string {
	var ce *callErr
	if errors.As(err, &ce) && ce.msg != "" {
		return ce.msg
	}
	return err.Error()
}

// SendParts is DiscordBot.sendMessageParts without the history line (the
// bot writes its own): every part's id, nil when it failed.
func (o *Owned) SendParts(ctx context.Context, channelID, text, replyTo string) []any {
	c, err := o.channelCall(ctx, channelID, nil)
	if err != nil {
		o.logf("[DiscordBot] sendMessage error: %s", errText(err))
		return nil
	}
	if c == nil {
		return nil
	}
	defer o.settle(c)
	var ids []any
	for i, part := range splitDiscordMessage(text) {
		ref := ""
		if i == 0 && replyTo != "" {
			ref = replyTo
		}
		p := part
		id, err := c.sendPayload(channelID, wireBody{json: messageBody(&p, ref, 0, nil)})
		if err != nil {
			o.logf("[DiscordBot] sendMessage error: %s", errText(err))
			return nil
		}
		if authbase.IsUndef(id) {
			id = nil
		}
		ids = append(ids, id)
	}
	return ids
}

// SendComponents is DiscordBot.sendMessageWithComponents: the last
// part's id ("" for none).
func (o *Owned) SendComponents(ctx context.Context, channelID, text string, components any) string {
	c, err := o.channelCall(ctx, channelID, nil)
	if err != nil {
		o.logf("[DiscordBot] sendMessageWithComponents error: %s", errText(err))
		return ""
	}
	if c == nil {
		return ""
	}
	defer o.settle(c)
	parts := splitDiscordMessage(text)
	for _, part := range parts[:len(parts)-1] {
		p := part
		if _, err := c.sendPayload(channelID, wireBody{json: messageBody(&p, "", 0, nil)}); err != nil {
			o.logf("[DiscordBot] sendMessageWithComponents error: %s", errText(err))
			return ""
		}
	}
	id, err := c.sendPayload(channelID, wireBody{json: componentBody(parts[len(parts)-1], components)})
	if err != nil {
		o.logf("[DiscordBot] sendMessageWithComponents error: %s", errText(err))
		return ""
	}
	return jsonx.ToString(id)
}

// componentBody is resolveBody for {content, components}.
func componentBody(content string, components any) []byte {
	b := jsonx.NewObject()
	b.Set("content", content)
	b.Set("tts", false)
	b.Set("enforce_nonce", false)
	if components != nil {
		b.Set("components", components)
	}
	return jsonx.Marshal(b)
}

// Typing is DiscordBot.sendTyping (errors ignored).
func (o *Owned) Typing(ctx context.Context, channelID string) {
	c, err := o.channelCall(ctx, channelID, nil)
	if err != nil || c == nil {
		return
	}
	_, _ = c.request(http.MethodPost, "/channels/"+channelID+"/typing", "", wireBody{})
	o.settle(c)
}

// React is DiscordBot.setReaction.
func (o *Owned) React(ctx context.Context, channelID, messageID, emoji string) bool {
	if !reID.MatchString(messageID) {
		return false
	}
	c, err := o.channelCall(ctx, channelID, map[string]any{"messageId": messageID})
	if err != nil {
		o.logf("[DiscordBot] setReaction error: %s", errText(err))
		return false
	}
	if c == nil {
		return false
	}
	defer o.settle(c)
	if err := c.fetchMessage(channelID, messageID); err != nil {
		o.logf("[DiscordBot] setReaction error: %s", errText(err))
		return false
	}
	e, ok := reactionEmoji(emoji)
	if !ok {
		o.logf("[DiscordBot] setReaction error: TypeError [EmojiType]: Emoji must be a string or GuildEmoji/ReactionEmoji")
		return false
	}
	if _, err := c.request(http.MethodPut, "/channels/"+channelID+"/messages/"+messageID+"/reactions/"+routeArg(e)+"/@me", "", wireBody{}); err != nil {
		o.logf("[DiscordBot] setReaction error: %s", errText(err))
		return false
	}
	return true
}

// SendFile is DiscordBot.sendPhoto / sendFile / sendVoice's request: one
// attachment (name, data) with the caption: the message id ("" on error,
// logged under what).
func (o *Owned) SendFile(ctx context.Context, channelID, name string, data []byte, caption, what string) string {
	c, err := o.channelCall(ctx, channelID, nil)
	if err != nil {
		o.logf("[DiscordBot] %s error: %s", what, errText(err))
		return ""
	}
	if c == nil {
		return ""
	}
	defer o.settle(c)
	var cap *string
	if caption != "" {
		cap = &caption
	}
	id, err := c.sendPayload(channelID, o.rt.formBody(name, fileContentType(data), data, messageBody(cap, "", 1, nil)))
	if err != nil {
		o.logf("[DiscordBot] %s error: %s", what, errText(err))
		return ""
	}
	return jsonx.ToString(id)
}

// FetchMessage is channel.messages.fetch(id): the cached message, or the
// API's (cached from then on).
func (o *Owned) FetchMessage(ctx context.Context, channelID, id string) (*jsonx.Object, error) {
	if !reID.MatchString(channelID) || !reID.MatchString(id) {
		return nil, errors.New("Unknown Message")
	}
	o.mu.Lock()
	if ch := o.channels[channelID]; ch != nil {
		if m := ch.msgs[id]; m != nil && !MessagePartial(m) {
			c := jsonx.DeepClone(m).(*jsonx.Object)
			o.mu.Unlock()
			return c, nil
		}
	}
	o.mu.Unlock()
	c := o.call(ctx, "bot")
	if c == nil {
		return nil, errors.New("no token")
	}
	raw, v, err := c.getJSON(http.MethodGet, "/channels/"+channelID+"/messages/"+id, "", wireBody{})
	if err != nil {
		o.settle(c)
		return nil, errors.New(errText(err))
	}
	m, ok := jsonx.AsObject(v)
	if !ok {
		return nil, errors.New("bad message")
	}
	c.add(map[string]any{"t": "message", "channelId": channelID, "data": json.RawMessage(raw)})
	o.settle(c)
	return m, nil
}

// GuildMember reports whether a user is in a server the bot is in (GET
// /guilds/{id}/members/{user}); an error is an answer that did not come.
func (o *Owned) GuildMember(ctx context.Context, guildID, userID string) (bool, error) {
	if !reID.MatchString(guildID) || !reID.MatchString(userID) {
		return false, nil
	}
	c := o.call(ctx, "bot")
	if c == nil {
		return false, errors.New("no token")
	}
	res, err := c.request(http.MethodGet, "/guilds/"+guildID+"/members/"+userID, "", wireBody{})
	o.settle(c)
	var ce *callErr
	if errors.As(err, &ce) && (ce.status == http.StatusNotFound || ce.status == http.StatusForbidden) {
		return false, nil
	}
	if err != nil {
		return false, errors.New(errText(err))
	}
	return res.ok(), nil
}

// ChannelGuild is the server of a cached channel, "" for none.
func (o *Owned) ChannelGuild(id string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if ch := o.channels[id]; ch != nil {
		return ch.guildID
	}
	return ""
}

// InteractionCallback is interaction.update(body) (body nil:
// deferUpdate()): POST /interactions/{id}/{token}/callback, no auth.
func (o *Owned) InteractionCallback(ctx context.Context, id, token string, data any) error {
	if !reID.MatchString(id) || token == "" || strings.ContainsAny(token, "/?#%") {
		return errors.New("bad interaction")
	}
	c := o.call(ctx, "bot")
	if c == nil {
		return errors.New("no token")
	}
	c.noAuth = true
	b := jsonx.NewObject()
	if data == nil {
		b.Set("type", 6)
	} else {
		b.Set("type", 7)
		b.Set("data", data)
	}
	_, err := c.request(http.MethodPost, "/interactions/"+id+"/"+token+"/callback", "?with_response=false", wireBody{json: jsonx.Marshal(b)})
	if err != nil {
		return errors.New(errText(err))
	}
	return nil
}

// UpdateBody is resolveBody for an interaction update's {content,
// components}.
func UpdateBody(content string, components any) *jsonx.Object {
	b := jsonx.NewObject()
	b.Set("content", content)
	b.Set("tts", false)
	b.Set("enforce_nonce", false)
	if components != nil {
		b.Set("components", components)
	}
	return b
}

// AvatarURL is user.displayAvatarURL({extension:'jpg', size:256}).
func AvatarURL(u *jsonx.Object) string {
	id := str(u.Val("id"))
	if h, ok := u.Val("avatar").(string); ok && h != "" {
		ext := "jpg"
		if strings.HasPrefix(h, "a_") {
			ext = "gif"
		}
		return "https://cdn.discordapp.com/avatars/" + id + "/" + h + "." + ext + "?size=256"
	}
	d := str(u.Val("discriminator"))
	idx := 0
	if d == "0" || d == "0000" || d == "" {
		// calculateUserDefaultAvatarIndex: Number(BigInt(id) >> 22n) % 6
		var n uint64
		for _, c := range id {
			if c < '0' || c > '9' {
				n = 0
				break
			}
			n = n*10 + uint64(c-'0')
		}
		idx = int((n >> 22) % 6)
	} else {
		var n int
		fmt.Sscan(d, &n)
		idx = n % 5
	}
	return fmt.Sprintf("https://cdn.discordapp.com/embed/avatars/%d.png", idx)
}

// --- seenSet: BoundedSeenSet ---

type seenSet struct {
	mu    sync.Mutex
	max   int
	order []string
	set   map[string]bool
}

func newSeenSet(n int) *seenSet { return &seenSet{max: n, set: map[string]bool{}} }

// checkAndMark is true when id was seen before (and marks it).
func (s *seenSet) checkAndMark(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.set[id] {
		return true
	}
	s.set[id] = true
	s.order = append(s.order, id)
	for len(s.order) > s.max {
		delete(s.set, s.order[0])
		s.order = s.order[1:]
	}
	return false
}
