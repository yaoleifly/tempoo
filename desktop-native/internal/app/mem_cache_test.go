package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestParseDesktopMemLimit(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	if got := parseDesktopMemLimit(env(nil)); got != defaultDesktopMemLimitBytes {
		t.Fatalf("default = %d, want %d", got, defaultDesktopMemLimitBytes)
	}
	if got := parseDesktopMemLimit(env(map[string]string{"GOMEMLIMIT": "256MiB"})); got != 0 {
		t.Fatalf("with GOMEMLIMIT = %d, want 0", got)
	}
	if got := parseDesktopMemLimit(env(map[string]string{"ALMA_DESKTOP_MEMLIMIT": "768"})); got != 768<<20 {
		t.Fatalf("custom MiB = %d, want %d", got, int64(768<<20))
	}
	for _, off := range []string{"0", "off", "OFF"} {
		if got := parseDesktopMemLimit(env(map[string]string{"ALMA_DESKTOP_MEMLIMIT": off})); got != 0 {
			t.Fatalf("disable (%q) = %d, want 0", off, got)
		}
	}
	if got := parseDesktopMemLimit(env(map[string]string{"ALMA_DESKTOP_MEMLIMIT": "bad"})); got != defaultDesktopMemLimitBytes {
		t.Fatalf("invalid = %d, want default %d", got, defaultDesktopMemLimitBytes)
	}
}

func TestPicCacheTrim(t *testing.T) {
	pics := map[string]*cvTeamPic{}
	for i := range 5 {
		p := &cvTeamPic{data: make([]byte, 100)}
		picCacheTouch(p)
		pics[fmt.Sprintf("k%d", i)] = p
	}
	// Protect k0 (oldest) via keep predicate and refresh k1 so k2/k3 are evicted first.
	picCacheTouch(pics["k1"])
	picCacheTrim(pics, func(k string) bool { return k == "k0" }, 3, 1000)
	if len(pics) != 3 {
		t.Fatalf("len = %d, want 3", len(pics))
	}
	for _, want := range []string{"k0", "k1", "k4"} {
		if _, ok := pics[want]; !ok {
			t.Fatalf("expected %s to be retained, got keys %v", want, pics)
		}
	}

	// Byte cap eviction.
	picCacheTrim(pics, func(k string) bool { return k == "k0" }, 10, 200)
	if len(pics) != 2 {
		t.Fatalf("after byte cap len = %d, want 2", len(pics))
	}
	if _, ok := pics["k0"]; !ok {
		t.Fatal("protected key k0 was evicted")
	}
}

func TestPicCacheTrimAtPinsActiveFramesAndLoading(t *testing.T) {
	pics := map[string]*cvTeamPic{}
	// Create inflight first so it has the oldest LRU seq and frame.
	loading := &cvTeamPic{loading: true}
	picCacheTouchAt(loading, 1)
	pics["inflight"] = loading
	for i := range 6 {
		p := &cvTeamPic{data: make([]byte, 100)}
		picCacheTouchAt(p, 10)
		pics[fmt.Sprintf("f10-%d", i)] = p
	}
	for i := range 4 {
		p := &cvTeamPic{data: make([]byte, 100)}
		picCacheTouchAt(p, 11)
		pics[fmt.Sprintf("f11-%d", i)] = p
	}

	// At frame 11, entries from frames 10 and 11 plus in-flight are all pinned
	// even though both entry count and byte count exceed the configured limits.
	if over := picCacheTrimAt(pics, nil, 11, 3, 200); !over {
		t.Fatal("expected over=true while all entries exceed budget and are pinned")
	}
	if len(pics) != 11 {
		t.Fatalf("len at frame 11 = %d, want 11", len(pics))
	}

	// At frame 12, frame-10 entries unpin and are evicted, while frame-11 and
	// in-flight entries remain.
	if over := picCacheTrimAt(pics, nil, 12, 3, 1000); !over {
		t.Fatal("expected over=true with 4 frame-11 entries + 1 in-flight")
	}
	if len(pics) != 5 {
		t.Fatalf("len at frame 12 = %d, want 5", len(pics))
	}
	for i := range 6 {
		if _, ok := pics[fmt.Sprintf("f10-%d", i)]; ok {
			t.Fatalf("stale f10-%d was not evicted at frame 12", i)
		}
	}

	// At frame 13, frame-11 entries also unpin, leaving 2 newest frame-11 + inflight.
	if over := picCacheTrimAt(pics, nil, 13, 3, 1000); over {
		t.Fatal("expected over=false once frame-11 entries trimmed to cap")
	}
	if len(pics) != 3 {
		t.Fatalf("len at frame 13 = %d, want 3", len(pics))
	}
	if _, ok := pics["inflight"]; !ok {
		t.Fatal("in-flight entry was evicted")
	}

	// Clearing loading lets the stale in-flight entry be evicted.
	loading.loading = false
	if over := picCacheTrimAt(pics, nil, 13, 2, 1000); over {
		t.Fatal("expected over=false after clearing loading")
	}
	if _, ok := pics["inflight"]; ok {
		t.Fatal("completed stale entry was not evicted")
	}
}

