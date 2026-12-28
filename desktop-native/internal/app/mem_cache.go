package app

// Memory policy, bounded image/cache eviction, and inactive-thread cleanup
// (Discord: xiaoyumuxi).

import (
	"context"
	"os"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/gctune"
)

const (
	// Default soft memory limit for the native desktop process when the user
	// has not configured GOMEMLIMIT or ALMA_DESKTOP_MEMLIMIT.
	defaultDesktopMemLimitBytes = 512 << 20

	// Bounded LRU limits for decoded message/team/board image caches.
	picCacheMaxEntries = 64
	picCacheMaxBytes   = 48 << 20

	// Drop un-uploaded CPU RGBA pixels on large bitmaps (e.g. off-screen images
	// inside one huge virtualized message row) after this many UI frames.
	picDormantReleaseFrames    = 4
	picDormantReleaseMinPixels = 512 * 512

	// Cap on finished subagent accumulators retained outside the active thread.
	maxIdleSubRuns = 32
)

var (
	picCacheSeq          atomic.Uint64
	picDecodeSem         = make(chan struct{}, max(2, min(4, runtime.NumCPU()/2)))
	desktopHeapWatchOnce sync.Once
)

func picDecodeAcquire(ctx context.Context) (func(), bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-ctx.Done():
		return nil, false
	case picDecodeSem <- struct{}{}:
		return func() { <-picDecodeSem }, true
	}
}

// picNeedsDecodeSlotForFetch reports URLs whose fetch step performs local
// CPU/memory work (base64 decoding or reading a local file) rather than waiting
// on a network request.
func picNeedsDecodeSlotForFetch(u string, remote bool) bool {
	if strings.HasPrefix(u, "data:") {
		return true
	}
	return !remote && msgLocalImage(u)
}

// picFetchAndDecode fetches and decodes an image under picDecodeSem so opening
// an image-heavy thread cannot saturate all CPU cores or decode dozens of RGBA
// buffers simultaneously. Network fetches run outside the semaphore so slow
// remote responses cannot starve local decodes.
func picFetchAndDecode(
	ctx context.Context,
	holdForFetch bool,
	fetch func() ([]byte, error),
	decode func([]byte) (ui.ImageSource, error),
) (b []byte, src ui.ImageSource, err error, canceled bool) {
	if holdForFetch {
		release, ok := picDecodeAcquire(ctx)
		if !ok {
			return nil, nil, nil, true
		}
		defer release()
		b, err = fetch()
		if err == nil {
			src, err = decode(b)
		}
		return b, src, err, false
	}
	b, err = fetch()
	if err != nil {
		return nil, nil, err, false
	}
	release, ok := picDecodeAcquire(ctx)
	if !ok {
		return nil, nil, nil, true
	}
	defer release()
	src, err = decode(b)
	return b, src, err, false
}

// releaseBitmapPixels tells a decoded static bitmap to drop its CPU RGBA
// pixels and mipmap buffers after the GPU renderer uploads the texture.
func releaseBitmapPixels(src ui.ImageSource) {
	if bm, ok := src.(*ui.Bitmap); ok {
		bm.ReleasePixelsOnUpload()
	}
}

func picIsLargeBitmap(src ui.ImageSource) bool {
	bm, ok := src.(*ui.Bitmap)
	if !ok {
		return false
	}
	w, h := bm.Size()
	return int64(w)*int64(h) >= picDormantReleaseMinPixels
}

// picCacheReleaseDormantPixels drops un-uploaded CPU RGBA pixels on large
// bitmaps once enough UI frames have elapsed for on-screen images to upload.
// Already-uploaded GPU textures keep their identity and do not re-decode;
// culled off-screen images retain their dimensions and encoded bytes and
// re-decode on demand if scrolled into view. Reports whether any entry still
// awaits release on a later frame.
func picCacheReleaseDormantPixels(pics map[string]*cvTeamPic, curFrame uint64) bool {
	if curFrame < picDormantReleaseFrames {
		return true
	}
	pending := false
	for _, p := range pics {
		if p == nil || p.pixelsReleased || p.doneFrame == 0 {
			continue
		}
		if curFrame < p.doneFrame+picDormantReleaseFrames {
			pending = true
			continue
		}
		if bm, ok := p.src.(*ui.Bitmap); ok {
			w, h := bm.Size()
			if int64(w)*int64(h) >= picDormantReleaseMinPixels {
				bm.ReleasePixels()
			}
		}
		p.pixelsReleased = true
	}
	return pending
}

