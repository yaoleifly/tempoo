package turns

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/attachments"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

type fakeFilesBridge struct {
	fakeHistoryNodeBridge
	record  bool
	threads []string
}

func (f *fakeFilesBridge) RecordTurnFiles(_ context.Context, threadID string) bool {
	f.threads = append(f.threads, threadID)
	return f.record
}

func g247PNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// G247: a history with gallery-cache file parts runs processFilePartsToText,
// the path notes and the record in Go; a file not on disk or a recorder
// that fails leaves it all to Node.
func TestG247HistoryFilesInGo(t *testing.T) {
	gallery, att := t.TempDir(), t.TempDir()
	pic := g247PNG(t)
	clip := bytes.Repeat([]byte("v"), 3000)
	for name, b := range map[string][]byte{"upload-pic": pic, "upload-clip": clip, "upload-aud": []byte("ID3"), "inline-a": pic} {
		if err := os.WriteFile(filepath.Join(gallery, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const base = "http://localhost:23001/api/gallery/cache/"
	messages := func(pic string) string {
		return `[{"id":"u","role":"user","parts":[{"type":"text","text":"look"},` +
			`{"type":"file","mediaType":"image/jpeg","filename":"pic.jpg","url":"` + base + pic + `"},` +
			`{"type":"file","mediaType":"video/mp4","filename":"clip.mp4","url":"` + base + `upload-clip"},` +
			`{"type":"file","mediaType":"audio/mpeg","url":"` + base + `upload-aud"}]},` +
			`{"id":"a","role":"assistant","parts":[{"type":"text","text":"here"},{"type":"file","mediaType":"image/webp","url":"` + base + `inline-a"}]},` +
			`{"id":"u2","role":"user","parts":[{"type":"text","text":"again"}]}]`
	}
	g, _ := json.Marshal(gallery)
	a, _ := json.Marshal(att)
	body := func(msgs string, record bool) json.RawMessage {
		rec := "false"
		if record {
			rec = "true"
		}
		return json.RawMessage(`{"messages":` + msgs + `,"readTools":[],"visionInput":true,"galleryCacheDir":` + string(g) +
			`,"imageOffloadAt":100,"attachmentsDir":` + string(a) + `,"files":true,"recordAttachments":` + rec + `}`)
	}
	node := json.RawMessage(`[{"role":"user","content":"node"}]`)

	b := &fakeFilesBridge{fakeHistoryNodeBridge: fakeHistoryNodeBridge{out: node}, record: true}
	p := nodebridge.TurnPrepareResponse{TurnID: "t", ThreadID: "th", HistoryInGo: body(messages("upload-pic"), true)}
	if err := applyHistoryInGo(context.Background(), b, &p); err != nil {
		t.Fatal(err)
	}
	if b.calls != 0 || len(b.threads) != 1 || b.threads[0] != "th" {
		t.Fatalf("node calls=%d recorded=%v: %s", b.calls, b.threads, p.ModelMessages)
	}
	var got []struct {
		Role    string `json:"role"`
		Content []struct {
			Type      string `json:"type"`
			Text      string `json:"text"`
			MediaType string `json:"mediaType"`
			Data      any    `json:"data"`
		} `json:"content"`
	}
	if err := json.Unmarshal(p.ModelMessages, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || len(got[0].Content) != 4 || len(got[1].Content) != 2 {
		t.Fatalf("shape: %s", p.ModelMessages)
	}
	u := got[0].Content
	picURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pic)
	if u[1].Type != "file" || u[1].MediaType != "image/png" || u[1].Data != picURL {
		t.Errorf("user image: %+v", u[1])
	}
	f, ok := attachments.PrepareTurnFile(att, pic, "pic.jpg", "image/png")
	if !ok {
		t.Fatal("PrepareTurnFile")
	}
	picPath := f.Path
	wantNote := `[Attachment saved: "pic.jpg" (image/png, 3x2, 1 KB) from the user is at ` + picPath + `. Open it with Read when you can see images; when you hand this work to another agent (alma herdr new/send, alma personal dispatch), put this path in the task.]`
	if u[2].Type != "text" || u[2].Text != wantNote {
		t.Errorf("path note:\n got %q\nwant %q", u[2].Text, wantNote)
	}
	if !strings.HasPrefix(u[3].Text, `[Attachment "clip.mp4" (video/mp4, 3 KB) was uploaded by the user and saved to: `+att) ||
		!strings.HasSuffix(u[3].Text, "\nRead or process it from that path with your tools; when you hand this work to another agent (alma herdr new/send, alma personal dispatch), put this path in the task.]") {
		t.Errorf("saved note: %q", u[3].Text)
	}
	if _, err := os.Stat(picPath); err != nil {
		t.Errorf("not written: %v", err)
	}
	if as := got[1].Content[1]; as.MediaType != "image/png" || as.Data != picURL {
		t.Errorf("assistant file: %+v", as)
	}

	// A video the assistant sent is told as its path, never inlined: it would
	// go along with every request, and every tool call (postmortem 604).
	sent := `[{"id":"a","role":"assistant","parts":[{"type":"text","text":"done"},{"type":"file","mediaType":"video/mp4","filename":"cut.mp4","url":"` + base + `upload-clip"}]},` +
		`{"id":"u","role":"user","parts":[{"type":"text","text":"run echo probe"}]}]`
	b = &fakeFilesBridge{fakeHistoryNodeBridge: fakeHistoryNodeBridge{out: node}, record: true}
	p = nodebridge.TurnPrepareResponse{TurnID: "t", ThreadID: "th", HistoryInGo: body(sent, false)}
	if err := applyHistoryInGo(context.Background(), b, &p); err != nil || b.calls != 0 {
		t.Fatalf("sent video: node calls=%d %v", b.calls, err)
	}
	got = nil
	if err := json.Unmarshal(p.ModelMessages, &got); err != nil {
		t.Fatal(err)
	}
	video, ok := attachments.PrepareTurnFile(att, clip, "cut.mp4", "video/mp4")
	if !ok {
		t.Fatal("PrepareTurnFile")
	}
	if n := got[0].Content[1]; n.Type != "text" || n.Text != `[File sent to the user: "cut.mp4" (video/mp4, 3 KB). A copy is at: `+video.Path+`]` {
		t.Errorf("sent video: %+v", n)
	}
	if b, err := os.ReadFile(video.Path); err != nil || !bytes.Equal(b, clip) {
		t.Errorf("sent video not saved: %v", err)
	}

	// A file not on disk: Node runs it all (Node fetches it), unrecorded.
	b = &fakeFilesBridge{fakeHistoryNodeBridge: fakeHistoryNodeBridge{out: node}, record: true}
	p = nodebridge.TurnPrepareResponse{TurnID: "t", ThreadID: "th", HistoryInGo: body(messages("upload-gone"), true)}
	if err := applyHistoryInGo(context.Background(), b, &p); err != nil || b.calls != 1 || len(b.threads) != 0 {
		t.Fatalf("missing file: node calls=%d recorded=%v %v", b.calls, b.threads, err)
	}
	// The recorder fails: Node runs it.
	b = &fakeFilesBridge{fakeHistoryNodeBridge: fakeHistoryNodeBridge{out: node}}
	p = nodebridge.TurnPrepareResponse{TurnID: "t", ThreadID: "th", HistoryInGo: body(messages("upload-pic"), true)}
	if err := applyHistoryInGo(context.Background(), b, &p); err != nil || b.calls != 1 {
		t.Fatalf("recorder failed: node calls=%d %v", b.calls, err)
	}
	// Nothing to record: no recorder needed.
	nb := &fakeHistoryNodeBridge{out: node}
	p = nodebridge.TurnPrepareResponse{TurnID: "t", ThreadID: "th", HistoryInGo: body(messages("upload-pic"), false)}
	if err := applyHistoryInGo(context.Background(), nb, &p); err != nil || nb.calls != 0 {
		t.Fatalf("no record: node calls=%d %v", nb.calls, err)
	}
	// A data: URL part is never processed here.
	p = nodebridge.TurnPrepareResponse{TurnID: "t", ThreadID: "th", HistoryInGo: body(`[{"id":"u","role":"user","parts":[{"type":"file","mediaType":"image/png","url":"data:image/png;base64,aGk="}]}]`, false)}
	if err := applyHistoryInGo(context.Background(), nb, &p); err != nil || nb.calls != 1 {
		t.Fatalf("data URL: node calls=%d %v", nb.calls, err)
	}
}

func TestG247Helpers(t *testing.T) {
	for in, want := range map[string]string{
		"\xff\xd8\xff\xe0": "image/jpeg", "\x89PNG": "image/png", "GIF8": "image/gif",
		"RIFF0000WEBP": "image/webp", "RIFF0000WEBX": "", "\xff\xd8": "", "abcd": "",
	} {
		if got := sniffImageMediaType([]byte(in)); got != want {
			t.Errorf("sniff %q = %q, want %q", in, got, want)
		}
	}
	for n, want := range map[float64]string{0: "1 KB", 500: "1 KB", 1536: "2 KB", 1_048_575: "1024 KB", 1_048_576: "1.0 MB", 2_621_440: "2.5 MB"} {
		if got := attachmentSize(n); got != want {
			t.Errorf("size %v = %q, want %q", n, got, want)
		}
	}
	for u, want := range map[string]string{
		"http://localhost:23001/api/gallery/cache/upload-1.png": "upload-1.png",
		"http://127.0.0.1:23002/api/gallery/cache/inline-x":     "inline-x",
		"http://localhost:23001/api/gallery/cache/..":           "",
		"http://localhost:23001/api/gallery/cache/a%2Fb":        "",
		"https://localhost:23001/api/gallery/cache/x":           "",
		"http://example.invalid/api/gallery/cache/x":            "",
		"http://localhost:23001/api/gallery/cache/x?y=1":        "",
	} {
		if got := HistoryGalleryName(u); got != want {
			t.Errorf("name %q = %q, want %q", u, got, want)
		}
	}
	if got := omittedAttachmentNote("", ""); got != "[Attachment (unknown type) omitted — the current model cannot take this kind of file as input. If it matters, ask the user for a link, a screenshot, or a transcript instead.]" {
		t.Errorf("omitted: %q", got)
	}
}
