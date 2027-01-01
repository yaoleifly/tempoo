package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Lead: every /api/lead/* call sends the contract's body and decodes the
// contract's answer (docs/lead.md); errors come back as *Error.
func TestLeadRequests(t *testing.T) {
	type call struct {
		method, path, query string
		body                map[string]any
	}
	var got []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		got = append(got, call{r.Method, r.URL.Path, r.URL.RawQuery, body})
		w.Header().Set("Content-Type", "application/json")
		q := r.URL.Query()
		switch r.URL.Path {
		case "/api/lead/links":
			if q.Get("etag") == "e1" {
				_, _ = w.Write([]byte(`{"unchanged":true}`))
				return
			}
			_, _ = w.Write([]byte(`{"etag":"e1","ref":"alma:t1",
				"lead":{"ref":"alma:t1","title":"Ship 1.2","goal":"Release","active":true,"createdAt":1700000000000,"open":{"threadId":"t1"}},
				"children":[
					{"ref":"alma:t2","n":1,"agent":"alma","kind":"alma","computer":null,"title":"Notes","origin":"spawn","state":"working","lastReply":null,"updatedAt":1700000001000,"archived":false,"open":{"threadId":"t2"}},
					{"ref":"herdr:ab12/w1:p3","n":2,"agent":"claude","kind":"herdr","computer":{"id":"ab12","label":"Mac mini"},"title":"Build","origin":"handoff","state":"needs_you","lastReply":"Which branch?","updatedAt":1700000002000,"archived":true,"open":{"pane":"w1:p3","computer":{"id":"ab12","label":"Mac mini"}}}],
				"ledBy":null,
				"handoffFrom":{"ref":"herdr:w2:p7","agent":"codex","kind":"herdr","computer":null,"title":"Old","at":5,"open":{"pane":"w2:p7"}},
				"handoffTo":[]}`))
		case "/api/lead/all":
			_, _ = w.Write([]byte(`{"leads":[{"ref":"alma:t1","title":"Ship","goal":"g","active":true,"open":{"threadId":"t1"},"counts":{"total":3,"working":1,"needs_you":1,"done":1}}],"childThreads":["t2","old"]}`))
		case "/api/lead/start", "/api/lead/stop", "/api/lead/goal":
			_, _ = w.Write([]byte(`{"ref":"alma:t1","title":"Ship","goal":"G","active":true,"createdAt":1,"open":{"threadId":"t1"}}`))
		case "/api/lead/spawn":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"ref":"herdr:w1:p9","n":3,"agent":"codex","kind":"herdr","computer":null,"title":"T","origin":"spawn","state":"starting","lastReply":null,"updatedAt":1,"archived":false,"open":{"pane":"w1:p9"}}`))
		case "/api/lead/send":
			if body["child"] == "busy" {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":"the chat is mid-turn"}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"steered":true}`))
		case "/api/lead/wait":
			_, _ = w.Write([]byte(`{"children":[{"ref":"alma:t2","n":1,"agent":"alma","kind":"alma","computer":null,"title":"Notes","origin":"spawn","state":"done","lastReply":"Done.","updatedAt":2,"archived":false,"open":{"threadId":"t2"}}],"timedOut":false}`))
		case "/api/lead/read":
			_, _ = w.Write([]byte(`{"ref":"alma:t2","title":"Notes","state":"done","text":"user: hi\nassistant: Done."}`))
		case "/api/lead/attach", "/api/lead/archive", "/api/lead/delete":
			_, _ = w.Write([]byte(`{"ref":"alma:t2","n":1,"agent":"alma","kind":"alma","computer":null,"title":"Notes","origin":"attach","state":"idle","lastReply":null,"updatedAt":1,"archived":true,"open":{"threadId":"t2"}}`))
		case "/api/lead/handoff":
			_, _ = w.Write([]byte(`{"target":{"ref":"herdr:ab12/w1:p4","agent":"claude","kind":"herdr","computer":{"id":"ab12","label":"Mac mini"},"title":"Fix","at":9,"open":{"pane":"w1:p4","computer":{"id":"ab12","label":"Mac mini"}}},"child":null}`))
		case "/api/lead/targets":
			_, _ = w.Write([]byte(`{"agents":[{"id":"alma","label":"Alma","installed":true},{"id":"claude","label":"Claude Code","installed":true},{"id":"pi","label":"pi","installed":false}],
				"computers":[{"id":"ab12","label":"Mac mini","state":"online","agents":[{"id":"opencode","label":"OpenCode","installed":true},{"id":"grok","label":"Grok Build","installed":false}]}],"computer":"ab12","cwd":"/src/app","projectId":null,"defaultAgent":"claude"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"no route"}`))
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	ctx := context.Background()

	l, err := c.LeadLinks(ctx, "alma:t1", "")
	if err != nil {
		t.Fatal(err)
	}
	if l.Unchanged || l.Etag != "e1" || l.Lead == nil || !l.Lead.Active || l.Lead.Open.ThreadID != "t1" || len(l.Children) != 2 {
		t.Fatalf("links: %+v", l)
	}
	ch := l.Children[1]
	if ch.Computer == nil || ch.Computer.Label != "Mac mini" || ch.State != "needs_you" || ch.LastReply == nil || *ch.LastReply != "Which branch?" ||
		!ch.Archived || ch.Open.Pane != "w1:p3" || ch.Open.Computer.ID != "ab12" || ch.UpdatedAt != 1700000002000 {
		t.Fatalf("child: %+v", ch)
	}
	if l.Children[0].Computer != nil || l.Children[0].LastReply != nil {
		t.Fatalf("null computer/lastReply: %+v", l.Children[0])
	}
	if l.HandoffFrom == nil || l.HandoffFrom.Agent != "codex" || l.LedBy != nil || len(l.HandoffTo) != 0 {
		t.Fatalf("links refs: %+v", l)
	}
	if u, err := c.LeadLinks(ctx, "alma:t1", "e1"); err != nil || !u.Unchanged {
		t.Fatalf("unchanged: %+v %v", u, err)
	}
	if q := got[1].query; q != "etag=e1&ref=alma%3At1" {
		t.Fatalf("links query %q", q)
	}

	all, kids, err := c.LeadAll(ctx)
	if len(kids) != 2 || kids[0] != "t2" || kids[1] != "old" {
		t.Fatalf("child threads: %v", kids)
	}
	if err != nil || len(all) != 1 || all[0].Counts.NeedsYou != 1 || all[0].Counts.Total != 3 {
		t.Fatalf("all: %+v %v", all, err)
	}

	if li, err := c.LeadStart(ctx, "alma:t1", "", "Ship"); err != nil || li.Goal != "G" {
		t.Fatalf("start: %+v %v", li, err)
	}
	if b := got[len(got)-1].body; b["ref"] != "alma:t1" || b["title"] != "Ship" || b["goal"] != nil {
		t.Fatalf("start body %v", b)
	}
	if _, err := c.LeadStop(ctx, "alma:t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.LeadGoal(ctx, "alma:t1", "G"); err != nil || got[len(got)-1].body["goal"] != "G" {
		t.Fatalf("goal %v", err)
	}

	sp, err := c.LeadSpawn(ctx, LeadSpawn{Lead: "alma:t1", Agent: "codex", Title: "T", Brief: "B", Cwd: "/src"})
	if err != nil || sp.State != "starting" || sp.N != 3 {
		t.Fatalf("spawn: %+v %v", sp, err)
	}
	if b := got[len(got)-1].body; b["cwd"] != "/src" || b["computer"] != nil {
		t.Fatalf("spawn body %v", b)
	}

	if s, err := c.LeadSend(ctx, "alma:t2", "go", ""); err != nil || !s.OK || !s.Steered {
		t.Fatalf("send: %+v %v", s, err)
	}
	var ae *Error
	if _, err := c.LeadSend(ctx, "busy", "go", ""); !errors.As(err, &ae) || ae.Status != http.StatusConflict || ae.Message != "the chat is mid-turn" {
		t.Fatalf("send busy: %v", err)
	}

	wr, err := c.LeadWait(ctx, []string{"alma:t2"}, true, 0, "")
	if err != nil || wr.TimedOut || len(wr.Children) != 1 || wr.Children[0].State != "done" {
		t.Fatalf("wait: %+v %v", wr, err)
	}
	if b := got[len(got)-1].body; b["any"] != true || b["timeoutMs"] != nil {
		t.Fatalf("wait body %v", b)
	}

	if rd, err := c.LeadRead(ctx, "alma:t2", 5); err != nil || rd.Text == "" || got[len(got)-1].query != "child=alma%3At2&limit=5" {
		t.Fatalf("read: %+v %v", rd, err)
	}
	if a, err := c.LeadAttach(ctx, "alma:t1", "alma:t2"); err != nil || a.Origin != "attach" {
		t.Fatalf("attach: %+v %v", a, err)
	}
	if _, err := c.LeadArchive(ctx, "alma:t1", "alma:t2", true); err != nil || got[len(got)-1].body["archived"] != true {
		t.Fatalf("archive %v", err)
	}
	if err := c.LeadDelete(ctx, "alma:t1", "alma:t2"); err != nil || got[len(got)-1].body["child"] != "alma:t2" {
		t.Fatalf("delete %v", err)
	}

	h, err := c.LeadHandoff(ctx, "alma:t1", LeadTo{Agent: "claude", Computer: "ab12", Cwd: "/src/app"}, "carry on")
	if err != nil || h.Target.Open.Pane != "w1:p4" || h.Target.Computer.Label != "Mac mini" || h.Child != nil {
		t.Fatalf("handoff: %+v %v", h, err)
	}
	b := got[len(got)-1].body
	to, _ := b["to"].(map[string]any)
	if b["from"] != "alma:t1" || b["note"] != "carry on" || to["agent"] != "claude" || to["computer"] != "ab12" || to["cwd"] != "/src/app" || to["model"] != nil {
		t.Fatalf("handoff body %v", b)
	}

	tg, err := c.LeadTargets(ctx, "alma:t1")
	if err != nil || len(tg.Agents) != 3 || tg.Agents[2].Installed || tg.Computer == nil || *tg.Computer != "ab12" || tg.Cwd == nil || *tg.Cwd != "/src/app" || tg.ProjectID != nil || tg.DefaultAgent != "claude" {
		t.Fatalf("targets: %+v %v", tg, err)
	}
	if len(tg.Computers) != 1 || len(tg.Computers[0].Agents) != 2 || tg.Computers[0].Agents[0].ID != "opencode" || !tg.Computers[0].Agents[0].Installed || tg.Computers[0].Agents[1].Installed {
		t.Fatalf("targets computer agents: %+v", tg.Computers)
	}
	if _, err := c.LeadTargetsFor(ctx, "alma:t1", "ab12"); err != nil {
		t.Fatalf("targets for computer: %v", err)
	}
	if q := got[len(got)-1].query; q != "computer=ab12&ref=alma%3At1" {
		t.Fatalf("targets query %q", q)
	}
}

func TestLeadHandoffOutlivesDefaultClientTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-time.After(100 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"target":{"ref":"herdr:w1:p4","agent":"pi","kind":"herdr","computer":null,"title":"Fix","at":1,"open":{"pane":"w1:p4"}},"child":null}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	c.HTTP.Timeout = 40 * time.Millisecond

	h, err := c.LeadHandoff(context.Background(), "herdr:w1:p1", LeadTo{Agent: "pi"}, "")
	if err != nil || h.Target.Open.Pane != "w1:p4" {
		t.Fatalf("LeadHandoff should outlive Client.HTTP.Timeout: h=%+v err=%v", h, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()
	if _, err := c.LeadHandoff(ctx, "herdr:w1:p1", LeadTo{Agent: "pi"}, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx: got err=%v, want context.Canceled", err)
	}
}

// The panel's calls: a thread's detail with what it asks, and the answer.
func TestLeadDetailAndAnswer(t *testing.T) {
	var body map[string]any
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /api/lead/detail":
			query = r.URL.RawQuery
			_, _ = w.Write([]byte(`{"child":{"ref":"herdr:w1:p3","n":2,"agent":"claude","kind":"herdr","title":"Build","state":"needs_you","open":{"pane":"w1:p3"},
				"ask":{"id":"screen-1","source":"screen","title":"","detail":"","code":"git push","questions":[{"header":"Branch","question":"Which branch?","multi":false,"custom":true,"options":[{"label":"main","description":"The default"},{"label":"Type something","description":"","kind":"text"}]}]}},
				"says":"Which branch?","pr":{"number":12,"url":"https://github.com/o/r/pull/12","title":"Build","state":"OPEN","draft":false,"branch":"b","base":"main","checks":null,"mergeable":"MERGEABLE","review":null}}`))
		case "POST /api/lead/answer":
			body = nil
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["ask"] == "old" {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":"it asks something else now"}`))
				return
			}
			_, _ = w.Write([]byte(`{"ref":"herdr:w1:p3","n":2,"state":"working","open":{"pane":"w1:p3"}}`))
		}
	}))
	defer srv.Close()
	c, ctx := NewClient(srv.URL), context.Background()
	d, err := c.LeadDetail(ctx, "alma:t1", "herdr:w1:p3")
	if err != nil {
		t.Fatal(err)
	}
	if query != "child=herdr%3Aw1%3Ap3&lead=alma%3At1" {
		t.Fatalf("query %q", query)
	}
	a := d.Child.Ask
	if a == nil || a.ID != "screen-1" || a.Code != "git push" || len(a.Questions) != 1 || !a.Questions[0].Custom || a.Questions[0].Options[1].Kind != "text" {
		t.Fatalf("ask %+v", a)
	}
	if d.Says == nil || *d.Says != "Which branch?" || d.PR == nil || d.PR.Number != 12 || d.PR.Checks != "" {
		t.Fatalf("detail %+v", d)
	}
	ch, err := c.LeadAnswer(ctx, "alma:t1", "herdr:w1:p3", "screen-1", []LeadAnswer{{Selected: []int{1}}, {Text: "dev"}})
	if err != nil || ch.State != "working" || ch.Ask != nil {
		t.Fatalf("answer %+v %v", ch, err)
	}
	b, _ := json.Marshal(body)
	if string(b) != `{"answers":[{"selected":[1]},{"selected":[],"text":"dev"}],"ask":"screen-1","child":"herdr:w1:p3","lead":"alma:t1"}` {
		t.Fatalf("body %s", b)
	}
	_, err = c.LeadAnswer(ctx, "alma:t1", "herdr:w1:p3", "old", []LeadAnswer{{Selected: []int{1}}})
	var ae *Error
	if !errors.As(err, &ae) || ae.Status != http.StatusConflict {
		t.Fatalf("old ask: %v", err)
	}
}
