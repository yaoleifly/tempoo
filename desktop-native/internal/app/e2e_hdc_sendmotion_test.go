//go:build e2e

package app

// What a sent message looks like from the press to its own row in the
// transcript, frame by frame (postmortem/629): one bubble, moving once.

import (
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// hsmRow is one frame of the trace.
type hsmRow struct {
	at                       time.Duration
	msg, prev, bar, box, rep float32 // tops on screen, -1 when not there
	n                        int     // how many times the message shows
	ink                      float64 // how far its bubble stands off the page
	y, max                   float32
	note                     string
}

type hsmRig struct {
	*hdcE2E
	fx   *hdcFixture
	sel  *hdcSel
	ps   *hdcPaneSt
	st   *hdcState
	msg  string
	rows []hsmRow
	t0   time.Time
	dir  string
	note string
	push chan []byte
	end  int
	// busy is whether the agent's terminal shows it at work.
	busy atomic.Bool
	// queues is on when the bubble is to turn into a queued one.
	queues bool
	shots  []*image.RGBA
}

const hsmPrev = "Reply number 7 ends here."

func hsmChat(n int, more ...string) json.RawMessage {
	var it []string
	at := time.Now().Add(-time.Hour).UTC()
	for i := range n {
		at = at.Add(time.Minute)
		it = append(it, fmt.Sprintf(`{"id":"u%d","kind":"user","text":"Question number %d","time":%q}`, i, i, at.Format(time.RFC3339)))
		at = at.Add(20 * time.Second)
		it = append(it, fmt.Sprintf(`{"id":"a%d","kind":"assistant","text":%q,"time":%q}`, i,
			fmt.Sprintf("Here is a first paragraph that says something.\n\n- one\n- two\n- three\n\nReply number %d ends here.", i), at.Format(time.RFC3339)))
	}
	it = append(it, more...)
	return json.RawMessage(fmt.Sprintf(`{"page":{"start":0,"end":%d,"items":[%s]},"queued":[],"settings":{"cwd":"/Users/me/alma"},"home":"/Users/me"}`, len(it), strings.Join(it, ",")))
}

func hsmItem(id, kind, text string) string {
	return fmt.Sprintf(`{"id":%q,"kind":%q,"text":%q,"time":%q}`, id, kind, text, time.Now().UTC().Format(time.RFC3339))
}

func newHsmRig(t *testing.T, turns int, msg string) *hsmRig {
	r := &hsmRig{msg: msg, dir: os.Getenv("ALMA_SENDMOTION_DIR")}
	hdcE2EFixture = func(f *hdcFixture) {
		r.fx = f
		f.Chats["p1"] = hsmChat(turns)
	}
	r.push, r.end = make(chan []byte, 8), 2*turns
	hdcE2EChatPush = r.push
	hdcE2ESel = func(s *hdcSel) {
		if s.Pane.ID == "p1" {
			s.Pane.AgentStatus = "idle"
			r.sel = s
		}
	}
	hdcE2EScreen = func(id, text string) string {
		if id == "p1" && !r.busy.Load() {
			return "\n\n❯ "
		}
		return text
	}
	t.Cleanup(func() { hdcE2EFixture, hdcE2ESel, hdcE2EChatPush, hdcE2EScreen = nil, nil, nil, nil })
	r.hdcE2E = hdcE2ESetup(t, false)
	r.cur = "p1"
	r.tt.Frame()
	r.st = r.a.hdcSt()
	r.until(t, "the chat", func() bool { return r.st.store != nil && r.st.store.State().Phase.Kind == "ready" })
	r.tt.Move(640, 5)
	r.ps = r.st.panes["local:p1"]
	time.Sleep(hdcInPlaceHold)
	r.idle(1200 * time.Millisecond)
	return r
}

// say has the chat's socket send items, as the transcript grows.
func (r *hsmRig) say(items ...string) {
	r.end += len(items)
	r.push <- []byte(fmt.Sprintf(`{"type":"items","items":[%s],"end":%d}`, strings.Join(items, ","), r.end))
}

// hsmTop is where s stands in the pane, right of the sidebar.
func hsmTop(tt *ui.Tester, s string) float32 {
	top := float32(-1)
	for _, r := range tt.FindAll(s) {
		if r.X > 300 {
			top = r.Y
		}
	}
	return top
}

// hsmInk is how far the bubble's padding, left of the message's text,
// stands off white.
func hsmInk(img *image.RGBA, r ui.Rect, scale float32) float64 {
	x, y := int((r.X-6)*scale), int((r.Y+r.H/2)*scale)
	if !(image.Point{X: x, Y: y}).In(img.Rect) {
		return 0
	}
	px := img.RGBAAt(x, y)
	return 255 - (float64(px.R)+float64(px.G)+float64(px.B))/3
}

// run plays d in real time, 16 ms a frame, noting each.
func (r *hsmRig) run(d time.Duration) {
	if r.t0.IsZero() {
		r.t0 = time.Now()
	}
	for end := time.Now().Add(d); time.Now().Before(end); {
		next := time.Now().Add(16 * time.Millisecond)
		r.drain()
		r.tt.Advance(16 * time.Millisecond)
		row := hsmRow{at: time.Since(r.t0), msg: -1, note: r.note, prev: hsmTop(r.tt, hsmPrev), rep: hsmTop(r.tt, "looking at the upload"),
			bar: hsmTop(r.tt, "Pondering"), box: hsmTop(r.tt, "Attach files"), y: r.ps.scroll.Y, max: r.ps.scroll.MaxY}
		r.note = ""
		img := r.tt.Image()
		for _, rc := range r.tt.FindAll(strings.SplitN(r.msg, "\n", 2)[0]) {
			if rc.X < 300 || row.box > 0 && rc.Y > row.box-30 { // the sidebar's, the box's
				continue
			}
			row.n++
			row.msg, row.ink = rc.Y, hsmInk(img, rc, 2)
		}
		r.rows = append(r.rows, row)
		if r.dir != "" {
			r.keep(img)
		}
		time.Sleep(time.Until(next))
	}
}

func (r *hsmRig) dump(t *testing.T) {
	var b strings.Builder
	last := hsmRow{}
	for i, w := range r.rows {
		same := w
		same.at, last.at, last.note = 0, 0, ""
		if i > 0 && same == last {
			continue
		}
		last = w
		fmt.Fprintf(&b, "%4d %6dms msg %7.1f×%d ink %5.1f prev %7.1f reply %7.1f bar %7.1f box %7.1f y %7.1f/%7.1f %s\n",
			i+1, w.at.Milliseconds(), w.msg, w.n, w.ink, w.prev, w.rep, w.bar, w.box, w.y, w.max, w.note)
	}
	t.Log("\n" + b.String())
}

// keep notes the lower half of the pane, at half size.
func (r *hsmRig) keep(img *image.RGBA) {
	small := image.NewRGBA(image.Rect(0, 0, 490, 230))
	for y := range 230 {
		for x := range 490 {
			small.SetRGBA(x, y, img.RGBAAt(600+x*4, 720+y*4))
		}
	}
	r.shots = append(r.shots, small)
}

// sheet writes every step'th frame of from..to as one picture, for the
// eye.
func (r *hsmRig) sheet(name string, from, to, step int) {
	if r.dir == "" {
		return
	}
	to = min(to, len(r.shots))
	n := (to - from + step - 1) / step
	out := image.NewRGBA(image.Rect(0, 0, 4*500, (n+3)/4*240))
	for i := range n {
		at := image.Pt(i%4*500, i/4*240)
		draw.Draw(out, image.Rect(0, 0, 490, 230).Add(at), r.shots[from+i*step], image.Point{}, draw.Src)
	}
	os.MkdirAll(r.dir, 0o755)
	if f, err := os.Create(filepath.Join(r.dir, name+".png")); err == nil {
		_ = png.Encode(f, out)
		f.Close()
	}
}

// at is the frame noted as note.
func (r *hsmRig) at(note string) int {
	return slices.IndexFunc(r.rows, func(w hsmRow) bool { return w.note == note })
}

// submit sends the message as the box does.
func (r *hsmRig) submit() {
	r.run(100 * time.Millisecond)
	d := r.st.draft("local:p1")
	d.text = r.msg
	r.tt.Invalidate()
	r.run(300 * time.Millisecond)
	r.note = "SEND"
	r.a.hdcSubmit(r.ps, d, func(string) {
		r.ps.suggestion, r.ps.replies = "", nil
		r.ps.sent++
		r.ps.following, r.ps.wheelLeft = true, false
	})
	r.tt.Invalidate()
	r.run(500 * time.Millisecond)
}

func (r *hsmRig) work() {
	r.busy.Store(true)
	r.sel.Pane.AgentStatus = "working"
	r.tt.Invalidate()
}

// smooth checks the frames from the send on: one bubble all the way, never
// paler than it was nor gone, and neither it nor the reply above it further
// in a frame than a glide goes.
func (r *hsmRig) smooth(t *testing.T) {
	t.Helper()
	const most = 24 // a pt a ms and a half: the spring's fastest here
	from := r.at("SEND") + 1
	last := r.rows[from]
	for i, w := range r.rows[from:] {
		at := fmt.Sprintf("frame %d, %d ms after the send", from+i+1, (w.at - r.rows[from].at).Milliseconds())
		if w.n != 1 {
			t.Errorf("%s: the message shows %d times", at, w.n)
			break
		}
		if d := w.msg - last.msg; d < -most || d > most {
			t.Errorf("%s: the message jumped %.1f", at, d)
		}
		if d := w.prev - last.prev; w.prev > 0 && last.prev > 0 && (d < -most || d > most) {
			t.Errorf("%s: the reply above jumped %.1f", at, d)
		}
		if w.ink < last.ink-1.5 && !r.queues {
			t.Errorf("%s: the bubble went paler, %.1f from %.1f", at, w.ink, last.ink)
		}
		last = w
	}
}

// Sent to an agent at rest: it goes to work, the transcript has the
// message, the reply comes.
func TestE2EHdcSendMotionTrace(t *testing.T) {
	r := newHsmRig(t, 8, "Fix the flaky upload test")
	r.ps.suggestion, r.ps.replies = "Run the whole suite once more", []string{"Open a pull request"}
	r.tt.Invalidate()
	r.run(500 * time.Millisecond)
	if !r.tt.HasText("Open a pull request") {
		t.Fatal("no suggestion chip")
	}
	r.submit()
	r.note = "WORKING"
	r.work()
	r.run(500 * time.Millisecond)
	r.note = "LANDED"
	r.say(hsmItem("real-user", "user", r.msg))
	r.run(500 * time.Millisecond)
	r.note = "REPLY"
	r.say(hsmItem("real-reply", "assistant", "On it, looking at the upload test now."))
	r.run(700 * time.Millisecond)
	r.dump(t)
	r.sheet("rest-send", r.at("SEND"), r.at("SEND")+24, 2)
	r.sheet("rest-landed", r.at("LANDED"), r.at("LANDED")+16, 2)
	r.sheet("rest-reply", r.at("REPLY"), r.at("REPLY")+24, 2)
	r.smooth(t)
	if a, b := r.rows[r.at("LANDED")-1], r.rows[r.at("REPLY")]; a.msg != b.msg || a.prev != b.prev {
		t.Errorf("landing moved the chat: %.1f/%.1f to %.1f/%.1f", a.msg, a.prev, b.msg, b.prev)
	}
}

// Sent to an agent at work: it queues the message, then takes it in.
func TestE2EHdcSendMotionQueued(t *testing.T) {
	r := newHsmRig(t, 8, "Fix the flaky upload test")
	r.queues = true
	r.work()
	r.run(700 * time.Millisecond)
	r.submit()
	r.note = "QUEUED"
	r.push <- []byte(fmt.Sprintf(`{"type":"queued","queued":[{"id":"q1","text":%q}]}`, r.msg))
	r.run(700 * time.Millisecond)
	r.note = "TAKEN"
	r.say(hsmItem("real-user", "user", r.msg))
	r.run(50 * time.Millisecond) // the server says the one, then the other
	r.push <- []byte(`{"type":"queued","queued":[]}`)
	r.run(700 * time.Millisecond)
	r.dump(t)
	r.sheet("queued", r.at("QUEUED"), r.at("QUEUED")+24, 2)
	r.sheet("taken", r.at("TAKEN"), r.at("TAKEN")+24, 2)
	r.smooth(t)
}

// Two wait, and the first is taken in: it goes to its place in the
// transcript, and the other closes up under it.
func TestE2EHdcSendMotionQueuedTwo(t *testing.T) {
	const one, two = "Fix the flaky upload test", "And then bump the version"
	for _, msg := range []string{one, two} {
		t.Run(msg, func(t *testing.T) {
			r := newHsmRig(t, 8, msg)
			r.queues = true
			r.work()
			r.run(300 * time.Millisecond)
			r.note = "SEND" // to nothing: smooth looks from here on
			r.queue(one, two)
			r.run(700 * time.Millisecond)
			r.note = "TAKEN"
			r.say(hsmItem("real-user", "user", one))
			r.run(50 * time.Millisecond)
			r.queue(two)
			r.run(700 * time.Millisecond)
			r.dump(t)
			r.sheet("two-taken-"+msg[:3], r.at("TAKEN"), r.at("TAKEN")+24, 2)
			r.rows = r.rows[r.at("TAKEN")-1:]
			r.rows[0].note = "SEND"
			r.smooth(t)
		})
	}
}

// queue has the server say what waits.
func (r *hsmRig) queue(texts ...string) {
	var q []string
	for _, s := range texts {
		q = append(q, fmt.Sprintf(`{"id":"q-%s","text":%q}`, s[:3], s))
	}
	r.push <- []byte(fmt.Sprintf(`{"type":"queued","queued":[%s]}`, strings.Join(q, ",")))
}

// Both that wait are taken in at once.
func TestE2EHdcSendMotionBothTaken(t *testing.T) {
	const one, two = "Fix the flaky upload test", "And then bump the version"
	for _, msg := range []string{one, two} {
		t.Run(msg, func(t *testing.T) {
			r := newHsmRig(t, 8, msg)
			r.queues = true
			r.work()
			r.queue(one, two)
			r.run(1000 * time.Millisecond)
			r.note = "SEND"
			r.say(hsmItem("real-one", "user", one), hsmItem("real-two", "user", two))
			r.run(50 * time.Millisecond)
			r.queue()
			r.run(600 * time.Millisecond)
			r.dump(t)
			r.sheet("both-taken-"+msg[:3], r.at("SEND"), r.at("SEND")+24, 2)
			r.smooth(t)
		})
	}
}

// Sent while another waits: it comes up as the last of those that wait,
// once, and the queue having it changes nothing.
func TestE2EHdcSendMotionJoinsQueue(t *testing.T) {
	const one, two = "Fix the flaky upload test", "And then bump the version"
	for _, msg := range []string{one, two} {
		t.Run(msg, func(t *testing.T) {
			r := newHsmRig(t, 8, msg)
			r.queues = true
			r.work()
			r.queue(one)
			r.run(1000 * time.Millisecond)
			r.note = "SEND"
			r.st.store.Send(two)
			r.tt.Invalidate()
			r.run(50 * time.Millisecond)
			r.note = "THERE"
			r.run(400 * time.Millisecond)
			r.note = "QUEUED"
			r.queue(one, two)
			r.run(400 * time.Millisecond)
			r.dump(t)
			r.sheet("joins-"+msg[:3], r.at("SEND"), r.at("SEND")+24, 2)
			if msg == two {
				r.rows[r.at("SEND")].note, r.rows[r.at("THERE")].note = "", "SEND"
			}
			r.smooth(t)
			if a, b := r.rows[r.at("QUEUED")-1], r.rows[len(r.rows)-1]; math.Abs(float64(a.msg-b.msg))+math.Abs(float64(a.prev-b.prev)) > .5 {
				t.Errorf("the queue having it moved the chat: %.1f/%.1f to %.1f/%.1f", a.msg, a.prev, b.msg, b.prev)
			}
		})
	}
}

// Two sent before the agent queues the first: both go on as those that
// wait, in the order they were sent.
func TestE2EHdcSendMotionTwoSent(t *testing.T) {
	const one, two = "Fix the flaky upload test", "And then bump the version"
	for _, msg := range []string{one, two} {
		t.Run(msg, func(t *testing.T) {
			r := newHsmRig(t, 8, msg)
			r.queues = true
			r.work()
			r.run(500 * time.Millisecond)
			r.st.store.Send(one)
			r.st.store.Send(two)
			r.tt.Invalidate()
			r.run(600 * time.Millisecond)
			r.note = "SEND"
			r.queue(one)
			r.run(400 * time.Millisecond)
			r.queue(one, two)
			r.run(400 * time.Millisecond)
			r.dump(t)
			r.sheet("two-sent-"+msg[:3], r.at("SEND"), r.at("SEND")+24, 2)
			r.smooth(t)
			if a, b := hsmTop(r.tt, one), hsmTop(r.tt, two); a >= b {
				t.Errorf("the first at %.1f, the second at %.1f", a, b)
			}
		})
	}
}

// Not sent after all: the bubble goes in an exit, not from one frame to
// the next.
func TestE2EHdcSendMotionFailed(t *testing.T) {
	r := newHsmRig(t, 8, "Fix the flaky upload test")
	r.run(100 * time.Millisecond)
	id := r.st.store.Send(r.msg)
	r.tt.Invalidate()
	r.run(500 * time.Millisecond)
	r.note = "FAILED"
	r.st.store.Unsend(id)
	r.run(600 * time.Millisecond)
	r.dump(t)
	from := r.at("FAILED")
	last, shown := r.rows[from-1], 0
	for _, w := range r.rows[from:] {
		if d := w.prev - last.prev; d > 24 || d < -24 {
			t.Errorf("%v: the reply above jumped %.1f", w.at, d)
		}
		shown += w.n
		last = w
	}
	if shown < 4 || last.n != 0 {
		t.Errorf("the bubble left in %d frames, %d at the end", shown, last.n)
	}
}
