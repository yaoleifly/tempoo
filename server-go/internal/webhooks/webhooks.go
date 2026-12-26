// Package webhooks starts Alma work from an HTTP POST: a trigger has a name
// (its URL), a secret the sender signs with, a prompt template, and where
// the work goes — a background run, the main conversation's inbox triage,
// or a turn in one thread (Discord: Taichi94).
//
// A delivery is checked before anything runs: the source IP against the
// trigger's allowlist, the body's signature (GitHub, Stripe, Slack,
// Standard Webhooks, a plain HMAC or a bearer token), a replay window for
// signed timestamps, the sender's delivery id against the ones already
// taken (senders retry), the event against the trigger's filter, and a
// per-trigger rate. The answer is 202 as soon as it is accepted; the work
// runs after it, so a sender's 10-second timeout never retries a slow start.
//
// The main server stays on 127.0.0.1 and answers POST
// /api/webhooks/in/<name> (for a tunnel or a local tool). A second listener,
// off until an address is set (`alma webhook listen 0.0.0.0:23100`), serves
// only POST /hooks/<name> — never the rest of the API.
package webhooks

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group (ALMA_GO_ROUTES).
const Group = "webhooks"

// Targets: where a delivery's work goes.
const (
	TargetRun    = "run"    // a background run of its own (personal dispatch); its conclusion is posted to the main conversation
	TargetInbox  = "inbox"  // the main conversation's triage, as an outside message (personal inbound)
	TargetThread = "thread" // a turn in ThreadID
)

// BodyLimit caps a delivery's body.
const BodyLimit = 1 << 20

// DefaultRate is a trigger's deliveries per minute when it sets none.
const DefaultRate = 30

// Trigger is one webhook.
type Trigger struct {
	Name          string   `json:"name"`
	Enabled       bool     `json:"enabled"`
	Verify        string   `json:"verify"`
	Secret        string   `json:"secret,omitempty"`
	Prompt        string   `json:"prompt,omitempty"`
	Target        string   `json:"target"`
	ThreadID      string   `json:"threadId,omitempty"`
	Model         string   `json:"model,omitempty"`
	Events        []string `json:"events,omitempty"`
	AllowIPs      []string `json:"allowIps,omitempty"`
	TrustProxy    bool     `json:"trustProxy,omitempty"`
	RatePerMinute int      `json:"ratePerMinute,omitempty"`
	CreatedAt     int64    `json:"createdAt"`
	UpdatedAt     int64    `json:"updatedAt"`
	LastAt        int64    `json:"lastAt,omitempty"`
	Delivered     int      `json:"delivered"`
	Rejected      int      `json:"rejected"`
}

// Event is one delivery as handled, newest first in Events.
type Event struct {
	ID       string `json:"id"`
	Trigger  string `json:"trigger"`
	At       int64  `json:"at"`
	Event    string `json:"event,omitempty"`
	Delivery string `json:"delivery,omitempty"`
	// Status: accepted, delivered, failed, duplicate, ignored, rejected.
	Status   string `json:"status"`
	Reason   string `json:"reason,omitempty"`
	ThreadID string `json:"threadId,omitempty"`
	IP       string `json:"ip,omitempty"`
	Test     bool   `json:"test,omitempty"`
}

// Work is what a delivery hands to its target.
type Work struct {
	Trigger  Trigger
	Event    string
	Delivery string
	Title    string
	Text     string
}

// Deliverer starts a delivery's work and returns the thread it went to.
type Deliverer func(ctx context.Context, w Work) (threadID string, err error)

type state struct {
	Listen   string           `json:"listen,omitempty"`
	Triggers []*Trigger       `json:"triggers"`
	Seen     map[string]int64 `json:"seen,omitempty"` // trigger + "\x00" + delivery id → when (ms)
}

// SeenFor is how long a delivery id is remembered (senders retry for a few
// hours; GitHub's redeliver is manual and within days).
const SeenFor = 72 * time.Hour

const seenMax = 2000

