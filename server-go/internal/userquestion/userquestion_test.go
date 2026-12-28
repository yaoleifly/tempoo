package userquestion

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

func obj(t *testing.T, s string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		t.Fatalf("not an object: %s", s)
	}
	return o
}

type recorder struct {
	mu     sync.Mutex
	events []string
	shown  chan string
}

func listen(d *Dispatcher) *recorder {
	rec := &recorder{shown: make(chan string, 16)}
	d.Subscribe(func(b []byte) {
		rec.mu.Lock()
		rec.events = append(rec.events, string(b))
		rec.mu.Unlock()
		v, _ := jsonx.Parse(b)
		o, _ := jsonx.AsObject(v)
		if o.Val("type") == "show" {
			r, _ := jsonx.AsObject(o.Val("request"))
			rec.shown <- r.Val("requestId").(string)
		}
	})
	return rec
}

func ask(d *Dispatcher, ctx context.Context, s string, t *testing.T) chan Result {
	ch := make(chan Result, 1)
	in := InputFrom(obj(t, s))
	go func() { ch <- d.Request(ctx, in) }()
	return ch
}

const twoQs = `{"source":"claude","threadId":"t1","questions":[{"question":"A?","header":"a","options":[]},{"question":"B?","header":"b","options":[]}],"metadata":{"toolCallId":"c1"}}`

func TestAnswer(t *testing.T) {
	d := &Dispatcher{}
	rec := listen(d)
	ch := ask(d, context.Background(), twoQs, t)
	id := <-rec.shown
	if !strings.HasPrefix(id, "user-question-") || len(id) != len("user-question-")+13+1+8 {
		t.Fatalf("request id %q", id)
	}
	p := jsonx.MarshalString(d.Pending())
	if !strings.Contains(p, `"requestId":"`+id+`","source":"claude","questions":[`) || !strings.Contains(p, `"threadId":"t1","metadata":{"toolCallId":"c1"}`) {
		t.Fatalf("pending %s", p)
	}
	if !d.Respond(id, obj(t, `{"action":"accept","answers":[{"selected":["x",1],"custom":"c"},null,{"selected":["z"]}]}`)) {
		t.Fatal("respond refused")
	}
	res := <-ch
	if got := jsonx.MarshalString(res.JSON()); got != `{"requestId":"`+id+`","action":"accept","answers":[{"selected":["x"],"custom":"c"},{"selected":[]}],"reason":"answered"}` {
		t.Fatalf("result %s", got)
	}
	if d.Respond(id, obj(t, `{"action":"decline"}`)) {
		t.Fatal("answered twice")
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.events) != 2 || rec.events[1] != `{"type":"resolved","decision":{"requestId":"`+id+`","action":"accept","reason":"answered"}}` {
		t.Fatalf("events %v", rec.events)
	}
}

func TestDeclines(t *testing.T) {
	d := &Dispatcher{NonInteractive: func(id string) bool { return id == "cron" }}
	listen(d)
	for _, s := range []string{
		`{"source":"claude","questions":[{}],"metadata":{"isSubagent":true}}`,
		`{"source":"claude","threadId":"cron","questions":[{}]}`,
		`{"source":"claude","questions":[]}`,
		`{"source":"claude","questions":"x"}`,
	} {
		res := d.Request(context.Background(), InputFrom(obj(t, s)))
		if res.Action != "decline" || res.Reason != "declined" {
			t.Errorf("%s: %+v", s, res)
		}
	}
	// No client at all.
	res := (&Dispatcher{}).Request(context.Background(), InputFrom(obj(t, twoQs)))
	if res.Action != "decline" || res.Reason != "no-window" {
		t.Errorf("no listener: %+v", res)
	}
}

