//go:build e2e

package app

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// TestE2EHdcFileCards: a reply that hands over a file shows it as a card
// under the reply.
func TestE2EHdcFileCards(t *testing.T) {
	dir := t.TempDir()
	pdf := filepath.Join(dir, "sponsor-deck", "Magpie 赞助合作方案 2026（11 月版）.pdf")
	os.MkdirAll(filepath.Dir(pdf), 0o755)
	os.WriteFile(pdf, []byte("%PDF-1.4"), 0o644)
	hdcE2EFixture = func(fx *hdcFixture) {
		ts := time.Now().UTC().Format(time.RFC3339)
		items := []any{
			map[string]any{"id": "u1", "kind": "user", "text": "把你更新后的PDF发过来。", "time": ts},
			map[string]any{"id": "a1", "kind": "assistant", "time": ts,
				"text": "更新后的 PDF 已经导出，并在 Finder 里选中了：\n\n`" + pdf + "`\n\n以后发给赞助方就用这一份。"},
		}
		var chat map[string]any
		json.Unmarshal(fx.Chats["p2"], &chat)
		chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
		fx.Chats["p2"], _ = json.Marshal(chat)
	}
	t.Cleanup(func() { hdcE2EFixture = nil })
	e := hdcE2ESetup(t, true)
	tt := e.tt
	e.cur = "p2"
	tt.Frame()
	e.until(t, "the reply", func() bool { return tt.HasText("以后发给赞助方就用这一份。") })
	e.until(t, "the file card", func() bool { return tt.HasText("Document") })
	shot(t, tt, "hdc-filecard")
}

// TestE2EHdcSentFile: a file the agent sent with `alma send file` shows as
// a card under its steps, and the reply naming it adds no second one.
func TestE2EHdcSentFile(t *testing.T) {
	dir := t.TempDir()
	pdf := filepath.Join(dir, "Magpie 赞助合作方案 2026（11 月版）.pdf")
	os.WriteFile(pdf, []byte("%PDF-1.4"), 0o644)
	hdcE2EFixture = func(fx *hdcFixture) {
		ts := time.Now().UTC().Format(time.RFC3339)
		items := []any{
			map[string]any{"id": "u1", "kind": "user", "text": "把你更新后的PDF发过来。", "time": ts},
			map[string]any{"id": "t1", "kind": "tool", "time": ts, "tool": map[string]any{
				"id": "t1", "name": "Bash", "summary": "alma send file", "done": true,
				"result": "✅ Sent it", "input": map[string]any{"command": `alma send file "` + pdf + `" "更新后的版本"`}}},
			map[string]any{"id": "a1", "kind": "assistant", "time": ts, "text": "发过去了：`" + pdf + "`"},
		}
		var chat map[string]any
		json.Unmarshal(fx.Chats["p2"], &chat)
		chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
		fx.Chats["p2"], _ = json.Marshal(chat)
	}
	t.Cleanup(func() { hdcE2EFixture = nil })
	e := hdcE2ESetup(t, true)
	tt := e.tt
	e.cur = "p2"
	tt.Frame()
	e.until(t, "the reply", func() bool { return tt.HasText("发过去了：") })
	// What the agent said the file is, under its name.
	e.until(t, "the file card", func() bool { return tt.HasText("更新后的版本") })
	if n := len(tt.FindAll("更新后的版本")); n != 1 || !tt.HasText("Document") {
		t.Fatalf("%d cards, want 1: %q", n, tt.Texts())
	}
	shot(t, tt, "hdc-sentfile")
}

