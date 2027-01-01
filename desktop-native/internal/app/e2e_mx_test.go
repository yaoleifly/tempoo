//go:build e2e

package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// mxSeed is a user message carrying a system reminder, and a reply with a
// blockquote, a plain paragraph, a markdown image and a used memory.
const mxSeed = `{"id": "mx-r-{S}", "title": "Alignment", "model": "fake:fake-1", "metadata": {"activePath": ["mx-r1-{S}", "mx-r2-{S}"]}, "createdAt": "2026-10-30T11:00:00.000Z", "updatedAt": "2026-10-30T11:00:20.000Z", "messages": [{"id": "mx-r1-{S}", "role": "user", "parts": [{"type": "text", "text": "Please check the build.\n\n<system-reminder>\nBackground task finished: build #42 passed in 1.2s.\n</system-reminder>"}], "_parentId": null, "_depth": 0, "_metadata": {}, "_createdAt": "2026-10-30T11:00:00.000Z"}, {"id": "mx-r2-{S}", "role": "assistant", "parts": [{"type": "step-start"}, {"type": "text", "text": "> Quoted guidance from the docs, rendered as an italic blockquote.\n\nThe quick brown fox jumps over the lazy dog at dawn by the river bank.\n\n![chart](data:image/svg+xml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHdpZHRoPSIzMjAiIGhlaWdodD0iMTgwIiB2aWV3Qm94PSIwIDAgMzIwIDE4MCI+PHJlY3Qgd2lkdGg9IjMyMCIgaGVpZ2h0PSIxODAiIGZpbGw9IiM2MWFmZWYiLz48Y2lyY2xlIGN4PSI5MCIgY3k9IjkwIiByPSI0MCIgZmlsbD0iI2ZmZmZmZiIgZmlsbC1vcGFjaXR5PSIuNyIvPjwvc3ZnPg==)", "state": "done"}], "_parentId": "mx-r1-{S}", "_depth": 1, "_metadata": {"model": "fake:fake-1", "usedMemories": [{"id": "m1", "content": "The user likes short, concrete answers."}]}, "_createdAt": "2026-10-30T11:00:02.000Z"}]}`

const mxPara = "The quick brown fox jumps over the lazy dog at dawn by the river bank."

