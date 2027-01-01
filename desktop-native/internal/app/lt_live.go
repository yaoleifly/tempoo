package app

// Live translation of agent output (settings liveTranslation): each finished
// block of an Alma or herdr reply is translated as it comes, and shows under
// its paragraph (bilingual) or in its place (translation). Blocks are cut by
// internal/livetr, as on the phones, and the server caches translations by
// block text (electron/live-translate.ts), so a block is paid for once.
//
// The view asks for the blocks it builds, each frame; the store sends them
// 300ms later in batches of up to 12 blocks (4000 characters), two batches
// at a time. A block is asked for only while built: one scrolled away
// before its batch goes is dropped, and a batch none of whose blocks has been
// built for a while is cancelled. With the mode Original, or the source
// language the target, the hook is not installed: views build as before and
// nothing is sent.
//
// Blocks not to translate (already in the target, not in the chosen source,
// or only code) are marked skip, show no translation and are never asked
// for: the client tells them before asking (livetr.ShouldTranslate, the
// server's own test), so a paragraph already in the target never shimmers
// as being translated, and the server, which tests every block it is sent
// again, may still answer one skipped. Changing either language starts the
// store over.

import (
	"context"
	"errors"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/livetr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	ltOriginal    = "original"
	ltTranslation = "translation"
	ltBilingual   = "bilingual"
	ltAuto        = "auto"

	ltBatchBlocks = 12
	ltBatchChars  = 4000
	ltInFlight    = 2
	ltDebounce    = 300 * time.Millisecond
	ltRetryAfter  = 2 * time.Minute
	ltTimeout     = 30 * time.Second
	// ltSettle: a reply whose text changed this recently is still being
	// written, even shown without streaming (a herdr reply grows by
	// upserts), so its last block may be half a sentence and waits.
	ltSettle = 1200 * time.Millisecond
)

type ltSeen struct {
	frame int
	at    time.Time
}

type ltBatch struct {
	texts  []string
	cancel context.CancelFunc
}

// ltDoc is when a view's text last changed; first seen, it is settled.
type ltDoc struct {
	src     string
	changed time.Time
	frame   int
	armed   bool
}

type ltChunks struct {
	blocks []livetr.Block
	starts []int // byte offset of each line
}

type ltStore struct {
	client  *api.Client
	got     map[string]string
	seen    map[string]ltSeen
	queue   []string
	pending map[string]bool
	// lt_motion.go, on the frame clock (c.Now): since, when a block still
	// being translated was first drawn so; arrived, when a translation that
	// came by a request was first drawn (zero until then).
	since       map[string]time.Time
	arrived     map[string]time.Time
	failed      map[string]time.Time
	skip        map[string]bool // not to translate: livetr.ShouldTranslate or the server
	langs       string          // source>target the store holds
	batches     map[int]*ltBatch
	next        int
	frame       int
	armed       bool
	unsupported bool
	hold        bool // ltHolding: the view built now may still grow
	mode        string
	hits        int       // blocks back on screen answered from got, since hitLog
	hitLog      time.Time // when they were last logged

	chunks    map[string]*ltChunks
	chunkKeys []string
	docs      map[*parser.Document]*ltDoc

	opts  map[*markdown.Options]*ltOpts
	theme *theme.Palette

	menu ltMenuState // lt_menu.go
}

// ltOpts are the looks a view's translation takes: as the view's own
// (translation) and muted (bilingual), without the hook.
type ltOpts struct {
	of           *markdown.Theme
	plain, muted markdown.Options
}

var ltStores = map[*App]*ltStore{}

func (a *App) lt() *ltStore {
	st := ltStores[a]
	if st == nil {
		st = &ltStore{}
		st.reset()
		st.chunks = map[string]*ltChunks{}
		st.docs = map[*parser.Document]*ltDoc{}
		st.opts = map[*markdown.Options]*ltOpts{}
		ltStores[a] = st
	}
	return st
}

func (st *ltStore) reset() {
	for _, b := range st.batches {
		b.cancel()
	}
	st.got = map[string]string{}
	st.seen = map[string]ltSeen{}
	st.queue = nil
	st.pending = map[string]bool{}
	st.since = map[string]time.Time{}
	st.arrived = map[string]time.Time{}
	st.failed = map[string]time.Time{}
	st.skip = map[string]bool{}
	st.batches = map[int]*ltBatch{}
	st.unsupported = false
}