func TestCancelAndTimeout(t *testing.T) {
	d := &Dispatcher{}
	rec := listen(d)
	ctx, cancel := context.WithCancel(context.Background())
	ch := ask(d, ctx, twoQs, t)
	<-rec.shown
	cancel()
	if res := <-ch; res.Action != "cancel" || res.Reason != "cancelled" {
		t.Fatalf("abort: %+v", res)
	}
	ch = ask(d, context.Background(), `{"source":"claude","threadId":"t2","questions":[{}],"timeoutMs":20}`, t)
	<-rec.shown
	if res := <-ch; res.Action != "decline" || res.Reason != "timeout" {
		t.Fatalf("timeout: %+v", res)
	}
	ch = ask(d, context.Background(), twoQs, t)
	ch2 := ask(d, context.Background(), `{"source":"claude","threadId":"t9","questions":[{}]}`, t)
	<-rec.shown
	<-rec.shown
	d.CancelThread("t1")
	if res := <-ch; res.Action != "cancel" || res.Reason != "cancelled" {
		t.Fatalf("cancel thread: %+v", res)
	}
	if n := len(d.Pending()); n != 1 {
		t.Fatalf("pending %d", n)
	}
	id := d.Pending()[0].(*jsonx.Object).Val("requestId").(string)
	d.Respond(id, obj(t, `{"action":"what"}`))
	if res := <-ch2; res.Action != "cancel" || res.Reason != "cancelled" || len(res.Answers) != 0 {
		t.Fatalf("bad action: %+v", res)
	}
}

func TestHandleRaw(t *testing.T) {
	d := &Dispatcher{}
	rec := listen(d)
	ch := ask(d, context.Background(), twoQs, t)
	id := <-rec.shown
	for _, c := range []struct {
		method, body string
		nilBody      bool
		status       int
		out          string
	}{
		{"PUT", "", true, 405, `{"error":"Method not allowed"}`},
		{"POST", "", true, 400, `{"error":"Invalid question response"}`},
		{"POST", "{", false, 400, `{"error":"Invalid JSON"}`},
		{"POST", `[]`, false, 400, `{"error":"Invalid question response"}`},
		{"POST", `{"requestId":"x","response":{"action":"nope"}}`, false, 400, `{"error":"Invalid question action"}`},
		{"POST", `{"requestId":"x","response":{"action":"accept"}}`, false, 400, `{"error":"Answers required"}`},
		{"POST", `{"requestId":"x","response":{"action":"decline","answers":[{"selected":[1]}]}}`, false, 400, `{"error":"Invalid answers"}`},
		{"POST", `{"requestId":"x","response":{"action":"decline"}}`, false, 409, `{"ok":false}`},
		{"POST", `{"requestId":"` + id + `","response":{"action":"accept","answers":[{"selected":["y"]}]}}`, false, 200, `{"ok":true}`},
		{"GET", "", true, 200, `[]`},
	} {
		var body []byte
		if !c.nilBody {
			body = []byte(c.body)
		}
		st, out := d.HandleRaw(c.method, body)
		if st != c.status || out != c.out {
			t.Errorf("%s %s: %d %s", c.method, c.body, st, out)
		}
	}
	if res := <-ch; res.Action != "accept" || len(res.Answers) != 2 {
		t.Fatalf("%+v", res)
	}
}

