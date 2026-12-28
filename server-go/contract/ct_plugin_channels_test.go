//go:build contract

package contract

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// A plugin that carries a network's chats (#382). `say` hands a message over
// and answers what became of it, `sent` is what Alma gave it to send.
const ctChannelPlugin = `export async function activate(context) {
  const sent = [];
  const channel = context.channels.register({ id: 'qq', name: 'CT QQ', send: async m => { sent.push(m); } });
  const ds = [
    context.commands.register('say', async m => channel.receive(m)),
    context.commands.register('sent', async () => sent),
  ];
  return { dispose() { ds.forEach(d => d.dispose()); channel.dispose(); } };
}
`

// Nobody is answered before the user allows the chat; then a group's message
// that names the bot is answered through the plugin, once, by a turn without
// tools in a conversation of its own.
func TestCtPluginChannels(t *testing.T) {
	if ctServer() != "go" {
		t.Skip("the Go server answers a plugin's chats")
	}
	c := newClient(t)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")
	id := ctPluginID("ct-chan")
	ctInstallPlugin(t, c, id, map[string]any{"permissions": []any{"channels:register"}}, ctChannelPlugin)
	channel := "plugin:" + id + ":qq"
	run := func(cmd string, args ...any) any {
		t.Helper()
		return c.post("/api/plugins/execute-command", map[string]any{"commandId": id + "." + cmd, "args": args}).Want(200).Obj()["result"]
	}
	say := func(mid, chat, text string, mentioned bool) string {
		t.Helper()
		return str(run("say", map[string]any{"id": mid, "account": "10001", "chatId": chat, "chatName": "Team " + chat, "kind": "group",
			"sender": map[string]any{"id": 7, "name": "Ann"}, "text": text, "mentioned": mentioned}))
	}
	find := func() map[string]any {
		list, _ := c.get("/api/plugin-channels").Want(200).Obj()["channels"].([]any)
		for _, v := range list {
			if m, ok := v.(map[string]any); ok && m["key"] == channel {
				return m
			}
		}
		return nil
	}
	if got := say("m1", "42", "is anyone there?", true); got != "waiting" {
		t.Fatalf("a chat nobody allowed: %q", got)
	}
	st := find()
	if st == nil || st["name"] != "CT QQ" {
		t.Fatalf("status: %v", st)
	}
	waiting, _ := st["waiting"].([]any)
	if len(waiting) != 1 || dig(waiting[0], "chat") != "10001/42" || dig(waiting[0], "name") != "Team 42" {
		t.Fatalf("waiting: %v", waiting)
	}
	if n := len(llm.RequestsOf(mockllm.KindChat)); n != 0 {
		t.Fatalf("%d model calls for a chat nobody allowed", n)
	}

	c.put("/api/settings", map[string]any{"chat": map[string]any{"defaultModel": model}, "pluginChannels": map[string]any{"chats": []any{
		map[string]any{"channel": channel, "chat": "10001/42", "name": "Team 42", "kind": "group", "answer": "mention"},
	}}}).Want(200)
	t.Cleanup(func() { c.put("/api/settings", map[string]any{"pluginChannels": map[string]any{"chats": []any{}}}) })
	llm.SetDefault(mockllm.Reply{Text: "Hello from Alma."})
	if got := say("m2", "42", "just talking", false); got != "ignored" {
		t.Fatalf("a message that names nobody: %q", got)
	}
	if got := say("m3", "42", "what is the plan?", true); got != "queued" {
		t.Fatalf("an allowed chat: %q", got)
	}
	var sent []any
	eventually(t, 90*time.Second, "the answer reaches the plugin", func() bool {
		sent, _ = run("sent").([]any)
		return len(sent) > 0
	})
	b, _ := json.Marshal(sent)
	if len(sent) != 1 || dig(sent[0], "text") != "Hello from Alma." || dig(sent[0], "chatId") != "42" || dig(sent[0], "account") != "10001" ||
		dig(sent[0], "kind") != "group" || dig(sent[0], "replyTo") != "m3" {
		t.Fatalf("sent: %s; status %v", b, find())
	}
	if got := say("m3", "42", "what is the plan?", true); got != "duplicate" {
		t.Fatalf("the same message again: %q", got)
	}
	var turn *mockllm.Request
	for _, r := range llm.RequestsOf(mockllm.KindChat) {
		if strings.Contains(string(r.Body), "what is the plan?") && strings.Contains(string(r.Body), "channel_context") {
			turn = &r
			break
		}
	}
	if turn == nil {
		t.Fatal("no model call carries the message and where it came from")
	}
	if tools, _ := turn.JSON["tools"].([]any); len(tools) != 0 {
		t.Fatalf("a chat without tools got %d", len(tools))
	}

	c.post("/api/plugins/"+esc(id)+"/disable", nil).Want(200)
	eventually(t, 10*time.Second, "a plugin that is off has no channel", func() bool { return find() == nil })
}

