package dingtalk

// bridge.go is the channel: settings.dingtalk turns the robot on; each
// chat (a one-to-one chat, or a group that @-mentions the robot) is an
// Alma thread (platform "dingtalk" in channel_mappings); a message starts
// a turn over /ws/threads, or steers the one running; the finished turn's
// answer goes back to the chat as markdown, with the files its text names.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

// Platform is the channel's name in channel_mappings, cron delivery and
// `alma send`.
const Platform = "dingtalk"

const (
	turnMax       = 60 * time.Minute
	maxReplyChars = 30000
)

// Config wires the channel.
type Config struct {
	DB       func() *sql.DB
	Settings func(context.Context) (*jsonx.Object, error) // the stored settings
	DataDir  string
	WSURL    func() string       // ws://127.0.0.1:<port>/ws/threads
	HTTP     func() *http.Client // to DingTalk (the proxy settings' client)
	Logf     func(string, ...any)
	Now      func() time.Time
	// APIBase and OAPIBase are DingTalk's hosts ("": the real ones).
	APIBase, OAPIBase string
	// Backoff is the Stream's first wait before dialling again (0: 2 s).
	Backoff time.Duration
}

// Service is the server's DingTalk slot.
type Service struct {
	cfg  Config
	life sync.Mutex // boot / restart / close, one at a time
	mu   sync.Mutex
	b    *bridge
	// blocked are the senders and groups the allowlist turned away lately,
	// latest first: Settings offers each for the list. A restart keeps them.
	blocked []*jsonx.Object
}

// blockedMax is how many turned-away senders and groups Settings is shown.
const blockedMax = 10

// noteBlocked keeps the latest turned-away sender or group first, once each.
func (s *Service) noteBlocked(kind, id, preview string, at int64) {
	if id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := []*jsonx.Object{obj("kind", kind, "id", id, "preview", preview, "at", float64(at))}
	for _, b := range s.blocked {
		if b.Val("kind") == kind && b.Val("id") == id {
			continue
		}
		next = append(next, b)
	}
	if len(next) > blockedMax {
		next = next[:blockedMax]
	}
	s.blocked = next
}

func (s *Service) blockedList() []any {
	if s == nil {
		return []any{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]any, 0, len(s.blocked))
	for _, b := range s.blocked {
		out = append(out, b)
	}
	return out
}

// New makes the service; nothing starts before Boot.
func New(cfg Config) *Service {
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if cfg.HTTP == nil {
		cfg.HTTP = func() *http.Client { return http.DefaultClient }
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg}
}

// Settings is settings.dingtalk.
type Settings struct {
	Enabled      bool
	ClientID     string
	ClientSecret string
	DefaultModel string
	// AllowlistOnly answers only AllowedUserIDs one-to-one and
	// AllowedChatIDs' groups, as Feishu's allowlistOnly does; off, anyone
	// who can reach the robot.
	AllowlistOnly  bool
	AllowedUserIDs []string // staff ids (or sender ids)
	AllowedChatIDs []string // group conversation ids (cid…)
}

// ReadSettings reads settings.dingtalk.
func ReadSettings(st *jsonx.Object) Settings {
	d := sub(st, "dingtalk")
	if d == nil {
		return Settings{}
	}
	s := Settings{
		Enabled:      jsonx.Truthy(d.Val("enabled")),
		ClientID:     strings.TrimSpace(str(d.Val("clientId"))),
		ClientSecret: strings.TrimSpace(str(d.Val("clientSecret"))),
		DefaultModel: strings.TrimSpace(str(d.Val("defaultModel"))),
	}
	s.AllowlistOnly = jsonx.Truthy(d.Val("allowlistOnly"))
	s.AllowedUserIDs = ids(d.Val("allowedUserIds"))
	s.AllowedChatIDs = ids(d.Val("allowedChatIds"))
	return s
}