// picCacheTouch marks pic as recently used without altering its drawn frame.
func picCacheTouch(pic *cvTeamPic) {
	if pic != nil {
		pic.used = picCacheSeq.Add(1)
	}
}

// picCacheTouchAt marks pic as recently used and stamps frame so
// picCacheTrimAt keeps images referenced during the active render pass.
func picCacheTouchAt(pic *cvTeamPic, frame uint64) {
	if pic == nil {
		return
	}
	pic.used = picCacheSeq.Add(1)
	if frame > 0 {
		pic.frame = frame
	}
}

// picCachePinned reports whether an entry last referenced at entryFrame (or
// still loading) must survive a trim at curFrame. Retaining curFrame-1 and
// curFrame protects images rendered later in the same build pass as well as
// those already visited.
func picCachePinned(entryFrame, curFrame uint64, loading bool) bool {
	return loading || (curFrame > 0 && entryFrame > 0 && entryFrame+1 >= curFrame)
}

// picCacheTrim evicts least-recently-used entries from pics until both entry
// count and total retained raw byte count fit within maxEntries / maxBytes.
// Keys for which keep returns true (e.g. open lightbox images) are retained.
func picCacheTrim(pics map[string]*cvTeamPic, keep func(string) bool, maxEntries, maxBytes int) {
	picCacheTrimAt(pics, keep, 0, maxEntries, maxBytes)
}

// picCacheTrimAt behaves like picCacheTrim, additionally pinning in-flight
// entries and entries referenced in the current or previous UI frame so visible
// images never enter an evict-refetch-decode loop (Discord: tangcuyu).
// Reports true when pics still exceeds maxEntries or maxBytes because all
// remaining entries are pinned.
func picCacheTrimAt(pics map[string]*cvTeamPic, keep func(string) bool, curFrame uint64, maxEntries, maxBytes int) bool {
	if len(pics) == 0 {
		return false
	}
	if maxEntries <= 0 {
		maxEntries = picCacheMaxEntries
	}
	if maxBytes <= 0 {
		maxBytes = picCacheMaxBytes
	}
	totalBytes := 0
	for _, p := range pics {
		if p != nil {
			totalBytes += len(p.data)
		}
	}
	for len(pics) > maxEntries || totalBytes > maxBytes {
		var oldestKey string
		var oldestUsed uint64
		found := false
		for k, p := range pics {
			if keep != nil && keep(k) {
				continue
			}
			var u uint64
			if p != nil {
				if picCachePinned(p.frame, curFrame, p.loading) {
					continue
				}
				u = p.used
			}
			if !found || u < oldestUsed {
				oldestKey, oldestUsed, found = k, u, true
			}
		}
		if !found {
			return true
		}
		if p := pics[oldestKey]; p != nil {
			totalBytes -= len(p.data)
		}
		delete(pics, oldestKey)
	}
	return false
}

// parseDesktopMemLimit resolves the soft Go memory limit in bytes (0 = unset).
// Respects GOMEMLIMIT if already set by the user, or ALMA_DESKTOP_MEMLIMIT
// (MiB integer, or "0"/"off" to disable).
func parseDesktopMemLimit(getenv func(string) string) int64 {
	if strings.TrimSpace(getenv("GOMEMLIMIT")) != "" {
		return 0
	}
	raw := strings.TrimSpace(getenv("ALMA_DESKTOP_MEMLIMIT"))
	if raw == "" {
		return defaultDesktopMemLimitBytes
	}
	if raw == "0" || strings.EqualFold(raw, "off") {
		return 0
	}
	if mb, err := strconv.ParseInt(raw, 10, 64); err == nil && mb > 0 {
		return mb << 20
	}
	return defaultDesktopMemLimitBytes
}

// InitMemoryPolicy installs a soft GOMEMLIMIT (unless configured via env),
// has the collector follow the allocation rate and give memory back at rest
// (unless GOGC is set, the pace is then that), and keeps the process to a few
// cores, on all desktop platforms.
func InitMemoryPolicy() {
	lim := parseDesktopMemLimit(os.Getenv)
	if lim > 0 {
		debug.SetMemoryLimit(lim)
	}
	// Only our default floats; a limit the user set is theirs.
	adaptive := lim == defaultDesktopMemLimitBytes && strings.TrimSpace(os.Getenv("ALMA_DESKTOP_MEMLIMIT")) == ""
	desktopHeapWatchOnce.Do(func() {
		ui.OnSoftwareDrawing(func() { gctune.Wide() }) // for good: it draws on up to eight
		gctune.LimitProcs()
		go watchDesktopHeap(adaptive)
	})
}