// TestE2EHdcSentCaptions: files, a picture and a video sent with a caption
// say what they are: on the card under the name, in full, and right under
// the picture.
func TestE2EHdcSentCaptions(t *testing.T) {
	dir := t.TempDir()
	// A page: a sidebar on a wide one, a heading, and rows of text.
	pic := func(name string, w, h int) string {
		m := image.NewRGBA(image.Rect(0, 0, w, h))
		fill := func(x, y, w, h int, v uint8) {
			draw.Draw(m, image.Rect(x, y, x+w, y+h), image.NewUniform(color.RGBA{v, v + 2, v + 5, 255}), image.Point{}, draw.Src)
		}
		fill(0, 0, w, h, 24)
		x := 28
		if w > h {
			fill(0, 0, w/5, h, 34)
			for y := 40; y < h-40; y += 56 {
				fill(28, y, w/5-56, 14, 62)
			}
			x += w / 5
		}
		fill(x, 44, (w-x)/3, 30, 210)
		for y := 120; y+72 < h; y += 96 {
			fill(x, y, w-x-28, 72, 40)
			fill(x+20, y+20, (w-x)/3, 12, 150)
			fill(x+20, y+42, (w-x)/2, 10, 86)
		}
		var b bytes.Buffer
		png.Encode(&b, m)
		path := filepath.Join(dir, name)
		os.WriteFile(path, b.Bytes(), 0o644)
		return path
	}
	file := func(name string) string {
		path := filepath.Join(dir, name)
		os.WriteFile(path, []byte("%PDF-1.4"), 0o644)
		return path
	}
	const (
		short = "首页改版后的样子，深色模式"
		long  = "第三季度各地区的销售额，按月分列。华东和华南分别涨了 18% 和 11%，西北在九月掉了一截，原因写在第 4 页；最后一页是下季度的预测和用到的假设。"
		tall  = "手机上的同一页"
		clip  = "从桌面切到手机的过程，十二秒，没有声音"
		sheet = "Raw numbers behind the report"
	)
	home, phone, video := pic("home.png", 1440, 900), pic("phone.png", 390, 844), file("handoff.mp4")
	sent := []struct{ path, caption string }{
		{home, short}, {phone, tall}, {video, clip},
		{file("Q3 销售报告.pdf"), long}, {file("q3-sales.xlsx"), sheet}, {file("notes.pdf"), ""},
	}
	hdcE2EFixture = func(fx *hdcFixture) {
		ts := time.Now().UTC().Format(time.RFC3339)
		out := ""
		for _, s := range sent {
			out += "✅ Sent " + s.path + " to the user: it shows in their Alma chat as a file they can open.\n"
			if s.caption != "" {
				out += "Caption: " + s.caption + "\n"
			}
		}
		items := []any{
			map[string]any{"id": "u1", "kind": "user", "text": "把报告和截图发我。", "time": ts},
			map[string]any{"id": "t1", "kind": "tool", "time": ts, "tool": map[string]any{
				"id": "t1", "name": "Bash", "summary": "sh send.sh", "done": true, "result": out, "input": map[string]any{"command": "sh send.sh"}}},
			map[string]any{"id": "a1", "kind": "assistant", "time": ts, "text": "都发过去了。"},
		}
		var chat map[string]any
		json.Unmarshal(fx.Chats["p2"], &chat)
		chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
		fx.Chats["p2"], _ = json.Marshal(chat)
	}
	hdcE2EMux = func(m *http.ServeMux) {
		serve := func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, r.URL.Query().Get("path")) }
		m.HandleFunc("/api/herdr/file", serve)
		m.HandleFunc("/api/herdr/sent", serve)
	}
	t.Cleanup(func() { hdcE2EFixture, hdcE2EMux = nil, nil })
	for _, dark := range []bool{true, false} {
		e := hdcE2ESetup(t, dark)
		e.a.client = api.NewClient(e.url)
		tt := e.tt
		tt.SetSize(1280, 1560)
		e.cur = "p2"
		tt.Frame()
		e.until(t, "the reply", func() bool { return tt.HasText("都发过去了。") })
		for _, s := range sent {
			if s.caption != "" {
				e.until(t, s.caption, func() bool { return tt.HasText(s.caption) })
			}
		}
		e.until(t, "the uncaptioned file's kind", func() bool { return tt.HasText("Document") })
		e.until(t, "both pictures", func() bool {
			n := 0
			for _, th := range e.a.gw().thumbs {
				if th.src != nil {
					n++
				}
			}
			return n >= 2
		})
		// Each caption is right under its own picture or video, level with
		// its left edge.
		player, ok := tt.Find("Video")
		if !ok {
			t.Fatal("no player for the video")
		}
		under, _ := tt.Find(clip)
		if gap := under.Y - (player.Y + player.H); gap < 0 || gap > 12 || under.X < player.X || under.X > player.X+8 {
			t.Errorf("the video's caption is at %+v, its player at %+v", under, player)
		}
		name, _ := tt.Find("Q3 销售报告.pdf")
		body, _ := tt.Find(long)
		if body.H < 30 || body.Y < name.Y+name.H-1 {
			t.Errorf("a long caption is not whole under the name: %+v under %+v", body, name)
		}
		e.idle(400 * time.Millisecond)
		shot(t, tt, "hdc-sentcaptions-"+map[bool]string{true: "dark", false: "light"}[dark])
	}
}