// Service is the webhooks store and handlers.
type Service struct {
	// Path is webhooks.json; "" keeps everything in memory (tests).
	Path    string
	Deliver Deliverer
	// Now is time.Now (tests set it).
	Now func() time.Time
	// LocalURL is the main server's base URL, for the addresses shown.
	LocalURL func() string

	mu      sync.Mutex
	st      *state
	events  []Event
	rate    map[string][]time.Time
	srv     *http.Server
	addr    string // the listener's bound address
	lisErr  string
	pending sync.WaitGroup
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) loadLocked() *state {
	if s.st != nil {
		return s.st
	}
	s.st = &state{}
	if s.Path != "" {
		if b, err := os.ReadFile(s.Path); err == nil {
			if err := json.Unmarshal(b, s.st); err != nil {
				log.Printf("[Webhooks] %s unreadable, starting empty: %v", s.Path, err)
				_ = os.Rename(s.Path, s.Path+".bad")
				s.st = &state{}
			}
		}
	}
	if s.st.Seen == nil {
		s.st.Seen = map[string]int64{}
	}
	return s.st
}

func (s *Service) saveLocked() error {
	if s.Path == "" || s.st == nil {
		return nil
	}
	b, err := json.MarshalIndent(s.st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.Path)
}

func (s *Service) findLocked(name string) *Trigger {
	for _, t := range s.loadLocked().Triggers {
		if t.Name == name {
			return t
		}
	}
	return nil
}

// HasTriggers reports whether any trigger is on (the boot's need for the
// public listener).
func (s *Service) HasTriggers() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.loadLocked().Triggers {
		if t.Enabled {
			return true
		}
	}
	return false
}

// NewSecret is 32 random bytes in hex.
func NewSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

var nameRe = lazyre.New(`^[a-z0-9][a-z0-9_-]{0,62}$`)

var reserved = map[string]bool{"in": true, "events": true, "config": true}

// ── delivery ────────────────────────────────────────────────────────────

func clientIP(r *http.Request, trustProxy bool) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if trustProxy && ip != nil && ip.IsLoopback() {
		// A tunnel on this Mac (cloudflared, ngrok, tailscale funnel) is the
		// peer; the caller is what it says.
		for _, h := range []string{"Cf-Connecting-Ip", "Fly-Client-Ip", "X-Real-Ip"} {
			if p := net.ParseIP(strings.TrimSpace(r.Header.Get(h))); p != nil {
				return p
			}
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if p := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); p != nil {
				return p
			}
		}
	}
	return ip
}

// allowed: an empty list lets every address through; an entry is an IP or
// a CIDR.
func allowed(list []string, ip net.IP) bool {
	if len(list) == 0 {
		return true
	}
	if ip == nil {
		return false
	}
	for _, e := range list {
		e = strings.TrimSpace(e)
		if _, n, err := net.ParseCIDR(e); err == nil {
			if n.Contains(ip) {
				return true
			}
		} else if p := net.ParseIP(e); p != nil && p.Equal(ip) {
			return true
		}
	}
	return false
}

func (s *Service) recordLocked(e Event) {
	if e.ID == "" {
		e.ID = newID()
	}
	if e.At == 0 {
		e.At = s.now().UnixMilli()
	}
	s.events = append([]Event{e}, s.events...)
	if len(s.events) > 200 {
		s.events = s.events[:200]
	}
}

func (s *Service) updateEvent(id string, f func(*Event)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.events {
		if s.events[i].ID == id {
			f(&s.events[i])
			return
		}
	}
}

type reply struct {
	status int
	body   map[string]any
}

func fail(status int, msg string) reply { return reply{status, map[string]any{"error": msg}} }

