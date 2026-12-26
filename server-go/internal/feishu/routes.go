package feishu

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/chatsend"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "feishu"

// Op posts one op to Node's /__alma_go/feishu.
type Op func(ctx context.Context, body []byte) ([]byte, error)

// Local is the bots when Go runs them (G21a, feishubridge.Service): the
// bridges, their bookkeeping, stop / restart and the status are Go's, and
// none of these reach Node.
type Local interface {
	// Bridge is the brand's bridge: present when there is one, hasBot
	// when it has a bot (lark-cli connected), and the bot's profile.
	Bridge(brand string) (present, hasBot bool, profile []string)
	// Record is op 'done': the sends' bookkeeping, in order.
	Record(brand string, records []any)
	// Stop drops the brand's bridge (disconnect).
	Stop(brand string)
	// Restart is restartFeishuBot (a connect flow finished).
	Restart(brand string)
	// Status is the bridge's getStatus() (nil: no bridge).
	Status(brand string) *jsonx.Object
}

// Service serves the /api/feishu/* routes. GET /api/feishu/status, the
// live bridge's in-memory status, is Go's only when Local is.
type Service struct {
	DB func() *sql.DB
	// Node is the bridge op (nil: every request is Node's).
	Node Op
	// NodeUp reports whether Node is running (no Node, no bridges).
	NodeUp func() bool
	CLI    *CLI
	// Local is set when the bots run in Go (G21a).
	Local Local

	managers map[string]*Manager
}

// New builds the service with one Manager per brand; a finished connect
// flow asks Node to restart that brand's bot.
func New(db func() *sql.DB, node Op, nodeUp func() bool, cli *CLI) *Service {
	s := &Service{DB: db, Node: node, NodeUp: nodeUp, CLI: cli, managers: map[string]*Manager{}}
	if cli.Env == nil {
		cli.Env = s.env
	}
	for _, b := range []string{"feishu", "lark"} {
		b := b
		m := NewManager(b, cli)
		m.OnConnected = func() {
			if s.Local != nil {
				s.Local.Restart(b)
				return
			}
			if _, err := s.op(context.Background(), "connected", b, nil); err != nil {
				log.Printf("[%s] Failed to restart after connect: %v", botTag(b), err)
			}
		}
		s.managers[b] = m
	}
	return s
}

// Manager is the brand's connection manager.
func (s *Service) Manager(brand string) *Manager { return s.managers[brand] }

func botTag(brand string) string {
	if brand == "lark" {
		return "LarkBot"
	}
	return "FeishuBot"
}

// Register adds the routes, in Express's order.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/feishu/connect/state", Group, false, s.state)
	r.Handle(http.MethodPost, "/api/feishu/connect/start", Group, true, s.start)
	r.Handle(http.MethodPost, "/api/feishu/connect/cancel", Group, true, s.cancel)
	r.Handle(http.MethodPost, "/api/feishu/disconnect", Group, true, s.disconnect)
	r.Handle(http.MethodPost, "/api/feishu/chats/:chatId/send", Group, true, s.send)
	r.Handle(http.MethodPost, "/api/feishu/send-photo", Group, true, func(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
		return s.sendMedia(w, r, raw, over, "--image")
	})
	r.Handle(http.MethodPost, "/api/feishu/send-file", Group, true, func(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
		return s.sendMedia(w, r, raw, over, "--file")
	})
	r.Handle(http.MethodPost, "/api/feishu/messages/:messageId/reaction", Group, true, s.reaction)
	r.Handle(http.MethodGet, "/api/feishu/status", Group, false, s.status)
}

// status is GET /api/feishu/status: the brand's bridge status, Go's when
// the bots are.
func (s *Service) status(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.Local == nil {
		return httpx.ErrDefer
	}
	brand, ok := queryBrand(r)
	if !ok {
		return httpx.ErrDefer
	}
	st := s.Local.Status(brand)
	if st == nil {
		st = jsonx.NewObject()
		st.Set("running", false)
		st.Set("startedAt", nil)
		st.Set("lastEventTime", nil)
		st.Set("logFile", "")
		st.Set("bridgeLogFile", "")
	}
	httpx.JSON(w, r, http.StatusOK, st)
	return nil
}