// TestE2EHdcSentPicturesOnADrive: pictures sent from an external drive show,
// though the pictures' route refuses what is outside the home folder, and
// one deleted since is a card. All six of a chat's were blank rows: a gap
// five times the usual between the steps and the reply (PM-812).
func TestE2EHdcSentPicturesOnADrive(t *testing.T) {
	dir := t.TempDir()
	var sent []string
	for i, name := range []string{"overview.png", "win-a.png", "gone.png"} {
		path := filepath.Join(dir, name)
		sent = append(sent, path)
		if name == "gone.png" {
			continue
		}
		m := image.NewRGBA(image.Rect(0, 0, 640, 400))
		draw.Draw(m, m.Bounds(), image.NewUniform(color.RGBA{uint8(60 + 90*i), 110, 150, 255}), image.Point{}, draw.Src)
		var b bytes.Buffer
		png.Encode(&b, m)
		os.WriteFile(path, b.Bytes(), 0o644)
	}
	captions := []string{"总览：四种卡片放在一起", "A 一行（推荐）", "已经删掉的那张"}
	hdcE2EFixture = func(fx *hdcFixture) {
		ts := time.Now().UTC().Format(time.RFC3339)
		out := "true\n"
		for i, path := range sent {
			out += "✅ Sent " + path + " to the user: it shows in their Alma chat as a file they can open.\nCaption: " + captions[i] + "\n"
		}
		items := []any{
			map[string]any{"id": "u1", "kind": "user", "text": "图呢？", "time": ts},
			map[string]any{"id": "t1", "kind": "tool", "time": ts, "tool": map[string]any{
				"id": "t1", "name": "Bash", "summary": "sh send.sh", "done": true, "result": out, "input": map[string]any{"command": "sh send.sh"}}},
			map[string]any{"id": "a1", "kind": "assistant", "time": ts, "text": "现在都发到这个聊天里了。"},
		}
		var chat map[string]any
		json.Unmarshal(fx.Chats["p2"], &chat)
		chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
		fx.Chats["p2"], _ = json.Marshal(chat)
	}
	hdcE2EMux = func(m *http.ServeMux) {
		m.HandleFunc("/api/herdr/file", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "not a place agents keep images", http.StatusForbidden)
		})
		m.HandleFunc("/api/herdr/sent", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("pane") == "" {
				t.Errorf("asked without its pane: %s", r.URL)
			}
			http.ServeFile(w, r, r.URL.Query().Get("path"))
		})
	}
	t.Cleanup(func() { hdcE2EFixture, hdcE2EMux = nil, nil })
	e := hdcE2ESetup(t, true)
	e.a.client = api.NewClient(e.url)
	tt := e.tt
	tt.SetSize(1280, 1100)
	e.cur = "p2"
	tt.Frame()
	e.until(t, "the reply", func() bool { return tt.HasText("现在都发到这个聊天里了。") })
	e.until(t, "both pictures", func() bool {
		n := 0
		for k, th := range e.a.gw().thumbs {
			if th.src != nil && strings.Contains(k, "/api/herdr/sent?") {
				n++
			}
		}
		return n == 2
	})
	for _, s := range captions {
		e.until(t, s, func() bool { return tt.HasText(s) })
	}
	e.until(t, "the deleted one's card", func() bool { return tt.HasText("gone.png") })
	if tt.HasText("overview.png") {
		t.Error("a picture that shows has a card too")
	}
	e.idle(400 * time.Millisecond)
	// Whole pictures over their captions, and no blank after the last one.
	first, _ := tt.Find(captions[0])
	second, _ := tt.Find(captions[1])
	if d := second.Y - (first.Y + first.H); d < 200 {
		t.Errorf("no room for the second picture: its caption is %.0f under the first's", d)
	}
	card, _ := tt.Find(captions[2])
	reply, _ := tt.Find("现在都发到这个聊天里了。")
	if d := reply.Y - (card.Y + card.H); d < 0 || d > 40 {
		t.Errorf("%.0f between the last file and the reply", d)
	}
	shot(t, tt, "hdc-sentdrive")
}

