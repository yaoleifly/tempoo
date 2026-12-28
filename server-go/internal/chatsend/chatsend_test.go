package chatsend

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"testing"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const schema = `
CREATE TABLE channel_mappings (id TEXT PRIMARY KEY, platform TEXT NOT NULL, external_chat_id TEXT NOT NULL,
 external_user_id TEXT NOT NULL, thread_id TEXT NOT NULL, is_active INTEGER DEFAULT 1, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
INSERT INTO channel_mappings (id, platform, external_chat_id, external_user_id, thread_id, is_active, created_at, updated_at) VALUES
 ('1', 'discord', 'dc1', 'u', 't', 1, 'x', 'x'),
 ('2', 'feishu', 'oc_f', 'u', 't', 1, 'x', 'x'),
 ('3', 'lark', 'oc_l', 'u', 't', 1, 'x', 'x'),
 ('4', 'weixin', 'wx1', 'u', 't', 1, 'x', 'x'),
 ('5', 'discord', '777', 'u', 't', 0, 'x', 'x'),
 ('6', 'slack', 'sl1', 'u', 't', 1, 'x', 'x');
`

type fake struct {
	reqs   []string
	answer func(req *jsonx.Object) (*jsonx.Object, error)
	up     bool
}

func setup(t *testing.T) (*router.Registry, *fake) {
	db := routetest.DB(t, schema)
	f := &fake{up: true}
	f.answer = func(*jsonx.Object) (*jsonx.Object, error) {
		o := jsonx.NewObject()
		o.Set("sent", true)
		o.Set("messageId", 42.0)
		return o, nil
	}
	reg := router.New("")
	(&Service{
		DB: func() *sql.DB { return db },
		Send: func(_ context.Context, req *jsonx.Object) (*jsonx.Object, error) {
			f.reqs = append(f.reqs, jsonx.MarshalString(req))
			return f.answer(req)
		},
		NodeUp: func() bool { return f.up },
	}).Register(reg)
	return reg, f
}

func TestChecks(t *testing.T) {
	reg, f := setup(t)
	for _, c := range []struct{ path, body, msg string }{
		{"/api/chat/12/send-photo", `{}`, "filePath required"},
		{"/api/chat/12/send-photo", "", "filePath required"},
		{"/api/chat/dc1/send-document", `{"filePath":""}`, "filePath required"},
		{"/api/chat/12/send-video", `{"filePath":0}`, "filePath required"},
		{"/api/chat/12/send-voice", `[1]`, ""}, // deferred below
	} {
		if c.msg == "" {
			continue
		}
		o := routetest.Obj(t, reg, http.MethodPost, c.path, c.body, 400)
		if o.Val("error") != c.msg {
			t.Errorf("%s %s: %v, want %s", c.path, c.body, o.Val("error"), c.msg)
		}
	}
	for _, c := range []struct{ path, msg string }{
		{"/api/chat/abc/send-photo", "Invalid chatId"},
		{"/api/chat/0/send-photo", "Invalid chatId"},
		{"/api/chat/-0/send-photo", "Invalid chatId"},
		{"/api/chat/NaN/send-voice", "Invalid chatId"},
		{"/api/chat/sl1/send-photo", "Invalid chatId"}, // an unknown platform is Telegram
	} {
		o := routetest.Obj(t, reg, http.MethodPost, c.path, `{"filePath":"/a.png"}`, 400)
		if o.Val("error") != c.msg {
			t.Errorf("%s: %v, want %s", c.path, o.Val("error"), c.msg)
		}
	}
	// send-audio: chat id before the body.
	for _, c := range []struct{ path, body, msg string }{
		{"/api/chat/abc/send-audio", `{}`, "Invalid chatId"},
		{"/api/chat/dc1/send-audio", `{"filePath":"/a"}`, "Invalid chatId"},
		{"/api/chat/12/send-audio", `{}`, "filePath required"},
	} {
		o := routetest.Obj(t, reg, http.MethodPost, c.path, c.body, 400)
		if o.Val("error") != c.msg {
			t.Errorf("%s %s: %v, want %s", c.path, c.body, o.Val("error"), c.msg)
		}
	}
	for _, c := range []struct{ path, body string }{
		{"/api/chat/12/send-voice", `[1]`},
		{"/api/chat/12/send-photo", `{"filePath":"\ud800"}`},
		{"/api/chat/Infinity/send-photo", `{"filePath":"/a"}`},
		{"/api/chat/-Infinity/send-audio", `{"filePath":"/a"}`},
	} {
		if _, err := routetest.Do(t, reg, http.MethodPost, c.path, c.body); err != httpx.ErrDefer {
			t.Errorf("%s %s: %v, want defer", c.path, c.body, err)
		}
	}
	if len(f.reqs) != 0 {
		t.Fatalf("checks reached Node: %v", f.reqs)
	}
}