// ids is an id list: an array, or one string of them.
func ids(v any) []string {
	var out []string
	switch v := v.(type) {
	case []any:
		for _, x := range v {
			if u := strings.TrimSpace(str(x)); u != "" {
				out = append(out, u)
			}
		}
	case string:
		out = strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '，' || r == '\n' || r == ' ' })
	}
	return out
}

func sub(o *jsonx.Object, k string) *jsonx.Object {
	if o == nil {
		return nil
	}
	v, _ := jsonx.AsObject(o.Val(k))
	return v
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// Boot starts the robot when settings.dingtalk is enabled with a Client
// ID and secret.
func (s *Service) Boot() {
	if s == nil {
		return
	}
	s.life.Lock()
	defer s.life.Unlock()
	s.initialize()
}

func (s *Service) settings(ctx context.Context) *jsonx.Object {
	if s.cfg.Settings == nil {
		return jsonx.NewObject()
	}
	o, err := s.cfg.Settings(ctx)
	if err != nil || o == nil {
		return jsonx.NewObject()
	}
	return o
}

func (s *Service) initialize() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	set := ReadSettings(s.settings(ctx))
	cancel()
	if !set.Enabled || set.ClientID == "" || set.ClientSecret == "" {
		return
	}
	b := newBridge(s, set)
	s.mu.Lock()
	s.b = b
	s.mu.Unlock()
	go b.start()
}

// SettingsWritten restarts the robot when the dingtalk section changed.
func (s *Service) SettingsWritten(previous, current *jsonx.Object) {
	if s == nil || current == nil {
		return
	}
	var prev any
	if previous != nil {
		prev = previous.Val("dingtalk")
	}
	if jsonx.MarshalString(prev) != jsonx.MarshalString(current.Val("dingtalk")) {
		s.Restart()
	}
}

// Restart stops the robot and starts it again from the settings.
func (s *Service) Restart() {
	if s == nil {
		return
	}
	go func() {
		s.life.Lock()
		defer s.life.Unlock()
		s.stopBridge()
		s.initialize()
	}()
}

// Close stops the robot (server shutdown).
func (s *Service) Close() {
	if s == nil {
		return
	}
	s.stopBridge()
}

func (s *Service) stopBridge() {
	s.mu.Lock()
	b := s.b
	s.b = nil
	s.mu.Unlock()
	if b != nil {
		b.stop()
	}
}

// Status is GET /api/dingtalk/status.
func (s *Service) Status() *jsonx.Object {
	var b *bridge
	if s != nil {
		s.mu.Lock()
		b = s.b
		s.mu.Unlock()
	}
	var st *jsonx.Object
	if b == nil {
		st = obj("running", false, "connected", false, "startedAt", nil, "lastEventTime", nil, "lastError", nil)
	} else {
		st = b.status()
	}
	st.Set("blocked", s.blockedList())
	return st
}

// api is a client for the settings given (a test of credentials not yet
// saved) or the running robot's.
func (s *Service) api(clientID, secret string) *API {
	return &API{ClientID: clientID, ClientSecret: secret, HTTP: s.cfg.HTTP(), APIBase: s.cfg.APIBase, OAPIBase: s.cfg.OAPIBase, Now: s.cfg.Now}
}

// Test proves a Client ID and secret: the gateway hands out an endpoint
// only to a robot whose Stream mode is set up.
func (s *Service) Test(ctx context.Context, clientID, secret string) error {
	if strings.TrimSpace(clientID) == "" || strings.TrimSpace(secret) == "" {
		return errors.New("Client ID and Client Secret are required")
	}
	st := &Stream{API: s.api(strings.TrimSpace(clientID), strings.TrimSpace(secret))}
	_, err := st.Open(ctx)
	return err
}

// Running is the robot's client, nil when it is off.
func (s *Service) Running() *API {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.b == nil {
		return nil
	}
	return s.b.api
}