// TestE2EHdcSentWidget: a page the agent sent with `alma send widget` is
// drawn in the chat under its steps, titled, as a widgetRenderer call is
// in Alma's own chat, not shown as a file card.
func TestE2EHdcSentWidget(t *testing.T) {
	dir := t.TempDir()
	page := filepath.Join(dir, "downloads.html")
	os.WriteFile(page, []byte(`<style>.n{font:600 28px var(--font-sans);color:var(--foreground)}</style><div class="n" id="n">0</div><button onclick="n.textContent=+n.textContent+1">Add one</button>`), 0o644)
	hdcE2EFixture = func(fx *hdcFixture) {
		ts := time.Now().UTC().Format(time.RFC3339)
		items := []any{
			map[string]any{"id": "u1", "kind": "user", "text": "画个计数器给我看看。", "time": ts},
			map[string]any{"id": "t1", "kind": "tool", "time": ts, "tool": map[string]any{
				"id": "t1", "name": "Bash", "summary": "alma send widget", "done": true,
				"result": "✅ Sent it", "input": map[string]any{"command": `alma send widget "` + page + `" "Counter"`}}},
			map[string]any{"id": "a1", "kind": "assistant", "time": ts, "text": "计数器在上面，点按钮加一。"},
		}
		var chat map[string]any
		json.Unmarshal(fx.Chats["p2"], &chat)
		chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
		fx.Chats["p2"], _ = json.Marshal(chat)
	}
	t.Cleanup(func() { hdcE2EFixture = nil })
	e := hdcE2ESetup(t, true)
	tt := e.tt
	e.cur = "p2"
	tt.Frame()
	e.until(t, "the reply", func() bool { return tt.HasText("计数器在上面，点按钮加一。") })
	e.until(t, "the widget's title", func() bool { return tt.HasText("Counter") })
	if tt.HasText("downloads.html") {
		t.Fatal("the widget shows as a file card")
	}
	var w *bpgWidget
	for k, x := range e.a.bpg().widgets {
		if strings.HasPrefix(k, "hdc-widget:") {
			w = x
		}
	}
	if w == nil || !strings.HasPrefix(w.thread, "hdc:") || w.prompt == nil || !strings.Contains(w.html, "Add one") {
		t.Fatalf("the widget: %+v", w)
	}
	shot(t, tt, "hdc-sentwidget")
}

// hdcE2EWidgetCalls are `alma send widget` calls for each path, titled.
func hdcE2EWidgetCalls(fx *hdcFixture, reply string, pages [][2]string) {
	ts := time.Now().UTC().Format(time.RFC3339)
	items := []any{map[string]any{"id": "u1", "kind": "user", "text": "做几个页面给我看看。", "time": ts}}
	for i, pg := range pages {
		id := "t" + string(rune('1'+i))
		items = append(items, map[string]any{"id": id, "kind": "tool", "time": ts, "tool": map[string]any{
			"id": id, "name": "Bash", "summary": "alma send widget", "done": true,
			"result": "✅ Sent " + pg[0] + " to the user: their Alma chat draws it as a live widget.",
			"input":  map[string]any{"command": `alma send widget "` + pg[0] + `" "` + pg[1] + `"`}}})
	}
	items = append(items, map[string]any{"id": "a1", "kind": "assistant", "time": ts, "text": reply})
	var chat map[string]any
	json.Unmarshal(fx.Chats["p2"], &chat)
	chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
	fx.Chats["p2"], _ = json.Marshal(chat)
}