func TestSends(t *testing.T) {
	reg, f := setup(t)
	for _, c := range []struct{ path, body, req string }{
		{"/api/chat/dc1/send-photo", `{"filePath":"/a.png","caption":"hi"}`,
			`{"platform":"discord","kind":"photo","chatId":"dc1","filePath":"/a.png","caption":"hi"}`},
		{"/api/chat/oc_f/send-document", `{"filePath":"/a.pdf","caption":null}`,
			`{"platform":"feishu","kind":"document","chatId":"oc_f","filePath":"/a.pdf","caption":null}`},
		{"/api/chat/oc_l/send-video", `{"filePath":"/v.mp4"}`,
			`{"platform":"lark","kind":"video","chatId":"oc_l","filePath":"/v.mp4"}`},
		{"/api/chat/dc1/send-voice", `{"filePath":"/v.ogg","caption":"dropped"}`,
			`{"platform":"discord","kind":"voice","chatId":"dc1","filePath":"/v.ogg"}`},
		// A WeChat chat id is the user id, sent as is.
		{"/api/chat/wx1/send-photo", `{"filePath":"/a.png","caption":"hi"}`,
			`{"platform":"weixin","kind":"photo","chatId":"wx1","filePath":"/a.png","caption":"hi"}`},
		{"/api/chat/wx1/send-document", `{"filePath":"/a.pdf"}`,
			`{"platform":"weixin","kind":"document","chatId":"wx1","filePath":"/a.pdf"}`},
		{"/api/chat/wx1/send-voice", `{"filePath":"/v.wav","caption":"dropped"}`,
			`{"platform":"weixin","kind":"voice","chatId":"wx1","filePath":"/v.wav"}`},
		// An inactive mapping is not a platform: Telegram, Number(' 777').
		{"/api/chat/777/send-photo", `{"filePath":5}`,
			`{"platform":"telegram","kind":"photo","chatId":777,"filePath":5}`},
		{"/api/chat/-1001234567890/send-document", `{"filePath":"/a","caption":"c"}`,
			`{"platform":"telegram","kind":"document","chatId":-1001234567890,"filePath":"/a","caption":"c"}`},
		{"/api/chat/0x10/send-video", `{"filePath":"/a"}`,
			`{"platform":"telegram","kind":"video","chatId":16,"filePath":"/a"}`},
		{"/api/chat/1e3/send-voice", `{"filePath":"/a"}`,
			`{"platform":"telegram","kind":"voice","chatId":1000,"filePath":"/a"}`},
		{"/api/chat/dc1x/send-audio", `{"filePath":"/a"}`, ""}, // Invalid chatId: no send
		{"/api/chat/%2012%20/send-audio", `{"filePath":"/a.mp3","caption":"x"}`,
			`{"platform":"telegram","kind":"audio","chatId":12,"filePath":"/a.mp3"}`},
	} {
		f.reqs = nil
		if c.req == "" {
			routetest.Want(t, reg, http.MethodPost, c.path, c.body, 400)
			continue
		}
		o := routetest.Obj(t, reg, http.MethodPost, c.path, c.body, 200)
		if got := jsonx.MarshalString(o); got != `{"ok":true,"messageId":42}` {
			t.Errorf("%s: %s", c.path, got)
		}
		if len(f.reqs) != 1 || f.reqs[0] != c.req {
			t.Errorf("%s: sent %v, want %s", c.path, f.reqs, c.req)
		}
	}
}