var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// body is express.json's req.body: {} for an empty request, the object
// for a JSON object; anything else is Node's (ok=false).
func body(r *http.Request, raw []byte, over bool) (*jsonx.Object, bool) {
	if len(raw) == 0 && !over && r.Header.Get("Content-Encoding") == "" {
		return jsonx.NewObject(), true
	}
	o, ok := httpx.JSONBody(r, raw, over)
	if !ok || loneSurrogate.Match(raw) {
		return nil, false
	}
	return o, true
}

// queryBrand is feishuBrandOf(req.query.brand): lark only for a single
// brand=lark. A bracketed brand key (qs's arrays and objects) is Node's.
func queryBrand(r *http.Request) (string, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return "", false
	}
	for k := range q {
		if strings.HasPrefix(k, "brand[") {
			return "", false
		}
	}
	if v := q["brand"]; len(v) == 1 && v[0] == "lark" {
		return "lark", true
	}
	return "feishu", true
}

func bodyBrand(b *jsonx.Object) string {
	if b.Val("brand") == "lark" {
		return "lark"
	}
	return "feishu"
}

func (s *Service) state(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	brand, ok := queryBrand(r)
	if !ok {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, http.StatusOK, s.managers[brand].State())
	return nil
}

func (s *Service) start(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := body(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	st, err := s.managers[bodyBrand(b)].StartConnect()
	if err != nil {
		httpx.Error(w, r, http.StatusInternalServerError, err.Error())
		return nil
	}
	httpx.JSON(w, r, http.StatusOK, st)
	return nil
}

func okTrue(w http.ResponseWriter, r *http.Request) {
	o := jsonx.NewObject()
	o.Set("ok", true)
	httpx.JSON(w, r, http.StatusOK, o)
}

func (s *Service) cancel(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := body(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	s.managers[bodyBrand(b)].Cancel()
	okTrue(w, r)
	return nil
}

func (s *Service) disconnect(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	b, ok := body(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	brand := bodyBrand(b)
	if s.Local != nil {
		s.Local.Stop(brand)
	} else if s.up() {
		// The brand's bridge stops (its event consumer) before the profile goes.
		if _, err := s.op(r.Context(), "stop", brand, nil); err != nil {
			httpx.Error(w, r, http.StatusInternalServerError, err.Error())
			return nil
		}
	}
	s.managers[brand].Disconnect()
	okTrue(w, r)
	return nil
}

func (s *Service) up() bool { return s.Node != nil && (s.NodeUp == nil || s.NodeUp()) }

// op posts {op, brand?, records?} and answers Node's object.
func (s *Service) op(ctx context.Context, name, brand string, records []any) (*jsonx.Object, error) {
	if s.Node == nil {
		return nil, errors.New("no Node bridge")
	}
	o := jsonx.NewObject()
	o.Set("op", name)
	if brand != "" {
		o.Set("brand", brand)
	}
	if records != nil {
		o.Set("records", records)
	}
	data, err := s.Node(ctx, jsonx.Marshal(o))
	if err != nil {
		return nil, err
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return nil, err
	}
	ans, ok := jsonx.AsObject(v)
	if !ok {
		return nil, fmt.Errorf("feishu op %s: not an object", name)
	}
	return ans, nil
}

// env answers findLarkCli's process.resourcesPath and process.cwd().
func (s *Service) env(ctx context.Context) (string, string, error) {
	if !s.up() {
		return "", "", errors.New("Node is not running")
	}
	o, err := s.op(ctx, "env", "", nil)
	if err != nil {
		return "", "", err
	}
	res, _ := o.Val("resourcesPath").(string)
	cwd, _ := o.Val("cwd").(string)
	return res, cwd, nil
}

// bot is one brand's bridge as Node holds it.
type bot struct {
	brand   string
	present bool // the bridge has a bot
	profile []string
}

// bridges answers each brand's bridge (nil: none); ok=false when Node
// could not be asked, and the request is then Node's.
func (s *Service) bridges(ctx context.Context) (map[string]*bot, bool) {
	out := map[string]*bot{}
	if s.Local != nil {
		for _, b := range []string{"feishu", "lark"} {
			if present, hasBot, profile := s.Local.Bridge(b); present {
				out[b] = &bot{brand: b, present: hasBot, profile: profile}
			}
		}
		return out, true
	}
	if !s.up() {
		return out, true
	}
	o, err := s.op(ctx, "bridges", "", nil)
	if err != nil {
		log.Printf("[feishu] bridges op: %v", err)
		return nil, false
	}
	for _, b := range []string{"feishu", "lark"} {
		st, ok := jsonx.AsObject(o.Val(b))
		if !ok {
			continue
		}
		ref := &bot{brand: b, present: st.Val("bot") == true}
		if args, ok := st.Val("profileArgs").([]any); ok {
			for _, a := range args {
				ref.profile = append(ref.profile, jsonx.ToString(a))
			}
		}
		out[b] = ref
	}
	return out, true
}

// resolve is resolveFeishuBridgeForChat (forChat) or the reaction route's
// choice: an explicit brand, else the chat's mapped platform, else feishu
// then lark.
func (s *Service) resolve(ctx context.Context, chatID string, rawBrand any, forChat bool) (*bot, bool) {
	all, ok := s.bridges(ctx)
	if !ok {
		return nil, false
	}
	if rawBrand == "lark" || rawBrand == "feishu" {
		return all[rawBrand.(string)], true
	}
	if forChat && s.DB != nil {
		switch chatsend.Platform(ctx, s.DB(), chatID) {
		case "lark":
			return all["lark"], true
		case "feishu":
			return all["feishu"], true
		}
	}
	if b := all["feishu"]; b != nil {
		return b, true
	}
	return all["lark"], true
}

// maxChunk is MAX_TEXT_CHUNK_CHARS (UTF-16 code units).
const maxChunk = 20000

// splitText is splitTextForSend. ok=false when a cut would split a
// surrogate pair (Node would send each half on its own): Node's turn.
func splitText(text string, lossy bool) ([]string, bool) {
	u := utf16.Encode([]rune(text))
	if len(u) <= maxChunk {
		return []string{text}, true
	}
	var chunks []string
	rest := u
	for len(rest) > maxChunk {
		cut := -1
		for i := maxChunk; i >= 0; i-- {
			if i < len(rest) && rest[i] == '\n' {
				cut = i
				break
			}
		}
		if cut < maxChunk/2 {
			cut = maxChunk
		}
		if !lossy && cut > 0 && utf16.IsSurrogate(rune(rest[cut-1])) && rest[cut-1] < 0xdc00 {
			return nil, false
		}
		chunks = append(chunks, string(utf16.Decode(rest[:cut])))
		rest = rest[cut:]
	}
	if tail := string(utf16.Decode(rest)); jsonx.TrimJS(tail) != "" {
		chunks = append(chunks, tail)
	}
	return chunks, true
}

// sender runs one request's lark-cli commands as the brand's bot and
// keeps the bookkeeping Node replays afterwards.
type sender struct {
	s       *Service
	b       *bot
	records []any
}

func errorf(format string, a ...any) error { return fmt.Errorf(format, a...) }

// RejectedError is LarkApiRejectedError: the API answered and refused
// (ok:false or a non-zero code), so nothing was delivered.
type RejectedError struct{ err error }

func (e *RejectedError) Error() string { return e.err.Error() }

// APIResult is FeishuBot.parseApiResult (G20b: the brain's sends).
func APIResult(res Result, label string) (any, error) { return result(res, label) }

// SplitText is FeishuBot.splitTextForSend (ok=false: a cut would split a
// surrogate pair, and the send is Node's).
func SplitText(text string) ([]string, bool) { return splitText(text, false) }

// SplitTextLossy is splitTextForSend for a send that is Go's whatever the
// text (G21a): a cut through a pair leaves each half as U+FFFD.
func SplitTextLossy(text string) []string {
	chunks, _ := splitText(text, true)
	return chunks
}

// result is parseApiResult: the response's data (or the whole response).
func result(res Result, label string) (any, error) {
	parsed := ParseJSON(res.Stdout)
	if parsed == nil {
		parsed = ParseJSON(res.Stderr)
	}
	if o, ok := jsonx.AsObject(parsed); ok {
		if o.Val("ok") == false {
			return nil, &RejectedError{errorf("lark-cli %s failed: %s", label, jsonx.MarshalString(o.Val("error")))}
		}
		if n, ok := o.Val("code").(float64); ok && n != 0 {
			return nil, &RejectedError{errorf("lark-cli %s API error %s: %s", label, jsonx.ToString(n), jsonx.ToString(o.Val("msg")))}
		}
	}
	if res.Code != 0 {
		return nil, errorf("lark-cli %s exited %d: %s", label, res.Code, sliceUnits(orOutput(res.Stderr, res.Stdout), 0, 300))
	}
	if o, ok := jsonx.AsObject(parsed); ok && o.Has("data") {
		return o.Val("data"), nil
	}
	return parsed, nil
}

func (x *sender) run(args []string, timeout time.Duration, cwd string) (Result, error) {
	return x.s.CLI.Run(context.Background(), append(append([]string{}, x.b.profile...), args...), timeout, cwd, nil)
}

// api is FeishuBot.api: `lark-cli api METHOD PATH --as bot`.
func (x *sender) api(method, path string, params, data *jsonx.Object) (any, error) {
	args := []string{"api", method, path, "--as", "bot"}
	if params != nil {
		args = append(args, "--params", jsonx.MarshalString(params))
	}
	if data != nil {
		args = append(args, "--data", jsonx.MarshalString(data))
	}
	res, err := x.run(args, 60*time.Second, "")
	if err != nil {
		return nil, err
	}
	return result(res, "api "+method+" "+path)
}

func field(v any, k string) any {
	if o, ok := jsonx.AsObject(v); ok {
		return o.Val(k)
	}
	return nil
}

func textContent(text string) string {
	o := jsonx.NewObject()
	o.Set("text", text)
	return jsonx.MarshalString(o)
}

// sendMessage is FeishuBot.sendMessage: each chunk as a text message; the
// id of the last one that answered one. A failure ends it with what was
// sent so far and no bookkeeping.
func (x *sender) sendMessage(chatID, text string, chunks []string) any {
	var sent any
	for _, c := range chunks {
		params := jsonx.NewObject()
		params.Set("receive_id_type", "chat_id")
		data := jsonx.NewObject()
		data.Set("receive_id", chatID)
		data.Set("msg_type", "text")
		data.Set("content", textContent(c))
		d, err := x.api("POST", "/open-apis/im/v1/messages", params, data)
		if err != nil {
			log.Printf("[%s] sendMessage error: %v", botTag(x.b.brand), err)
			return sent
		}
		if id := field(d, "message_id"); jsonx.Truthy(id) {
			sent = id
		}
	}
	rec := jsonx.NewObject()
	rec.Set("kind", "reply")
	rec.Set("chatId", chatID)
	rec.Set("text", text)
	rec.Set("messageId", sent)
	x.records = append(x.records, rec)
	return sent
}

func (x *sender) history(chatID, text string) {
	rec := jsonx.NewObject()
	rec.Set("kind", "history")
	rec.Set("chatId", chatID)
	rec.Set("text", text)
	x.records = append(x.records, rec)
}

// flush hands the bookkeeping to the bot (best effort, as Node's is).
func (x *sender) flush(ctx context.Context) {
	if len(x.records) == 0 {
		return
	}
	if x.s.Local != nil {
		x.s.Local.Record(x.b.brand, x.records)
		return
	}
	if _, err := x.s.op(ctx, "done", x.b.brand, x.records); err != nil {
		log.Printf("[%s] bookkeeping: %v", botTag(x.b.brand), err)
	}
}

func inactive(w http.ResponseWriter, r *http.Request) {
	httpx.Error(w, r, http.StatusBadRequest, "Feishu bot not active")
}

// str reads a body field that must be absent, falsy or a string; ok=false
// for a truthy non-string (Node would hand it on as-is).
func str(b *jsonx.Object, k string) (string, bool) {
	v := b.Val(k)
	if s, ok := v.(string); ok {
		return s, true
	}
	return "", !jsonx.Truthy(v)
}

func (s *Service) send(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	chatID := router.Param(r, "chatId")
	b, ok := body(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	msg, ok := str(b, "message")
	if !ok {
		return httpx.ErrDefer
	}
	if chatID == "" {
		httpx.Error(w, r, http.StatusBadRequest, "Invalid chatId")
		return nil
	}
	if msg == "" {
		httpx.Error(w, r, http.StatusBadRequest, "Message required")
		return nil
	}
	chunks, ok := splitText(msg, false)
	if !ok {
		return httpx.ErrDefer
	}
	ref, ok := s.resolve(r.Context(), chatID, b.Val("brand"), true)
	if !ok {
		return httpx.ErrDefer
	}
	if ref == nil {
		inactive(w, r)
		return nil
	}
	var id any
	if ref.present {
		x := &sender{s: s, b: ref}
		id = x.sendMessage(chatID, msg, chunks)
		x.flush(r.Context())
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	o.Set("messageId", id)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// cleanAbs: path.dirname/basename agree with Go's only for a clean
// absolute path.
func cleanAbs(p string) bool { return filepath.IsAbs(p) && filepath.Clean(p) == p }

// sendMedia is send-photo (--image) and send-file (--file): lark-cli
// uploads the file and sends it in one step, run from the file's
// directory; a caption follows as a text message. A file that fails falls
// back to a text message naming it.
func (s *Service) sendMedia(w http.ResponseWriter, r *http.Request, raw []byte, over bool, flag string) error {
	b, ok := body(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	chatID, ok1 := str(b, "chatId")
	filePath, ok2 := str(b, "filePath")
	caption, ok3 := str(b, "caption")
	if !ok1 || !ok2 || !ok3 {
		return httpx.ErrDefer
	}
	if chatID == "" {
		httpx.Error(w, r, http.StatusBadRequest, "chatId required")
		return nil
	}
	if filePath == "" {
		httpx.Error(w, r, http.StatusBadRequest, "filePath required")
		return nil
	}
	if !cleanAbs(filePath) {
		return httpx.ErrDefer
	}
	name := filepath.Base(filePath)
	var capChunks, fallback []string
	if caption != "" {
		if capChunks, ok = splitText(caption, false); !ok {
			return httpx.ErrDefer
		}
	}
	fallbackText := "📎 " + name
	if caption != "" {
		fallbackText = caption + "\n📎 " + name
	}
	if flag == "--file" {
		if fallback, ok = splitText(fallbackText, false); !ok {
			return httpx.ErrDefer
		}
	}
	ref, ok := s.resolve(r.Context(), chatID, b.Val("brand"), true)
	if !ok {
		return httpx.ErrDefer
	}
	if ref == nil {
		inactive(w, r)
		return nil
	}
	var id any
	if ref.present {
		x := &sender{s: s, b: ref}
		args := []string{"im", "+messages-send", "--chat-id", chatID, flag, name, "--as", "bot"}
		res, err := x.run(args, 120*time.Second, filepath.Dir(filePath))
		var data any
		if err == nil {
			data, err = result(res, "im +messages-send")
		}
		switch {
		case err == nil:
			if caption != "" {
				x.sendMessage(chatID, caption, capChunks)
			}
			label := "[photo]"
			if flag == "--file" {
				label = "[file: " + name + "]"
			}
			if caption != "" {
				label = caption
			}
			x.history(chatID, label)
			if v := field(data, "message_id"); jsonx.Truthy(v) {
				id = v
			}
		case flag == "--file":
			log.Printf("[%s] sendFile error: %v", botTag(ref.brand), err)
			id = x.sendMessage(chatID, fallbackText, fallback)
		default:
			log.Printf("[%s] sendPhoto error: %v", botTag(ref.brand), err)
		}
		x.flush(r.Context())
	}
	o := jsonx.NewObject()
	o.Set("ok", jsonx.Truthy(id))
	o.Set("messageId", id)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func (s *Service) reaction(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	messageID := router.Param(r, "messageId")
	b, ok := body(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	emoji, ok := str(b, "emoji")
	if !ok {
		return httpx.ErrDefer
	}
	if messageID == "" {
		httpx.Error(w, r, http.StatusBadRequest, "Invalid messageId")
		return nil
	}
	if emoji == "" {
		httpx.Error(w, r, http.StatusBadRequest, "emoji required")
		return nil
	}
	ref, ok := s.resolve(r.Context(), "", b.Val("brand"), false)
	if !ok {
		return httpx.ErrDefer
	}
	if ref == nil {
		inactive(w, r)
		return nil
	}
	done := false
	if ref.present {
		x := &sender{s: s, b: ref}
		rt := jsonx.NewObject()
		rt.Set("emoji_type", emoji)
		data := jsonx.NewObject()
		data.Set("reaction_type", rt)
		d, err := x.api("POST", "/open-apis/im/v1/messages/"+messageID+"/reactions", nil, data)
		if err != nil {
			log.Printf("[%s] addReaction error: %v", botTag(ref.brand), err)
		}
		done = err == nil && jsonx.Truthy(field(d, "reaction_id"))
	}
	o := jsonx.NewObject()
	o.Set("ok", done)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}