// TestE2EHdcSentWidgetRemote: a page an agent on another computer sent
// comes from that computer's server and is drawn here; one deleted there,
// or over 1 MB, leaves a quiet note in its place, never nothing (email: a
// MacBook driving a Mac mini's herdr saw no widget, placeholder or error).
func TestE2EHdcSentWidgetRemote(t *testing.T) {
	hdcWidgetFilesMu.Lock()
	hdcWidgetFiles = map[string]*hdcWidgetFile{}
	hdcWidgetFilesMu.Unlock()
	const dir = "/Users/mini-user/pages/"
	demo, gone, big := dir+"demo.html", dir+"gone.html", dir+"big.html"
	for _, p := range []string{demo, gone, big} {
		if _, err := os.Stat(p); err == nil {
			t.Skipf("%s is on this computer", p)
		}
	}
	var asked atomic.Int32
	hdcE2EMux = func(m *http.ServeMux) {
		m.HandleFunc("/api/herdr/sent", func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			asked.Add(1)
			switch {
			case q.Get("pane") != "p2":
				http.Error(w, `{"error":"not a file this pane's agent sent"}`, 404)
			case q.Get("path") == demo:
				w.Write([]byte(`<style>.n{font:600 28px var(--font-sans);color:var(--foreground)}</style><div class="n">Demo from the mini</div>`))
			case q.Get("path") == big:
				w.Write([]byte(strings.Repeat("x", hdcWidgetLimit+1)))
			default:
				http.Error(w, `{"error":"not found"}`, 404)
			}
		})
	}
	hdcE2ESel = func(s *hdcSel) {
		s.HostID, s.HostName, s.Remote = "mini", "Mac mini", true
		s.Backend = herdr.NewChatBackend("mini", s.Backend.Base)
	}
	hdcE2EFixture = func(fx *hdcFixture) {
		hdcE2EWidgetCalls(fx, "三个页面都发了。", [][2]string{{demo, "Demo"}, {gone, "Gone"}, {big, "Big"}})
	}
	t.Cleanup(func() { hdcE2EFixture, hdcE2EMux, hdcE2ESel = nil, nil, nil })
	e := hdcE2ESetup(t, true)
	tt := e.tt
	e.cur = "p2"
	tt.Frame()
	e.until(t, "the reply", func() bool { return tt.HasText("三个页面都发了。") })
	e.until(t, "the remote page", func() bool {
		for k, w := range e.a.bpg().widgets {
			if strings.HasPrefix(k, "hdc-widget:mini:p2:") && strings.Contains(w.html, "Demo from the mini") {
				return true
			}
		}
		return false
	})
	e.until(t, "the deleted page's note", func() bool { return tt.HasText("gone.html is no longer on Mac mini") })
	e.until(t, "the big page's note", func() bool { return tt.HasText("big.html is over 1 MB, too big to show here") })
	for _, s := range []string{"Demo", "Gone", "Big"} {
		if !tt.HasText(s) {
			t.Errorf("no title %q", s)
		}
	}
	if n := asked.Load(); n < 3 {
		t.Fatalf("asked the other computer %d times, want one per page", n)
	}
	shot(t, tt, "hdc-sentwidget-remote")
}

// TestE2EHdcSentWidgetLocalNotes: this computer's page, deleted or over
// 1 MB, leaves the same note.
func TestE2EHdcSentWidgetLocalNotes(t *testing.T) {
	hdcWidgetFilesMu.Lock()
	hdcWidgetFiles = map[string]*hdcWidgetFile{}
	hdcWidgetFilesMu.Unlock()
	dir := t.TempDir()
	gone, big := filepath.Join(dir, "gone.html"), filepath.Join(dir, "big.html")
	os.WriteFile(big, make([]byte, hdcWidgetLimit+1), 0o644)
	hdcE2EFixture = func(fx *hdcFixture) {
		hdcE2EWidgetCalls(fx, "两个页面都发了。", [][2]string{{gone, "Gone"}, {big, "Big"}})
	}
	t.Cleanup(func() { hdcE2EFixture = nil })
	e := hdcE2ESetup(t, true)
	tt := e.tt
	e.cur = "p2"
	tt.Frame()
	e.until(t, "the reply", func() bool { return tt.HasText("两个页面都发了。") })
	e.until(t, "the deleted page's note", func() bool { return tt.HasText("gone.html is no longer on this computer") })
	e.until(t, "the big page's note", func() bool { return tt.HasText("big.html is over 1 MB, too big to show here") })
	for k := range e.a.bpg().widgets {
		if strings.HasPrefix(k, "hdc-widget:") {
			t.Fatalf("a widget drawn for %s", k)
		}
	}
	shot(t, tt, "hdc-sentwidget-local-notes")
}