// ltMode is the stored mode: original (off), translation or bilingual.
func (a *App) ltMode() string {
	switch v, _ := a.settingAt("liveTranslation.mode").(string); v {
	case ltTranslation, ltBilingual:
		return v
	}
	return ltOriginal
}

// ltTranslationFirst: in bilingual mode the translation is the text to read
// and the original is the faded one, instead of the other way round (X:
// @Tinwung11).
func (a *App) ltTranslationFirst() bool {
	v, _ := a.settingAt("liveTranslation.emphasis").(string)
	return v == ltTranslation
}

// ltLangs are the stored source ("auto" by default) and target; a target
// never set follows the text selection's "Translate into" (Discord: humorce).
func (a *App) ltLangs() (source, target string) {
	source, _ = a.settingAt("liveTranslation.source").(string)
	target, _ = a.settingAt("liveTranslation.target").(string)
	if source == "" {
		source = ltAuto
	}
	if target == "" {
		target = ltDefaultTarget(a.msgTranslateTarget())
	}
	return source, target
}

// ltDefaultTarget is live translation's code for a "Translate into" or UI
// language code (zh-CN, zh-TW, zh, en…); 简体中文 when it has no such target.
func ltDefaultTarget(lang string) string {
	switch lang {
	case "zh", "zh-CN", "zh-Hans":
		return "zh-Hans"
	case "zh-TW", "zh-Hant":
		return "zh-Hant"
	}
	for _, o := range ltTargets {
		if o.value == lang {
			return lang
		}
	}
	return "zh-Hans"
}

// ltSame: the source is the target, so there is nothing to translate.
func ltSame(source, target string) bool { return source != ltAuto && source == target }

// ltSetMode stores the mode, here at once and on the server.
func (a *App) ltSetMode(mode string) { a.ltSave(map[string]any{"mode": mode}) }

// ltSetTarget stores the language to translate into. One picked while
// replies show as written is asked for, so they turn bilingual; and a source
// set to that very language goes back to being detected, or nothing would be
// translated.
func (a *App) ltSetTarget(target string) {
	set := map[string]any{"target": target}
	if a.ltMode() == ltOriginal {
		set["mode"] = ltBilingual
	}
	if source, _ := a.ltLangs(); source == target {
		set["source"] = ltAuto
	}
	a.ltSave(set)
}

// ltSave stores some of the liveTranslation settings, here at once and on
// the server.
func (a *App) ltSave(set map[string]any) {
	if a.settingsTree == nil {
		a.settingsTree = map[string]any{}
	}
	for _, tree := range []map[string]any{a.settingsTree, a.sw.local, a.sw.saved} {
		if tree == nil {
			continue
		}
		for k, v := range set {
			setPath(tree, "liveTranslation."+k, v)
		}
	}
	log.Printf("livetr: set %v", set)
	c := a.client
	if c == nil {
		return
	}
	go func() {
		if err := c.UpdateSettings(a.ctx, map[string]any{"liveTranslation": set}); err != nil {
			log.Printf("livetr: saving %v: %v", set, err)
		}
	}()
}

func ltModeLabel(m string) string {
	switch m {
	case ltTranslation:
		return i18n.T("liveTranslate.mode.translation", "Translation")
	case ltBilingual:
		return i18n.T("liveTranslate.mode.bilingual", "Bilingual")
	}
	return i18n.T("liveTranslate.mode.original", "Original")
}

// ltFrame begins each frame of the main window: a new server forgets what
// was asked of the old one, the mode Original stops all work, and batches
// none of whose blocks has been built for a while are cancelled.
func (a *App) ltFrame() {
	st := a.lt()
	st.frame++
	st.ltMenuFrame() // lt_menu.go
	if st.client != a.client {
		st.reset()
		st.client = a.client
	}
	if src, dst := a.ltLangs(); st.langs != src+">"+dst {
		if st.langs != "" {
			log.Printf("livetr: languages → %s > %s: starting over", src, dst)
		}
		st.reset()
		st.langs = src + ">" + dst
	}
	mode := a.ltMode()
	if mode != st.mode {
		st.mode = mode
		if mode == ltOriginal && (len(st.batches) > 0 || len(st.queue) > 0) {
			log.Printf("livetr: off: dropped %d queued block(s), cancelled %d batch(es)", len(st.queue), len(st.batches))
			for _, b := range st.batches {
				b.cancel()
			}
			st.batches = map[int]*ltBatch{}
			st.queue = nil
			st.pending = map[string]bool{}
		}
	}
	if st.hits > 0 && time.Since(st.hitLog) > time.Second {
		log.Printf("livetr: %d block(s) from this session's cache, no request", st.hits)
		st.hits, st.hitLog = 0, time.Now()
	}
	if st.frame%120 == 0 {
		for d, x := range st.docs {
			if x.frame < st.frame-120 {
				delete(st.docs, d)
			}
		}
		for t := range st.since {
			if !st.pending[t] {
				delete(st.since, t)
			}
		}
		for t := range st.arrived {
			if st.seen[t].frame < st.frame-120 {
				delete(st.arrived, t)
			}
		}
	}
	for id, b := range st.batches {
		if !st.abandoned(b.texts) {
			continue
		}
		b.cancel()
		delete(st.batches, id)
		for _, t := range b.texts {
			delete(st.pending, t)
		}
		log.Printf("livetr: cancelled a batch of %d block(s) no longer on screen", len(b.texts))
	}
}

