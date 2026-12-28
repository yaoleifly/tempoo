package pluginchannels

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const png = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"

// with sends a message that has attachments, first without them as the plugin's
// host does. files: name → content; "" stands for one that could not be had.
func (r *rig) with(chat, text string, mentioned bool, files ...[3]string) (first, then, dir string) {
	r.t.Helper()
	nextID++
	dir, err := os.MkdirTemp("", dirPrefix)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { os.RemoveAll(dir) })
	var told, got []string
	for i, f := range files {
		told = append(told, fmt.Sprintf(`{"kind":%q,"name":%q}`, f[0], f[1]))
		if f[2] == "" {
			got = append(got, fmt.Sprintf(`{"kind":%q,"name":%q,"error":"its address answered 404"}`, f[0], f[1]))
			continue
		}
		path := filepath.Join(dir, fmt.Sprint(i))
		if err := os.WriteFile(path, []byte(f[2]), 0o600); err != nil {
			r.t.Fatal(err)
		}
		got = append(got, fmt.Sprintf(`{"kind":%q,"name":%q,"path":%q,"size":%d}`, f[0], f[1], path, len(f[2])))
	}
	post := func(more string, list []string) string {
		code, out := r.post(fmt.Sprintf(`{"op":"receive","channel":%q,"message":{"id":"f%d","chatId":%q,"kind":"group","sender":{"id":"42","name":"Lin"},"text":%q,"mentioned":%v,"attachments":[%s]%s}}`,
			qq, nextID, chat, text, mentioned, strings.Join(list, ","), more))
		if code != 200 {
			r.t.Fatalf("receive: %d %s", code, out)
		}
		v, _ := jsonx.Parse([]byte(out))
		o, _ := jsonx.AsObject(v)
		return str(o, "result")
	}
	if first = post("", told); first != "fetch" {
		return first, "", dir
	}
	return first, post(fmt.Sprintf(`,"ready":true,"dir":%q`, dir), got), dir
}

func gone(path string) bool {
	_, err := os.Stat(path)
	return os.IsNotExist(err)
}

// Nothing of a chat that gets no answer is ever loaded.
func TestFilesAreAskedForOnlyWhenTheMessageIsTaken(t *testing.T) {
	r := newRig(t, "")
	first, _, _ := r.with("100", "look", true, [3]string{Image, "a.png", png})
	eq(t, first, "waiting")
	r.allow(group("100", ""))
	first, _, _ = r.with("100", "look", false, [3]string{Image, "a.png", png})
	eq(t, first, "ignored")

	var turn Turn
	r.run = func(_ context.Context, _ string, got Turn) (string, error) {
		turn = got
		if len(got.Files) != 1 || gone(got.Files[0].Path) {
			t.Errorf("files during the turn: %+v", got.Files)
		}
		return "seen", nil
	}
	first, then, dir := r.with("100", "look", true, [3]string{Image, "a.png", png})
	eq(t, first+" "+then, "fetch queued")
	r.idle()
	eq(t, turn.Files[0].Mime, "image/png")
	if !strings.HasSuffix(turn.Text, "look") {
		t.Errorf("text %q", turn.Text)
	}
	if !gone(dir) {
		t.Error("the files are still there after the turn")
	}
}

// What a guest's chat cannot open is named; what the bytes are counts, not
// what the message says.
func TestWhatEachFileBecomes(t *testing.T) {
	r := newRig(t, group("100", ""))
	var turn Turn
	r.run = func(_ context.Context, _ string, got Turn) (string, error) { turn = got; return "ok", nil }
	files := [][3]string{
		{Voice, "", "said:see you at nine"}, {Image, "b.png", "<html>"}, {Plain, "c.zip", "PK\x03\x04"},
		{Plain, "notes.md", "# Plan"}, {Image, "gone.png", ""}, {Plain, "photo.dat", png},
	}
	r.with("100", "", true, files...)
	r.idle()
	for _, want := range []string{"[Voice message] see you at nine", "it is not a picture that can be read",
		"cannot be opened in this chat", "not received, its address answered 404"} {
		if !strings.Contains(turn.Text, want) {
			t.Errorf("no %q in %q", want, turn.Text)
		}
	}
	var names []string
	for _, f := range turn.Files {
		names = append(names, f.Name+" "+f.Mime)
	}
	eq(t, strings.Join(names, ", "), "notes.md application/octet-stream, photo.dat image/png")

	// With tools the archive is the agent's to unpack.
	r.allow(group("100", `,"tools":true`))
	r.with("100", "unpack", true, files[2])
	r.idle()
	if len(turn.Files) != 1 || turn.Files[0].Name != "c.zip" {
		t.Errorf("with tools: %+v", turn.Files)
	}
}