// TestE2EHdcSentVideoAndFileRemote: videos and non-image files sent with
// `alma send video|file` in a remote herdr pane show in the chat — videos as
// inline players proxied from the remote host's /api/herdr/sent, and other
// files as clickable file cards instead of being skipped when sel.Remote.
func TestE2EHdcSentVideoAndFileRemote(t *testing.T) {
	const (
		vidA = "/tmp/remote-ichor/promo_A.mp4"
		vidB = "/tmp/remote-ichor/promo_B.mp4"
		pdf  = "/tmp/remote-ichor/brief.pdf"
	)
	hdcE2EMux = func(m *http.ServeMux) {
		m.HandleFunc("/api/herdr/sent", func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if q.Get("pane") != "p2" {
				http.NotFound(w, r)
				return
			}
			switch q.Get("path") {
			case vidA, vidB:
				w.Header().Set("Content-Type", "video/mp4")
				w.Header().Set("Accept-Ranges", "bytes")
				_, _ = w.Write([]byte("fake-mp4"))
			case pdf:
				w.Header().Set("Content-Type", "application/pdf")
				_, _ = w.Write([]byte("%PDF-1.4"))
			default:
				http.NotFound(w, r)
			}
		})
	}
	hdcE2ESel = func(s *hdcSel) {
		s.HostID, s.HostName, s.Remote = "mini", "Mac mini", true
		s.Backend = herdr.NewChatBackend("mini", s.Backend.Base)
	}
	hdcE2EFixture = func(fx *hdcFixture) {
		ts := time.Now().UTC().Format(time.RFC3339)
		items := []any{
			map[string]any{"id": "u1", "kind": "user", "text": "把两个视频和文档发过来。", "time": ts},
			map[string]any{"id": "t1", "kind": "tool", "time": ts, "tool": map[string]any{
				"id": "t1", "name": "Bash", "summary": "Send videos and brief", "done": true,
				"result": "✅ Sent " + vidA + " to the user: it shows in their Alma chat as a file they can open.\r\n" +
					"✅ Sent " + vidB + " to the user: it shows in their Alma chat as a file they can open.\r\n" +
					"✅ Sent " + pdf + " to the user: it shows in their Alma chat as a file they can open.\r\n",
				"input": map[string]any{"command": `alma send video "` + vidA + `" && alma send video "` + vidB + `" && alma send file "` + pdf + `"`},
			}},
			map[string]any{"id": "a1", "kind": "assistant", "time": ts, "text": "已发送两个宣传片视频和文档。"},
		}
		var chat map[string]any
		json.Unmarshal(fx.Chats["p2"], &chat)
		chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
		fx.Chats["p2"], _ = json.Marshal(chat)
	}
	t.Cleanup(func() { hdcE2EFixture, hdcE2EMux, hdcE2ESel = nil, nil, nil })
	e := hdcE2ESetup(t, true)
	tt := e.tt
	e.cur = "p2"
	tt.Frame()
	e.until(t, "the reply", func() bool { return tt.HasText("已发送两个宣传片视频和文档。") })
	e.until(t, "the remote pdf card", func() bool { return tt.HasText("brief.pdf") && tt.HasText("Document") })
	e.until(t, "both remote inline videos", func() bool {
		var sawA, sawB bool
		for k, v := range e.a.apS().vids {
			if !strings.HasPrefix(k, "hdc-vid:") || v.err != "" || v.web == nil {
				continue
			}
			if strings.Contains(v.src, "promo_A.mp4") && strings.Contains(v.src, "%2Fapi%2Fherdr%2Fsent") {
				sawA = true
			}
			if strings.Contains(v.src, "promo_B.mp4") && strings.Contains(v.src, "%2Fapi%2Fherdr%2Fsent") {
				sawB = true
			}
		}
		return sawA && sawB
	})
	shot(t, tt, "hdc-sentvideo-remote")
}