// TargetFor is where a message to chatID goes: the chat's latest message
// gave its kind (and a session webhook); else a group's id starts "cid".
func (s *Service) TargetFor(chatID string) Target {
	s.mu.Lock()
	b := s.b
	s.mu.Unlock()
	if b != nil {
		b.mu.Lock()
		t, ok := b.targets[chatID]
		b.mu.Unlock()
		if ok {
			return t
		}
	}
	if strings.HasPrefix(chatID, "cid") {
		return Target{ConversationID: chatID}
	}
	return Target{UserID: chatID}
}

type turn struct {
	threadID, chatID string
	startedAt        time.Time
}

// bridge is one running robot.
type bridge struct {
	s      *Service
	set    Settings
	api    *API
	ctx    context.Context
	cancel context.CancelFunc
	inbox  chan *Message

	mu        sync.Mutex
	running   bool
	connected bool
	startedAt int64 // ms, 0: null
	lastEvent int64
	lastError string
	pending   map[string]*turn
	delivered map[string]string
	targets   map[string]Target // by chat id
	seen      map[string]bool   // message ids (the gateway may send one again)
	seenOrder []string

	wsMu   sync.Mutex
	wsOpen bool
	wsOut  chan []byte
}

func newBridge(s *Service, set Settings) *bridge {
	ctx, cancel := context.WithCancel(context.Background())
	return &bridge{
		s: s, set: set, api: s.api(set.ClientID, set.ClientSecret),
		ctx: ctx, cancel: cancel, inbox: make(chan *Message, 64),
		pending: map[string]*turn{}, delivered: map[string]string{},
		targets: map[string]Target{}, seen: map[string]bool{},
		wsOut: make(chan []byte, 64),
	}
}

func (b *bridge) logf(format string, args ...any) { b.s.cfg.Logf("[DingTalk] "+format, args...) }

func (b *bridge) nowMS() int64 { return b.s.cfg.Now().UnixMilli() }

func (b *bridge) status() *jsonx.Object {
	b.mu.Lock()
	defer b.mu.Unlock()
	ms := func(v int64) any {
		if v == 0 {
			return nil
		}
		return float64(v)
	}
	var le any
	if b.lastError != "" {
		le = b.lastError
	}
	return obj("running", b.running, "connected", b.running && b.connected, "startedAt", ms(b.startedAt), "lastEventTime", ms(b.lastEvent), "lastError", le)
}

func (b *bridge) start() {
	b.mu.Lock()
	if b.ctx.Err() != nil {
		b.mu.Unlock()
		return
	}
	b.running = true
	b.startedAt = b.nowMS()
	b.mu.Unlock()
	st := &Stream{
		API:     b.api,
		Backoff: b.s.cfg.Backoff,
		OnMessage: func(m *Message) {
			select {
			case b.inbox <- m:
			case <-b.ctx.Done():
			}
		},
		OnState: func(err error) {
			b.mu.Lock()
			b.connected = err == nil
			if err != nil {
				b.lastError = err.Error()
			} else {
				b.lastError = ""
			}
			b.mu.Unlock()
			if err != nil {
				b.logf("stream down: %v", err)
			} else {
				b.logf("connected")
			}
		},
	}
	go b.wsLoop()
	go b.inboxLoop()
	st.Run(b.ctx)
}

func (b *bridge) stop() {
	b.mu.Lock()
	b.running = false
	b.connected = false
	b.pending = map[string]*turn{}
	b.mu.Unlock()
	b.cancel()
}

func (b *bridge) inboxLoop() {
	for {
		select {
		case <-b.ctx.Done():
			return
		case m := <-b.inbox:
			if err := b.handle(m); err != nil && b.ctx.Err() == nil {
				b.logf("message failed: %v", err)
				b.reply(m.Target(), "⚠️ "+err.Error())
			}
		}
	}
}