// Headroom the soft limit keeps above what the process needs. A soft limit
// at or under the live heap makes the GC run back to back: the runtime's
// limiter lets it take up to half of every core (field report, 0.4.2798: a
// 1 GiB database, 3 replies streaming, 313–552% CPU with 12 threads in
// gcDrain; X: @ajia1206).
const (
	desktopMemHeadroomMin = 128 << 20
	desktopMemLimitStep   = 32 << 20
)

// desktopAdaptiveMemLimit is the soft limit for a process whose live heap
// is live and whose memory outside the heap (stacks, runtime metadata) is
// other: the base while that fits with headroom, else above it by half
// the live heap (at least desktopMemHeadroomMin), so the GC runs at most
// about twice as often as GOGC alone would have it, never continuously.
// It comes back down as the heap shrinks.
func desktopAdaptiveMemLimit(base int64, live, other uint64) int64 {
	need := int64(live) + int64(other) + max(int64(live)/2, desktopMemHeadroomMin)
	if need <= base {
		return base
	}
	// Rounded up to a step so small swings don't move it every tick.
	return (need + desktopMemLimitStep - 1) / desktopMemLimitStep * desktopMemLimitStep
}

// watchDesktopHeap follows the heap for as long as the process lives: a
// metrics read every gctune.Tick and after each collection.
func watchDesktopHeap(adaptive bool) {
	sample := []metrics.Sample{
		{Name: "/memory/classes/heap/free:bytes"},
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/gc/heap/live:bytes"},
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/unused:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
		{Name: "/gc/heap/allocs:bytes"},
	}
	u64 := func(i int) uint64 {
		if sample[i].Value.Kind() == metrics.KindUint64 {
			return sample[i].Value.Uint64()
		}
		return 0
	}
	setGC := func(percent int) { debug.SetGCPercent(percent) }
	if strings.TrimSpace(os.Getenv("GOGC")) != "" {
		setGC = func(int) {}
	}
	metrics.Read(sample)
	pace := gctune.NewPacer(time.Now(), u64(6), u64(2), setGC)
	cycles := gctune.Cycles()
	t := time.NewTicker(gctune.Tick)
	defer t.Stop()
	limit := int64(defaultDesktopMemLimitBytes)
	for {
		ticked := false
		select {
		case <-cycles:
		case <-t.C:
			ticked = true
		}
		metrics.Read(sample)
		free, objs, live, total, unused, released, allocs := u64(0), u64(1), u64(2), u64(3), u64(4), u64(5), u64(6)
		if adaptive {
			var other uint64
			if heap := objs + unused + free + released; total > heap {
				other = total - heap
			}
			if next := desktopAdaptiveMemLimit(defaultDesktopMemLimitBytes, live, other); next != limit {
				debug.SetMemoryLimit(next)
				limit = next
			}
		}
		if !ticked {
			pace.Cycle(allocs, live)
			continue
		}
		switch pace.Tick(time.Now(), allocs, live, objs+unused+free) {
		case gctune.Pools:
			// The first collection only moves what the sync.Pools hold to
			// their victim caches; the next frees it.
			runtime.GC()
			debug.FreeOSMemory()
		case gctune.Collect:
			debug.FreeOSMemory()
		}
	}
}