func TestPicFetchAndDecodeBoundsConcurrency(t *testing.T) {
	limit := cap(picDecodeSem)
	var active, peak atomic.Int32
	var wg sync.WaitGroup
	n := limit * 4
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err, canceled := picFetchAndDecode(
				context.Background(),
				true,
				func() ([]byte, error) {
					cur := active.Add(1)
					for {
						prev := peak.Load()
						if cur <= prev || peak.CompareAndSwap(prev, cur) {
							break
						}
					}
					time.Sleep(15 * time.Millisecond)
					return []byte("x"), nil
				},
				func(b []byte) (ui.ImageSource, error) {
					active.Add(-1)
					return nil, nil
				},
			)
			if err != nil || canceled {
				t.Errorf("unexpected err=%v canceled=%v", err, canceled)
			}
		}()
	}
	wg.Wait()
	if got := int(peak.Load()); got > limit {
		t.Fatalf("peak concurrent fetch+decode = %d, want <= %d", got, limit)
	}
}

func TestMsgPicNoThrashAndIdleReclaim(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(raw)
	}))
	defer srv.Close()

	a := New()
	defer a.Close()
	if a.ctx == nil {
		a.ctx = context.Background()
	}
	a.client = api.NewClient(srv.URL)
	postCh := make(chan func(), 256)
	a.post = func(fn func()) { postCh <- fn }

	total := picCacheMaxEntries + 12
	a.picFrame.Store(1)
	for i := range total {
		a.msgPic(fmt.Sprintf("%s/%d.png", srv.URL, i))
	}

	// Simulate UI frames re-rendering every image while completions drain: no
	// image may be evicted or fetched a second time (Discord: tangcuyu).
	deadline := time.After(10 * time.Second)
	for done := 0; done < total; {
		select {
		case fn := <-postCh:
			fn()
			done++
			a.picFrame.Add(1)
			for i := range total {
				a.msgPic(fmt.Sprintf("%s/%d.png", srv.URL, i))
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %d/%d image loads", done, total)
		}
	}
	if got := int(hits.Load()); got != total {
		t.Fatalf("HTTP fetches = %d, want %d (eviction thrash)", got, total)
	}
	if got := len(a.msgUI.media.pics); got != total {
		t.Fatalf("cached pics while visible = %d, want %d", got, total)
	}
	if !a.msgUI.media.picsOver {
		t.Fatal("expected picsOver=true while above picCacheMaxEntries")
	}

	// Scrolling away / switching threads advances two frames without touching
	// those URLs; msgTrimIdlePics must reclaim back down to picCacheMaxEntries.
	a.picFrame.Add(1)
	a.msgTrimIdlePics()
	if got := len(a.msgUI.media.pics); got != total {
		t.Fatalf("reclaimed too early on next frame: %d, want %d", got, total)
	}
	a.picFrame.Add(1)
	a.msgTrimIdlePics()
	if got := len(a.msgUI.media.pics); got != picCacheMaxEntries {
		t.Fatalf("cached pics after leaving frame = %d, want %d", got, picCacheMaxEntries)
	}
	if a.msgUI.media.picsOver {
		t.Fatal("expected picsOver=false after reclaiming idle pics")
	}
}