// firstSeen says whether a message id is new (the last 500 are kept).
func (b *bridge) firstSeen(id string) bool {
	if id == "" {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.seen[id] {
		return false
	}
	b.seen[id] = true
	b.seenOrder = append(b.seenOrder, id)
	if len(b.seenOrder) > 500 {
		delete(b.seen, b.seenOrder[0])
		b.seenOrder = b.seenOrder[1:]
	}
	return true
}

func (b *bridge) allowed(m *Message) bool {
	if !b.set.AllowlistOnly {
		return true
	}
	if m.IsGroup() {
		return slices.Contains(b.set.AllowedChatIDs, m.ConversationID)
	}
	for _, u := range b.set.AllowedUserIDs {
		if u == m.SenderStaffID || u == m.SenderID {
			return true
		}
	}
	return false
}

// idField names the id the allowlist checked: allowedChatIds for a group,
// allowedUserIds for a user.
func idField(kind string, m *Message) string {
	if kind == "group" {
		return "chatId"
	}
	if m.SenderStaffID != "" {
		return "staffId"
	}
	return "senderId"
}

const helpText = "/new — start a new conversation (新对话)\n/help — this help"

// handle is one robot message: a command, or a turn.
func (b *bridge) handle(m *Message) error {
	if !b.firstSeen(m.MsgID) {
		return nil
	}
	b.mu.Lock()
	b.lastEvent = b.nowMS()
	b.mu.Unlock()
	if !b.allowed(m) {
		kind, id := "user", m.UserID()
		if m.IsGroup() {
			kind, id = "group", m.ConversationID
		}
		// Say who, so the right id can go on the list (Discord: Jason): a
		// group by its chat id, a user by staff id or, from another
		// organisation, the "$:LWCP_v1:" sender id.
		b.logf("ignored a message from %s %q (%s %s) not on the allowlist", kind, m.SenderNick, idField(kind, m), id)
		preview := "[" + m.MsgType + "]"
		if text, _ := m.Body(); text != "" {
			preview = text
		}
		if m.SenderNick != "" && kind == "user" {
			preview = m.SenderNick + ": " + preview
		} else if m.ConversationName != "" && kind == "group" {
			preview = m.ConversationName + ": " + preview
		}
		b.s.noteBlocked(kind, id, cut16(preview, 60), b.nowMS())
		return nil
	}
	chatID := m.ChatID()
	if chatID == "" {
		return nil
	}
	target := m.Target()
	b.mu.Lock()
	b.targets[chatID] = target
	b.mu.Unlock()
	text, atts := m.Body()
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "/new", "/reset", "/clear":
		if err := b.endMapping(chatID); err != nil {
			return err
		}
		b.reply(target, "✅ New conversation started (已开始新对话)")
		return nil
	case "/help", "/start":
		b.reply(target, helpText)
		return nil
	}
	var images []string
	var notes []string
	for i, a := range atts {
		if a.DownloadCode == "" {
			continue
		}
		name := a.FileName
		if name == "" {
			name = fmt.Sprintf("%s-%d", a.Kind, i+1)
		}
		dir := filepath.Join(b.s.cfg.DataDir, "dingtalk-media", safeName(m.MsgID))
		ctx, cancel := context.WithTimeout(b.ctx, 2*time.Minute)
		p, err := b.api.Download(ctx, a.DownloadCode, dir, name)
		cancel()
		if err != nil {
			b.logf("download failed: %v", err)
			notes = append(notes, "[The user sent a "+a.Kind+" that could not be downloaded]")
			continue
		}
		if a.Kind == "picture" {
			images = append(images, p)
		} else {
			notes = append(notes, "[The user sent a "+a.Kind+": "+p+"]")
		}
	}
	if len(notes) > 0 {
		text = strings.TrimSpace(text + "\n\n" + strings.Join(notes, "\n"))
	}
	if text == "" && len(images) == 0 {
		if m.MsgType == "audio" {
			b.reply(target, "⚠️ DingTalk gave no transcript for this voice message (语音未识别)")
		}
		return nil
	}
	if text == "" {
		text = "[image]"
	}
	if m.IsGroup() && m.SenderNick != "" {
		text = m.SenderNick + ": " + text
	}
	return b.dispatch(m, chatID, text, images)
}

var unsafeName = lazyre.New(`[^0-9A-Za-z._-]+`)