// Receive handles one delivery for trigger name. test skips the checks a
// local test has nothing to sign with.
func (s *Service) Receive(r *http.Request, name string, body []byte, test bool) reply {
	now := s.now()
	s.mu.Lock()
	t := s.findLocked(strings.ToLower(name))
	if t == nil || (!t.Enabled && !test) {
		s.mu.Unlock()
		return fail(http.StatusNotFound, "No such webhook")
	}
	trig := *t
	ip := clientIP(r, trig.TrustProxy)
	ipText := ""
	if ip != nil {
		ipText = ip.String()
	}
	reject := func(status int, why string) reply {
		t.Rejected++
		s.recordLocked(Event{Trigger: trig.Name, Status: "rejected", Reason: why, IP: ipText, Test: test})
		_ = s.saveLocked()
		s.mu.Unlock()
		log.Printf("[Webhooks] %s: refused a delivery from %s: %s", trig.Name, ipText, why)
		return fail(status, why)
	}
	if !test {
		if !allowed(trig.AllowIPs, ip) {
			return reject(http.StatusForbidden, "source address not allowed")
		}
		if err := Verify(trig.Verify, trig.Secret, r.Header, r.URL.Query(), body, now); err != nil {
			return reject(http.StatusUnauthorized, err.Error())
		}
	}
	p := Parse(r.Header, body)
	if test && p.Event == "" {
		p.Event = "test"
	}
	// Slack checks the URL with a signed url_verification before it sends events.
	if m, ok := p.Data.(map[string]any); ok && m["type"] == "url_verification" {
		if c, ok := m["challenge"].(string); ok {
			s.mu.Unlock()
			return reply{http.StatusOK, map[string]any{"challenge": c}}
		}
	}
	if p.Event == "ping" && r.Header.Get("X-GitHub-Event") == "ping" {
		s.recordLocked(Event{Trigger: trig.Name, Event: "ping", Delivery: p.Delivery, Status: "ignored", Reason: "GitHub ping", IP: ipText})
		s.mu.Unlock()
		return reply{http.StatusOK, map[string]any{"ok": true, "ignored": "ping"}}
	}
	if !Match(trig.Events, p.Event) {
		s.recordLocked(Event{Trigger: trig.Name, Event: p.Event, Delivery: p.Delivery, Status: "ignored", Reason: "event not in the filter", IP: ipText, Test: test})
		s.mu.Unlock()
		return reply{http.StatusAccepted, map[string]any{"ok": true, "ignored": "event not in the filter"}}
	}
	st := s.loadLocked()
	if p.Delivery != "" && !test {
		key := trig.Name + "\x00" + p.Delivery
		if _, dup := st.Seen[key]; dup {
			s.recordLocked(Event{Trigger: trig.Name, Event: p.Event, Delivery: p.Delivery, Status: "duplicate", IP: ipText})
			s.mu.Unlock()
			return reply{http.StatusOK, map[string]any{"ok": true, "duplicate": true}}
		}
	}
	limit := trig.RatePerMinute
	if limit <= 0 {
		limit = DefaultRate
	}
	if s.rate == nil {
		s.rate = map[string][]time.Time{}
	}
	recent := s.rate[trig.Name][:0:0]
	for _, at := range s.rate[trig.Name] {
		if now.Sub(at) < time.Minute {
			recent = append(recent, at)
		}
	}
	if len(recent) >= limit {
		s.rate[trig.Name] = recent
		return reject(http.StatusTooManyRequests, fmt.Sprintf("more than %d deliveries a minute", limit))
	}
	s.rate[trig.Name] = append(recent, now)
	if p.Delivery != "" && !test {
		st.Seen[trig.Name+"\x00"+p.Delivery] = now.UnixMilli()
		s.pruneSeenLocked(now)
	}
	t.Delivered++
	t.LastAt = now.UnixMilli()
	ev := Event{ID: newID(), Trigger: trig.Name, Event: p.Event, Delivery: p.Delivery, Status: "accepted", IP: ipText, Test: test}
	s.recordLocked(ev)
	_ = s.saveLocked()
	deliver := s.Deliver
	s.mu.Unlock()

	title := "Webhook · " + trig.Name
	if p.Event != "" {
		title += " · " + p.Event
	}
	work := Work{Trigger: trig, Event: p.Event, Delivery: p.Delivery, Title: title, Text: Render(trig.Prompt, trig.Name, p)}
	work.Trigger.Secret = ""
	if deliver == nil {
		s.updateEvent(ev.ID, func(e *Event) { e.Status, e.Reason = "failed", "no deliverer" })
		return reply{http.StatusAccepted, map[string]any{"ok": true, "id": ev.ID}}
	}
	s.pending.Add(1)
	go func() {
		defer s.pending.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		thread, err := deliver(ctx, work)
		s.updateEvent(ev.ID, func(e *Event) {
			e.ThreadID = thread
			if err != nil {
				e.Status, e.Reason = "failed", err.Error()
			} else {
				e.Status = "delivered"
			}
		})
		if err != nil {
			log.Printf("[Webhooks] %s: %s could not start: %v", trig.Name, ev.Event, err)
		}
	}()
	return reply{http.StatusAccepted, map[string]any{"ok": true, "id": ev.ID}}
}