// pruneThreadCaches releases per-message UI caches, inline artifact parse
// caches, and completed subagent accumulators associated with an evicted or
// removed thread.
func (a *App) pruneThreadCaches(id string, ts *threadState) {
	if id == "" {
		return
	}
	if ts != nil && ts.data != nil {
		msgIDs := make(map[string]struct{}, len(ts.data.Messages))
		toolIDs := map[string]struct{}{}
		for i := range ts.data.Messages {
			m := &ts.data.Messages[i]
			if m.ID != "" {
				msgIDs[m.ID] = struct{}{}
			}
			for j := range m.Message.Parts {
				if tc := m.Message.Parts[j].ToolCallID; tc != "" {
					toolIDs[tc] = struct{}{}
				}
			}
		}
		if len(msgIDs) > 0 {
			s := &a.msgUI
			for mid := range msgIDs {
				delete(s.derived, mid)
				delete(s.failed, mid)
				delete(s.compact, mid)
			}
			if len(s.segs) > 0 {
				for k := range s.segs {
					if mid, _, ok := strings.Cut(k, "-activity-"); ok {
						if _, gone := msgIDs[mid]; gone {
							delete(s.segs, k)
						}
					}
				}
			}
			if len(s.collapse) > 0 {
				for k := range s.collapse {
					for mid := range msgIDs {
						if strings.HasPrefix(k, mid) {
							delete(s.collapse, k)
							break
						}
					}
				}
			}
			if xc := x1ArtCaches[a]; len(xc) > 0 {
				for mid := range msgIDs {
					delete(xc, x1ArtKey{mid, false})
					delete(xc, x1ArtKey{mid, true})
				}
			}
			if cw := msgCullW[a]; len(cw) > 0 {
				for k := range cw {
					for mid := range msgIDs {
						if strings.HasPrefix(k, mid) {
							delete(cw, k)
							break
						}
					}
				}
			}
		}
		if len(toolIDs) > 0 && len(a.msgUI.rows) > 0 {
			for k := range a.msgUI.rows {
				if _, gone := toolIDs[k]; gone {
					delete(a.msgUI.rows, k)
					delete(a.msgUI.collapse, k+"/detail")
				}
			}
		}
		if ms := a.mzSPeek(); ms != nil {
			if len(msgIDs) > 0 {
				for k := range ms.think {
					if mid, _, ok := strings.Cut(k, ":"); ok {
						if _, gone := msgIDs[mid]; gone {
							delete(ms.think, k)
						}
					}
				}
				for k := range ms.user.texts {
					if mid, _, ok := strings.Cut(k, ":"); ok {
						if _, gone := msgIDs[mid]; gone {
							delete(ms.user.texts, k)
						}
					}
				}
			}
			for tc := range toolIDs {
				delete(ms.tasks, "task:"+tc)
			}
		}
	}

	if len(a.tk.acp) > 0 {
		prefix := id + "\x00"
		for k := range a.tk.acp {
			if strings.HasPrefix(k, prefix) {
				delete(a.tk.acp, k)
			}
		}
	}
	delete(w6Fields, id)

	if mt := a.msgToolsPeek(); mt != nil {
		for k, r := range mt.subs {
			if r != nil && !r.streaming && r.threadID == id {
				delete(mt.subs, k)
			}
		}
		delete(mt.subLoaded, id)
		a.trimIdleSubRuns(mt)
	}
}

// trimIdleSubRuns caps finished subagent accumulators kept for non-active
// threads so long multi-thread sessions do not accumulate multi-MB transcripts.
func (a *App) trimIdleSubRuns(mt *msgToolStore) {
	if mt == nil || len(mt.subs) <= maxIdleSubRuns {
		return
	}
	var idleKeys []string
	for k, r := range mt.subs {
		if r == nil || r.streaming {
			continue
		}
		if r.threadID != "" && (r.threadID == a.current || a.cvSplitShowsThread(r.threadID)) {
			continue
		}
		idleKeys = append(idleKeys, k)
	}
	excess := len(idleKeys) - maxIdleSubRuns
	for i := 0; i < excess; i++ {
		k := idleKeys[i]
		if r := mt.subs[k]; r != nil && r.threadID != "" {
			delete(mt.subLoaded, r.threadID)
		}
		delete(mt.subs, k)
	}
}

