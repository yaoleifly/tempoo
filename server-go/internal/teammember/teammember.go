// Package teammember keeps a team member's socket to its host while the
// lazy Node child is idle (G47).
//
// Node's TeamClient (electron/team/client.ts) dials the host's /ws/team
// when this instance joined someone else's team, relays every frame to
// its own /ws/team subscribers, keeps the team's name in step
// (noteTeamName) and, through server.ts onTeamMemberEvent and
// catchUpTeamMentionClues, reads the time clues of posts that address me
// (references/teamTimeClues.ts). A membership used to start Node at launch
// for that alone. Now Go holds the socket while Node is idle:
//
//   - team_hello / team_members_changed: the team's name, as noteTeamName.
//   - message_deleted: forgetTeamMessageClues and time_clues_changed.
//   - a post that addresses me (a person's post naming my @name) whose
//     current version has not been read: Node is woken; its TeamClient
//     connects and its catch-up (the host's search for my @name) reads it
//     with the tool model, as when Node was up all along.
//   - a post that does not address me drops what an earlier version of it
//     left (rows, receipts, its read state), so an edit that took the
//     mention away takes the clue too; message_updated says so on
//     /ws/threads, as Node does.
//   - on each (re)connect, the same search Node's catch-up runs: a post
//     that addressed me while nothing listened wakes Node.
//
// G225: with Config.ReadClues set, the posts are read here instead, as
// onTeamMemberEvent and catchUpTeamMentionClues read them
// (refs.IndexTeamPostClues: the tool model, the grammar without a usable
// answer); Node is woken only for a post Go cannot read. Kill switch
// ALMA_NODE_IDLE_TEAMCLUES=1 (Config.ReadClues nil: G47 as before).
//
// Nothing subscribes to this instance's /ws/team while Node is idle (the
// hub hands the socket of a member to Node), so no frame is relayed. When
// Node wakes the socket closes and Node's TeamClient takes over.
//
// Kill switch ALMA_NODE_GEN_LAZY_TEAMMEMBER=1 (a membership starts Node at
// launch, as before).
package teammember

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/refs"
)

// Kill is G47's kill switch.
func Kill() bool { return os.Getenv("ALMA_NODE_GEN_LAZY_TEAMMEMBER") == "1" }

// Membership is the team_membership row's part the socket needs.
type Membership struct {
	HostURL, Token, Name, TeamName string
}