func TestBadAttachments(t *testing.T) {
	r := newRig(t, group("100", ""))
	dir, err := os.MkdirTemp("", dirPrefix)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	secret := filepath.Join(t.TempDir(), "secret.txt")
	for _, m := range []string{
		`"attachments":[{"kind":"sticker"}]`,
		`"attachments":[null]`,
		`"attachments":[` + strings.Repeat(`{"kind":"file"},`, maxFiles) + `{"kind":"file"}]`,
		fmt.Sprintf(`"ready":true,"dir":%q,"attachments":[{"kind":"file","path":%q}]`, dir, secret),
		fmt.Sprintf(`"ready":true,"dir":%q,"attachments":[{"kind":"file","path":%q}]`, filepath.Dir(secret), secret),
		fmt.Sprintf(`"ready":true,"dir":%q,"attachments":[{"kind":"file"}]`, dir),
	} {
		if code, out := r.post(`{"op":"receive","channel":"` + qq + `","message":{"id":"1","chatId":"100","kind":"group","sender":{"id":"3"},"mentioned":true,` + m + `}}`); code != 400 {
			t.Errorf("%s: %d %s", cut(m, 80), code, out)
		}
	}
}

func (r *rig) can(more string) {
	r.t.Helper()
	if code, out := r.post(`{"op":"register","channel":"` + qq + `","plugin":"qq-bridge","name":"QQ"` + more + `}`); code != 200 {
		r.t.Fatalf("register: %d %s", code, out)
	}
}