func TestMsgPicStaleCompletionIgnored(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(raw)
	}))
	defer srv.Close()

	a := New()
	defer a.Close()
	if a.ctx == nil {
		a.ctx = context.Background()
	}
	a.client = api.NewClient(srv.URL)
	postCh := make(chan func(), 4)
	a.post = func(fn func()) { postCh <- fn }

	u := srv.URL + "/stale.png"
	oldPic := a.msgPic(u)
	replacement := &cvTeamPic{}
	a.msgUI.media.pics[u] = replacement

	select {
	case fn := <-postCh:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for stale completion")
	}
	if oldPic.loading {
		t.Fatal("expected oldPic.loading=false after completion")
	}
	if a.msgUI.media.pics[u] != replacement {
		t.Fatal("stale completion replaced newer cache entry")
	}
	if replacement.src != nil {
		t.Fatal("stale completion mutated replacement entry")
	}
}

func TestPruneThreadCachesAndIdleSubRuns(t *testing.T) {
	a := &App{
		current: "t-active",
		msgUI: msgUIState{
			derived:  map[string]*msgDerived{"m1": {}, "m2": {}},
			failed:   map[string]string{"m1": "err", "m2": "err"},
			compact:  map[string]bool{"m1": true, "m2": true},
			segs:     map[string]*msgSegState{"m1-activity-0": {}, "m2-activity-0": {}},
			collapse: map[string]*msgCollapseState{"m1/think": {}, "tc1/detail": {}, "m2/think": {}},
			rows:     map[string]bool{"tc1": true, "tc2": true},
		},
		tk: tkState{
			acp: map[string]*tkACPList{"t-evict\x00p1": {}, "t-active\x00p1": {}},
		},
	}
	x1ArtCaches[a] = map[x1ArtKey]*x1ArtCache{{"m1", false}: {}, {"m1", true}: {}, {"m2", false}: {}}
	msgCullW[a] = map[string]*msgCullRow{"m1/tool": {}, "m2/tool": {}}
	w6Fields["t-evict"] = &w6DotField{}
	w6Fields["t-active"] = &w6DotField{}
	ms := a.mzS()
	ms.think["m1:0"] = &mzText{in: "a", out: "a"}
	ms.think["m2:0"] = &mzText{in: "b", out: "b"}
	ms.user.texts = map[string]*mzText{"m1:0:0": {in: "u1", out: "u1"}, "m2:0:0": {in: "u2", out: "u2"}}
	ms.tasks = map[string]*mzTaskScroll{"task:tc1": {}, "task:tc2": {}}
	t.Cleanup(func() {
		delete(x1ArtCaches, a)
		delete(msgCullW, a)
		delete(w6Fields, "t-evict")
		delete(w6Fields, "t-active")
		delete(msgToolStores, a)
		mzStatesMu.Lock()
		delete(mzStates, a)
		mzStatesMu.Unlock()
	})

	mt := a.msgTools()
	mt.subs["sub-done-evict"] = &msgSubRun{threadID: "t-evict", streaming: false}
	mt.subs["sub-stream-evict"] = &msgSubRun{threadID: "t-evict", streaming: true}
	mt.subs["sub-active"] = &msgSubRun{threadID: "t-active", streaming: false}
	mt.subLoaded["t-evict"] = true
	for i := range maxIdleSubRuns + 10 {
		mt.subs[fmt.Sprintf("sub-idle-%d", i)] = &msgSubRun{threadID: fmt.Sprintf("t-other-%d", i), streaming: false}
	}

	ts := &threadState{
		id: "t-evict",
		data: &api.ThreadWithMessages{
			Messages: []api.Message{{
				ID: "m1",
				Message: api.UIMessage{
					Parts: []api.Part{{ToolCallID: "tc1"}},
				},
			}},
		},
	}
	a.pruneThreadCaches("t-evict", ts)

	if _, ok := a.msgUI.derived["m1"]; ok {
		t.Fatal("m1 derived not pruned")
	}
	if _, ok := a.msgUI.derived["m2"]; !ok {
		t.Fatal("m2 derived should remain")
	}
	if _, ok := a.msgUI.segs["m1-activity-0"]; ok {
		t.Fatal("m1 segs not pruned")
	}
	if _, ok := a.msgUI.collapse["m1/think"]; ok {
		t.Fatal("m1 collapse not pruned")
	}
	if _, ok := a.msgUI.collapse["tc1/detail"]; ok {
		t.Fatal("tc1 detail collapse not pruned")
	}
	if _, ok := a.msgUI.rows["tc1"]; ok {
		t.Fatal("tc1 row not pruned")
	}
	if _, ok := x1ArtCaches[a][x1ArtKey{"m1", false}]; ok {
		t.Fatal("m1 x1ArtCache not pruned")
	}
	if _, ok := msgCullW[a]["m1/tool"]; ok {
		t.Fatal("m1 msgCullW not pruned")
	}
	if _, ok := a.tk.acp["t-evict\x00p1"]; ok {
		t.Fatal("t-evict acp slash cache not pruned")
	}
	if _, ok := a.tk.acp["t-active\x00p1"]; !ok {
		t.Fatal("t-active acp slash cache should remain")
	}
	if _, ok := w6Fields["t-evict"]; ok {
		t.Fatal("w6Fields for evicted thread not pruned")
	}
	if _, ok := ms.think["m1:0"]; ok {
		t.Fatal("m1 mzState.think not pruned")
	}
	if _, ok := ms.think["m2:0"]; !ok {
		t.Fatal("m2 mzState.think should remain")
	}
	if _, ok := ms.user.texts["m1:0:0"]; ok {
		t.Fatal("m1 mzState.user.texts not pruned")
	}
	if _, ok := ms.user.texts["m2:0:0"]; !ok {
		t.Fatal("m2 mzState.user.texts should remain")
	}
	if _, ok := ms.tasks["task:tc1"]; ok {
		t.Fatal("tc1 mzState.tasks not pruned")
	}
	if _, ok := ms.tasks["task:tc2"]; !ok {
		t.Fatal("tc2 mzState.tasks should remain")
	}
	if _, ok := mt.subs["sub-done-evict"]; ok {
		t.Fatal("finished subagent run for evicted thread not pruned")
	}
	if _, ok := mt.subs["sub-stream-evict"]; !ok {
		t.Fatal("streaming subagent run must not be pruned")
	}
	if _, ok := mt.subs["sub-active"]; !ok {
		t.Fatal("active thread subagent run must not be pruned")
	}
	idleCount := 0
	for _, r := range mt.subs {
		if !r.streaming && r.threadID != "t-active" {
			idleCount++
		}
	}
	if idleCount > maxIdleSubRuns {
		t.Fatalf("idle subagent runs = %d, want <= %d", idleCount, maxIdleSubRuns)
	}
}