func TestServeNode(t *testing.T) {
	old := keepAlive
	keepAlive = 10 * time.Millisecond
	defer func() { keepAlive = old }()
	d := &Dispatcher{}
	rec := listen(d)
	srv := httptest.NewServer(http.HandlerFunc(d.ServeNode))
	defer srv.Close()
	go func() {
		id := <-rec.shown
		time.Sleep(40 * time.Millisecond)
		d.Respond(id, obj(t, `{"action":"decline"}`))
	}()
	resp, err := http.Post(srv.URL, "application/json", strings.NewReader(`{"op":"request","input":`+twoQs+`}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	got := sb.String()
	if !strings.HasPrefix(got, " ") {
		t.Errorf("no keepalive before the answer: %q", got)
	}
	v, err := jsonx.Parse([]byte(strings.TrimSpace(got)))
	if err != nil {
		t.Fatal(err)
	}
	val, _ := jsonx.AsObject(v)
	res, _ := jsonx.AsObject(val.Val("value"))
	if res == nil || res.Val("action") != "decline" || res.Val("reason") != "declined" {
		t.Fatalf("%s", got)
	}
}

// A bot room member asks from its hidden lane: the card is its room's, and
// the lane's own stop still cancels it.
func TestShownThread(t *testing.T) {
	d := &Dispatcher{ShownThread: func(id string) string { return strings.Replace(id, "lane1", "room1", 1) }}
	rec := listen(d)
	ch := ask(d, context.Background(), strings.Replace(twoQs, `"t1"`, `"lane1"`, 1), t)
	<-rec.shown
	if p := jsonx.MarshalString(d.Pending()); !strings.Contains(p, `"threadId":"room1"`) || strings.Contains(p, "lane1") {
		t.Fatalf("card %s", p)
	}
	if waiting, _ := d.WaitState("lane1"); !waiting {
		t.Fatal("the lane's turn clock runs while its card waits")
	}
	d.CancelThread("lane1")
	if res := <-ch; res.Action != "cancel" {
		t.Fatalf("result %+v", res)
	}
}

func readQuestionEvent(t *testing.T, ctx context.Context, ws *websocket.Conn) *jsonx.Object {
	t.Helper()
	_, b, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	v, err := jsonx.Parse(b)
	if err != nil {
		t.Fatalf("frame %q: %v", b, err)
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		t.Fatalf("frame not an object: %s", b)
	}
	return o
}

func questionEventID(o *jsonx.Object) string {
	if o.Val("type") == "show" {
		req, _ := jsonx.AsObject(o.Val("request"))
		return jsonx.ToString(req.Val("requestId"))
	}
	dec, _ := jsonx.AsObject(o.Val("decision"))
	return jsonx.ToString(dec.Val("requestId"))
}

// A client that (re)connects after missing a show frame sees the questions
// still pending first, oldest first, then the live events: an answered one
// is not replayed.
func TestStreamReplaysPendingOnConnect(t *testing.T) {
	d := &Dispatcher{}
	rec := listen(d)
	c1 := ask(d, context.Background(), twoQs, t)
	id1 := <-rec.shown
	c2 := ask(d, context.Background(), twoQs, t)
	id2 := <-rec.shown

	srv := httptest.NewServer(http.HandlerFunc(d.ServeWS))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer ws.CloseNow()

	if o := readQuestionEvent(t, ctx, ws); o.Val("type") != "show" || questionEventID(o) != id1 {
		t.Fatalf("first frame %s, want show %s", jsonx.MarshalString(o), id1)
	}
	if o := readQuestionEvent(t, ctx, ws); o.Val("type") != "show" || questionEventID(o) != id2 {
		t.Fatalf("second frame %s, want show %s", jsonx.MarshalString(o), id2)
	}

	// Answering while connected still reaches the stream as resolved.
	if !d.Respond(id2, obj(t, `{"action":"decline"}`)) {
		t.Fatal("respond refused")
	}
	if res := <-c2; res.Action != "decline" {
		t.Fatalf("result %+v", res)
	}
	if o := readQuestionEvent(t, ctx, ws); o.Val("type") != "resolved" || questionEventID(o) != id2 {
		t.Fatalf("frame %s, want resolved %s", jsonx.MarshalString(o), id2)
	}

	// A question raised while connected shows up on the same stream.
	c3 := ask(d, context.Background(), twoQs, t)
	id3 := <-rec.shown
	if o := readQuestionEvent(t, ctx, ws); o.Val("type") != "show" || questionEventID(o) != id3 {
		t.Fatalf("frame %s, want show %s", jsonx.MarshalString(o), id3)
	}

	// A later connection gets only what is still pending: id1 and id3, not id2.
	ws2, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial 2: %v", err)
	}
	defer ws2.CloseNow()
	if o := readQuestionEvent(t, ctx, ws2); o.Val("type") != "show" || questionEventID(o) != id1 {
		t.Fatalf("reconnect first frame %s, want show %s", jsonx.MarshalString(o), id1)
	}
	if o := readQuestionEvent(t, ctx, ws2); o.Val("type") != "show" || questionEventID(o) != id3 {
		t.Fatalf("reconnect second frame %s, want show %s", jsonx.MarshalString(o), id3)
	}
	// The next frame on the new connection is a live event, not id2 replayed.
	if !d.Respond(id1, obj(t, `{"action":"decline"}`)) {
		t.Fatal("respond refused")
	}
	if res := <-c1; res.Action != "decline" {
		t.Fatalf("result %+v", res)
	}
	if o := readQuestionEvent(t, ctx, ws2); o.Val("type") != "resolved" || questionEventID(o) != id1 {
		t.Fatalf("reconnect third frame %s, want resolved %s", jsonx.MarshalString(o), id1)
	}
	if !d.Respond(id3, obj(t, `{"action":"decline"}`)) {
		t.Fatal("respond refused")
	}
	<-c3
}