func (s *Service) pruneSeenLocked(now time.Time) {
	cut := now.Add(-SeenFor).UnixMilli()
	for k, at := range s.st.Seen {
		if at < cut {
			delete(s.st.Seen, k)
		}
	}
	if len(s.st.Seen) <= seenMax {
		return
	}
	type kv struct {
		k  string
		at int64
	}
	all := make([]kv, 0, len(s.st.Seen))
	for k, at := range s.st.Seen {
		all = append(all, kv{k, at})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at < all[j].at })
	for _, e := range all[:len(all)-seenMax] {
		delete(s.st.Seen, e.k)
	}
}

// Wait waits for the deliveries in flight (tests).
func (s *Service) Wait() { s.pending.Wait() }

// ── the public listener ─────────────────────────────────────────────────

func writeJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	b, _ := json.Marshal(v)
	httpx.Send(w, r, status, "application/json; charset=utf-8", b)
}

// hookHandler is the listener's only route: POST /hooks/<name>.
func (s *Service) hookHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, ok := strings.CutPrefix(r.URL.Path, "/hooks/")
		if !ok || name == "" || strings.Contains(name, "/") {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		s.serveIn(w, r, name)
	})
}

func (s *Service) serveIn(w http.ResponseWriter, r *http.Request, name string) {
	body, over, err := httpx.ReadBody(r, BodyLimit)
	if err != nil {
		writeJSON(w, r, http.StatusBadRequest, map[string]any{"error": "could not read the body"})
		return
	}
	if over {
		writeJSON(w, r, http.StatusRequestEntityTooLarge, map[string]any{"error": "body over 1 MB"})
		return
	}
	rep := s.Receive(r, name, body, false)
	writeJSON(w, r, rep.status, rep.body)
}

// Start opens the public listener when an address is set.
func (s *Service) Start() {
	s.mu.Lock()
	addr := s.loadLocked().Listen
	s.mu.Unlock()
	if addr != "" {
		if err := s.listen(addr); err != nil {
			log.Printf("[Webhooks] listener on %s: %v", addr, err)
		}
	}
}

func (s *Service) listen(addr string) error {
	s.mu.Lock()
	old := s.srv
	s.srv, s.addr, s.lisErr = nil, "", ""
	s.mu.Unlock()
	if old != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = old.Shutdown(ctx)
		cancel()
	}
	if addr == "" {
		return nil
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.mu.Lock()
		s.lisErr = err.Error()
		s.mu.Unlock()
		return err
	}
	srv := &http.Server{
		Handler:           s.hookHandler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	s.mu.Lock()
	s.srv, s.addr = srv, ln.Addr().String()
	s.mu.Unlock()
	log.Printf("[Webhooks] listening on %s (POST /hooks/<name> only)", ln.Addr())
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[Webhooks] listener stopped: %v", err)
			s.mu.Lock()
			if s.srv == srv {
				s.srv, s.addr, s.lisErr = nil, "", err.Error()
			}
			s.mu.Unlock()
		}
	}()
	return nil
}

// Addr is the listener's bound address ("" when it is off).
func (s *Service) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// Close stops the listener.
func (s *Service) Close() {
	_ = s.listen("")
}

// ── management routes ───────────────────────────────────────────────────