func TestCleanupAppCaches(t *testing.T) {
	a := &App{}
	powerCancelled, awakeReleased, ttsCancelled := false, false, false
	fa6PowerStates.Store(a, &fa6PowerState{
		cancel:       func() { powerCancelled = true },
		awakeRelease: func() { awakeReleased = true },
	})
	w4TtsHubs.Store(a, &w4TtsHub{cancel: func() { ttsCancelled = true }})
	tgsStates.Store(a, &tgsState{
		almaTimer:  time.AfterFunc(time.Hour, func() {}),
		herdrTimer: time.AfterFunc(time.Hour, func() {}),
	})
	daemonAppStates.Store(a, "x")
	fa6CapHosts.Store(a, "y")
	k2UpdHosts.Store(a, "z")
	bpgStates[a] = &bpgState{inputs: map[string]*bpgInput{}, widgets: map[string]*bpgWidget{}, heights: map[string]float32{}}
	x1ArtCaches[a] = map[x1ArtKey]*x1ArtCache{{"m1", false}: {}}

	a.cleanupAppCaches()

	if !powerCancelled || !awakeReleased || !ttsCancelled {
		t.Fatalf("expected callbacks to run: power=%v awake=%v tts=%v", powerCancelled, awakeReleased, ttsCancelled)
	}
	for name, m := range map[string]*struct{ loaded bool }{
		"fa6PowerStates":  {func() bool { _, ok := fa6PowerStates.Load(a); return ok }()},
		"w4TtsHubs":       {func() bool { _, ok := w4TtsHubs.Load(a); return ok }()},
		"tgsStates":       {func() bool { _, ok := tgsStates.Load(a); return ok }()},
		"daemonAppStates": {func() bool { _, ok := daemonAppStates.Load(a); return ok }()},
		"fa6CapHosts":     {func() bool { _, ok := fa6CapHosts.Load(a); return ok }()},
		"k2UpdHosts":      {func() bool { _, ok := k2UpdHosts.Load(a); return ok }()},
	} {
		if m.loaded {
			t.Errorf("%s entry leaked after cleanupAppCaches", name)
		}
	}
	if _, ok := bpgStates[a]; ok {
		t.Error("bpgStates entry leaked")
	}
	if _, ok := x1ArtCaches[a]; ok {
		t.Error("x1ArtCaches entry leaked")
	}
}