// Read is the membership (nil: none).
func Read(ctx context.Context, db *sql.DB) (*Membership, error) {
	var m Membership
	err := db.QueryRowContext(ctx, `SELECT host_url, token, name, team_name FROM team_membership WHERE id = 1`).
		Scan(&m.HostURL, &m.Token, &m.Name, &m.TeamName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

var privateHost = lazyre.New(`(?i)^(127\.|10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.|\[?::1\]?$|\[?fe80:)`)

// PrivateHost is client.ts isPrivateHost: the configured proxy is never
// used for a host on this LAN.
func PrivateHost(hostURL string) bool {
	u, err := url.Parse(hostURL)
	if err != nil || u.Host == "" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if strings.Contains(h, ":") {
		h = "[" + h + "]" // WHATWG's hostname keeps an IPv6 address's brackets
	}
	return h == "localhost" || privateHost.MatchString(h)
}

// Config is what the watcher needs from the server.
type Config struct {
	DB func() *sql.DB
	// HTTP is the client for the host (the proxy rule applied).
	HTTP func(hostURL string) *http.Client
	// Wake asks for Node.
	Wake func(reason string)
	// Broadcast sends a frame on /ws/threads.
	Broadcast func(ctx context.Context, typ string, data any)
	Logf      func(format string, args ...any)
	// Retry is the reconnect delay (client.ts: 5 s).
	Retry time.Duration
	// ReadClues reads a post's time clues (G225: refs.IndexTeamPostClues);
	// nil leaves a post that addresses me to Node.
	ReadClues func(ctx context.Context, db *sql.DB, p refs.TeamPost, channelTitle string) (refs.TimeClueResult, error)
}

// Watcher is one member socket.
type Watcher struct {
	cfg Config

	mu      sync.Mutex
	titles  map[string]string      // teamChannelTitles
	reading map[string]*postReader // indexTeamMentionClues's inFlight
	client  clientState            // G226: TeamClient's state and lastError
	busy    sync.WaitGroup
}

// postReader is one post's reading: the newest delivery while it runs
// is read after it.
type postReader struct {
	next    *jsonx.Object
	updated bool
}

// New returns a watcher.
func New(cfg Config) *Watcher {
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if cfg.Retry == 0 {
		cfg.Retry = 5 * time.Second
	}
	if cfg.Wake == nil {
		cfg.Wake = func(string) {}
	}
	if cfg.Broadcast == nil {
		cfg.Broadcast = func(context.Context, string, any) {}
	}
	// sync() at launch: connect() reads "connecting" before the dial.
	return &Watcher{cfg: cfg, titles: map[string]string{}, reading: map[string]*postReader{}, client: clientState{state: "connecting"}}
}

// readLimit bounds one frame (a post's parts may carry inline files).
const readLimit = 64 << 20

// Run holds the socket until ctx ends, the membership is gone or the
// host revokes it (close 4001).
func (w *Watcher) Run(ctx context.Context) {
	for ctx.Err() == nil {
		db := w.cfg.DB()
		if db == nil {
			w.noteGone()
			return
		}
		m, err := Read(ctx, db)
		if err != nil || m == nil {
			w.noteGone()
			return
		}
		if w.session(ctx, m) {
			w.cfg.Logf("[Team] membership revoked")
			return
		}
		t := time.NewTimer(w.cfg.Retry)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// wsURL is the socket's address (hostUrl.replace(/^http/, 'ws')).
func wsURL(m *Membership) string {
	base := m.HostURL
	if strings.HasPrefix(base, "http") {
		base = "ws" + base[len("http"):]
	}
	return base + "/ws/team?token=" + encodeURIComponent(m.Token)
}

func encodeURIComponent(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// session is one connection; revoked reports close 4001.
func (w *Watcher) session(ctx context.Context, m *Membership) (revoked bool) {
	w.noteConnecting()
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	conn, resp, err := websocket.Dial(dctx, wsURL(m), &websocket.DialOptions{HTTPClient: w.cfg.HTTP(m.HostURL), CompressionMode: websocket.CompressionDisabled})
	cancel()
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			w.cfg.Logf("[Team] token rejected by host (revoked?)")
		}
		if ctx.Err() == nil {
			w.dialFailed(resp, err, m.HostURL)
		}
		return false
	}
	defer conn.CloseNow()
	conn.SetReadLimit(readLimit)
	w.noteOpen()
	go w.catchUp(ctx, m)
	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				_ = conn.Close(websocket.StatusNormalClosure, "leaving")
				return false
			}
			code := websocket.CloseStatus(err)
			switch {
			case code == 4001:
				w.noteError("Membership revoked")
			case code == -1 && socketGone(err):
				// G291: the socket ended or failed under an open ws (ws's
				// socketOnError emits no error event): close 1006 alone.
				w.noteClosed()
			case code == -1:
				// No close frame: ws emitted an error event first (a frame
				// it could not read), whose message is its own.
				w.noteTransient("", false)
			default:
				w.noteClosed()
			}
			return code == 4001
		}
		w.Handle(ctx, raw)
	}
}