// view is a trigger as the API shows it: the secret only on create,
// rotate and /secret.
func (s *Service) view(t *Trigger, withSecret bool) map[string]any {
	b, _ := json.Marshal(t)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if !withSecret {
		delete(m, "secret")
	}
	m["secretSet"] = t.Secret != ""
	if t.Target == "" {
		m["target"] = TargetRun
	}
	if t.Verify == "" {
		m["verify"] = VerifyHMAC
	}
	urls := map[string]any{}
	if s.LocalURL != nil {
		if u := s.LocalURL(); u != "" {
			urls["local"] = strings.TrimRight(u, "/") + "/api/webhooks/in/" + t.Name
		}
	}
	if s.addr != "" {
		urls["listener"] = "http://" + s.addr + "/hooks/" + t.Name
	}
	m["urls"] = urls
	return m
}

type input struct {
	Name          *string   `json:"name"`
	Enabled       *bool     `json:"enabled"`
	Verify        *string   `json:"verify"`
	Secret        *string   `json:"secret"`
	Prompt        *string   `json:"prompt"`
	Target        *string   `json:"target"`
	ThreadID      *string   `json:"threadId"`
	Model         *string   `json:"model"`
	Events        *[]string `json:"events"`
	AllowIPs      *[]string `json:"allowIps"`
	TrustProxy    *bool     `json:"trustProxy"`
	RatePerMinute *int      `json:"ratePerMinute"`
}

func (in input) apply(t *Trigger) error {
	if in.Enabled != nil {
		t.Enabled = *in.Enabled
	}
	if in.Verify != nil {
		v := strings.ToLower(strings.TrimSpace(*in.Verify))
		if v == "gitlab" {
			v = VerifyToken
		}
		if v == "svix" {
			v = VerifyStandard
		}
		if !validKind(v) {
			return fmt.Errorf("verify must be one of %s", strings.Join(Kinds, ", "))
		}
		t.Verify = v
	}
	if in.Secret != nil {
		if len(strings.TrimSpace(*in.Secret)) < 8 {
			return errors.New("secret must be at least 8 characters")
		}
		t.Secret = strings.TrimSpace(*in.Secret)
	}
	if in.Prompt != nil {
		t.Prompt = *in.Prompt
	}
	if in.Target != nil {
		v := strings.ToLower(strings.TrimSpace(*in.Target))
		switch v {
		case "", TargetRun:
			v = TargetRun
		case TargetInbox, TargetThread:
		case "main":
			v = TargetInbox
		default:
			return errors.New("target must be run, inbox or thread")
		}
		t.Target = v
	}
	if in.ThreadID != nil {
		t.ThreadID = strings.TrimSpace(*in.ThreadID)
	}
	if in.Model != nil {
		t.Model = strings.TrimSpace(*in.Model)
	}
	if in.Events != nil {
		t.Events = clean(*in.Events)
	}
	if in.AllowIPs != nil {
		ips := clean(*in.AllowIPs)
		for _, e := range ips {
			if _, _, err := net.ParseCIDR(e); err != nil && net.ParseIP(e) == nil {
				return fmt.Errorf("%q is not an IP address or CIDR", e)
			}
		}
		t.AllowIPs = ips
	}
	if in.TrustProxy != nil {
		t.TrustProxy = *in.TrustProxy
	}
	if in.RatePerMinute != nil {
		if *in.RatePerMinute < 0 || *in.RatePerMinute > 600 {
			return errors.New("ratePerMinute must be between 0 and 600")
		}
		t.RatePerMinute = *in.RatePerMinute
	}
	if t.Target == TargetThread && t.ThreadID == "" {
		return errors.New("target thread needs a threadId")
	}
	return nil
}

func clean(list []string) []string {
	var out []string
	for _, e := range list {
		for _, f := range strings.Split(e, ",") {
			if f = strings.TrimSpace(f); f != "" {
				out = append(out, f)
			}
		}
	}
	return out
}

func decode(body []byte, v any) error {
	if len(body) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, v); err != nil {
		return errors.New("body must be a JSON object")
	}
	return nil
}