func TestApServerAndVisualCacheBounds(t *testing.T) {
	srv := &apServer{base: "http://127.0.0.1:1/tok"}
	for i := range apMaxPages + 20 {
		srv.pageURL(fmt.Sprintf("<html>page-%d</html>", i))
	}
	if got := len(srv.pages); got != apMaxPages {
		t.Fatalf("apServer.pages len = %d, want %d", got, apMaxPages)
	}
	for i := range apMaxDirs + 20 {
		srv.absPageURLOn(nil, fmt.Sprintf("/tmp/dir-%d/index.html", i))
	}
	if got := len(srv.dirs); got != apMaxDirs {
		t.Fatalf("apServer.dirs len = %d, want %d", got, apMaxDirs)
	}

	origSvg := apSvgCaches
	origMer := apMermaidCaches
	apSvgCaches = map[string]*apSvgCache{}
	apMermaidCaches = map[string]*apMermaidCache{}
	t.Cleanup(func() {
		apSvgCaches = origSvg
		apMermaidCaches = origMer
	})
	for i := range apMaxSvgCaches + 15 {
		k := fmt.Sprintf("svg-%d", i)
		apSvgCaches[k] = &apSvgCache{used: uint64(i + 1)}
		apTrimSvgCaches(k)
	}
	if got := len(apSvgCaches); got != apMaxSvgCaches {
		t.Fatalf("apSvgCaches len = %d, want %d", got, apMaxSvgCaches)
	}
	for i := range apMaxMermaidCaches + 15 {
		k := fmt.Sprintf("mer-%d", i)
		apMermaidCaches[k] = &apMermaidCache{used: uint64(i + 1)}
		apTrimMermaidCaches(k)
	}
	if got := len(apMermaidCaches); got != apMaxMermaidCaches {
		t.Fatalf("apMermaidCaches len = %d, want %d", got, apMaxMermaidCaches)
	}
}