// abandoned: none of texts has been built for three frames and a second.
func (st *ltStore) abandoned(texts []string) bool {
	for _, t := range texts {
		s := st.seen[t]
		if s.frame >= st.frame-3 || time.Since(s.at) < 1500*time.Millisecond {
			return false
		}
	}
	return true
}

// ltAround is the hook views of agent replies take (Options.Around), or nil
// with live translation off.
func (a *App) ltAround(o *markdown.Options, p *theme.Palette) func(c *ui.Context, d *parser.Document, i int, build func()) {
	if a.ltMode() == ltOriginal || a.client == nil || a.lt().unsupported || ltSame(a.ltLangs()) {
		return nil
	}
	return func(c *ui.Context, d *parser.Document, i int, build func()) {
		a.ltBlock(c, p, o, d, i, build)
	}
}

func (a *App) ltBlock(c *ui.Context, p *theme.Palette, o *markdown.Options, d *parser.Document, i int, build func()) {
	b := d.Block(i)
	switch b.Kind {
	case parser.Paragraph, parser.Heading, parser.Quote, parser.List:
	default:
		build() // code, tables, rules, HTML, math: never translated
		return
	}
	st := a.lt()
	src := d.Source()
	ch := st.chunksOf(src, d.Streaming() || st.hold || a.ltWriting(st, d, src))
	l0 := ch.line(b.Start)
	l1 := ch.line(max(b.Start, b.End-1))
	var pieces []livetr.Block
	for _, lb := range ch.blocks {
		if lb.Start >= l0 && lb.End <= l1 && lb.Done && lb.Translate {
			pieces = append(pieces, lb)
		}
	}
	if len(pieces) == 0 {
		build()
		return
	}
	st.want(a, pieces)
	got, skipped := 0, 0
	// since: the earliest ask of a block still being translated; arrived:
	// the newest translation that came while on screen (lt_motion.go).
	var since, arrived time.Time
	now := c.Now()
	for _, pc := range pieces {
		t := pc.Text
		if st.skip[t] {
			skipped++
		}
		if _, ok := st.got[t]; ok {
			got++
			if at, ok := st.arrived[t]; ok {
				if at.IsZero() {
					at = now
					st.arrived[t] = at
				}
				if now.Sub(at) >= ltFadeIn {
					delete(st.arrived, t)
				} else if at.After(arrived) {
					arrived = at
				}
			}
		}
		if !st.pending[t] {
			delete(st.since, t)
			continue
		}
		at, ok := st.since[t]
		if !ok {
			at = now
			st.since[t] = at
		}
		if since.IsZero() || at.Before(since) {
			since = at
		}
	}
	// The original, in a box of its own whatever comes, so its dim eases
	// out on the same element it eased in on.
	swap := st.mode == ltBilingual && a.ltTranslationFirst()
	// Not in a list with items in the target language already: they have no
	// translation, the original is where they are read.
	faded := swap && got > 0 && skipped == 0
	original := func() {
		box := ui.Column(c.Key("lt-src")).AlignSelf(ui.Stretch)
		box.Children(build)
		ltShimmering(c, box, since, faded)
	}
	if got == 0 {
		original()
		return
	}
	lo := st.optsFor(o, p)
	lines := strings.Split(src, "\n")
	if st.mode == ltTranslation {
		out := append([]string(nil), lines[l0:l1+1]...)
		for k := len(pieces) - 1; k >= 0; k-- {
			pc := pieces[k]
			t, ok := st.got[pc.Text]
			if !ok {
				continue
			}
			out = append(out[:pc.Start-l0], append([]string{ltIndent(lines[pc.Start], t)}, out[pc.End-l0+1:]...)...)
		}
		tr := ui.Column(c.Key("lt-tr-box")).AlignSelf(ui.Stretch)
		tr.Children(func() { markdown.View(c.Key("lt-tr"), strings.Join(out, "\n"), &lo.plain) })
		if since.IsZero() {
			ltFade(c, tr, arrived)
		} else {
			ltShimmering(c, tr, since, false) // a list with items still to come
		}
		return
	}
	original()
	var sb strings.Builder
	prevItem := false
	for _, pc := range pieces {
		t, ok := st.got[pc.Text]
		if !ok {
			continue
		}
		item := strings.ContainsRune("-*+0123456789", rune(pc.Text[0]))
		if sb.Len() > 0 {
			if item && prevItem {
				sb.WriteString("\n")
			} else {
				sb.WriteString("\n\n")
			}
		}
		sb.WriteString(ltIndent(lines[pc.Start], t))
		prevItem = item
	}
	bi := ui.Row(c.Key("lt-bi")).AlignSelf(ui.Stretch).Margin(4, 0, 0, 0).Gap(9)
	ltFade(c, bi, arrived)
	if swap {
		bi.Children(func() {
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				markdown.View(c.Key("lt-bi-md"), sb.String(), &lo.plain)
			})
		})
		return
	}
	bi.Children(func() {
		ui.Column(c).Width(2).Shrink(0).AlignSelf(ui.Stretch).Radius(1).Background(p.MutedForeground.Alpha(.28))
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			markdown.View(c.Key("lt-bi-md"), sb.String(), &lo.muted)
		})
	})
}