// Register adds the routes.
func (s *Service) Register(g *router.Registry) {
	g.Handle(http.MethodGet, "/api/webhooks", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		st := s.loadLocked()
		list := make([]map[string]any, 0, len(st.Triggers))
		for _, t := range st.Triggers {
			list = append(list, s.view(t, false))
		}
		writeJSON(w, r, http.StatusOK, map[string]any{
			"listen": st.Listen, "listening": s.addr, "listenError": s.lisErr,
			"triggers": list, "verifyKinds": Kinds,
		})
		return nil
	})
	g.Handle(http.MethodPost, "/api/webhooks", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		var in input
		if err := decode(body, &in); err != nil {
			httpx.Error(w, r, http.StatusBadRequest, err.Error())
			return nil
		}
		name := ""
		if in.Name != nil {
			name = strings.ToLower(strings.TrimSpace(*in.Name))
		}
		if !nameRe.MatchString(name) || reserved[name] {
			httpx.Error(w, r, http.StatusBadRequest, "name must be 1–63 lowercase letters, digits, - or _ (and not in, events or config)")
			return nil
		}
		now := s.now().UnixMilli()
		t := &Trigger{Name: name, Enabled: true, Verify: VerifyHMAC, Target: TargetRun, CreatedAt: now, UpdatedAt: now}
		if err := in.apply(t); err != nil {
			httpx.Error(w, r, http.StatusBadRequest, err.Error())
			return nil
		}
		if t.Secret == "" {
			t.Secret = NewSecret()
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.findLocked(name) != nil {
			httpx.Error(w, r, http.StatusConflict, "A webhook named "+name+" already exists")
			return nil
		}
		st := s.loadLocked()
		st.Triggers = append(st.Triggers, t)
		if err := s.saveLocked(); err != nil {
			st.Triggers = st.Triggers[:len(st.Triggers)-1]
			httpx.Error(w, r, http.StatusInternalServerError, err.Error())
			return nil
		}
		writeJSON(w, r, http.StatusCreated, s.view(t, true))
		return nil
	})
	g.Handle(http.MethodGet, "/api/webhooks/events", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		name := strings.ToLower(r.URL.Query().Get("name"))
		s.mu.Lock()
		out := make([]Event, 0, 20)
		for _, e := range s.events {
			if name == "" || e.Trigger == name {
				out = append(out, e)
			}
		}
		s.mu.Unlock()
		writeJSON(w, r, http.StatusOK, map[string]any{"events": out})
		return nil
	})
	g.Handle(http.MethodPut, "/api/webhooks/config", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		var in struct {
			Listen *string `json:"listen"`
		}
		if err := decode(body, &in); err != nil || in.Listen == nil {
			httpx.Error(w, r, http.StatusBadRequest, `body must be {"listen": "host:port" or ""}`)
			return nil
		}
		addr := strings.TrimSpace(*in.Listen)
		if addr != "" {
			if _, port, err := net.SplitHostPort(addr); err != nil || port == "" {
				httpx.Error(w, r, http.StatusBadRequest, "listen must be host:port, e.g. 0.0.0.0:23100")
				return nil
			}
		}
		lerr := s.listen(addr)
		s.mu.Lock()
		defer s.mu.Unlock()
		if lerr != nil {
			httpx.Error(w, r, http.StatusBadRequest, "could not listen on "+addr+": "+lerr.Error())
			return nil
		}
		s.loadLocked().Listen = addr
		if err := s.saveLocked(); err != nil {
			httpx.Error(w, r, http.StatusInternalServerError, err.Error())
			return nil
		}
		writeJSON(w, r, http.StatusOK, map[string]any{"listen": addr, "listening": s.addr})
		return nil
	})
	g.Handle(http.MethodPost, "/api/webhooks/in/:name", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		s.serveIn(w, r, router.Param(r, "name"))
		return nil
	})
	withTrigger := func(f func(w http.ResponseWriter, r *http.Request, t *Trigger, body []byte) (int, any)) router.Handler {
		return func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
			s.mu.Lock()
			t := s.findLocked(strings.ToLower(router.Param(r, "name")))
			if t == nil {
				s.mu.Unlock()
				httpx.Error(w, r, http.StatusNotFound, "No such webhook")
				return nil
			}
			status, out := f(w, r, t, body)
			s.mu.Unlock()
			if msg, ok := out.(string); ok {
				httpx.Error(w, r, status, msg)
			} else if out != nil {
				writeJSON(w, r, status, out)
			}
			return nil
		}
	}
	g.Handle(http.MethodGet, "/api/webhooks/:name", Group, false, withTrigger(func(_ http.ResponseWriter, _ *http.Request, t *Trigger, _ []byte) (int, any) {
		return http.StatusOK, s.view(t, false)
	}))
	g.Handle(http.MethodGet, "/api/webhooks/:name/secret", Group, false, withTrigger(func(_ http.ResponseWriter, _ *http.Request, t *Trigger, _ []byte) (int, any) {
		return http.StatusOK, map[string]any{"name": t.Name, "verify": t.Verify, "secret": t.Secret}
	}))
	g.Handle(http.MethodPut, "/api/webhooks/:name", Group, true, withTrigger(func(_ http.ResponseWriter, _ *http.Request, t *Trigger, body []byte) (int, any) {
		var in input
		if err := decode(body, &in); err != nil {
			return http.StatusBadRequest, err.Error()
		}
		if in.Name != nil && strings.ToLower(strings.TrimSpace(*in.Name)) != t.Name {
			return http.StatusBadRequest, "a webhook's name is its URL and does not change; add a new one instead"
		}
		next := *t
		if err := in.apply(&next); err != nil {
			return http.StatusBadRequest, err.Error()
		}
		next.UpdatedAt = s.now().UnixMilli()
		prev := *t
		*t = next
		if err := s.saveLocked(); err != nil {
			*t = prev
			return http.StatusInternalServerError, err.Error()
		}
		return http.StatusOK, s.view(t, false)
	}))
	g.Handle(http.MethodPost, "/api/webhooks/:name/rotate", Group, false, withTrigger(func(_ http.ResponseWriter, _ *http.Request, t *Trigger, _ []byte) (int, any) {
		prev := t.Secret
		t.Secret = NewSecret()
		t.UpdatedAt = s.now().UnixMilli()
		if err := s.saveLocked(); err != nil {
			t.Secret = prev
			return http.StatusInternalServerError, err.Error()
		}
		return http.StatusOK, s.view(t, true)
	}))
	g.Handle(http.MethodDelete, "/api/webhooks/:name", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		name := strings.ToLower(router.Param(r, "name"))
		s.mu.Lock()
		defer s.mu.Unlock()
		st := s.loadLocked()
		for i, t := range st.Triggers {
			if t.Name == name {
				st.Triggers = append(st.Triggers[:i:i], st.Triggers[i+1:]...)
				for k := range st.Seen {
					if strings.HasPrefix(k, name+"\x00") {
						delete(st.Seen, k)
					}
				}
				if err := s.saveLocked(); err != nil {
					httpx.Error(w, r, http.StatusInternalServerError, err.Error())
					return nil
				}
				writeJSON(w, r, http.StatusOK, map[string]any{"ok": true})
				return nil
			}
		}
		httpx.Error(w, r, http.StatusNotFound, "No such webhook")
		return nil
	})
	// test: a delivery from this Mac without a signature, through the same
	// prompt and target as a real one.
	g.Handle(http.MethodPost, "/api/webhooks/:name/test", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		body, over, err := httpx.ReadBody(r, BodyLimit)
		if err != nil || over {
			httpx.Error(w, r, http.StatusRequestEntityTooLarge, "body over 1 MB")
			return nil
		}
		if len(body) == 0 {
			body = []byte(`{"type":"test","message":"A test delivery from alma webhook test"}`)
			r.Header.Set("Content-Type", "application/json")
		}
		rep := s.Receive(r, router.Param(r, "name"), body, true)
		writeJSON(w, r, rep.status, rep.body)
		return nil
	})
}