// cleanupAppCaches releases live resources and global per-*App map entries
// when an App window closes so secondary and remote windows do not leak
// webviews, stores, timers, or state forever.
func (a *App) cleanupAppCaches() {
	a.plpClose() // plp_panel.go
	hdcStatesMu.Lock()
	hs := hdcStates[a]
	delete(hdcStates, a)
	hdcStatesMu.Unlock()
	if hs != nil {
		if hs.store != nil {
			hs.store.Stop()
		}
		for _, st := range hs.kept {
			if st != nil {
				st.Stop()
			}
		}
		hs.kept = nil
		for _, ps := range hs.panes {
			ps.stopEffects()
			ps.citeItems, ps.citeRects = nil, nil
		}
	}

	hdcSplitMu.Lock()
	spSt := hdcSplits[a]
	delete(hdcSplits, a)
	hdcSplitMu.Unlock()
	if spSt != nil {
		for _, sp := range spSt.panes {
			if sp == nil || sp.st == nil {
				continue
			}
			if sp.st.store != nil {
				sp.st.store.Stop()
			}
			for _, ps := range sp.st.panes {
				ps.stopEffects()
				ps.citeItems, ps.citeRects = nil, nil
			}
			sp.st = nil
		}
	}

	hdtMu.Lock()
	ht := hdtStates[a]
	delete(hdtStates, a)
	hdtMu.Unlock()
	if ht != nil {
		for _, sc := range ht.screens {
			sc.close()
		}
	}

	bpStatesMu.Lock()
	bp := bpStates[a]
	delete(bpStates, a)
	bpStatesMu.Unlock()
	if bp != nil {
		if bp.sleep.timer != nil {
			bp.sleep.timer.Stop()
			bp.sleep.timer = nil
		}
		for _, w := range bp.ws {
			for _, t := range w.tabs {
				a.bpDropView(t)
			}
		}
	}

	apStatesMu.Lock()
	ap := apStates[a]
	delete(apStates, a)
	apStatesMu.Unlock()
	if ap != nil {
		a.apClear(ap)
	}

	if bpg := bpgStates[a]; bpg != nil {
		for _, w := range bpg.widgets {
			w.destroy()
		}
		delete(bpgStates, a)
	}

	if ct := cvTeamStates[a]; ct != nil {
		a.cvTeamLeave(ct)
		delete(cvTeamStates, a)
	}

	artStatesMu.Lock()
	delete(artStates, a)
	delete(artHdStates, a)
	artStatesMu.Unlock()

	brCkStatesMu.Lock()
	delete(brCkStates, a)
	brCkStatesMu.Unlock()

	brIabStatesMu.Lock()
	delete(brIabStates, a)
	brIabStatesMu.Unlock()

	brIabPipMu.Lock()
	delete(brIabPanelWas, a)
	brIabPipMu.Unlock()

	brPlMu.Lock()
	delete(brPlChannels, a)
	brPlMu.Unlock()

	bzStatesMu.Lock()
	delete(bzStates, a)
	bzStatesMu.Unlock()

	c1ArtStatesMu.Lock()
	delete(c1ArtStates, a)
	c1ArtStatesMu.Unlock()

	c2StatesMu.Lock()
	delete(c2States, a)
	c2StatesMu.Unlock()

	c4StatesMu.Lock()
	delete(c4States, a)
	c4StatesMu.Unlock()

	cgRevealMu.Lock()
	delete(cgRevealStates, a)
	cgRevealMu.Unlock()

	cvAppStatesMu.Lock()
	delete(cvAppStates, a)
	cvAppStatesMu.Unlock()

	czCaretsMu.Lock()
	delete(czCarets, a)
	czCaretsMu.Unlock()

	czGlidesMu.Lock()
	delete(czGlides, a)
	czGlidesMu.Unlock()

	czQuotesMu.Lock()
	delete(czQuotes, a)
	czQuotesMu.Unlock()

	gapResyncMu.Lock()
	delete(gapResyncMaps, a)
	gapResyncMu.Unlock()

	gwlMu.Lock()
	delete(gwlStates, a)
	gwlMu.Unlock()

	hdGlueMu.Lock()
	delete(hdGlues, a)
	hdGlueMu.Unlock()

	k3LiveStatesMu.Lock()
	delete(k3LiveStates, a)
	k3LiveStatesMu.Unlock()

	leadHubsMu.Lock()
	delete(leadHubs, a)
	leadHubsMu.Unlock()

	lgStatesMu.Lock()
	delete(lgHosts, a)
	lgStatesMu.Unlock()

	mzStatesMu.Lock()
	delete(mzStates, a)
	mzStatesMu.Unlock()

	pjStatesMu.Lock()
	delete(pjStates, a)
	pjStatesMu.Unlock()

	polStatesMu.Lock()
	delete(polStates, a)
	polStatesMu.Unlock()

	qwPaMu.Lock()
	delete(qwPaStates, a)
	qwPaMu.Unlock()

	sbLampsMu.Lock()
	delete(sbLamps, a)
	sbLampsMu.Unlock()

	srcStatesMu.Lock()
	delete(srcStates, a)
	srcStatesMu.Unlock()

	tsCodeStatesMu.Lock()
	delete(tsCodeStates, a)
	tsCodeStatesMu.Unlock()

	tsPreviewStatesMu.Lock()
	delete(tsPreviewStates, a)
	tsPreviewStatesMu.Unlock()

	w1StatesMu.Lock()
	delete(w1States, a)
	w1StatesMu.Unlock()

	w1MentSelsMu.Lock()
	delete(w1MentSels, a)
	w1MentSelsMu.Unlock()

	z4ParkMu.Lock()
	delete(z4ParkSizes, a)
	z4ParkMu.Unlock()

	z5LayoutMu.Lock()
	delete(z5LayoutSubs, a)
	z5LayoutMu.Unlock()

	// sync.Map per-*App registries.
	if v, ok := syncSettingsSockets.LoadAndDelete(a); ok && v != nil {
		v.(*api.Socket).Close()
	}
	if v, ok := syncProviderSockets.LoadAndDelete(a); ok && v != nil {
		v.(*api.Socket).Close()
	}
	if v, ok := fa6PowerStates.LoadAndDelete(a); ok && v != nil {
		ps := v.(*fa6PowerState)
		ps.mu.Lock()
		if ps.cancel != nil {
			ps.cancel()
			ps.cancel = nil
		}
		ps.mu.Unlock()
		ps.awakeMu.Lock()
		if ps.awakeRelease != nil {
			ps.awakeRelease()
			ps.awakeRelease = nil
		}
		ps.awakeMu.Unlock()
	}
	if v, ok := w4TtsHubs.LoadAndDelete(a); ok && v != nil {
		h := v.(*w4TtsHub)
		h.mu.Lock()
		if h.cancel != nil {
			h.cancel()
			h.cancel = nil
		}
		h.mu.Unlock()
	}
	if v, ok := ttsPlayers.LoadAndDelete(a); ok && v != nil {
		a.ttsStop(v.(*ttsState))
	}
	if v, ok := vcStates.LoadAndDelete(a); ok && v != nil {
		vs := v.(*vcState)
		vs.mu.Lock()
		pl := vs.pl
		vs.id, vs.url, vs.stat, vs.pl, vs.at = "", "", "", nil, 0
		vs.mu.Unlock()
		if pl != nil {
			z2TtsFadeOut(pl, nil)
		}
	}
	if v, ok := tgsStates.LoadAndDelete(a); ok && v != nil {
		st := v.(*tgsState)
		st.mu.Lock()
		if st.almaTimer != nil {
			st.almaTimer.Stop()
			st.almaTimer = nil
		}
		if st.herdrTimer != nil {
			st.herdrTimer.Stop()
			st.herdrTimer = nil
		}
		st.mu.Unlock()
	}
	daemonAppStates.Delete(a)
	fa6CapHosts.Delete(a)
	k2UpdHosts.Delete(a)

	// UI-thread-only registries.
	delete(a1States, a)
	delete(c1ArtTestWins, a)
	delete(cvIndStates, a)
	delete(e1Annos, a)
	delete(e1MentionStores, a)
	delete(e1PptHis, a)
	delete(e1PptFrames, a)
	delete(e1TermCache, a)
	delete(gwStates, a)
	delete(gwcStates, a)
	delete(hdcMds, a)
	delete(ltStores, a)
	delete(ltModels, a)
	delete(msgChromeStates, a)
	delete(msgToolStores, a)
	delete(mrMetaStates, a)
	delete(msgCullW, a)
	delete(p2MentionsLast, a)
	delete(settingsTabErrs, a)
	delete(tcStores, a)
	delete(w2MdScheme, a)
	delete(w2MdPal, a)
	delete(w4Grips, a)
	delete(w5States, a)
	delete(w6Jumps, a)
	delete(w6ImageGen, a)
	delete(w8States, a)
	delete(w8PaErr, a)
	delete(x1ArtCaches, a)
	delete(x1ComposerRect, a)
	delete(x1QuotePress, a)
	delete(x1TxStates, a)
	delete(z5PicWaiters, a)
	delete(z5TaskFloors, a)
	delete(z9States, a)

	outImgsMu.Lock()
	for k, v := range outImgs {
		if v != nil && v.app == a {
			delete(outImgs, k)
		}
	}
	outImgsMu.Unlock()
}