// TestE2EMx shoots the alignment pass: the italic blockquote, a reminder
// bubble's Copy, the read-aloud spinner, the memory popover with its
// toolbar kept, the selection pill (and wrapped), the scratch toast, the
// snippet dialog idle and busy, the lightbox's enter frames and its error
// toast, and the sources list's favicons.
func TestE2EMx(t *testing.T) {
	src := strings.TrimSuffix(strings.TrimPrefix(srcE2ESeed, `{"threads": [`), `]}`)
	seed := `{"threads": [` + strings.ReplaceAll(mxSeed, "{S}", "light") + `, ` + strings.ReplaceAll(mxSeed, "{S}", "dark") + `, ` + src + `]}`
	a, p, tt, _ := msgE2EStart(t, seed)
	defer a.Close()
	if a.settingsTree == nil {
		a.settingsTree = map[string]any{}
	}
	chat, _ := a.settingsTree["chat"].(map[string]any)
	if chat == nil {
		chat = map[string]any{}
		a.settingsTree["chat"] = chat
	}
	chat["selectionActions"] = []any{
		map[string]any{"label": "Explain in plain words", "prompt": "Explain this"},
		map[string]any{"label": "Summarize for a reader", "prompt": "Summarize this"},
		map[string]any{"label": "Find counterexamples", "prompt": "Find counterexamples"},
	}
	for _, scheme := range []string{"light", "dark"} {
		a.themeSetting = scheme
		tt.SetDark(scheme == "dark")
		tt.SetSize(1280, 820)
		sh := func(name string) { shot(t, tt, scheme+"-"+name) }
		rest := func() {
			tt.Move(640, 20)
			tt.Advance(700 * time.Millisecond)
		}
		id, uid, mid := "mx-r-"+scheme, "mx-r1-"+scheme, "mx-r2-"+scheme
		a.msgUI = msgUIState{}
		a.toasts = nil
		a.openThread(id)
		p.until(t, id, 10*time.Second, tt, func() bool {
			ts := a.states[id]
			return ts != nil && ts.data != nil && len(ts.data.Messages) == 2
		})
		// The reply's image decodes off the UI thread; the Electron ref
		// waits 3s after load, so shoot with it in place.
		p.until(t, "mx pic", 10*time.Second, tt, func() bool {
			for _, pic := range a.msgState().media.pics {
				if pic.src != nil || pic.failed {
					return true
				}
			}
			return false
		})
		rest()
		sh("mx-rest")

		// A reminder bubble keeps Copy.
		if r, ok := tt.Find("Please check the build."); ok {
			tt.Move(r.X+r.W/2, r.Y+r.H/2)
			tt.Advance(400 * time.Millisecond)
			if _, ok := tt.Find("Copy"); !ok {
				t.Errorf("%s: reminder bubble has no Copy", scheme)
			}
			sh("mx-reminder-hover")
		} else {
			t.Errorf("%s: user text not found; texts %q", scheme, tt.Texts())
		}
		_ = uid

		// The read-aloud spinner (loading) on the reply's toolbar.
		para, ok := tt.Find(mxPara)
		if !ok {
			t.Fatalf("%s: paragraph not found; texts %q", scheme, tt.Texts())
		}
		sp := a.ttsPlayer()
		sp.mu.Lock()
		sp.playID, sp.playStat = mid, "loading"
		sp.mu.Unlock()
		tt.Move(para.X+20, para.Y+para.H/2)
		tt.Advance(400 * time.Millisecond)
		sh("mx-readaloud-0")
		tt.Advance(250 * time.Millisecond)
		sh("mx-readaloud-250")
		sp.mu.Lock()
		sp.playID, sp.playStat = "", ""
		sp.mu.Unlock()

		// The memory popover: the toolbar stays while it is open.
		if mem, ok := tt.Find("Memory"); ok {
			tt.Move(mem.X+mem.W/2, mem.Y+mem.H/2)
			tt.Advance(400 * time.Millisecond)
			if !tt.HasText("Used Memories") {
				t.Errorf("%s: memory popover not shown", scheme)
			}
			if !a.mxMemOpen(&a.states[id].data.Messages[1]) {
				t.Errorf("%s: memMsg %q", scheme, a.msgChrome().memMsg)
			}
			sh("mx-memory")
		} else {
			t.Errorf("%s: no memory button", scheme)
		}
		rest()
		tt.Advance(400 * time.Millisecond)

		// The selection pill, then a narrow window that wraps it.
		sel := func() {
			para, _ = tt.Find(mxPara)
			y := para.Y + para.H/2
			tt.Press(para.X+1, y)
			tt.Move(para.X+para.W/2, y)
			tt.Move(para.X+para.W-1, y)
			tt.Release(para.X+para.W-1, y)
			tt.Advance(300 * time.Millisecond)
		}
		sel()
		if !a.msgChrome().sel.open {
			t.Errorf("%s: toolbar not open", scheme)
		}
		sh("mx-pill")

		// Add as reference: the stacked scratch toast. In dark the draft
		// has text, which Enter must keep (the toast takes it, not send).
		if scheme == "dark" {
			a.draft[id] = "note"
		}
		if err := tt.Click("Add as reference"); err != nil {
			t.Errorf("%s: %v", scheme, err)
		}
		p.until(t, "scratch toast", 10*time.Second, tt, func() bool {
			return len(a.toasts) > 0 && (a.toasts[0].action != "" || a.toasts[0].kind == toastError)
		})
		tt.Advance(500 * time.Millisecond)
		sh("mx-scratch-toast")
		if a.toasts[0].kind == toastError {
			t.Errorf("%s: scratch failed: %s", scheme, a.toasts[0].title)
		}
		// Enter confirms it: the token lands in the draft.
		tt.Key(0, ui.KeyEnter)
		tt.Advance(100 * time.Millisecond)
		if !strings.Contains(a.cmpRefMaterialize(id, a.draft[id]), "@[") || scheme == "dark" && !strings.HasPrefix(a.draft[id], "note ") {
			t.Errorf("%s: Enter did not insert (draft %q)", scheme, a.draft[id])
		}
		a.draft[id] = ""
		a.toasts = nil
		rest()

		// The snippet dialog, idle then creating.
		sel()
		if err := tt.Click("Mention selection"); err != nil {
			t.Errorf("%s: %v", scheme, err)
		}
		tt.Advance(400 * time.Millisecond)
		if !a.msgChrome().snip.open {
			t.Errorf("%s: snippet dialog not open", scheme)
		}
		sh("mx-snippet")
		a.msgChrome().snip.busy = true
		tt.Advance(250 * time.Millisecond)
		sh("mx-snippet-busy")
		a.msgChrome().snip.busy = false
		a.msgChrome().snip.open = false
		rest()

		// The wrapped pill in a narrow window.
		tt.SetSize(600, 820)
		rest()
		sel()
		sh("mx-pill-wrap")
		a.msgChrome().sel.open = false
		tt.SetSize(1280, 820)
		rest()

		// The lightbox: its enter frames, then a copy failure's toast.
		p.until(t, "pics", 10*time.Second, tt, func() bool {
			for _, pic := range a.msgState().media.pics {
				if pic.src != nil || pic.failed {
					return true
				}
			}
			return false
		})
		var u string
		for k := range a.msgState().media.pics {
			u = k
		}
		lb := &a.msgState().media.lb
		if lb.img.pics == nil {
			lb.img.pics = map[string]*cvTeamPic{}
		}
		lb.img.pics[u] = a.msgPic(u)
		lb.img.lb.imgs = append(lb.img.lb.imgs[:0], cvTeamLbImg{url: u, filename: "chart.svg"})
		lb.img.lb.open, lb.img.lb.mxEnter = true, true
		a.cvTeamLightboxGo(lb, 0)
		tt.Frame()
		sh("mx-lb-0")
		for _, ms := range []int{50, 100, 200} {
			tt.Advance(50 * time.Millisecond)
			if ms == 200 {
				tt.Advance(50 * time.Millisecond)
			}
			sh("mx-lb-" + itoa(ms))
		}
		tt.Advance(300 * time.Millisecond)
		a.mxLbFailed(true)
		tt.Frame() // the app calls it in a.update, which asks for the frame
		tt.Advance(500 * time.Millisecond)
		if lt := a.mxLb().toasts; len(lt) != 1 || lt[0].h == 0 {
			t.Errorf("%s: lightbox error toast not shown", scheme)
		}
		sh("mx-lb-error")
		lb.img.lb.open = false
		a.toasts, a.mxLb().toasts = nil, nil
		rest()

		// The sources list with favicons, and its link going to the dock.
		a.msgUI = msgUIState{}
		a.openThread("src-a")
		p.until(t, "src-a", 10*time.Second, tt, func() bool {
			ts := a.states["src-a"]
			return ts != nil && ts.data != nil && len(ts.data.Messages) == 2
		})
		rest()
		if err := tt.Click("Used 3 sources"); err != nil {
			t.Errorf("%s: %v", scheme, err)
		}
		tt.Advance(300 * time.Millisecond)
		p.until(t, "favicons", 20*time.Second, tt, func() bool {
			msgFaviconsMu.Lock()
			defer msgFaviconsMu.Unlock()
			f := msgFavicons["go.dev"]
			return f != nil && (f.src != nil || f.missed)
		})
		msgFaviconsMu.Lock()
		if f := msgFavicons["go.dev"]; f == nil || f.src == nil {
			t.Logf("%s: no go.dev favicon (offline?)", scheme)
		}
		msgFaviconsMu.Unlock()
		rest()
		sh("mx-sources")
		_ = tt.Click("Used 3 sources")
		rest()
	}
}
