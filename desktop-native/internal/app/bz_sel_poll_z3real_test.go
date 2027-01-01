//go:build z3real

package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

// TestZ3RealSelectionPollRestsWithThePage: an open page nobody selects in
// redraws nothing, and a selection made in it still shows at once. The poll
// used to build the main window some thirteen times a second.
func TestZ3RealSelectionPollRestsWithThePage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><title>Words</title><p id=p>Some words to select.</p>`)
	}))
	defer srv.Close()
	a := New()
	a.win = z3RealWin
	onMain := func(fn func()) {
		done := make(chan struct{})
		mygo.RunOnMain(func() { fn(); close(done) })
		<-done
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			var is bool
			onMain(func() { is = ok() })
			if is {
				return
			}
		}
		t.Fatal("never: ", what)
	}
	var tb *bpTab
	z := a.bzS()
	onMain(func() {
		a.bpS().sessions[""] = mygo.NewEphemeralSession()
		s := a.artS()
		s.wsID, s.open, s.tab = "ws-0", true, artTabPreview
		w := a.bpWorkspace(s.wsID)
		tb = a.bpOpenURL(w, srv.URL, "user")
		a.bpEnsureView(w, tb)
	})
	defer onMain(func() { a.artS().open = false }) // ends the poll
	until("the page loaded", func() bool { return tb.view != nil && tb.loadSeq > 0 })
	onMain(func() { z.polling = true; a.bzSelPoll() })
	until("the page reports", func() bool { return z.selKey != "" })
	time.Sleep(time.Second)

	before := a.looks.updates.Load()
	time.Sleep(3 * time.Second)
	if n := a.looks.updates.Load() - before; n > 0 {
		t.Errorf("a page at rest redrew the window %d times in 3s", n)
	}
	if _, err := tb.view.Page().Eval(`getSelection().selectAllChildren(document.getElementById('p')); document.dispatchEvent(new MouseEvent('mouseup', {bubbles: true})); 1`); err != nil {
		t.Fatal(err)
	}
	until("the selection shows", func() bool { return z.sel != nil && z.sel.Text == "Some words to select." })
	if a.looks.updates.Load() == before {
		t.Error("the selection redrew nothing")
	}
	if _, err := tb.view.Page().Eval(`getSelection().removeAllRanges(); document.dispatchEvent(new MouseEvent('mouseup', {bubbles: true})); 1`); err != nil {
		t.Fatal(err)
	}
	until("the selection goes", func() bool { return z.sel == nil })
}
