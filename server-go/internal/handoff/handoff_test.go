package handoff

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/toolapproval"
	"github.com/yetone/alma/server-go/internal/userquestion"
)

type call struct{ op, id, resp string }

func reg(t *testing.T, fail bool) (*router.Registry, *[]call) {
	t.Helper()
	var calls []call
	r := router.New("")
	Register(r, func(_ context.Context, op, id string, resp *jsonx.Object) (*nodebridge.Answer, error) {
		s := ""
		if resp != nil {
			s = jsonx.MarshalString(resp)
		}
		calls = append(calls, call{op, id, s})
		if fail {
			return nil, errors.New("node down")
		}
		switch op {
		case "questions", "approvals":
			return &nodebridge.Answer{Status: 200, Body: `[]`}, nil
		}
		if id == "known" {
			return &nodebridge.Answer{Status: 200, Body: `{"ok":true}`}, nil
		}
		return &nodebridge.Answer{Status: 409, Body: `{"ok":false}`}, nil
	}, nil, nil)
	return r, &calls
}

func wantErr(t *testing.T, r *router.Registry, path, body string, status int, msg string) {
	t.Helper()
	got := jsonx.MarshalString(routetest.Obj(t, r, "POST", path, body, status))
	if want := `{"error":"` + msg + `"}`; got != want {
		t.Fatalf("%s %s: %s, want %s", path, body, got, want)
	}
}

func TestQuestions(t *testing.T) {
	r, calls := reg(t, false)
	routetest.Want(t, r, "GET", questionPath, "", 200)
	bad := "Invalid question response"
	for _, b := range []string{"", "{}", `{"requestId":1,"response":{"action":"cancel"}}`, `{"requestId":"x","response":"accept"}`, `{"requestId":"x","response":[]}`, `{"requestId":"x","response":null}`} {
		wantErr(t, r, questionPath, b, 400, bad)
	}
	wantErr(t, r, questionPath, `{"requestId":"x","response":{"action":"maybe"}}`, 400, "Invalid question action")
	wantErr(t, r, questionPath, `{"requestId":"x","response":{"action":"accept"}}`, 400, "Answers required")
	wantErr(t, r, questionPath, `{"requestId":"x","response":{"action":"accept","answers":{}}}`, 400, "Answers required")
	for _, a := range []string{`[{"selected":"a"}]`, `[null]`, `[[]]`, `[{"selected":[1]}]`, `[{"selected":[],"custom":null}]`, `[{"selected":[],"custom":3}]`} {
		wantErr(t, r, questionPath, `{"requestId":"x","response":{"action":"accept","answers":`+a+`}}`, 400, "Invalid answers")
	}
	wantErr(t, r, questionPath, `{"requestId":"x","response":{"action":"decline","answers":null}}`, 400, "Invalid answers")
	// The cap is on the re-stringified body: whitespace doesn't count.
	big := `{"requestId":"x","response":{"action":"cancel","pad":"` + strings.Repeat("a", 65_536) + `"}}`
	wantErr(t, r, questionPath, big, 400, bad)
	ok := `{"requestId":"known","response":{"action":"accept","answers":[{"selected":["a"],"custom":"c","extra":1}],"other":true}}`
	if got := jsonx.MarshalString(routetest.Obj(t, r, "POST", questionPath, ok, 200)); got != `{"ok":true}` {
		t.Fatal(got)
	}
	routetest.Obj(t, r, "POST", questionPath, `{"requestId":"nobody","response":{"action":"cancel"}}`, 409)
	want := []call{
		{"questions", "", ""},
		{"answer-question", "known", `{"action":"accept","answers":[{"selected":["a"],"custom":"c","extra":1}]}`},
		{"answer-question", "nobody", `{"action":"cancel"}`},
	}
	if len(*calls) != len(want) {
		t.Fatalf("calls %+v", *calls)
	}
	for i := range want {
		if (*calls)[i] != want[i] {
			t.Fatalf("call %d: %+v, want %+v", i, (*calls)[i], want[i])
		}
	}
	for _, b := range []string{"[1]", "{bad", `{"requestId":"\ud800"}`, "{\"requestId\":\"a\xff\"}", "null"} {
		if _, err := routetest.Do(t, r, "POST", questionPath, b); !errors.Is(err, httpx.ErrDefer) {
			t.Fatalf("%q: %v, want defer", b, err)
		}
	}
}

