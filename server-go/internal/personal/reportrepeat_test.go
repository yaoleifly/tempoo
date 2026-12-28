package personal

import (
	"context"
	"testing"
)

// yetone/alma#9: a dispatch report posted after the main conversation
// already gave the same answer is marked a repeat of it and not pushed;
// a report that says something else is posted and pushed as before.
func TestDispatchReportRepeatingMainReplyIsHidden(t *testing.T) {
	finish := func(t *testing.T, kind, reportOf string) (*fakeHost, *Agent) {
		t.Helper()
		a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true}}`)
		h.threads["bg1"] = true
		h.reportOf = reportOf
		a.mu.Lock()
		run := a.newRunLocked(obj("kind", kind, "title", "Release notes", "threadId", "bg1", "status", "running"))
		a.finishRunLocked(context.Background(), run, "done", sp("All done: the report is shipped."), nil, true)
		a.mu.Unlock()
		return h, a
	}

	h, a := finish(t, "dispatch", "main--a1")
	if len(h.notices) != 1 || len(h.reportAsks) != 1 || h.reportAsks[0] != "main|n1" {
		t.Fatalf("posted %q asked %q", h.notices, h.reportAsks)
	}
	if len(h.hidden) != 1 || h.hidden[0] != "n1|main--a1" {
		t.Fatalf("hidden %q", h.hidden)
	}
	if len(h.pushes) != 0 {
		t.Fatalf("a hidden report was pushed: %q", h.pushes)
	}
	run := a.GetRun(sv(a.st.runs[0], "id"))
	if run.Val("reportStatus") != "delivered" || run.Val("reportMessageId") != "n1" {
		t.Fatalf("run %v", run)
	}

	h, _ = finish(t, "dispatch", "")
	if len(h.notices) != 1 || len(h.hidden) != 0 || len(h.pushes) != 1 {
		t.Fatalf("distinct report: notices %q hidden %q pushes %q", h.notices, h.hidden, h.pushes)
	}

	h, _ = finish(t, "routine", "main--a1")
	if len(h.notices) != 1 || len(h.reportAsks) != 0 || len(h.hidden) != 0 || len(h.pushes) != 1 {
		t.Fatalf("routine report: notices %q asks %q hidden %q pushes %q", h.notices, h.reportAsks, h.hidden, h.pushes)
	}
}

// A progress line is not a report: it is never checked.
func TestDispatchProgressNoticeIsNotChecked(t *testing.T) {
	a, h, _ := newTurnAgent(t, `{"settings":{"threadId":"main","reportResults":true}}`)
	h.reportOf = "main--a1"
	a.mu.Lock()
	a.notifyToLocked(context.Background(), "", "found the numbers", obj("type", "message", "status", "progress", "kind", "dispatch"), nil, "run:r1", nil)
	a.mu.Unlock()
	if len(h.notices) != 1 || len(h.reportAsks) != 0 || len(h.hidden) != 0 {
		t.Fatalf("notices %q asks %q hidden %q", h.notices, h.reportAsks, h.hidden)
	}
}