func TestAnswers(t *testing.T) {
	reg, f := setup(t)
	set := func(kv ...any) {
		f.answer = func(*jsonx.Object) (*jsonx.Object, error) {
			o := jsonx.NewObject()
			for i := 0; i < len(kv); i += 2 {
				o.Set(kv[i].(string), kv[i+1])
			}
			return o, nil
		}
	}
	for _, c := range []struct {
		path string
		kv   []any
		code int
		want string
	}{
		{"/api/chat/12/send-photo", []any{"inactive", true}, 400, `{"error":"Telegram bot not active"}`},
		{"/api/chat/12/send-audio", []any{"inactive", true}, 400, `{"error":"Telegram bot not active"}`},
		{"/api/chat/dc1/send-photo", []any{"inactive", true}, 400, `{"error":"Discord bot not active"}`},
		{"/api/chat/oc_f/send-voice", []any{"inactive", true}, 400, `{"error":"Feishu bot not active"}`},
		{"/api/chat/oc_l/send-video", []any{"inactive", true}, 400, `{"error":"Lark bot not active"}`},
		{"/api/chat/wx1/send-video", []any{"inactive", true}, 400, `{"error":"WeChat bot not active"}`},
		{"/api/chat/wx1/send-photo", []any{"sent", true}, 200, `{"ok":true}`},
		{"/api/chat/12/send-photo", []any{"sent", true, "messageId", nil}, 200, `{"ok":true,"messageId":null}`},
		{"/api/chat/dc1/send-photo", []any{"sent", true}, 200, `{"ok":true}`},
		{"/api/chat/dc1/send-photo", []any{"sent", true, "messageId", "1234"}, 200, `{"ok":true,"messageId":"1234"}`},
		{"/api/chat/12/send-voice", []any{"failed", true, "message", "ENOENT: no such file"}, 500, `{"error":"ENOENT: no such file"}`},
		{"/api/chat/12/send-voice", []any{"failed", true}, 500, `{}`},
		{"/api/chat/12/send-voice", []any{"what", 1}, 500, `{"error":"Send failed"}`},
	} {
		set(c.kv...)
		w, err := routetest.Do(t, reg, http.MethodPost, c.path, `{"filePath":"/a"}`)
		if err != nil || w.Code != c.code || w.Body.String() != c.want {
			t.Errorf("%s %v: %v %d %s, want %d %s", c.path, c.kv, err, w.Code, w.Body, c.code, c.want)
		}
	}
	// Node's send did not answer: it may have reached the bot, so Go
	// answers instead of handing it to Node again.
	f.answer = func(*jsonx.Object) (*jsonx.Object, error) { return nil, errors.New("connection reset") }
	w, err := routetest.Do(t, reg, http.MethodPost, "/api/chat/12/send-photo", `{"filePath":"/a"}`)
	if err != nil || w.Code != 500 || w.Body.String() != `{"error":"Send failed"}` {
		t.Errorf("bridge error: %v %d %s", err, w.Code, w.Body)
	}
	// Node not running: nothing was sent, Node answers when it is back.
	f.up, f.reqs = false, nil
	if _, err := routetest.Do(t, reg, http.MethodPost, "/api/chat/12/send-photo", `{"filePath":"/a"}`); err != httpx.ErrDefer || len(f.reqs) != 0 {
		t.Errorf("node down: %v %v", err, f.reqs)
	}
}

func TestPlatformValueTypes(t *testing.T) {
	db := routetest.DB(t, schema)
	if _, err := db.Exec(`INSERT INTO channel_mappings VALUES ('b', CAST('discord' AS BLOB), 'blob1', 'u', 't', 1, 'x', 'x')`); err != nil {
		t.Fatal(err)
	}
	for chat, want := range map[string]string{"dc1": "discord", "oc_f": "feishu", "oc_l": "lark", "wx1": "weixin", "777": "telegram", "sl1": "telegram", "none": "telegram", "blob1": "telegram", "o9x@im.wechat": "weixin"} {
		if got := Platform(context.Background(), db, chat); got != want {
			t.Errorf("%s: %s, want %s", chat, got, want)
		}
	}
}