func file(t *testing.T, kind, name, content string) File {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := FileFor(kind, path)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// sentWords is what went out, one line each: "text|kind name|reply".
func (r *rig) sentWords() string {
	var out []string
	for _, o := range r.sent {
		var files []string
		for _, f := range o.Files {
			files = append(files, f.Kind+" "+f.Name)
		}
		out = append(out, fmt.Sprintf("%s|%s|%v", o.Text, strings.Join(files, ","), o.ReplyTo != ""))
	}
	r.sent = nil
	return strings.Join(out, "\n")
}

func TestAnswerWithFiles(t *testing.T) {
	r := newRig(t, group("100", ""))
	r.files = []File{file(t, Image, "chart.png", png)}
	r.say("100", "group", "draw", true)
	r.idle()
	eq(t, r.sentWords(), "answer\n\n[Image \"chart.png\" could not be sent here.]||true")

	r.can(`,"accepts":["image"]`)
	r.say("100", "group", "draw", true)
	r.idle()
	eq(t, r.sentWords(), "answer||true\n|image chart.png|false")

	// Nothing but a picture answers the message itself.
	r.run = func(context.Context, string, Turn) (string, error) { return "", nil }
	r.say("100", "group", "draw", true)
	r.idle()
	eq(t, r.sentWords(), "|image chart.png|true")
}

func TestPush(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, group("100", ""))
	picture, sound := file(t, Image, "chart.png", png), file(t, Voice, "hi.mp3", "ID3")
	try := func(chat, text string, files ...File) string {
		if err := r.s.Push(ctx, qq, chat, text, files); err != nil {
			return err.Error()
		}
		return "ok"
	}
	eq(t, try("100", "report"), "ok")
	eq(t, r.sentWords(), "report||false")
	for want, got := range map[string]string{
		"not allowed":      try("200", "report"),
		"takes only text":  try("100", "look", picture),
		"nothing to send":  try("100", "  "),
		"is not running":   fmt.Sprint(r.s.Push(ctx, "plugin:other:x", "100", "report", nil)),
		"QQ takes at most": func() string { r.can(`,"accepts":["image","file"],"maxBytes":10`); return try("100", "look", picture) }(),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
	eq(t, r.sentWords(), "")

	r.can(`,"accepts":["image","file"]`)
	eq(t, try("100", "look", picture), "ok")
	eq(t, try("100", "", sound), "ok")
	eq(t, r.sentWords(), "look|image chart.png|false\n|file hi.mp3|false")

	b := string(jsonx.Marshal(r.s.Status(ctx)))
	if !strings.Contains(b, `"address":"`+qq+`/100"`) || !strings.Contains(b, `"accepts":["image","file"]`) {
		t.Errorf("status %s", b)
	}
}

func TestAddress(t *testing.T) {
	for _, c := range [][2]string{{"", "42"}, {"10001", "42"}, {"", "a/b"}, {"10001", "a/b"}} {
		channel, chat, ok := SplitAddress(Address(qq, Key(c[0], c[1])))
		account, id := SplitKey(chat)
		if !ok || channel != qq || account != c[0] || id != c[1] {
			t.Errorf("%v: %q %q %q %v", c, channel, account, id, ok)
		}
	}
	for _, s := range []string{"", "42", "telegram/42", qq, qq + "/", "plugin:x/42"} {
		if _, _, ok := SplitAddress(s); ok {
			t.Errorf("%q is taken for an address", s)
		}
	}
}

// Only files the turn made go out: a path in the answer, another address or a
// way out of the gallery is nothing.
func TestAnswerFiles(t *testing.T) {
	root := t.TempDir()
	gallery := filepath.Join(root, "gallery")
	if err := os.Mkdir(gallery, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(gallery, "abc.png"), filepath.Join(root, "secret.png")} {
		if err := os.WriteFile(p, []byte(png), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	part := func(url, more string) string { return fmt.Sprintf(`{"type":"file","url":%q%s}`, url, more) }
	v, err := jsonx.Parse([]byte("[" + strings.Join([]string{
		`{"type":"text","text":"see /etc/passwd"}`,
		part("http://localhost:23001/api/gallery/cache/abc.png", `,"mediaType":"image/png"`),
		part("data:image/png;base64,"+base64.StdEncoding.EncodeToString([]byte(png)), `,"mediaType":"image/png","filename":"b.png"`),
		part("http://localhost:23001/api/gallery/cache/abc.png", `,"mediaType":"image/png","parentToolCallId":"x"`),
		part("http://localhost:23001/api/gallery/cache/../secret.png", ""),
		part("http://evil.example/api/gallery/cache/abc.png", ""),
		part("file://"+filepath.Join(root, "secret.png"), ""),
		part(filepath.Join(root, "secret.png"), ""),
	}, ",") + "]"))
	if err != nil {
		t.Fatal(err)
	}
	files, done := AnswerFiles(v.([]any), gallery)
	names := []string{}
	for _, f := range files {
		names = append(names, f.Kind+" "+f.Name)
	}
	if !slices.Equal(names, []string{"image image.png", "image b.png"}) || done == nil {
		t.Fatalf("%q", names)
	}
	done()
	if !gone(files[1].Path) || gone(files[0].Path) {
		t.Error("done removes what was unpacked, and only that")
	}
}

// What does not come through is said, and does not hold the rest up.
func TestWhatIsLeftOutIsNamed(t *testing.T) {
	room := int64(maxTurnBytes)
	big := File{Kind: Plain, Name: "a.txt", Mime: "text/plain", Size: 20 << 20}
	text, files := Message{Text: "look", Files: []File{{Kind: Voice}, big, big, {Kind: Plain, Name: "b.txt", Mime: "text/plain", Size: 9}}}.words(false, false, &room)
	for _, want := range []string{"look\n", "it could not be turned into text", "20.0 MB, left out: too much for one message"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in %q", want, text)
		}
	}
	if len(files) != 2 || files[1].Name != "b.txt" || room != 10<<20-9 {
		t.Errorf("files %+v, room %d", files, room)
	}
}