// ltHolding builds a reply that may still grow without being streamed (a
// herdr chat's last item while the agent works): its last block, maybe
// half a sentence, waits.
func (a *App) ltHolding(on bool, build func()) {
	st := a.lt()
	prev := st.hold
	st.hold = on
	build()
	st.hold = prev
}

// ltWriting: d's text changed under ltSettle ago. A frame comes when it
// settles, for its last block to be asked for.
func (a *App) ltWriting(st *ltStore, d *parser.Document, src string) bool {
	x := st.docs[d]
	if x == nil {
		st.docs[d] = &ltDoc{src: src, frame: st.frame}
		return false
	}
	x.frame = st.frame
	if x.src != src {
		x.src, x.changed = src, time.Now()
	}
	left := ltSettle - time.Since(x.changed)
	if left <= 0 {
		return false
	}
	if !x.armed {
		x.armed = true
		time.AfterFunc(left+20*time.Millisecond, func() {
			a.update(func() { x.armed = false })
		})
	}
	return true
}

// ltIndent puts t at the indent of line (a nested list item stays nested).
func ltIndent(line, t string) string {
	ind := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	if ind == "" {
		return t
	}
	return ind + strings.ReplaceAll(t, "\n", "\n"+ind)
}

func (st *ltStore) optsFor(o *markdown.Options, p *theme.Palette) *ltOpts {
	lo := st.opts[o]
	if lo != nil && lo.of == o.Theme && st.theme == p {
		return lo
	}
	st.theme = p
	lo = &ltOpts{of: o.Theme}
	for _, dst := range []*markdown.Options{&lo.plain, &lo.muted} {
		msgCopyOptions(dst, o)
		dst.HardBreaks, dst.LinkIcon, dst.LinkLabel, dst.LinkObject = o.HardBreaks, o.LinkIcon, o.LinkLabel, o.LinkObject
		dst.InlineEmoji = o.InlineEmoji // Twemoji, as the text it translates
		dst.Reveal = nil
	}
	if o.Theme != nil {
		th := *o.Theme
		fg := p.MutedForeground
		th.Text, th.Strong, th.Marker = fg, fg, fg
		th.FontSize *= .94
		lo.muted.Theme = &th
	}
	st.opts[o] = lo
	return lo
}

func (st *ltStore) chunksOf(src string, streaming bool) *ltChunks {
	key := src
	if streaming {
		key = "\x00" + src
	}
	if ch := st.chunks[key]; ch != nil {
		return ch
	}
	ch := &ltChunks{blocks: livetr.Blocks(src, streaming), starts: []int{0}}
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			ch.starts = append(ch.starts, i+1)
		}
	}
	if len(st.chunkKeys) >= 256 {
		for _, k := range st.chunkKeys[:128] {
			delete(st.chunks, k)
		}
		st.chunkKeys = append([]string(nil), st.chunkKeys[128:]...)
	}
	st.chunks[key] = ch
	st.chunkKeys = append(st.chunkKeys, key)
	return ch
}