// send-text: the text as is, the platform named or the chat's, a WeChat
// user id WeChat's without a mapping (Discord: smithereens).
func TestText(t *testing.T) {
	reg, f := setup(t)
	for _, c := range []struct{ path, body, msg string }{
		{"/api/chat/12/send-text", `{}`, "text required"},
		{"/api/chat/12/send-text", `{"text":"  \n"}`, "text required"},
		{"/api/chat/12/send-text", `{"text":5}`, "text required"},
		{"/api/chat/12/send-text", `{"text":"hi","platform":"slack"}`, "Unknown platform: use telegram, discord, feishu, lark, weixin, dingtalk or a plugin's channel (plugin:<plugin>:<channel>)"},
		{"/api/chat/abc/send-text", `{"text":"hi"}`, "Invalid chatId"},
		{"/api/chat/abc/send-text", `{"text":"hi","platform":"telegram"}`, "Invalid chatId"},
	} {
		o := routetest.Obj(t, reg, http.MethodPost, c.path, c.body, 400)
		if o.Val("error") != c.msg {
			t.Errorf("%s %s: %v, want %s", c.path, c.body, o.Val("error"), c.msg)
		}
	}
	if len(f.reqs) != 0 {
		t.Fatalf("checks reached Node: %v", f.reqs)
	}
	for _, c := range []struct{ path, body, req string }{
		{"/api/chat/wx1/send-text", `{"text":"line 1\nline 2"}`,
			`{"platform":"weixin","kind":"text","chatId":"wx1","text":"line 1\nline 2"}`},
		{"/api/chat/o9abc%40im.wechat/send-text", `{"text":"hi"}`,
			`{"platform":"weixin","kind":"text","chatId":"o9abc@im.wechat","text":"hi"}`},
		{"/api/chat/anyone/send-text", `{"text":"hi","platform":"WeChat"}`,
			`{"platform":"weixin","kind":"text","chatId":"anyone","text":"hi"}`},
		{"/api/chat/dc1/send-text", `{"text":"hi"}`,
			`{"platform":"discord","kind":"text","chatId":"dc1","text":"hi"}`},
		{"/api/chat/oc_x/send-text", `{"text":"hi","platform":"lark"}`,
			`{"platform":"lark","kind":"text","chatId":"oc_x","text":"hi"}`},
		{"/api/chat/-100123/send-text", `{"text":"hi"}`,
			`{"platform":"telegram","kind":"text","chatId":-100123,"text":"hi"}`},
	} {
		f.reqs = nil
		o := routetest.Obj(t, reg, http.MethodPost, c.path, c.body, 200)
		if got := jsonx.MarshalString(o); got != `{"ok":true,"messageId":42}` {
			t.Errorf("%s: %s", c.path, got)
		}
		if len(f.reqs) != 1 || f.reqs[0] != c.req {
			t.Errorf("%s: sent %v, want %s", c.path, f.reqs, c.req)
		}
	}
	f.answer = func(*jsonx.Object) (*jsonx.Object, error) {
		o := jsonx.NewObject()
		o.Set("inactive", true)
		return o, nil
	}
	o := routetest.Obj(t, reg, http.MethodPost, "/api/chat/wx1/send-text", `{"text":"hi"}`, 400)
	if o.Val("error") != "WeChat bot not active" {
		t.Errorf("inactive: %v", o.Val("error"))
	}
}

// yetone/alma-releases#960: DingTalk is Go's alone. A cid… group is
// DingTalk's without a mapping; with no robot the send is inactive and
// never reaches Node; with one its answer is final.
func TestI960Dingtalk(t *testing.T) {
	db := routetest.DB(t, schema)
	if got := Platform(context.Background(), db, "cidAbc=="); got != "dingtalk" {
		t.Errorf("cid platform %s", got)
	}
	var nodeReqs, dingReqs []string
	mk := func(ding func(context.Context, *jsonx.Object) (*jsonx.Object, bool)) *router.Registry {
		reg := router.New("")
		(&Service{
			DB: func() *sql.DB { return db },
			Send: func(_ context.Context, req *jsonx.Object) (*jsonx.Object, error) {
				nodeReqs = append(nodeReqs, jsonx.MarshalString(req))
				return jsonx.NewObject(), nil
			},
			NodeUp:   func() bool { return true },
			Dingtalk: ding,
		}).Register(reg)
		return reg
	}
	reg := mk(nil)
	if o := routetest.Obj(t, reg, http.MethodPost, "/api/chat/staff1/send-text", `{"text":"hi","platform":"dingtalk"}`, 400); o.Val("error") != "DingTalk bot not active" {
		t.Errorf("inactive %v", o.Val("error"))
	}
	reg = mk(func(_ context.Context, req *jsonx.Object) (*jsonx.Object, bool) {
		dingReqs = append(dingReqs, jsonx.MarshalString(req))
		o := jsonx.NewObject()
		o.Set("sent", true)
		return o, true
	})
	routetest.Obj(t, reg, http.MethodPost, "/api/chat/staff1/send-text", `{"text":"hi","platform":"dingtalk"}`, 200)
	routetest.Obj(t, reg, http.MethodPost, "/api/chat/cidAbc==/send-photo", `{"filePath":"/a.png","caption":"c"}`, 200)
	if len(nodeReqs) != 0 || len(dingReqs) != 2 {
		t.Fatalf("node %v ding %v", nodeReqs, dingReqs)
	}
	if dingReqs[1] != `{"platform":"dingtalk","kind":"photo","chatId":"cidAbc==","filePath":"/a.png","caption":"c"}` {
		t.Errorf("photo req %s", dingReqs[1])
	}
}