// The same with files (#512): the plugin says which it can send, and what it
// is given is read while send runs.
const ctFilePlugin = `export async function activate(context) {
  const sent = [];
  let reads = 0;
  const channel = context.channels.register({ id: 'qq', name: 'CT QQ', accepts: ['image'], send: async m => {
    const files = await Promise.all((m.attachments ?? []).map(async a => ({ kind: a.kind, name: a.name, mime: a.mime, bytes: Buffer.from(await a.read()).toString('base64') })));
    sent.push({ chatId: m.chatId, text: m.text, files });
  } });
  const ds = [
    context.commands.register('say', async m => channel.receive({ ...m, attachments: m.attachments.map(({ later, ...a }) => ({ ...a, read: () => (reads++, later) })) })),
    context.commands.register('sent', async () => sent),
    context.commands.register('reads', async () => reads),
  ];
  return { dispose() { ds.forEach(d => d.dispose()); channel.dispose(); } };
}
`

// A picture and a text file of an allowed chat reach the model, those of a
// chat nobody allowed are not even read; and Alma can write there first, with
// a picture but not with a file the plugin cannot send.
func TestCtPluginChannelFiles(t *testing.T) {
	if ctServer() != "go" {
		t.Skip("the Go server answers a plugin's chats")
	}
	c := newClient(t)
	llm := ctLLM(t)
	p, model := ctProvider(t, c, llm, "custom")
	c.put("/api/providers/"+esc(str(p["id"]))+"/models", map[string]any{"models": []any{"mock-custom"}, "availableModels": []any{
		map[string]any{"id": "mock-custom", "capabilityOverrides": map[string]any{"functionCalling": true, "vision": true}},
	}}).Want(200)
	id := ctPluginID("ct-files")
	ctInstallPlugin(t, c, id, map[string]any{"permissions": []any{"channels:register"}}, ctFilePlugin)
	channel := "plugin:" + id + ":qq"
	run := func(cmd string, args ...any) any {
		t.Helper()
		return c.post("/api/plugins/execute-command", map[string]any{"commandId": id + "." + cmd, "args": args}).Want(200).Obj()["result"]
	}
	const dot = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
	say := func(mid, text string) any {
		t.Helper()
		return run("say", map[string]any{"id": mid, "chatId": "7", "kind": "private", "sender": map[string]any{"id": 7, "name": "Ann"}, "text": text, "attachments": []any{
			map[string]any{"kind": "image", "name": "dot.png", "later": dot},
			map[string]any{"kind": "file", "name": "bird.md", "later": base64.StdEncoding.EncodeToString([]byte("The secret bird is a heron."))},
		}})
	}
	if got := say("f1", "look"); got != "waiting" {
		t.Fatalf("a chat nobody allowed: %v", got)
	}
	if n := run("reads"); n != 0.0 {
		t.Fatalf("%v files read of a chat nobody allowed", n)
	}
	var chat string
	list, _ := c.get("/api/plugin-channels").Want(200).Obj()["channels"].([]any)
	for _, v := range list {
		if str(dig(v, "key")) == channel {
			chat = str(dig(v, "waiting", 0, "chat"))
		}
	}
	if chat == "" {
		t.Fatalf("the chat is not listed: %v", list)
	}
	c.put("/api/settings", map[string]any{"chat": map[string]any{"defaultModel": model}, "pluginChannels": map[string]any{"chats": []any{
		map[string]any{"channel": channel, "chat": chat, "name": "Ann", "kind": "private"},
	}}}).Want(200)
	t.Cleanup(func() { c.put("/api/settings", map[string]any{"pluginChannels": map[string]any{"chats": []any{}}}) })
	llm.SetDefault(mockllm.Reply{Text: "A heron."})
	if got := say("f2", "which bird?"); got != "queued" {
		t.Fatalf("an allowed chat: %v", got)
	}
	sent := func(n int) any {
		t.Helper()
		var all []any
		eventually(t, 90*time.Second, "the plugin gets it to send", func() bool {
			all, _ = run("sent").([]any)
			return len(all) >= n
		})
		return all[n-1]
	}
	if got := sent(1); dig(got, "text") != "A heron." {
		t.Fatalf("the answer: %v", got)
	}
	seen := false
	for _, r := range llm.RequestsOf(mockllm.KindChat) {
		b := string(r.Body)
		if strings.Contains(b, "which bird?") && strings.Contains(b, "channel_context") {
			seen = true
			if !strings.Contains(b, "image_url") || !strings.Contains(b, "The secret bird is a heron.") {
				t.Fatalf("the files did not reach the model: %.3000s", b)
			}
		}
	}
	if !seen {
		t.Fatal("no model call carries the message")
	}

	// Alma writes first.
	dir := t.TempDir()
	png, _ := base64.StdEncoding.DecodeString(dot)
	pic, zip := filepath.Join(dir, "chart.png"), filepath.Join(dir, "all.zip")
	for f, b := range map[string][]byte{pic: png, zip: []byte("PK")} {
		if err := os.WriteFile(f, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	to := "/api/chat/" + esc(channel+"/"+chat)
	c.post(to+"/send-text", map[string]any{"text": "Good morning"}).Want(200)
	if got := sent(2); dig(got, "text") != "Good morning" || dig(got, "chatId") != "7" {
		t.Fatalf("a text: %v", got)
	}
	c.post(to+"/send-photo", map[string]any{"filePath": pic, "caption": "Numbers"}).Want(200)
	if got := sent(3); dig(got, "text") != "Numbers" || dig(got, "files", 0, "kind") != "image" || dig(got, "files", 0, "name") != "chart.png" || dig(got, "files", 0, "bytes") != dot {
		t.Fatalf("a picture: %v", got)
	}
	if r := c.post(to+"/send-document", map[string]any{"filePath": zip}); r.Status < 400 {
		t.Fatalf("a file the plugin cannot send: %d %s", r.Status, r.Body)
	}
	if r := c.post("/api/chat/"+esc(channel+"/999")+"/send-text", map[string]any{"text": "psst"}); r.Status < 400 {
		t.Fatalf("a chat nobody allowed: %d %s", r.Status, r.Body)
	}
	if all, _ := run("sent").([]any); len(all) != 3 {
		t.Fatalf("sent: %v", all)
	}
}

// The owner's own chat is answered by the bot picked for it, as that bot: its
// name and its files reach the model, not the default bot's (#562). Another
// bot starts a conversation of its own there, and the first one's goes on
// when the chat is given back.
func TestCtPluginChatBots(t *testing.T) {
	if ctServer() != "go" {
		t.Skip("the Go server answers a plugin's chats")
	}
	c := newClient(t)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")
	id := ctPluginID("ct-bots")
	ctInstallPlugin(t, c, id, map[string]any{"permissions": []any{"channels:register"}}, ctChannelPlugin)
	channel := "plugin:" + id + ":qq"
	c.put("/api/settings", map[string]any{"chat": map[string]any{"defaultModel": model}}).Want(200)
	t.Cleanup(func() { c.put("/api/settings", map[string]any{"pluginChannels": map[string]any{"chats": []any{}}}) })
	llm.SetDefault(mockllm.Reply{Text: "Aye."})
	bot := func(name string) string {
		t.Helper()
		b := c.post("/api/bots", map[string]any{"name": name, "slug": uniq(strings.ToLower(name))}).Want(200).Obj()
		bid := str(b["id"])
		if bid == "" {
			t.Fatalf("no bot: %v", b)
		}
		t.Cleanup(func() { c.del("/api/bots/" + esc(bid)) })
		return bid
	}
	first, second := bot("Quill"), bot("Rook")
	// ask has bot answer text and gives what the model was sent for it.
	ask := func(bot, text string) string {
		t.Helper()
		c.put("/api/settings", map[string]any{"pluginChannels": map[string]any{"chats": []any{
			map[string]any{"channel": channel, "chat": "10001/7", "name": "Me", "kind": "private", "mine": true, "bot": bot},
		}}}).Want(200)
		got := str(c.post("/api/plugins/execute-command", map[string]any{"commandId": id + ".say", "args": []any{map[string]any{
			"id": uniq("m"), "account": "10001", "chatId": "7", "kind": "private", "sender": map[string]any{"id": 7, "name": "Ann"}, "text": text,
		}}}).Want(200).Obj()["result"])
		if got != "queued" {
			t.Fatalf("%q: %q", text, got)
		}
		var body string
		eventually(t, 90*time.Second, "the model gets "+text, func() bool {
			for _, r := range llm.RequestsOf(mockllm.KindChat) {
				if b := string(r.Body); strings.Contains(b, text) && strings.Contains(b, "channel_context") {
					body = b
					return true
				}
			}
			return false
		})
		return body
	}
	a := ask(first, "first-question")
	if !strings.Contains(a, "You are Quill (@") {
		t.Error("the chat's bot does not answer as itself")
	}
	b := ask(second, "second-question")
	if !strings.Contains(b, "You are Rook (@") || strings.Contains(b, "You are Quill (@") || strings.Contains(b, "first-question") {
		t.Error("the other bot answers as the first, or in its conversation")
	}
	a = ask(first, "third-question")
	if !strings.Contains(a, "You are Quill (@") || !strings.Contains(a, "first-question") || strings.Contains(a, "second-question") {
		t.Error("the first bot does not go on where it was")
	}
}