// Handle is one host frame (client.ts on 'message', then
// onTeamMemberEvent).
func (w *Watcher) Handle(ctx context.Context, raw []byte) {
	v, err := jsonx.Parse(raw)
	if err != nil {
		return
	}
	f, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	typ, _ := f.Val("type").(string)
	data, _ := jsonx.AsObject(f.Val("data"))
	db := w.cfg.DB()
	if db == nil {
		return
	}
	switch typ {
	case "team_channels_changed":
		if data == nil || w.cfg.ReadClues == nil {
			return
		}
		if chans, ok := data.Val("channels").([]any); ok {
			w.noteChannels(chans)
		}
	case "team_hello", "team_members_changed":
		if data == nil {
			return
		}
		if name, ok := data.Val("teamName").(string); ok && name != "" {
			if _, err := db.ExecContext(ctx, `UPDATE team_membership SET team_name = ? WHERE id = 1 AND team_name <> ?`, name, name); err != nil {
				w.cfg.Logf("[Team] team name not kept: %v", err)
			}
		}
	case "message_deleted":
		if data == nil {
			return
		}
		if id, ok := data.Val("id").(string); ok && id != "" {
			if err := Forget(ctx, db, id); err != nil {
				w.cfg.Logf("[Team] mention clue indexing failed: %v", err)
				return
			}
			w.cfg.Broadcast(ctx, "time_clues_changed", cluesChanged(id))
		}
	case "message_added", "message_updated":
		if data == nil {
			return
		}
		id, _ := data.Val("id").(string)
		thread, _ := data.Val("threadId").(string)
		if id == "" || thread == "" {
			return
		}
		m, err := Read(ctx, db)
		if err != nil || m == nil {
			return
		}
		if w.cfg.ReadClues != nil {
			w.enqueue(ctx, data, typ == "message_updated")
			return
		}
		changed, err := w.post(ctx, db, data, m)
		if err != nil {
			w.cfg.Logf("[Team] mention clue indexing failed: %v", err)
			return
		}
		if changed || typ == "message_updated" {
			w.cfg.Broadcast(ctx, "time_clues_changed", cluesChanged(id))
		}
	}
}

func cluesChanged(id string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("team", true)
	o.Set("id", id)
	return o
}

