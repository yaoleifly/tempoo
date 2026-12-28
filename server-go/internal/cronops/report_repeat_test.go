package cronops

import (
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The pair from yetone/alma#9: the main conversation's answer, then the
// dispatch report 70s later, 80.7% bigram overlap.
const (
	issue9Reply  = "最新版本的主要变化：桌面端现在会在子代理中途加入时显示它已经做过的事情，Bash 工具的超时参数改名为 timeout_ms 并标明单位，iOS 打开文件时先显示内容再排版，代码块可以横向滚动而不会误触选择。另外修复了若干稳定性问题，包括通知重复和线程状态同步。"
	issue9Report = "这次更新的主要变化：桌面端在子代理中途加入时会显示它已经做过的事情，Bash 工具的超时参数改名为 timeout_ms 并标明单位，iOS 打开文件时先显示内容再排版，代码块可以横向滚动而不会误触选择。"
	issue9Other  = "我已经把发布说明整理好并发到了群里，另外明天上午十点有一个和设计团队的评审会议，需要准备新版本的截图和演示脚本。"
)

var t0 = time.Date(2026, 12, 24, 10, 19, 7, 0, time.UTC)

func iso(t time.Time) string { return t.Format("2006-01-02T15:04:05.000Z") }

func trow(id, role, text string, at time.Time, meta string) any {
	m, _ := jsonx.Parse([]byte(`{"id":"` + id + `","role":"` + role + `","parts":[{"type":"text","text":` + jsonx.MarshalString(text) + `}]}`))
	md, _ := jsonx.Parse([]byte(meta))
	o := jsonx.NewObject()
	o.Set("id", id)
	o.Set("message", m)
	o.Set("metadata", md)
	o.Set("createdAt", iso(at))
	return o
}

func TestReportRepeatsEarlier(t *testing.T) {
	if dup, ok := IsNearDuplicateReply(issue9Reply, issue9Report); !ok || !dup {
		t.Fatalf("the issue's pair should be a near duplicate: %v %v", dup, ok)
	}
	if dup, _ := IsNearDuplicateReply(issue9Reply, issue9Other); dup {
		t.Fatal("the unrelated report should not be a near duplicate")
	}
	user := func(at time.Time) any { return trow("u1", "user", "最新版本改了什么", at, `{}`) }
	reply := func(at time.Time) any { return trow("main--a1", "assistant", issue9Reply, at, `{}`) }
	report := func(text string, at time.Time) any {
		return trow("main--pn-b8a81297053db591a9a01dc1", "assistant", text, at, `{"personal":{"type":"message","kind":"dispatch","status":"done"}}`)
	}
	sec := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Second) }

	cases := []struct {
		name string
		path []any
		want string
	}{
		{"issue 9: report 70s after the main reply", []any{user(sec(-60)), reply(t0), report(issue9Report, sec(70))}, "main--a1"},
		{"exact repeat after 70s", []any{user(sec(-60)), reply(t0), report(issue9Reply, sec(70))}, "main--a1"},
		{"a different report is kept", []any{user(sec(-60)), reply(t0), report(issue9Other, sec(70))}, ""},
		{"outside the 10 minute window", []any{user(sec(-60)), reply(t0), report(issue9Report, sec(601))}, ""},
		{"exactly 10 minutes is still in the window", []any{user(sec(-60)), reply(t0), report(issue9Report, sec(600))}, "main--a1"},
		{"a new user request in between", []any{user(sec(-60)), reply(t0), trow("u2", "user", "谢谢", sec(30), `{}`), report(issue9Report, sec(70))}, ""},
		{"a progress notice in between is passed over", []any{user(sec(-60)), reply(t0),
			trow("main--pn-p1", "assistant", "还在整理发布说明", sec(20), `{"personal":{"type":"message","kind":"dispatch","status":"progress"}}`),
			report(issue9Report, sec(70))}, "main--a1"},
		{"a reply already marked a repeat is not the target", []any{user(sec(-60)), reply(t0),
			trow("main--a2", "assistant", issue9Other, sec(10), `{"personalDuplicateOf":"main--a1"}`),
			report(issue9Report, sec(70))}, "main--a1"},
		{"an empty report", []any{user(sec(-60)), reply(t0), report("", sec(70))}, ""},
		{"a report already hidden", []any{user(sec(-60)), reply(t0),
			trow("main--pn-b8a81297053db591a9a01dc1", "assistant", issue9Report, sec(70), `{"personal":{"type":"message","kind":"dispatch"},"personalDuplicateOf":"main--a1"}`)}, ""},
		{"no earlier reply", []any{user(sec(-60)), report(issue9Report, sec(70))}, ""},
		{"the report is not on the path", []any{user(sec(-60)), reply(t0)}, ""},
	}
	for _, c := range cases {
		got, ok := ReportRepeatsEarlier(c.path, "main--pn-b8a81297053db591a9a01dc1")
		if !ok || got != c.want {
			t.Errorf("%s: got %q %v, want %q", c.name, got, ok, c.want)
		}
	}
}
