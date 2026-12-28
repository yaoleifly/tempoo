// Package pluginchannels lets a plugin carry an outside chat into Alma (#382:
// QQ groups through OneBot). The plugin only hands messages over and sends
// texts and files back (electron/plugins/channels.ts); who is answered, by
// which bot, in which conversation, is decided here from what the user allowed
// in Settings.
//
// Closed by default: a chat nobody allowed is only listed as waiting. Each
// allowed chat has a conversation of its own. Unless the user said "this is
// me", that conversation is isolated and incognito: it holds none of the
// owner's memories, files or profile, and it teaches Alma nothing.
package pluginchannels

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Path is where Node's plugin host reports: {op: "register" | "unregister" |
// "receive", channel, …}.
const Path = "/__alma_go/pluginchannel-brain"

// Source is the turn source of these messages.
const Source = "plugin-channel"

const (
	maxWaiting  = 20    // chats kept as "asked, not allowed" per channel
	maxSeen     = 500   // message ids remembered per channel
	maxQueued   = 50    // messages waiting for one chat's turn
	maxText     = 20000 // UTF-16 units of one message
	defaultSize = 2000  // UTF-16 units of one text sent back
	minSize     = 200
	sendTimeout = 60 * time.Second
)

// Failed is all an outside chat hears of a turn that failed; the reason is in
// Settings only.
const Failed = "Sorry, I can't answer right now. (抱歉，我现在没法回答。)"

// Started answers /new.
const Started = "New conversation started. (已开始新对话。)"

// Turn is one turn to run in a chat's conversation.
type Turn struct {
	Channel, ChannelName string
	Chat                 Chat
	Text                 string
	Files                []File   // what the model gets besides the text
	Accepts              []string // kinds of file the plugin can send
}

// Answer is what a turn says.
type Answer struct {
	Text  string
	Files []File
	// Done lets go of the files, when they were made for the answer.
	Done func()
}

// Outgoing is one message for the plugin to send: a text, a file, or a file
// with its caption.
type Outgoing struct {
	Channel, Account, ChatID, Kind, Text, ReplyTo string
	Files                                         []File
}

type Config struct {
	DB       func() *sql.DB
	Settings func(context.Context) (*jsonx.Object, error)
	// BotID is the id of the bot that answers in a chat.
	BotID func(ctx context.Context, c Chat) (string, error)
	// NewThread makes the conversation of a chat.
	NewThread func(ctx context.Context, t Turn) (string, error)
	// Run runs one turn in threadID and returns its answer.
	Run func(ctx context.Context, threadID string, t Turn) (Answer, error)
	// Transcribe is what is said in a sound file ("" when it is not known).
	Transcribe func(ctx context.Context, path string) (string, error)
	// Send has the plugin send a message.
	Send  func(ctx context.Context, o Outgoing) error
	Now   func() time.Time
	NewID func() string
	Logf  func(string, ...any)
}

type Service struct {
	cfg    Config
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex
	closed   bool
	channels map[string]*channel
}

type channel struct {
	key, plugin string
	can         ability
	// done ends with the registration: what a disabled plugin's running
	// turn still says is not sent.
	done    context.Context
	end     context.CancelFunc
	seen    map[string]bool
	order   []string // of seen
	waiting []*waiting
	chats   map[string]*worker
	err     string
	errAt   time.Time
}

type waiting struct {
	chat, name, kind, sender string
	at                       time.Time
}

type worker struct {
	pending []Message
	running bool
}

func New(cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	s := &Service{cfg: cfg, channels: map[string]*channel{}}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s
}

// Close ends every channel and waits for its workers.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	s.wg.Wait()
}