func TestApprovals(t *testing.T) {
	r, calls := reg(t, false)
	routetest.Want(t, r, "GET", approvalPath, "", 200)
	bad := "Invalid approval response"
	for _, b := range []string{"", "{}", `{"requestId":"x"}`, `{"requestId":"x","response":[]}`, `{"requestId":3,"response":{"action":"deny"}}`} {
		wantErr(t, r, approvalPath, b, 400, bad)
	}
	for _, resp := range []string{`{"action":"approve"}`, `{"action":3}`, `{}`, `{"action":"deny_with_reason","reason":3}`, `{"action":"deny","reason":null}`} {
		wantErr(t, r, approvalPath, `{"requestId":"x","response":`+resp+`}`, 400, "Invalid approval action")
	}
	wantErr(t, r, approvalPath, `{"requestId":"x","response":{"action":"deny","pad":"`+strings.Repeat("a", 16_384)+`"}}`, 400, bad)
	routetest.Obj(t, r, "POST", approvalPath, `{"requestId":"known","response":{"action":"deny_with_reason","reason":"no","x":1}}`, 200)
	routetest.Obj(t, r, "POST", approvalPath, `{"requestId":"zz","response":{"action":"allow_once"}}`, 409)
	if got := (*calls)[1]; got != (call{"answer-approval", "known", `{"action":"deny_with_reason","reason":"no"}`}) {
		t.Fatalf("%+v", got)
	}
	if got := (*calls)[2]; got != (call{"answer-approval", "zz", `{"action":"allow_once"}`}) {
		t.Fatalf("%+v", got)
	}
}

func TestNodeDownDefers(t *testing.T) {
	r, _ := reg(t, true)
	if _, err := routetest.Do(t, r, "GET", approvalPath, ""); !errors.Is(err, httpx.ErrDefer) {
		t.Fatal(err)
	}
	if _, err := routetest.Do(t, r, "POST", questionPath, `{"requestId":"x","response":{"action":"cancel"}}`); !errors.Is(err, httpx.ErrDefer) {
		t.Fatal(err)
	}
}

// With the Go dispatcher the question routes are answered here, not by Node.
func TestQuestionsGo(t *testing.T) {
	r := router.New("")
	called := false
	q := &userquestion.Dispatcher{}
	Register(r, func(_ context.Context, op, id string, resp *jsonx.Object) (*nodebridge.Answer, error) {
		called = true
		return &nodebridge.Answer{Status: 200, Body: `[]`}, nil
	}, q, nil)
	q.Subscribe(func([]byte) {})
	done := make(chan userquestion.Result, 1)
	go func() {
		v, _ := jsonx.Parse([]byte(`{"source":"claude","questions":[{"question":"Q"}]}`))
		o, _ := jsonx.AsObject(v)
		done <- q.Request(context.Background(), userquestion.InputFrom(o))
	}()
	var id string
	for id == "" {
		if p := q.Pending(); len(p) == 1 {
			id = p[0].(*jsonx.Object).Val("requestId").(string)
		}
	}
	if list := jsonx.MarshalString(routetest.Want(t, r, "GET", questionPath, "", 200)); !strings.Contains(list, id) {
		t.Fatalf("pending %s", list)
	}
	if got := jsonx.MarshalString(routetest.Obj(t, r, "POST", questionPath, `{"requestId":"x","response":{"action":"decline"}}`, 409)); got != `{"ok":false}` {
		t.Fatalf("unknown id: %s", got)
	}
	routetest.Want(t, r, "POST", questionPath, `{"requestId":"`+id+`","response":{"action":"accept","answers":[{"selected":["a"]}]}}`, 200)
	if res := <-done; res.Action != "accept" {
		t.Fatalf("%+v", res)
	}
	if called {
		t.Fatal("a question op reached Node")
	}
}