func safeName(s string) string {
	s = unsafeName.ReplaceAllString(s, "_")
	if s == "" || s == "." || s == ".." {
		return "msg"
	}
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}

// ── Alma side ──

var errNoDB = errors.New("database not open")

func (b *bridge) db() (*sql.DB, error) {
	if b.s.cfg.DB == nil {
		return nil, errNoDB
	}
	if db := b.s.cfg.DB(); db != nil {
		return db, nil
	}
	return nil, errNoDB
}

func (b *bridge) opCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(b.ctx, 10*time.Second)
}

func randomUUID() string {
	var u [16]byte
	_, _ = rand.Read(u[:])
	u[6] = u[6]&0x0f | 0x40
	u[8] = u[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}

func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

// or is a || b || ….
func or(vs ...any) any {
	for _, v := range vs {
		if jsonx.Truthy(v) {
			return v
		}
	}
	return vs[len(vs)-1]
}

// mapping is the chat's thread, made (with its mapping) when it has none.
func (b *bridge) mapping(chatID, title string, model, workspaceID any) (string, error) {
	db, err := b.db()
	if err != nil {
		return "", err
	}
	ctx, cancel := b.opCtx()
	defer cancel()
	var threadID string
	err = db.QueryRowContext(ctx, `SELECT thread_id FROM channel_mappings WHERE platform = ? AND external_chat_id = ? AND is_active = 1 ORDER BY updated_at DESC LIMIT 1`, Platform, chatID).Scan(&threadID)
	if err == nil {
		return threadID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	threadID, err = chanops.CreateThread(ctx, db, title, model, workspaceID, nil)
	if err != nil {
		return "", err
	}
	now := b.s.cfg.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	if _, err := db.ExecContext(ctx, `INSERT INTO channel_mappings (id, platform, external_chat_id, external_user_id, thread_id, is_active, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 1, ?, ?)`,
		randomUUID(), Platform, chatID, chatID, threadID, now, now); err != nil {
		return "", err
	}
	return threadID, nil
}

// endMapping is /new: the chat's next message starts a new thread.
func (b *bridge) endMapping(chatID string) error {
	db, err := b.db()
	if err != nil {
		return err
	}
	ctx, cancel := b.opCtx()
	defer cancel()
	now := b.s.cfg.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	_, err = db.ExecContext(ctx, `UPDATE channel_mappings SET is_active = 0, updated_at = ? WHERE platform = ? AND external_chat_id = ? AND is_active = 1`, now, Platform, chatID)
	return err
}

func (b *bridge) threadModel(threadID string) any {
	db, err := b.db()
	if err != nil {
		return nil
	}
	ctx, cancel := b.opCtx()
	defer cancel()
	var m sql.NullString
	if db.QueryRowContext(ctx, `SELECT model FROM chat_threads WHERE id = ?`, threadID).Scan(&m) != nil || !m.Valid {
		return nil
	}
	return m.String
}

// dispatch starts a turn on the chat's thread, or steers the running one.
func (b *bridge) dispatch(m *Message, chatID, text string, images []string) error {
	ctx, cancel := b.opCtx()
	st := b.s.settings(ctx)
	cancel()
	var own any
	if b.set.DefaultModel != "" {
		own = b.set.DefaultModel
	}
	defaultModel := or(own, sub(st, "chat").Val("defaultModel"))
	var workspaceID any
	if db, err := b.db(); err == nil {
		ctx, cancel := b.opCtx()
		if id, err := chanops.Workspace(ctx, db, st, b.s.cfg.DataDir, Platform, chatID); err == nil && id != "" {
			workspaceID = id
		}
		cancel()
	}
	name := m.ConversationName
	if !m.IsGroup() || name == "" {
		name = m.SenderNick
	}
	if name == "" {
		name = "Chat"
	}
	threadID, err := b.mapping(chatID, "DingTalk · "+name, defaultModel, workspaceID)
	if err != nil {
		return err
	}
	model := or(own, b.threadModel(threadID), defaultModel)
	if !jsonx.Truthy(model) {
		b.reply(m.Target(), "⚠️ No model configured. Please set a default model in Alma settings.")
		return nil
	}
	if !b.wsIsOpen() {
		b.waitForSocket()
	}
	if !b.wsIsOpen() {
		return errors.New("Alma connection not available")
	}
	parts := []any{obj("type", "text", "text", text)}
	for _, p := range images {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		mime := http.DetectContentType(data)
		if !strings.HasPrefix(mime, "image/") {
			mime = "image/png"
		}
		parts = append(parts, obj("type", "file", "url", "data:"+mime+";base64,"+base64.StdEncoding.EncodeToString(data), "mediaType", mime))
	}
	userMessage := obj("role", "user", "parts", parts)
	b.mu.Lock()
	if b.pending[threadID] != nil {
		b.mu.Unlock()
		return b.wsSend("steer_generation", obj("threadId", threadID, "model", model, "userMessage", userMessage, "source", Platform))
	}
	b.pending[threadID] = &turn{threadID: threadID, chatID: chatID, startedAt: b.s.cfg.Now()}
	b.mu.Unlock()
	return b.wsSend("generate_response", obj("threadId", threadID, "model", model, "userMessage", userMessage, "ephemeralContext", Ephemeral(chatID, m.IsGroup(), m.ConversationName), "source", Platform))
}

// Ephemeral is the turn's note on where the message came from.
func Ephemeral(chatID string, group bool, groupName string) string {
	e := "[System: The user is chatting via DingTalk (钉钉), chatId: " + chatID
	if group {
		e += ", a group chat"
		if groupName != "" {
			e += ` named "` + groupName + `"`
		}
		e += "; each message starts with who said it, and you only see the messages that @-mention you"
	} else {
		e += ", a one-to-one chat"
	}
	return e + ". DingTalk is just the communication channel; you live on the user's computer with full access to it." +
		" Your text reply is sent back to this chat automatically as DingTalk Markdown (headings, bold, lists, links and code work; tables do not) — do not send it yourself." +
		" Any absolute path of an existing image or document in your reply is sent as an attachment." +
		" To send something to this chat at another time, use `alma send text --platform dingtalk --chat " + chatID + " \"<text>\"` or `alma send photo|file --chat " + chatID + " <path>`." +
		" Keep replies concise — this is chat. ALWAYS reply in the language the user writes in.]"
}

func (b *bridge) waitForSocket() {
	deadline := time.Now().Add(10 * time.Second)
	for !b.wsIsOpen() && time.Now().Before(deadline) && b.ctx.Err() == nil {
		select {
		case <-b.ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// --- /ws/threads ---

var errWSClosed = errors.New("WebSocket is not open")

func (b *bridge) wsIsOpen() bool {
	b.wsMu.Lock()
	defer b.wsMu.Unlock()
	return b.wsOpen
}

func (b *bridge) wsSend(typ string, data *jsonx.Object) error {
	raw := jsonx.Marshal(obj("type", typ, "data", data))
	b.wsMu.Lock()
	defer b.wsMu.Unlock()
	if !b.wsOpen {
		return errWSClosed
	}
	select {
	case b.wsOut <- raw:
		return nil
	default:
		return errors.New("WebSocket send queue full")
	}
}

// wsLoop keeps /ws/threads open: again after 1 s, doubling to 30 s; a
// connection that opens resets the delay.
func (b *bridge) wsLoop() {
	attempts := 0
	for b.ctx.Err() == nil {
		if b.wsConnectOnce() {
			attempts = 0
		}
		if b.ctx.Err() != nil {
			return
		}
		delay := min(time.Second<<min(attempts, 5), 30*time.Second)
		attempts++
		select {
		case <-b.ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (b *bridge) wsConnectOnce() bool {
	wsURL := ""
	if b.s.cfg.WSURL != nil {
		wsURL = b.s.cfg.WSURL()
	}
	if wsURL == "" {
		return false
	}
	dctx, dcancel := context.WithTimeout(b.ctx, 10*time.Second)
	conn, _, err := websocket.Dial(dctx, wsURL, nil)
	dcancel()
	if err != nil {
		b.logf("WS error: %v", err)
		return false
	}
	conn.SetReadLimit(64 << 20)
	defer conn.CloseNow()
	b.wsMu.Lock()
	b.wsOpen = true
	for len(b.wsOut) > 0 {
		<-b.wsOut
	}
	b.wsMu.Unlock()
	defer func() {
		b.wsMu.Lock()
		b.wsOpen = false
		b.wsMu.Unlock()
	}()
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-b.ctx.Done():
				return
			case <-done:
				return
			case raw := <-b.wsOut:
				wctx, cancel := context.WithTimeout(b.ctx, 30*time.Second)
				err := conn.Write(wctx, websocket.MessageText, raw)
				cancel()
				if err != nil {
					conn.CloseNow()
					return
				}
			}
		}
	}()
	for {
		_, data, err := conn.Read(b.ctx)
		if err != nil {
			return true
		}
		v, err := jsonx.Parse(data)
		if err != nil {
			continue
		}
		m, _ := jsonx.AsObject(v)
		b.handleWS(m)
	}
}

func (b *bridge) handleWS(m *jsonx.Object) {
	if m == nil {
		return
	}
	data := sub(m, "data")
	threadID, _ := data.Val("threadId").(string)
	if threadID == "" {
		return
	}
	switch m.Val("type") {
	case "generation_completed":
		id, _ := data.Val("assistantMessageId").(string)
		go b.complete(threadID, id)
	case "generation_error":
		e := data.Val("error")
		msg := "Unknown error"
		if jsonx.Truthy(e) {
			msg = jsonx.ToString(e)
		}
		go b.fail(threadID, msg)
	case "generation_stopped":
		b.mu.Lock()
		delete(b.pending, threadID)
		b.mu.Unlock()
	}
	b.expireStale()
}

func (b *bridge) expireStale() {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.s.cfg.Now()
	for id, t := range b.pending {
		if now.Sub(t.startedAt) > turnMax {
			delete(b.pending, id)
		}
	}
}

func (b *bridge) take(threadID string) *turn {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.pending[threadID]
	delete(b.pending, threadID)
	return t
}

func (b *bridge) targetOf(chatID string) Target {
	b.mu.Lock()
	t, ok := b.targets[chatID]
	b.mu.Unlock()
	if ok {
		return t
	}
	return b.s.TargetFor(chatID)
}

// complete sends the turn's answer to its chat.
func (b *bridge) complete(threadID, assistantMessageID string) {
	t := b.take(threadID)
	if t == nil {
		return
	}
	db, err := b.db()
	if err != nil {
		return
	}
	rows, err := threadshttp.ThreadMessages(db, threadID)
	if err != nil {
		b.logf("complete failed: %v", err)
		return
	}
	var answerID string
	var answer *jsonx.Object
	for i := len(rows) - 1; i >= 0; i-- {
		ro, _ := jsonx.AsObject(rows[i])
		if ro == nil || jsonx.Truthy(ro.Val("parentToolCallId")) {
			continue
		}
		msg := ro.Val("message")
		if s, ok := msg.(string); ok {
			v, err := jsonx.Parse([]byte(s))
			if err != nil {
				continue
			}
			msg = v
		}
		mo, _ := jsonx.AsObject(msg)
		id := jsonx.ToString(ro.Val("id"))
		if mo == nil || mo.Val("role") != "assistant" {
			continue
		}
		if assistantMessageID == "" || id == assistantMessageID {
			answerID, answer = id, mo
			break
		}
		if answer == nil {
			answerID, answer = id, mo // the last one, unless the named one turns up
		}
	}
	if answer == nil {
		return
	}
	b.mu.Lock()
	if b.delivered[threadID] == answerID {
		b.mu.Unlock()
		return
	}
	b.delivered[threadID] = answerID
	b.mu.Unlock()
	parts, _ := answer.Val("parts").([]any)
	text, files := SplitFiles(AnswerText(parts))
	if cut := cut16(text, maxReplyChars); cut != text {
		text = cut + "\n…"
	}
	target := b.targetOf(t.chatID)
	if text != "" {
		b.reply(target, text)
	}
	for _, f := range files {
		ctx, cancel := context.WithTimeout(b.ctx, 2*time.Minute)
		var err error
		if isImage(f) {
			err = b.api.SendImage(ctx, target, f)
		} else {
			err = b.api.SendFile(ctx, target, f)
		}
		cancel()
		if err != nil {
			b.logf("file send failed: %v", err)
		}
	}
}

// fail sends the turn's error to its chat.
func (b *bridge) fail(threadID, msg string) {
	t := b.take(threadID)
	if t == nil {
		return
	}
	b.reply(b.targetOf(t.chatID), "⚠️ "+msg)
}

func (b *bridge) reply(t Target, text string) {
	ctx, cancel := context.WithTimeout(b.ctx, time.Minute)
	defer cancel()
	if err := b.api.SendMarkdown(ctx, t, "", text); err != nil {
		b.mu.Lock()
		b.lastError = err.Error()
		b.mu.Unlock()
		b.logf("send failed: %v", err)
	}
}

var reSpaces = lazyre.New(`\s+`)

// AnswerText is a turn's answer: its text parts, and an AttemptCompletion
// result the text does not already hold.
func AnswerText(parts []any) string {
	var texts []string
	completion := ""
	for _, p := range parts {
		o, _ := jsonx.AsObject(p)
		if o == nil {
			continue
		}
		if jsonx.Truthy(o.Val("parentToolCallId")) {
			continue
		}
		typ := o.Val("type")
		if t, ok := o.Val("text").(string); ok && (typ == "text" || typ == "output_text") {
			texts = append(texts, t)
		}
		if completion == "" && typ == "tool-AttemptCompletion" {
			out, _ := jsonx.AsObject(o.Val("output"))
			if out != nil {
				if r, ok := out.Val("result").(string); ok {
					completion = strings.TrimSpace(r)
				}
			}
		}
	}
	text := strings.TrimSpace(strings.Join(texts, "\n"))
	if completion != "" && !strings.Contains(reSpaces.ReplaceAllString(text, " "), reSpaces.ReplaceAllString(completion, " ")) {
		if text == "" {
			return completion
		}
		return text + "\n" + completion
	}
	return text
}

var (
	filePathRe = lazyre.New("(?i)(?:^|[\\s(（`\"'])((?:/|[a-z]:[\\\\/])[^\\s`\"'<>()（）\\[\\]{}]+\\.(?:jpe?g|png|gif|webp|pdf|zip|csv|xlsx?|docx?|pptx?|txt|md|mp3|mp4|wav|ogg|m4a))")
	imageExt   = lazyre.New(`(?i)\.(?:jpe?g|png|gif|webp)$`)
)

func isImage(p string) bool { return imageExt.MatchString(p) }

// SplitFiles takes out of an answer the absolute paths of files that
// exist (each once), leaving the rest of the text.
func SplitFiles(text string) (string, []string) {
	var files []string
	seen := map[string]bool{}
	for _, m := range filePathRe.FindAllStringSubmatchIndex(text, -1) {
		p := text[m[2]:m[3]]
		if seen[p] {
			continue
		}
		if st, err := os.Stat(p); err != nil || !st.Mode().IsRegular() {
			continue
		}
		seen[p] = true
		files = append(files, p)
	}
	if len(files) == 0 {
		return text, nil
	}
	for _, p := range files {
		text = strings.ReplaceAll(text, "`"+p+"`", "")
		text = strings.ReplaceAll(text, p, "")
	}
	return strings.TrimSpace(text), files
}

// cut16 is s.slice(0, n) in UTF-16 units.
func cut16(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s
	}
	return string(utf16.Decode(u[:n]))
}
