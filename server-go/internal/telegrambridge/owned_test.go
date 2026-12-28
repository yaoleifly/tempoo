package telegrambridge

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

type ownedRig struct {
	mu       sync.Mutex
	settings string
	polls    []string
	stops    int
	polling  bool
	external []ExternalMsg
}

func (r *ownedRig) cfg(t *testing.T, rt *rtLog, send *sendRec) Config {
	return Config{
		Logf: func(string, ...any) {},
		RT:   rt.rt,
		Send: send.send,
		Settings: func(context.Context) (*jsonx.Object, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			v, err := jsonx.Parse([]byte(r.settings))
			if err != nil {
				t.Fatal(err)
			}
			o, _ := jsonx.AsObject(v)
			return o, nil
		},
		BotInGo: true,
		Poll: func(token string) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.polls = append(r.polls, token)
			r.polling = true
			return nil
		},
		StopPoll: func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.stops++
			r.polling = false
		},
		Polling: func() bool {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.polling
		},
		API: func(_ context.Context, token, method string, _ []byte) (any, error) {
			if method == "getMe" {
				return parsed(t, `{"ok":true,"result":{"id":99,"is_bot":true,"username":"AlmaBot"}}`), nil
			}
			return parsed(t, `{"ok":false}`), nil
		},
		External: func(m ExternalMsg) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.external = append(r.external, m)
		},
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// G39: the bot Go owns outright — settings, poll, intake.
func TestG39OwnedBot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	rig := &ownedRig{settings: `{"telegram":{"enabled":true,"botToken":"tok1","allowedUserIds":"[\"7\"]","ownerId":"7"}}`}
	rt := &rtLog{}
	send := &sendRec{reply: func(method string) (any, error) {
		return parsed(t, `{"ok":true,"result":{"message_id":5}}`), nil
	}}
	s := New(rig.cfg(t, rt, send))
	defer s.Close()

	s.Boot()
	b := s.owned()
	if b == nil {
		t.Fatal("no owned bot after Boot")
	}
	rig.mu.Lock()
	if strings.Join(rig.polls, ",") != "tok1" {
		t.Fatalf("polls %v", rig.polls)
	}
	rig.mu.Unlock()
	b.mu.Lock()
	if b.det.botUsername != "AlmaBot" || b.det.botID != float64(99) {
		t.Fatalf("getMe: %q %v", b.det.botUsername, b.det.botID)
	}
	b.mu.Unlock()

	up := func(js string) any { return parsed(t, js) }
	// Every update of the owned poll is Go's, whatever it is.
	for _, js := range []string{
		`{"update_id":1,"message":{"message_id":3,"chat":{"id":-100,"type":"supergroup"},"from":{"id":8},"text":"hi"}}`,
		`{"update_id":2,"edited_message":{}}`,
	} {
		if !s.Claim(OwnedID, up(js)) {
			t.Fatalf("not claimed: %s", js)
		}
	}

	// A stranger's DM: refused, and the owner hears of it.
	s.HandleUpdate(OwnedID, up(`{"update_id":3,"message":{"message_id":4,"chat":{"id":8,"type":"private"},"from":{"id":8,"first_name":"Amy","last_name":"Li","username":"amy"},"text":"are you there?"}}`))
	waitFor(t, "the refusal", func() bool {
		for _, c := range send.calls0() {
			if strings.Contains(c, `"chat_id":8`) && strings.Contains(c, "⛔") {
				return true
			}
		}
		return false
	})
	waitFor(t, "the external message", func() bool {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		return len(rig.external) == 1
	})
	rig.mu.Lock()
	if m := rig.external[0]; m.Reason != "stranger_dm" || m.FromName != "Amy Li" || m.FromUsername != "amy" || m.Text != "are you there?" || m.ChatID != 8 || m.IsGroup {
		t.Fatalf("external %+v", m)
	}
	rig.mu.Unlock()

	// A bot's DM is refused but not passed on.
	s.HandleUpdate(OwnedID, up(`{"update_id":4,"message":{"message_id":5,"chat":{"id":9,"type":"private"},"from":{"id":9,"is_bot":true,"first_name":"B"},"text":"spam"}}`))

	// A group message is Go's too (group.go), not the headless bot's: here
	// in a group a listed user let the bot in to (groupgate.go).
	b.openGroup(-100, true, "test")
	s.HandleUpdate(OwnedID, up(`{"update_id":5,"message":{"message_id":6,"chat":{"id":-100,"type":"supergroup"},"from":{"id":8},"text":"hello group"}}`))
	waitFor(t, "the group message in the history", func() bool {
		return strings.Contains(jsonx.MarshalString(s.ledger().op(obj("call", "view", "chatId", float64(-100)))), "hello group")
	})
	for _, c := range rt.all() {
		if c == "update" {
			t.Fatal("the group update went to Node")
		}
	}
	time.Sleep(50 * time.Millisecond)
	rig.mu.Lock()
	if len(rig.external) != 1 {
		t.Fatalf("a bot's DM was passed on: %+v", rig.external)
	}
	rig.mu.Unlock()

	// Settings: an unrelated change keeps the bot; a new token restarts it.
	prev := parsed(t, `{"telegram":{"enabled":true,"botToken":"tok1"},"theme":"a"}`)
	cur := parsed(t, `{"telegram":{"enabled":true,"botToken":"tok1"},"theme":"b"}`)
	po, _ := jsonx.AsObject(prev)
	co, _ := jsonx.AsObject(cur)
	s.SettingsWritten(po, co)
	time.Sleep(50 * time.Millisecond)
	if s.owned() != b {
		t.Fatal("restarted for an unrelated change")
	}
	rig.mu.Lock()
	rig.settings = `{"telegram":{"enabled":true,"botToken":"tok2"}}`
	rig.mu.Unlock()
	co2, _ := jsonx.AsObject(parsed(t, rig.settings))
	s.SettingsWritten(po, co2)
	waitFor(t, "the restart", func() bool {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		return len(rig.polls) == 2 && rig.polls[1] == "tok2" && rig.stops == 1
	})
	if nb := s.owned(); nb == nil || nb == b || nb.own.token != "tok2" {
		t.Fatal("no new bot for the new token")
	}

	// Disabled: stopped, nothing polls.
	rig.mu.Lock()
	rig.settings = `{"telegram":{"enabled":false,"botToken":"tok2"}}`
	rig.mu.Unlock()
	co3, _ := jsonx.AsObject(parsed(t, rig.settings))
	s.SettingsWritten(co2, co3)
	waitFor(t, "the stop", func() bool { return s.owned() == nil })
	rig.mu.Lock()
	if rig.polling || len(rig.polls) != 2 {
		t.Fatalf("still polling: %v %v", rig.polling, rig.polls)
	}
	rig.mu.Unlock()
}