// ServeNode answers Path.
func (s *Service) ServeNode(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	v, err := jsonx.Parse(data)
	body, ok := jsonx.AsObject(v)
	key := str(body, "channel")
	if err != nil || !ok || !validKey(key) {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	out := jsonx.NewObject()
	switch str(body, "op") {
	case "register":
		can := ability{name: str(body, "name"), size: defaultSize, maxBytes: defaultBytes}
		if n, ok := body.Val("maxLength").(float64); ok && n >= minSize {
			can.size = int(min(n, maxText))
		}
		if n, ok := body.Val("maxBytes").(float64); ok && n > 0 {
			can.maxBytes = int64(min(n, 1<<40))
		}
		list, _ := body.Val("accepts").([]any)
		for _, k := range kinds {
			if slices.Contains(list, any(k)) {
				can.accepts = append(can.accepts, k)
			}
		}
		s.register(key, str(body, "plugin"), can)
	case "unregister":
		s.unregister(key)
	case "receive":
		m, err := parseMessage(body.Val("message"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		result, err := s.receive(r.Context(), key, m)
		if errors.Is(err, errNoChannel) {
			http.Error(w, err.Error(), http.StatusGone) // Node registers again
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out.Set("result", result)
	default:
		http.Error(w, "unknown op", http.StatusBadRequest)
		return
	}
	out.Set("ok", true)
	b := jsonx.Marshal(out)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

func (s *Service) register(key, plugin string, can ability) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	c := s.channels[key]
	if c == nil {
		c = &channel{key: key, seen: map[string]bool{}, chats: map[string]*worker{}}
		c.done, c.end = context.WithCancel(s.ctx)
		s.channels[key] = c
	}
	if can.name = cut(can.name, 100); can.name == "" {
		can.name = key
	}
	c.plugin, c.can = plugin, can
}

func (s *Service) unregister(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.channels[key]; c != nil {
		c.end()
		delete(s.channels, key)
	}
}

var errNoChannel = errors.New("no such channel")

// receive files one message: "queued" (it will be answered), "waiting" (the
// chat is not allowed yet), "ignored" (a group message that names nobody, or
// an empty one), "duplicate", "busy" (too many already wait), or "fetch": it
// will be answered, and Node is to send it again with its files. So a file is
// only ever fetched for a chat that is allowed and a message that counts.
func (s *Service) receive(ctx context.Context, key string, m Message) (string, error) {
	allowed, err := s.allowed(ctx, key)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.channels[key]
	if c == nil || s.closed {
		return "", errNoChannel
	}
	id := m.key() + "\x00" + m.ID
	if c.seen[id] {
		return "duplicate", nil
	}
	chat, ok := allowed[m.key()]
	w := c.chats[m.key()]
	empty := m.Text == "" && len(m.Files) == 0
	unnamed := m.Kind == Group && chat.Answer != Always && !m.Mentioned
	full := w != nil && len(w.pending) >= maxQueued
	if ok && !empty && !unnamed && !full && len(m.Files) > 0 && !m.ready {
		return "fetch", nil // not seen yet: it comes again
	}
	c.seen[id] = true
	if c.order = append(c.order, id); len(c.order) > maxSeen {
		delete(c.seen, c.order[0])
		c.order = c.order[1:]
	}
	if !ok {
		c.wait(m, s.cfg.Now())
		return "waiting", nil
	}
	c.forget(m.key())
	switch {
	case empty || unnamed:
		return "ignored", nil
	case full:
		return "busy", nil
	}
	if w == nil {
		w = &worker{}
		c.chats[m.key()] = w
	}
	w.pending = append(w.pending, m)
	if !w.running {
		w.running = true
		s.wg.Add(1)
		go s.work(c, m.key(), w)
	}
	return "queued", nil
}

// wait lists a chat nobody allowed yet, newest last.
func (c *channel) wait(m Message, now time.Time) {
	c.forget(m.key())
	c.waiting = append(c.waiting, &waiting{chat: m.key(), name: m.title(), kind: m.Kind, sender: m.SenderName, at: now})
	if n := len(c.waiting) - maxWaiting; n > 0 {
		c.waiting = append([]*waiting(nil), c.waiting[n:]...)
	}
}

func (c *channel) forget(chat string) {
	kept := c.waiting[:0]
	for _, w := range c.waiting {
		if w.chat != chat {
			kept = append(kept, w)
		}
	}
	clear(c.waiting[len(kept):])
	c.waiting = kept
}

// work answers one chat's messages, a turn at a time. What comes in while a
// turn runs is answered together in the next one.
func (s *Service) work(c *channel, chat string, w *worker) {
	defer s.wg.Done()
	for {
		s.mu.Lock()
		batch := w.pending
		w.pending = nil
		if len(batch) == 0 || c.done.Err() != nil {
			w.running = false
			if c.chats[chat] == w {
				delete(c.chats, chat)
			}
			s.mu.Unlock()
			drop(batch)
			return
		}
		can := c.can
		s.mu.Unlock()
		err := s.answer(c, can, chat, batch)
		drop(batch)
		if c.done.Err() != nil {
			continue
		}
		s.mu.Lock()
		if err != nil {
			c.err, c.errAt = cut(err.Error(), 300), s.cfg.Now()
			s.cfg.Logf("[PluginChannel] %s: %v", c.key, err)
		} else {
			c.err = ""
		}
		s.mu.Unlock()
	}
}

func (s *Service) answer(c *channel, can ability, key string, batch []Message) error {
	ctx := c.done
	last := batch[len(batch)-1]
	send := func(text string, files []File, replyTo string) error {
		// Allowed when the message came is not allowed now: the user may
		// have taken the chat off the list while the turn ran.
		allowed, err := s.allowed(ctx, c.key)
		if err != nil {
			return err
		}
		if _, ok := allowed[key]; !ok || ctx.Err() != nil {
			return errors.New("the chat is no longer allowed: nothing sent")
		}
		sctx, cancel := context.WithTimeout(ctx, sendTimeout)
		defer cancel()
		return s.cfg.Send(sctx, Outgoing{Channel: c.key, Account: last.Account, ChatID: last.ChatID, Kind: last.Kind, Text: text, Files: files, ReplyTo: replyTo})
	}
	allowed, err := s.allowed(ctx, c.key)
	if err != nil {
		return err
	}
	chat, ok := allowed[key]
	if !ok {
		return nil
	}
	chat.Kind = last.Kind // who may be in it is the message's word, not the list's
	if chat.Kind == Group {
		chat.Mine = false
	}
	if chat.Name == "" {
		chat.Name = last.title()
	}
	// Everything up to the last /new belongs to the conversation it ends.
	for i := len(batch) - 1; i >= 0; i-- {
		if !isNew(batch[i].Text) {
			continue
		}
		if err := s.endThread(ctx, c.key, chat); err != nil {
			return err
		}
		if err := send(Started, nil, batch[i].ID); err != nil {
			return err
		}
		batch = batch[i+1:]
		break
	}
	if len(batch) == 0 {
		return nil
	}
	s.open(ctx, batch)
	t := Turn{Channel: c.key, ChannelName: can.name, Chat: chat, Accepts: can.accepts}
	t.Text, t.Files = turnText(batch, chat.Tools)
	a, err := s.turn(ctx, t)
	if a.Done != nil {
		defer a.Done()
	}
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		if serr := send(Failed, nil, last.ID); serr != nil {
			err = errors.Join(err, serr)
		}
		return err
	}
	return s.deliver(s.ability(c), a, last.ID, send)
}

func (s *Service) turn(ctx context.Context, t Turn) (Answer, error) {
	threadID, err := s.thread(ctx, t)
	if err != nil {
		return Answer{}, err
	}
	return s.cfg.Run(ctx, threadID, t)
}

// Status is GET /api/plugin-channels: the channels that plugins hold open
// now, what they can send, the chats that are allowed (each with the address
// `alma send` and a routine take), and those that wrote and wait to be.
func (s *Service) Status(ctx context.Context) *jsonx.Object {
	rows, err := s.chatRows(ctx)
	if err != nil {
		s.cfg.Logf("[PluginChannel] settings: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list := []any{}
	for _, key := range sortedKeys(s.channels) {
		c := s.channels[key]
		o := jsonx.NewObject()
		o.Set("key", c.key)
		o.Set("plugin", c.plugin)
		o.Set("name", c.can.name)
		accepts := make([]any, len(c.can.accepts))
		for i, k := range c.can.accepts {
			accepts[i] = k
		}
		o.Set("accepts", accepts)
		if c.err != "" {
			o.Set("error", c.err)
			o.Set("errorAt", stamp(c.errAt))
		}
		chats := []any{}
		for _, r := range rows {
			if r.channel != key {
				continue
			}
			p := jsonx.NewObject()
			p.Set("chat", r.Key)
			p.Set("address", Address(key, r.Key))
			p.Set("name", r.Name)
			p.Set("kind", r.Kind)
			chats = append(chats, p)
		}
		o.Set("chats", chats)
		wait := []any{}
		for i := len(c.waiting) - 1; i >= 0; i-- { // newest first
			w := c.waiting[i]
			p := jsonx.NewObject()
			p.Set("chat", w.chat)
			p.Set("name", w.name)
			p.Set("kind", w.kind)
			p.Set("sender", w.sender)
			p.Set("at", stamp(w.at))
			wait = append(wait, p)
		}
		o.Set("waiting", wait)
		list = append(list, o)
	}
	out := jsonx.NewObject()
	out.Set("channels", list)
	return out
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func isNew(text string) bool {
	switch strings.ToLower(text) {
	case "/new", "/reset", "/clear":
		return true
	}
	return false
}