func TestBpgHdcPaneAndQwPaCacheBounds(t *testing.T) {
	a := &App{}
	t.Cleanup(func() { delete(bpgStates, a) })

	st := a.bpg()
	for i := range bpgMaxHeights + 30 {
		st.setHeight(fmt.Sprintf("h-%d", i), float32(100+i))
	}
	if got := len(st.heights); got != bpgMaxHeights {
		t.Fatalf("bpg heights len = %d, want %d", got, bpgMaxHeights)
	}
	for i := range bpgMaxInputs + 20 {
		pt := &api.Part{Input: json.RawMessage(fmt.Sprintf(`{"title":"t-%d"}`, i))}
		a.bpgParse(fmt.Sprintf("in-%d", i), pt)
	}
	if got := len(st.inputs); got != bpgMaxInputs {
		t.Fatalf("bpg inputs len = %d, want %d", got, bpgMaxInputs)
	}

	mkSel := func(id string) *hdcSel {
		s := &hdcSel{HostID: "h"}
		s.Pane.ID = id
		return s
	}
	hs := &hdcState{
		panes: map[string]*hdcPaneSt{},
		kept:  []*herdr.ChatStore{{PaneID: "p-kept"}},
		key:   "h:p-active",
	}
	hs.pane(mkSel("p-active"))
	hs.pane(mkSel("p-kept"))
	effPane := hs.pane(mkSel("p-eff"))
	effPane.effects = map[string]*hdcEffect{"run": {}}
	for i := range maxHdcPanes + 15 {
		hs.pane(mkSel(fmt.Sprintf("p-%d", i)))
	}
	if got := len(hs.panes); got != maxHdcPanes {
		t.Fatalf("hdcState.panes len = %d, want %d", got, maxHdcPanes)
	}
	for _, preserved := range []string{"h:p-active", "h:p-kept", "h:p-eff"} {
		if _, ok := hs.panes[preserved]; !ok {
			t.Fatalf("expected %s to survive trimPanes", preserved)
		}
	}

	r := &qwPaRunner{pics: map[string]*qwPaPic{}}
	for i := range picCacheMaxEntries + 10 {
		k := fmt.Sprintf("pic-%d", i)
		r.pics[k] = &qwPaPic{data: make([]byte, 16), used: uint64(i + 1)}
		r.trimPics(k)
	}
	if got := len(r.pics); got != picCacheMaxEntries {
		t.Fatalf("qwPaRunner.pics len = %d, want %d", got, picCacheMaxEntries)
	}
}

func TestTkSlashLoadIgnoresURLsAndPaths(t *testing.T) {
	a := &App{
		client: &api.Client{},
		tk: tkState{
			acp: map[string]*tkACPList{},
		},
	}
	// Non-command slashes must not start plugin/ACP command fetches.
	for _, txt := range []string{
		"https://example.com/foo/bar",
		"check src/internal/app/main.go",
		"a/b/c",
		"already picked /cmd and kept typing",
	} {
		a.tkSlashLoad("main", txt)
		if a.tk.plugGet || !a.tk.plugAt.IsZero() {
			t.Fatalf("tkSlashLoad(%q) unexpectedly triggered plugin/ACP load", txt)
		}
	}
}

func TestTgsStateCacheBounds(t *testing.T) {
	st := &tgsState{}
	for i := range tgsMaxAsked + 50 {
		st.markAskedLocked(fmt.Sprintf("k-%d", i))
	}
	if got := len(st.asked); got != tgsMaxAsked {
		t.Fatalf("tgsState.asked len = %d, want %d", got, tgsMaxAsked)
	}
	for i := range tgsMaxCache + 50 {
		st.putLocked(fmt.Sprintf("c-%d", i), api.ToolGroupSummaryText{En: fmt.Sprintf("sum-%d", i)})
	}
	if got := len(st.cache); got != tgsMaxCache {
		t.Fatalf("tgsState.cache len = %d, want %d", got, tgsMaxCache)
	}
	if _, ok := st.cache["c-0"]; ok {
		t.Fatal("oldest tgs cache entry c-0 should have been evicted")
	}
	if _, ok := st.cache[fmt.Sprintf("c-%d", tgsMaxCache+49)]; !ok {
		t.Fatal("newest tgs cache entry should be retained")
	}
}