// post is one delivered post: an unread one addressed to me wakes Node;
// one that is not drops what an earlier version left.
func (w *Watcher) post(ctx context.Context, db *sql.DB, p *jsonx.Object, m *Membership) (changed bool, err error) {
	id, _ := p.Val("id").(string)
	if Addressed(p, m.Name) {
		cur, err := Current(ctx, db, p, m.Name)
		if err != nil {
			return false, err
		}
		if !cur {
			w.cfg.Wake("team post addressed to me")
		}
		return false, nil
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM team_time_clues WHERE message_id=?) + (SELECT COUNT(*) FROM time_clue_index_state WHERE message_id=?)`, id, stateKey(id)).Scan(&n); err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	return true, Forget(ctx, db, id)
}

// catchUp is catchUpTeamMentionClues's question: did a post address me
// while nothing listened?
func (w *Watcher) catchUp(ctx context.Context, m *Membership) {
	if m.Name == "" {
		return
	}
	if w.cfg.ReadClues != nil {
		w.catchUpRead(ctx, m)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.HostURL+"/api/team/search?q="+encodeURIComponent("@"+m.Name), nil)
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+m.Token)
	res, err := w.cfg.HTTP(m.HostURL).Do(req)
	if err != nil {
		w.cfg.Logf("[Team] mention clue catch-up failed: %v", err)
		return
	}
	defer res.Body.Close()
	w.noteStatus(res.StatusCode) // request()'s 401
	body, err := io.ReadAll(io.LimitReader(res.Body, readLimit))
	if err != nil || res.StatusCode < 200 || res.StatusCode > 299 {
		w.cfg.Logf("[Team] mention clue catch-up failed: host returned %d", res.StatusCode)
		return
	}
	var out struct {
		Results []json.RawMessage `json:"results"`
	}
	if json.Unmarshal(body, &out) != nil {
		return
	}
	db := w.cfg.DB()
	if db == nil {
		return
	}
	for _, r := range out.Results {
		v, err := jsonx.Parse(r)
		if err != nil {
			continue
		}
		p, ok := jsonx.AsObject(v)
		if !ok || !Addressed(p, m.Name) {
			continue
		}
		if cur, err := Current(ctx, db, p, m.Name); err == nil && !cur {
			w.cfg.Wake("team post addressed to me (catch-up)")
			return
		}
	}
}

// ---- teamTimeClues.ts ----------------------------------------------------

func stateKey(id string) string { return "team:" + id }

// textOf is the post's text parts, joined.
func textOf(parts any) string {
	arr, ok := parts.([]any)
	if !ok {
		return ""
	}
	var out []string
	for _, p := range arr {
		o, ok := jsonx.AsObject(p)
		if !ok || o.Val("type") != "text" {
			continue
		}
		if s, ok := o.Val("text").(string); ok {
			out = append(out, s)
		}
	}
	return strings.Join(out, "\n")
}

func timeZoneOf(p *jsonx.Object) any {
	meta, ok := jsonx.AsObject(p.Val("metadata"))
	if !ok {
		return nil
	}
	if s, ok := meta.Val("sentAtTimeZone").(string); ok {
		return s
	}
	return nil
}

// Addressed is readTeamPostClues's test: a person's post naming me.
func Addressed(p *jsonx.Object, me string) bool {
	return p.Val("role") == "user" && me != "" && MentionsName(textOf(p.Val("parts")), me)
}

// SourceHash is teamTimeClues.ts sourceHash.
func SourceHash(p *jsonx.Object, me string) string {
	var meV any
	if me != "" {
		meV = me
	}
	b := jsonx.Marshal([]any{textOf(p.Val("parts")), p.Val("timestamp"), timeZoneOf(p), p.Val("role"), meV})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Current reports this version of the post read before (by the model or
// the grammar: Node upgrades a grammar reading on its next catch-up).
func Current(ctx context.Context, db *sql.DB, p *jsonx.Object, me string) (bool, error) {
	id, _ := p.Val("id").(string)
	var hash string
	switch err := db.QueryRowContext(ctx, `SELECT source_hash FROM time_clue_index_state WHERE message_id=?`, stateKey(id)).Scan(&hash); {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, err
	}
	return hash == SourceHash(p, me), nil
}

// Forget is forgetTeamMessageClues.
func Forget(ctx context.Context, db *sql.DB, id string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []struct {
		sql string
		arg string
	}{
		{`DELETE FROM time_clue_seen WHERE clue_id IN (SELECT id FROM team_time_clues WHERE message_id=?)`, id},
		{`DELETE FROM team_time_clues WHERE message_id=?`, id},
		{`DELETE FROM time_clue_index_state WHERE message_id=?`, stateKey(id)},
	} {
		if _, err := tx.ExecContext(ctx, q.sql, q.arg); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---- shared/lib/teamMentions.ts ------------------------------------------

func wordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r)
}

func jsTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF })
}

// MentionsName is mentionsName: the whole name at an `@`, case-
// insensitively, not followed by more of a word (CJK names excepted).
func MentionsName(text, name string) bool {
	target := jsTrim(name)
	if target == "" || text == "" {
		return false
	}
	re, err := regexp.Compile(`^(?i:` + regexp.QuoteMeta(target) + `)`)
	if err != nil {
		return false
	}
	last, _ := utf8.DecodeLastRuneInString(target)
	cjkTail := last >= 0x3400 && last <= 0x9FFF
	for i := 0; i < len(text); i++ {
		if text[i] != '@' {
			continue
		}
		if i > 0 {
			if r, _ := utf8.DecodeLastRuneInString(text[:i]); wordRune(r) {
				continue
			}
		}
		loc := re.FindStringIndex(text[i+1:])
		if loc == nil {
			continue
		}
		if cjkTail {
			return true
		}
		rest := text[i+1+loc[1]:]
		if rest == "" {
			return true
		}
		if r, _ := utf8.DecodeRuneInString(rest); !wordRune(r) {
			return true
		}
	}
	return false
}