// line is the line holding byte offset off.
func (ch *ltChunks) line(off int) int {
	return sort.Search(len(ch.starts), func(i int) bool { return ch.starts[i] > off }) - 1
}

// want: the view built these blocks this frame.
func (st *ltStore) want(a *App, pieces []livetr.Block) {
	now := time.Now()
	added := false
	source, target := a.ltLangs()
	for _, pc := range pieces {
		t := pc.Text
		prev, seen := st.seen[t]
		st.seen[t] = ltSeen{st.frame, now}
		if st.skip[t] {
			continue
		}
		if _, ok := st.got[t]; ok {
			if !seen || prev.frame < st.frame-3 && now.Sub(prev.at) > 2*time.Second {
				st.hits++ // back on screen (a thread entered again): no request
			}
			continue
		}
		if st.pending[t] {
			continue
		}
		if at, ok := st.failed[t]; ok && now.Sub(at) < ltRetryAfter {
			continue
		}
		if !livetr.ShouldTranslate(t, source, target) {
			st.skip[t] = true // already in the target, say: never asked, never shimmering
			continue
		}
		st.pending[t] = true
		st.queue = append(st.queue, t)
		added = true
	}
	if added && !st.armed {
		st.armed = true
		time.AfterFunc(ltDebounce, func() { a.update(a.ltFlush) })
	}
}

// ltFlush sends what is queued and still on screen.
func (a *App) ltFlush() {
	st := a.lt()
	st.armed = false
	if st.mode == ltOriginal || a.client == nil || ltSame(a.ltLangs()) {
		return
	}
	dropped := 0
	for len(st.batches) < ltInFlight && len(st.queue) > 0 {
		var texts []string
		chars := 0
		for len(st.queue) > 0 && len(texts) < ltBatchBlocks {
			t := st.queue[0]
			if len(texts) > 0 && chars+len(t) > ltBatchChars {
				break
			}
			st.queue = st.queue[1:]
			if _, ok := st.got[t]; ok || st.abandoned([]string{t}) {
				delete(st.pending, t)
				dropped++
				continue
			}
			texts = append(texts, t)
			chars += len(t)
		}
		if len(texts) > 0 {
			a.ltSend(texts)
		}
	}
	if dropped > 0 {
		log.Printf("livetr: dropped %d queued block(s) no longer on screen", dropped)
	}
}

func (a *App) ltSend(texts []string) {
	st := a.lt()
	client := a.client
	id := st.next
	st.next++
	ctx, cancel := context.WithTimeout(a.ctx, ltTimeout)
	st.batches[id] = &ltBatch{texts: texts, cancel: cancel}
	started := time.Now()
	source, target := a.ltLangs()
	langs := st.langs
	go func() {
		defer cancel()
		r, err := client.LiveTranslate(ctx, texts, source, target)
		a.update(func() {
			st := a.lt()
			if st.client != client || st.langs != langs || st.batches[id] == nil {
				return // cancelled, another server's or other languages'
			}
			delete(st.batches, id)
			var ae *api.Error
			if errors.As(err, &ae) && ae.Status == 404 {
				st.unsupported = true
				log.Printf("livetr: the server has no /api/translate/live (an older Alma): off")
			}
			failed, skipped := 0, 0
			for i, t := range texts {
				delete(st.pending, t)
				if err == nil && i < len(r.Skipped) && r.Skipped[i] {
					st.skip[t] = true
					skipped++
					continue
				}
				if err == nil && i < len(r.Translations) && r.Translations[i] != nil && strings.TrimSpace(*r.Translations[i]) != "" {
					st.got[t] = *r.Translations[i]
					st.arrived[t] = time.Time{} // fades in when next drawn
					continue
				}
				st.failed[t] = time.Now()
				failed++
			}
			if err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("livetr: %d block(s) failed after %dms: %v", len(texts), time.Since(started).Milliseconds(), err)
			} else if err == nil {
				log.Printf("livetr: %d block(s) %s > %s: %d not to translate, %d from the server's cache, %d translated, %d failed, %dms", len(texts), source, target, skipped, r.Hits, len(texts)-r.Hits-failed-skipped, failed, time.Since(started).Milliseconds())
			}
			a.ltFlush()
		})
	}()
}