func (r *sendRec) calls0() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func TestG39BotInGo(t *testing.T) {
	if !BotInGo() {
		t.Fatal("not Go's by default")
	}
	for _, k := range []string{"ALMA_NODE_TELEGRAM", EnvNodeBot, EnvNodeCallback, "ALMA_NODE_TG_OFFSET", EnvNodeMedia, EnvNodeGroup, "ALMA_NODE_CHANNEL_TELEGRAM"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, "1")
			if BotInGo() {
				t.Fatalf("Go's under %s=1", k)
			}
		})
	}
}

// buildReplyContext and getForwardPrefix, as TelegramBot composes them.
func TestG39ReplyContextAndForward(t *testing.T) {
	s := New(Config{Logf: func(string, ...any) {}})
	defer s.Close()
	b := newBot(s, OwnedID)
	b.det.botID = float64(99)
	cases := []struct{ reply, want string }{
		{`null`, ""},
		{`{"message_id":1,"from":{"id":99,"is_bot":true},"text":"  sure  "}`, `[Replying to Alma's message: "sure"]`},
		{`{"message_id":1,"from":{"id":5,"first_name":"Bo"},"caption":"pic","photo":[{"file_id":"a"}]}`, `[Replying to Bo's message: "pic" [photo attached]]`},
		{`{"message_id":1,"from":{"id":6,"is_bot":true,"username":"other_bot"},"document":{"file_name":"a.pdf"}}`, `[Replying to other_bot [BOT]'s message: [file: a.pdf]]`},
		{`{"message_id":1,"from":{"id":5},"document":{}}`, `[Replying to someone's message: [file: document]]`},
		{`{"message_id":1,"from":{"id":5}}`, ""},
		{`{"message_id":1,"text":"` + strings.Repeat("字", 201) + `"}`, `[Replying to someone's message: "` + strings.Repeat("字", 200) + `..."]`},
	}
	for _, c := range cases {
		var v any
		if c.reply != "null" {
			v = parsed(t, c.reply)
		}
		if got := b.replyContext(v); got != c.want {
			t.Errorf("replyContext(%s) = %q, want %q", c.reply, got, c.want)
		}
	}
	fwd := []struct{ msg, want string }{
		{`{}`, ""},
		{`{"forward_origin":{"type":"user","sender_user":{"first_name":"Amy","username":"amy"}}}`, "[Forwarded from Amy (@amy)]:"},
		{`{"forward_origin":{"type":"user","sender_user":{"username":"amy"}}}`, "[Forwarded from (@amy)]:"},
		{`{"forward_origin":{"type":"chat","chat":{"title":"Club"}}}`, "[Forwarded from Club]:"},
		{`{"forward_origin":{"type":"channel","chat":{}}}`, "[Forwarded from a channel]:"},
		{`{"forward_origin":{"type":"hidden_user","sender_user_name":"Zed"}}`, "[Forwarded from Zed]:"},
		{`{"forward_origin":{"type":"user"}}`, "[Forwarded from unknown source]:"},
	}
	for _, c := range fwd {
		if got := forwardPrefix(parsed(t, c.msg)); got != c.want {
			t.Errorf("forwardPrefix(%s) = %q, want %q", c.msg, got, c.want)
		}
	}
}

func TestG39TelegramSettings(t *testing.T) {
	st, _ := jsonx.AsObject(parsed(t, `{"telegram":{"enabled":true,"botToken":"x","allowedUserIds":["1",2],"ownerId":42}}`))
	on, tok, allowed, owner := telegramSettings(st)
	if !on || tok != "x" || !allowed["1"] || allowed["2"] || len(allowed) != 1 || owner != "42" {
		t.Fatalf("%v %q %v %q", on, tok, allowed, owner)
	}
	st, _ = jsonx.AsObject(parsed(t, `{"telegram":{"enabled":1,"botToken":"x","allowedUserIds":"[\"3\"]"}}`))
	on, _, allowed, owner = telegramSettings(st)
	if !on || !allowed["3"] || owner != "" {
		t.Fatalf("%v %v %q", on, allowed, owner)
	}
}