func TestDesktopAdaptiveMemLimit(t *testing.T) {
	const mb = 1 << 20
	base := int64(defaultDesktopMemLimitBytes)
	if got := desktopAdaptiveMemLimit(base, 120*mb, 40*mb); got != base {
		t.Fatalf("small heap keeps the base, got %d MiB", got/mb)
	}
	// A heap past the base: the limit clears it by half the live heap.
	got := desktopAdaptiveMemLimit(base, 700*mb, 60*mb)
	if got < 700*mb+60*mb+350*mb || got%desktopMemLimitStep != 0 {
		t.Fatalf("700 MiB live: %d MiB", got/mb)
	}
	// Never within desktopMemHeadroomMin of what the process holds.
	for live := uint64(0); live < 4096*mb; live += 37 * mb {
		if lim := desktopAdaptiveMemLimit(base, live, 50*mb); lim < int64(live)+50*mb+desktopMemHeadroomMin && lim != base {
			t.Fatalf("live %d MiB: limit %d MiB", live/mb, lim/mb)
		}
	}
	// Back to the base as the heap shrinks.
	if got := desktopAdaptiveMemLimit(base, 200*mb, 50*mb); got != base {
		t.Fatalf("shrunk: %d MiB", got/mb)
	}
}

// BenchmarkGCUnderSoftLimit shows why the soft limit floats: a live heap
// over the limit makes the GC run back to back. Each op allocates 1 MiB
// of garbage over a retained 256 MiB heap; gc-cycles/op and gc-cpu-% are
// reported for a fixed 192 MiB limit (the 0.4.2784 policy for a heap past
// it) and for desktopAdaptiveMemLimit's.
func BenchmarkGCUnderSoftLimit(b *testing.B) {
	const mb = 1 << 20
	run := func(b *testing.B, limit func(live uint64) int64) {
		keep := make([][]byte, 256)
		for i := range keep {
			keep[i] = make([]byte, mb)
			for j := 0; j < mb; j += 4096 {
				keep[i][j] = 1
			}
		}
		runtime.GC()
		prev := debug.SetMemoryLimit(limit(256 * mb))
		defer debug.SetMemoryLimit(prev)
		s := []metrics.Sample{{Name: "/gc/cycles/total:gc-cycles"}, {Name: "/cpu/classes/gc/total:cpu-seconds"}, {Name: "/cpu/classes/total:cpu-seconds"}}
		metrics.Read(s)
		c0, g0, t0 := s[0].Value.Uint64(), s[1].Value.Float64(), s[2].Value.Float64()
		var sink []byte
		b.ResetTimer()
		for b.Loop() {
			for range 16 {
				sink = make([]byte, 64<<10)
			}
		}
		b.StopTimer()
		metrics.Read(s)
		c1, g1, t1 := s[0].Value.Uint64(), s[1].Value.Float64(), s[2].Value.Float64()
		b.ReportMetric(float64(c1-c0)/float64(b.N), "gc-cycles/op")
		if t1 > t0 {
			b.ReportMetric(100*(g1-g0)/(t1-t0), "gc-cpu-%")
		}
		runtime.KeepAlive(keep)
		_ = sink
	}
	b.Run("fixed", func(b *testing.B) { run(b, func(uint64) int64 { return 192 * mb }) })
	b.Run("adaptive", func(b *testing.B) {
		run(b, func(live uint64) int64 { return desktopAdaptiveMemLimit(192*mb, live, 16*mb) })
	})
}
