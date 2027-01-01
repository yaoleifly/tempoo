// Package cronops answers the Go cron scheduler's ops in Go (G10): what
// Node's goCronOp (electron/server.ts) did for it over /__alma_go/cron —
// the personal agent's run hooks, the run's hidden thread, the finished
// reply's text, a routine's quote and V8's date parse (the live interval
// phases are read from the scheduler: cron-node 'phases'); since G10b also
// a main-session run's prompt (main-prepare), its reply posted into the
// conversation (post; the notification stays Electron's, a reply_notify
// frame) and a Telegram delivery; since G13a a Discord delivery too (its
// REST is Go's, Node keeps discord.js's caches). WeChat deliveries are
// still Node's (the iLink bot lives there). An op whose input Go cannot
// answer as Node would is still sent to Node (handled=false), with a log
// line naming why.
//
// Kill switch: ALMA_NODE_GEN_CRON=1 (or ALMA_NODE_GEN_OWNER=1 /
// ALMA_NODE_GEN_REGISTRY=1) sends every op to Node, as before G10.
package cronops

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

// Enabled reports whether the cron ops are Go's (the kill switch is off).
func Enabled() bool {
	return os.Getenv("ALMA_NODE_GEN_CRON") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" && os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// NodeChannel reports whether a channel's transport stays Node's (G13):
// ALMA_NODE_CHANNEL_<NAME>=1, or ALMA_NODE_GEN_OWNER=1 /
// ALMA_NODE_GEN_REGISTRY=1.
func NodeChannel(name string) bool {
	return os.Getenv("ALMA_NODE_CHANNEL_"+name) == "1" || os.Getenv("ALMA_NODE_GEN_OWNER") == "1" || os.Getenv("ALMA_NODE_GEN_REGISTRY") == "1"
}

// Ops is the Go side of goCronOp.
type Ops struct {
	DB       func() *sql.DB
	DataDir  string
	Settings func(context.Context) (*jsonx.Object, error)
	// Personal runs one personal-node op on the Go personal agent; nil
	// when the personal agent is Node's (then observe goes to Node).
	Personal func(ctx context.Context, in *jsonx.Object) (any, error)
	// MainThread is getPersonalAgent()?.mainThreadId() ("" when none).
	MainThread func(ctx context.Context) string
	// Telegram sends a cron delivery's Bot API requests (nil while the
	// telegram group is Node's: then deliver goes to Node).
	Telegram TelegramFetch
	// Post is cronPostToThread (threadshttp.Service.CronPost): the new
	// row's id, nil while the conversation is busy or gone; errDefer-like
	// threadshttp.ErrCronPostDefer leaves it to Node. nil: Node posts.
	Post func(ctx context.Context, threadID, text string, meta *jsonx.Object, replyTo any, cards []any) (any, error)
	// Discord is cronSendToDiscord (discord.Runtime.CronSend, G13a); nil
	// while the discord group is Node's or ALMA_NODE_CHANNEL_DISCORD=1.
	// An error wrapping DiscordDefer leaves the send to Node.
	Discord      func(ctx context.Context, channelID, text string) error
	DiscordDefer error
	// Weixin is cronSendToWeixin (weixinbridge.Service.CronSend, G13b);
	// nil while the WeixinBot is Node's (ALMA_NODE_CHANNEL_WEIXIN=1).
	Weixin func(ctx context.Context, userID, text string) error
	// Feishu is cronSendToFeishu (feishubridge.Service.ChatSend) for
	// "feishu" and "lark"; handled false leaves the send to Node, nil
	// while the bot is Node's.
	Feishu func(ctx context.Context, platform, chatID, text string) (handled bool, err error)
	// Dingtalk sends to a DingTalk chat (dingtalk.Service.CronSend,
	// yetone/alma-releases#960): the robot is Go's alone.
	Dingtalk func(ctx context.Context, chatID, text string) error
	// Plugin sends to an allowed chat of a plugin's channel
	// ("plugin:<plugin>:<channel>", #512): Go's alone as well.
	Plugin func(ctx context.Context, channel, chat, text string) error

	once  sync.Once
	queue chan func()
}

var errDefer = errors.New("defer")

// deferWhy is errDefer with the reason the log names.
func deferWhy(why string) error { return fmt.Errorf("%w (%s)", errDefer, why) }

// Handle answers op; handled=false sends it to Node.
func (o *Ops) Handle(op string, b *jsonx.Object) (out *jsonx.Object, handled bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	switch op {
	case "observe":
		out, err = o.observe(ctx, b)
	case "thread":
		out, err = o.thread(ctx, b)
	case "response":
		out, err = o.response(ctx, b)
	case "date":
		ms, ok := Date(b.Val("value"))
		if !ok {
			err = errDefer
		} else {
			out = obj("ms", ms)
		}
	case "reply-to":
		out, err = o.replyTo(ctx, b)
	case "main-prepare":
		out, err = o.mainPrepare(ctx, b)
	case "post":
		out, err = o.post(ctx, b)
	case "deliver":
		out, err = o.deliver(b)
	default:
		return nil, false, nil
	}
	if errors.Is(err, errDefer) {
		log.Printf("[cron-go] op %s: Node answers it: %v", op, err)
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	return out, true, nil
}

// ── post: cronPostToThread ──

type silentKey struct{}

// Silent is whether a post needs no notification: somebody sent it by hand.
func Silent(ctx context.Context) bool { return ctx.Value(silentKey{}) != nil }

func (o *Ops) post(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	if o.Post == nil {
		return nil, errDefer
	}
	threadID, ok := b.Val("threadId").(string)
	if !ok {
		return nil, errDefer
	}
	text, ok := b.Val("text").(string)
	if !ok {
		return nil, errDefer
	}
	meta, ok := jsonx.AsObject(b.Val("meta"))
	if !ok {
		return nil, errDefer
	}
	cards, _ := b.Val("cards").([]any) // the run's cards (response), none for a failure notice
	if jsonx.Truthy(b.Val("silent")) {
		ctx = context.WithValue(ctx, silentKey{}, true)
	}
	id, err := o.Post(ctx, threadID, text, meta, b.Val("replyTo"), cards)
	if errors.Is(err, threadshttp.ErrCronPostDefer) {
		return nil, errDefer
	}
	if err != nil {
		return nil, err
	}
	return obj("id", id), nil
}

func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

// ── observe: the personal agent's cronObserver ──

// serial runs fn after every earlier queued call, as GoPersonalAgent.send
// queues its ops; the run hooks never wait on the agent.
func (o *Ops) serial(fn func()) {
	o.once.Do(func() {
		o.queue = make(chan func(), 256)
		go func() {
			for f := range o.queue {
				f()
			}
		}()
	})
	o.queue <- fn
}

func (o *Ops) observe(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	if o.Personal == nil {
		return nil, errDefer
	}
	hook, _ := b.Val("hook").(string)
	job, _ := jsonx.AsObject(b.Val("job"))
	if job == nil {
		job = jsonx.NewObject()
	}
	threadID, _ := b.Val("threadId").(string)
	switch hook {
	case "before":
		// beforeRoutine: over the day's budget, the run is skipped with
		// that reason (and the agent's one budget notice).
		done := make(chan struct{})
		var skip any
		o.serial(func() {
			defer close(done)
			v, err := o.Personal(context.WithoutCancel(ctx), obj("op", "cronBefore"))
			if err != nil {
				log.Printf("[CronService] Run observer failed: %v", err)
				return
			}
			if s, ok := v.(string); ok {
				skip = s
			}
		})
		select {
		case <-done:
		case <-ctx.Done():
		}
		return obj("skip", skip), nil
	case "start":
		in := obj("op", "cronStart", "job", obj("id", job.Val("id"), "name", job.Val("name")), "runId", b.Val("runId"), "threadId", threadID)
		o.serial(func() { o.hook(in) })
	case "end":
		in := obj("op", "cronEnd", "job", job, "runId", b.Val("runId"), "result", nullish(b.Val("result")), "error", nullish(b.Val("error")), "threadId", threadID)
		o.serial(func() { o.hook(in) })
	}
	return jsonx.NewObject(), nil
}

func (o *Ops) hook(in *jsonx.Object) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if _, err := o.Personal(ctx, in); err != nil {
		log.Printf("[CronService] Run observer failed: %v", err)
	}
}

func nullish(v any) any {
	if v == nil {
		return nil
	}
	return v
}

var validEfforts = map[string]bool{
	"off": true, "low": true, "medium": true, "high": true,
	"xhigh": true, "max": true, "ultra": true, "persistent": true,
}

func normalizeEffort(v any) (string, bool) {
	if v == nil {
		return "", true
	}
	s, ok := v.(string)
	if !ok {
		return "", false
	}
	norm := strings.ToLower(jsonx.TrimJS(s))
	if validEfforts[norm] {
		return norm, true
	}
	return "", true
}

// ── thread: databaseService.createThread + updateThread(metadata) ──

func (o *Ops) thread(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	db := o.DB()
	if db == nil {
		return nil, errDefer
	}
	title, ok := b.Val("title").(string)
	if !ok {
		return nil, errDefer // String(b.title) of anything else
	}
	var model any
	if m := b.Val("model"); jsonx.Truthy(m) {
		s, ok := m.(string)
		if !ok {
			return nil, errDefer
		}
		model = s
	}
	effort, ok := normalizeEffort(b.Val("reasoningEffort"))
	if !ok {
		return nil, errDefer
	}
	meta, ok := jsonx.AsObject(b.Val("metadata"))
	if !ok {
		return nil, errDefer
	}
	var ws any
	if w, ok := b.Val("workspaceId").(string); ok && w != "" {
		ws = w
	} else if jsonx.Truthy(b.Val("workspaceId")) {
		return nil, errDefer
	} else {
		id, err := o.defaultWorkspace(ctx, db)
		if err != nil {
			return nil, err
		}
		if id != "" {
			ws = id
		}
	}
	if effort == "" {
		if wsStr, ok := ws.(string); ok && wsStr != "" {
			if _, pEffort, perr := threadshttp.ProjectRunDefaults(db, wsStr); perr == nil {
				if pe, ok := normalizeEffort(pEffort); ok && pe != "" {
					effort = pe
				}
			}
		}
	}
	if effort == "" {
		effort = "medium"
	}
	id := dbrow.NewID()
	created := dbrow.Now()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// createThread's insert, as Drizzle binds it, then updateThread.
	if _, err := tx.ExecContext(ctx, `INSERT INTO "chat_threads" ("id", "title", "model", "tools", "tools_compact_view", "prompt_app_id", "workspace_id", "artifact_workspace_id", "is_generating", "is_favorited", "is_favorite_pinned", "favorite_pinned_order", "sidebar_pin_slot", "is_incognito", "enable_artifacts", "parent_thread_id", "reasoning_effort", "fast_mode", "skill_ids", "metadata", "created_at", "updated_at")
		VALUES (?, ?, ?, NULL, NULL, NULL, ?, NULL, 0, 0, 0, NULL, NULL, 0, 0, NULL, ?, NULL, NULL, '{}', ?, ?)`,
		id, title, model, ws, effort, created, created); err != nil {
		return nil, err
	}
	u := jsonx.NewObject()
	u.Set("metadata", meta)
	if _, err := threadshttp.UpdateThread(tx, id, u, false); err != nil {
		return nil, errDefer
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return obj("id", id), nil
}

// defaultWorkspace is defaultCronWorkspaceId (cronService.ts): the
// settings' default project when it exists, else the Default workspace's
// row. errDefer where Node would create that row or parse differently.
func (o *Ops) defaultWorkspace(ctx context.Context, db *sql.DB) (string, error) {
	if o.Settings != nil {
		st, err := o.Settings(ctx)
		if err != nil {
			return "", errDefer
		}
		if st != nil {
			if g, ok := jsonx.AsObject(st.Val("general")); ok {
				if v := g.Val("defaultWorkspaceId"); jsonx.Truthy(v) {
					id, ok := v.(string)
					if !ok {
						return "", errDefer
					}
					var one int
					err := db.QueryRowContext(ctx, `SELECT 1 FROM "workspaces" WHERE "id" = ?`, id).Scan(&one)
					if err == nil {
						return id, nil
					}
					if !errors.Is(err, sql.ErrNoRows) {
						return "", err
					}
				}
			}
		}
	}
	if o.DataDir == "" {
		return "", errDefer
	}
	var id string
	err := db.QueryRowContext(ctx, `SELECT "id" FROM "workspaces" WHERE "path" = ? LIMIT 1`, filepath.Join(o.DataDir, "workspaces", "default")).Scan(&id)
	if err != nil {
		return "", errDefer // getOrCreateDefaultWorkspace creates it
	}
	return id, nil
}