// With the Go dispatcher the approval routes are answered here, not by Node.
func TestApprovalsGo(t *testing.T) {
	t.Setenv("ALMA_TOOL_APPROVAL", "ask")
	r := router.New("")
	called := false
	a := &toolapproval.Dispatcher{}
	Register(r, func(_ context.Context, op, id string, resp *jsonx.Object) (*nodebridge.Answer, error) {
		called = true
		return &nodebridge.Answer{Status: 200, Body: `[]`}, nil
	}, nil, a)
	a.Subscribe(func([]byte) {})
	done := make(chan toolapproval.Decision, 1)
	go func() {
		v, _ := jsonx.Parse([]byte(`{"source":"bash","title":"T","message":"rm x","threadId":"t"}`))
		o, _ := jsonx.AsObject(v)
		done <- a.Request(context.Background(), toolapproval.InputFrom(o))
	}()
	var id string
	for id == "" {
		if p := a.Pending(); len(p) == 1 {
			id = p[0].(*jsonx.Object).Val("requestId").(string)
		}
	}
	if list := jsonx.MarshalString(routetest.Want(t, r, "GET", approvalPath, "", 200)); !strings.Contains(list, id) {
		t.Fatalf("pending %s", list)
	}
	if got := jsonx.MarshalString(routetest.Obj(t, r, "POST", approvalPath, `{"requestId":"x","response":{"action":"deny"}}`, 409)); got != `{"ok":false}` {
		t.Fatalf("unknown id: %s", got)
	}
	routetest.Obj(t, r, "POST", approvalPath, `{"requestId":"x","response":{"action":"later"}}`, 400)
	routetest.Want(t, r, "POST", approvalPath, `{"requestId":"`+id+`","response":{"action":"deny_with_reason","reason":" no "}}`, 200)
	if res := <-done; res.Action != "deny_with_reason" || res.DenyReason == nil || *res.DenyReason != "no" {
		t.Fatalf("%+v", res)
	}
	// "Allow in This Chat", listed and taken back.
	a.Subscribe(func([]byte) {})
	go func() {
		v, _ := jsonx.Parse([]byte(`{"source":"bash","title":"T","message":"ls","threadId":"t 1","metadata":{"command":"ls"}}`))
		o, _ := jsonx.AsObject(v)
		done <- a.Request(context.Background(), toolapproval.InputFrom(o))
	}()
	for id = ""; id == ""; {
		if p := a.Pending(); len(p) == 1 {
			id = p[0].(*jsonx.Object).Val("requestId").(string)
		}
	}
	routetest.Want(t, r, "POST", approvalPath, `{"requestId":"`+id+`","response":{"action":"allow_always"}}`, 200)
	<-done
	if got := jsonx.MarshalString(routetest.Obj(t, r, "GET", grantsPath, "", 200)); got != `{"threadIds":["t 1"],"modes":{"t 1":"auto"},"defaultMode":"ask","asks":true}` {
		t.Fatalf("grants %s", got)
	}
	routetest.Obj(t, r, "DELETE", grantsPath, "", 400)
	routetest.Obj(t, r, "DELETE", grantsPath+"?threadId=t%201", "", 200)
	if got := jsonx.MarshalString(routetest.Obj(t, r, "GET", grantsPath, "", 200)); got != `{"threadIds":[],"modes":{"t 1":"ask"},"defaultMode":"ask","asks":true}` {
		t.Fatalf("grants after revoking %s", got)
	}
	// The chat's permission mode (X: @LockUrLep).
	for _, bad := range []string{`{"threadId":"t2","mode":"yolo"}`, `{"mode":"auto"}`, `[]`} {
		routetest.Obj(t, r, "PUT", grantsPath, bad, 400)
	}
	routetest.Obj(t, r, "PUT", grantsPath, `{"threadId":"t2","mode":"bypass"}`, 200)
	if got := jsonx.MarshalString(routetest.Obj(t, r, "GET", grantsPath, "", 200)); got != `{"threadIds":["t2"],"modes":{"t 1":"ask","t2":"bypass"},"defaultMode":"ask","asks":true}` {
		t.Fatalf("after switching %s", got)
	}
	routetest.Obj(t, r, "PUT", grantsPath, `{"threadId":"t2","mode":"ask"}`, 200)
	if got := jsonx.MarshalString(routetest.Obj(t, r, "GET", grantsPath, "", 200)); got != `{"threadIds":[],"modes":{"t 1":"ask","t2":"ask"},"defaultMode":"ask","asks":true}` {
		t.Fatalf("after switching back %s", got)
	}
	if called {
		t.Fatal("an approval op reached Node")
	}
}
