package app

import (
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The @ reference picker is ReferencePicker as ChatComposer wires it: an
// "@" at a line start or after a non-word character, with the caret right
// after the run, opens it over the form. Typing a kind name lists the
// matching types (picking one rewrites the run to "@prefix:"), "@kind:q"
// searches that kind, anything else searches every kind on the server
// (/api/refs/search). A pick lays down an "@label " shorthand backed by a
// per-draft token table; the send materialises it to "@[label](uri)".
//
// The badge overlay (a tinted, ringed box with the kind icon over the
// "@") is drawn by tk_chips.go as ui.TextBoxes. The snippet delete has no
// confirmation in Electron either.

var (
	cmpRefStrict = lazyre.New(`(?:^|[^\w@])@([^\s@]*)$`)
	cmpRefLoose  = lazyre.New(`(?:^|[^\w@])@([^\s@][^@\n]*)$`)
	cmpRefInline = lazyre.New(`^@\[([^\]\n]{1,200})\]\((alma://[^\s()]+)\)`)
	cmpRefClean  = lazyre.New(`[\[\]()\r\n\t]+`)
	cmpRefSpaces = lazyre.New(`\s+`)
)

const cmpRefScratchLimit = 5 // SCRATCH_REFERENCE_LIMIT

// cmpRefToken is ComposerReferenceToken: a label in the draft and the
// object it stands for.
type cmpRefToken struct {
	label, uri, kind string
}

// cmpRefRow is one navigable row: a kind suggestion or an object.
type cmpRefRow struct {
	kind *api.CmpRefKind
	cand *api.CmpRefCandidate
}

// cmpRefGroup is the object rows of one kind, flat[from:to].
type cmpRefGroup struct {
	kind     string
	label    string // the uppercase header
	from, to int
	viewAll  string // "View all … →" when the group is full
}

type cmpRefRes struct {
	items []api.CmpRefCandidate
	at    time.Time
}

type cmpRefState struct {
	toks map[string][]cmpRefToken // per draft key

	key, text string
	caret     int  // the textarea's caret, in runes, as of this frame
	focused   bool // and whether it has the focus
	want      bool // refPickerOpen
	multi     bool // several are being picked: composer_refs_multi.go
	search    string
	favs      bool

	kinds        []api.CmpRefKind
	kindLabel    map[string]string // references.kinds.*
	kindUpper    map[string]string
	kindsAt      time.Time
	kindsLoading bool

	// analyze(search, kinds)
	anSearch string
	anN      int
	kind     string
	query    string
	types    []*api.CmpRefKind
	invalid  string

	dq, dqWant string // useDebounced(query, 120)
	dqGen      int

	cache   map[string]*cmpRefRes
	skey    string
	items   []api.CmpRefCandidate
	itemsN  int // bumped when items change
	loading bool
	pending map[string]bool

	// bots is the open room's members matching the query, listed first
	// (cmpRefRoomBots); botsSig changes when that list does.
	bots    []api.CmpRefCandidate
	botsSig string

	flat    []cmpRefRow
	groups  []cmpRefGroup
	grouped bool
	flatSig cmpRefSig
	resetAt cmpRefReset
	sel     int
	hov     int
	listH   float32 // the list's content height last frame
	bannerH float32 // the unknown-type banner's height last frame
	scroll  bool
	p       cmpHover
	ptr     cmpPtrGate
	picked  map[string]bool // by URI, the rows the draft already refers to
}

type cmpRefSig struct {
	itemsN, types int
	kind, invalid string
	grouped, favs bool
	dq            string
	bots          string
}

type cmpRefReset struct {
	n          int
	dq, kind   string
	openedOnce bool
}

func (a *App) cmpRefS() *cmpRefState {
	if a.cmp.refs == nil {
		a.cmp.refs = &cmpRefState{toks: map[string][]cmpRefToken{}, cache: map[string]*cmpRefRes{}, pending: map[string]bool{}, hov: -1}
	}
	return a.cmp.refs
}

// cmpRefRun is findReferenceTriggerRun on the text before the caret: the
// run's start (at the "@", in bytes) and its query.
//
// Both regexps take the last "@" (their query holds none), so they run
// from the rune before it rather than over the whole draft on every
// keystroke; that rune is no "@", so the cut start matches no "^@".
func cmpRefRun(before string, allowSpaces bool) (int, string, bool) {
	at := strings.LastIndexByte(before, '@')
	if at < 0 {
		return 0, "", false
	}
	_, size := utf8.DecodeLastRuneInString(before[:at])
	off := at - size
	tail := before[off:]
	m := cmpRefStrict.FindStringSubmatchIndex(tail)
	loose := false
	if m == nil && allowSpaces {
		m = cmpRefLoose.FindStringSubmatchIndex(tail)
		loose = true
	}
	if m == nil {
		return 0, "", false
	}
	q := tail[m[2]:m[3]]
	if strings.HasPrefix(q, "[") {
		return 0, "", false
	}
	if loose && (utf8.RuneCountInString(q) > 64 || strings.Contains(q, "  ")) {
		return 0, "", false
	}
	return off + m[2] - 1, q, true
}

// cmpRuneByte is the byte offset of rune index i in s.
func cmpRuneByte(s string, i int) int {
	if i <= 0 {
		return 0
	}
	n := 0
	for b := range s {
		if n == i {
			return b
		}
		n++
	}
	return len(s)
}

// cmpRefLabel is sanitizeReferenceLabel.
func cmpRefLabel(in string) string {
	s := strings.TrimSpace(cmpRefSpaces.ReplaceAllString(cmpRefClean.ReplaceAllString(in, " "), " "))
	if s == "" {
		return "untitled"
	}
	if _, more := clipChars(s, 80); more {
		cut, _ := clipChars(s, 79)
		return strings.TrimRight(cut, " \t\n") + "…"
	}
	return s
}

// cmpRefAllocate is allocateTokenLabel.
func cmpRefAllocate(desired, uri string, toks []cmpRefToken) string {
	base := cmpRefLabel(desired)
	taken := map[string]bool{}
	for _, t := range toks {
		if t.uri == uri {
			return t.label
		}
		taken[t.label] = true
	}
	if !taken[base] {
		return base
	}
	for n := 2; n < 100; n++ {
		if c := base + " " + itoa(n); !taken[c] {
			return c
		}
	}
	tail := uri
	if len(tail) > 6 {
		tail = tail[len(tail)-6:]
	}
	return base + " " + tail
}

// cmpRefSeg is one token run of segmentDraft, in bytes.
type cmpRefSeg struct {
	start, end int
	tok        cmpRefToken
	inline     bool // a materialised @[label](uri)
}

// cmpRefSegments is segmentDraft's token runs: materialised tokens, then
// the longest label that follows an "@".
func cmpRefSegments(text string, toks []cmpRefToken, out []cmpRefSeg) []cmpRefSeg {
	out = out[:0]
	if !strings.Contains(text, "@") {
		return out
	}
	byLen := make([]cmpRefToken, 0, len(toks))
	for _, t := range toks {
		if t.label != "" {
			byLen = append(byLen, t)
		}
	}
	sort.SliceStable(byLen, func(i, j int) bool { return len(byLen[i].label) > len(byLen[j].label) })
	for i := 0; i < len(text); {
		if text[i] != '@' {
			i++
			continue
		}
		if m := cmpRefInline.FindStringSubmatchIndex(text[i:]); m != nil {
			uri := text[i+m[4] : i+m[5]]
			if kind := cmpRefURIKind(uri); kind != "" {
				out = append(out, cmpRefSeg{start: i, end: i + m[1], tok: cmpRefToken{label: text[i+m[2] : i+m[3]], uri: uri, kind: kind}, inline: true})
				i += m[1]
				continue
			}
		}
		hit := false
		for _, t := range byLen {
			if strings.HasPrefix(text[i+1:], t.label) {
				out = append(out, cmpRefSeg{start: i, end: i + 1 + len(t.label), tok: t})
				i += 1 + len(t.label)
				hit = true
				break
			}
		}
		if !hit {
			i++
		}
	}
	return out
}

// cmpRefURIKind is parseReferenceUri's kind: alma://<kind>/<id>.
func cmpRefURIKind(uri string) string {
	rest := strings.TrimPrefix(uri, "alma://")
	i := strings.IndexByte(rest, '/')
	if i <= 0 || i == len(rest)-1 {
		return ""
	}
	return rest[:i]
}

// cmpRefMaterialize is materializeDraft(text, tokensInDraft(text, …)).
func (a *App) cmpRefMaterialize(key, text string) string {
	s := a.cmp.refs
	if s == nil || len(s.toks[key]) == 0 {
		return text
	}
	segs := cmpRefSegments(text, s.toks[key], nil)
	if len(segs) == 0 {
		return text
	}
	var b strings.Builder
	at := 0
	for _, g := range segs {
		b.WriteString(text[at:g.start])
		if g.inline {
			b.WriteString(text[g.start:g.end])
		} else {
			b.WriteString("@[" + cmpRefLabel(g.tok.label) + "](" + g.tok.uri + ")")
		}
		at = g.end
	}
	b.WriteString(text[at:])
	return b.String()
}

// cmpRefSent drops a draft's token table once it is sent.
func (a *App) cmpRefSent(key string) {
	if s := a.cmp.refs; s != nil {
		delete(s.toks, key)
	}
}

// cmpRefRanges paints the draft's tokens: the "@" muted, the label in
// foreground/90 (the badge overlay's text; see the stub note above).
func (a *App) cmpRefRanges(key, text string, p *theme.Palette) []ui.TextRange {
	s := a.cmp.refs
	if s == nil || !strings.Contains(text, "@") {
		return nil
	}
	if text == a.cmp.refText && key == a.cmp.refKey && len(s.toks[key]) == a.cmp.refN && a.tk.refPal == p {
		return a.cmp.refRanges
	}
	a.cmp.refText, a.cmp.refKey, a.cmp.refN, a.tk.refPal = text, key, len(s.toks[key]), p
	a.cmp.refSegs = cmpRefSegments(text, s.toks[key], a.cmp.refSegs)
	a.cmp.refRanges = a.cmp.refRanges[:0]
	for _, g := range a.cmp.refSegs {
		st := utf8.RuneCountInString(text[:g.start])
		en := st + utf8.RuneCountInString(text[g.start:g.end])
		a.cmp.refRanges = tkRefChipRanges(a.cmp.refRanges, st, en, p) // tk_chips.go
	}
	return a.cmp.refRanges
}

// cmpRefDelete is referenceTokenAtCaret's atomic delete: Backspace right
// after a token (or after it and one space), Delete right before one.
func (a *App) cmpRefDelete(key, text string, caret int, back bool) (string, int, bool) {
	s := a.cmp.refs
	if s == nil || len(s.toks[key]) == 0 {
		return "", 0, false
	}
	b := cmpRuneByte(text, caret)
	for _, g := range cmpRefSegments(text, s.toks[key], nil) {
		from, to := -1, -1
		switch {
		case back && g.end == b:
			from, to = g.start, g.end
		case back && g.end+1 == b && text[g.end] == ' ':
			from, to = g.start, g.end+1
		case !back && g.start == b:
			from, to = g.start, g.end
		}
		if from >= 0 {
			return text[:from] + text[to:], utf8.RuneCountInString(text[:from]), true
		}
	}
	return "", 0, false
}

// cmpRefWatch is handleInputChange's reference half: on a text change,
// the run ending at the caret opens the picker or keeps it searching;
// none closes it.
func (a *App) cmpRefWatch(key, text string, ta ui.Element) *cmpRefState {
	s := a.cmpRefS()
	st, _ := ta.TextSelection()
	s.caret = st
	s.focused = ta.Focused()
	if s.key != key {
		s.key, s.text, s.want, s.multi, s.search = key, text, false, false, ""
		return s
	}
	if s.text == text {
		return s
	}
	s.text = text
	run, q, ok := 0, "", false
	if b := cmpRuneByte(text, st); b <= len(text) {
		run, q, ok = cmpRefRun(text[:b], s.want)
	}
	_ = run
	if ok {
		s.search, s.want = q, true
	} else if s.want {
		s.want, s.multi, s.search = false, false, ""
	}
	return s
}

// cmpRefLoadKinds is the reference-kinds SWR (dedupingInterval 60s).
func (a *App) cmpRefLoadKinds(s *cmpRefState) {
	if s.kindsLoading || a.client == nil || (!s.kindsAt.IsZero() && time.Since(s.kindsAt) < time.Minute) {
		return
	}
	s.kindsLoading = true
	cl := a.client
	go func() {
		ks, err := cl.CmpRefKinds(a.ctx)
		a.update(func() {
			s.kindsLoading = false
			s.kindsAt = time.Now()
			if err != nil {
				return
			}
			s.kinds = ks
			s.kindLabel = make(map[string]string, len(ks))
			s.kindUpper = make(map[string]string, len(ks))
			for _, k := range ks {
				l := i18n.T("references.kinds."+k.Kind, k.Label)
				s.kindLabel[k.Kind] = l
				s.kindUpper[k.Kind] = strings.ToUpper(l)
			}
			s.anN = -1
		})
	}()
}

func (s *cmpRefState) label(kind string) string {
	if l, ok := s.kindLabel[kind]; ok {
		return l
	}
	return kind
}

func (s *cmpRefState) info(kind string) *api.CmpRefKind {
	for i := range s.kinds {
		if s.kinds[i].Kind == kind {
			return &s.kinds[i]
		}
	}
	return nil
}

func cmpRefAlias(x string) string { return strings.ToLower(cmpRefSpaces.ReplaceAllString(x, "")) }

// cmpRefNames is every spelling of a kind one may type before the colon.
func (s *cmpRefState) names(k *api.CmpRefKind, out []string) []string {
	out = append(out[:0], cmpRefAlias(k.Kind), cmpRefAlias(k.Label), cmpRefAlias(s.label(k.Kind)))
	for _, p := range k.Prefixes {
		out = append(out, cmpRefAlias(p))
	}
	return out
}

// cmpRefAnalyze is analyze(): the kind filter, the query, the types the
// typed head matches and an unknown "prefix:".
func (s *cmpRefState) analyze() {
	if s.anSearch == s.search && s.anN == len(s.kinds) {
		return
	}
	s.anSearch, s.anN = s.search, len(s.kinds)
	s.kind, s.query, s.invalid = "", s.search, ""
	s.types = s.types[:0]
	var names []string
	raw := s.search
	if i := strings.IndexAny(raw, ":："); i > 0 && utf8.RuneCountInString(raw[:i]) <= 24 {
		if head := strings.TrimSpace(raw[:i]); head != "" {
			colon := 1
			if raw[i] != ':' {
				colon = len("：")
			}
			prefix := cmpRefAlias(head)
			for ki := range s.kinds {
				k := &s.kinds[ki]
				if !k.Available {
					continue
				}
				names = s.names(k, names)
				for _, n := range names {
					if n != "" && n == prefix {
						s.kind, s.query = k.Kind, raw[i+colon:]
						return
					}
				}
			}
			if strings.ContainsAny(head, " \t\n") {
				return
			}
			s.query, s.invalid = "", head
			for ki := range s.kinds {
				k := &s.kinds[ki]
				if !k.Available {
					continue
				}
				names = s.names(k, names)
				for _, n := range names {
					if n != "" && (strings.HasPrefix(n, prefix) || strings.HasPrefix(prefix, n)) {
						s.types = append(s.types, k)
						break
					}
				}
			}
			return
		}
	}
	typed := cmpRefAlias(strings.TrimSpace(raw))
	if typed == "" {
		return
	}
	for ki := range s.kinds {
		k := &s.kinds[ki]
		if !k.Available {
			continue
		}
		names = s.names(k, names)
		for _, n := range names {
			if n != "" && strings.HasPrefix(n, typed) {
				s.types = append(s.types, k)
				break
			}
		}
	}
}

func (s *cmpRefState) favActive() bool { return s.favs && (s.kind == "" || s.kind == "thread") }

func (s *cmpRefState) perKind() int {
	switch {
	case s.kind != "":
		return 40
	case s.dq != "":
		return 6
	}
	return 4
}

// cmpRefDebounce is useDebounced(query, 120).
func (a *App) cmpRefDebounce(s *cmpRefState) {
	if s.query == s.dqWant {
		return
	}
	s.dqWant = s.query
	s.dqGen++
	gen, want := s.dqGen, s.query
	time.AfterFunc(120*time.Millisecond, func() {
		a.update(func() {
			if s.dqGen == gen {
				s.dq = want
			}
		})
	})
}

// cmpRefSearch is the reference-picker SWR: keyed by the debounced query,
// the kind, favorites, the thread and the project; keepPreviousData, with
// a 2s dedupe.
func (a *App) cmpRefSearch(s *cmpRefState, threadID, wsID string) {
	if !s.want || s.invalid != "" || a.client == nil {
		return
	}
	fav := s.favActive()
	limit := s.perKind()
	key := s.dq + "\x00" + s.kind + "\x00" + threadID + "\x00" + wsID + "\x00" + itoa(limit)
	if fav {
		key += "\x00fav"
	}
	if key == s.skey {
		return
	}
	s.skey = key
	if r := s.cache[key]; r != nil {
		s.items, s.loading = r.items, false
		s.itemsN++
		if time.Since(r.at) < 2*time.Second {
			return
		}
	} else {
		s.loading = true
	}
	if s.pending[key] {
		return
	}
	s.pending[key] = true
	cl := a.client
	q, kind := s.dq, s.kind
	go func() {
		res, err := cl.CmpRefSearch(a.ctx, q, kind, threadID, wsID, limit, fav)
		a.update(func() {
			delete(s.pending, key)
			if err != nil {
				if s.skey == key {
					s.loading = false
				}
				return
			}
			if res == nil {
				res = []api.CmpRefCandidate{}
			}
			s.cache[key] = &cmpRefRes{items: res, at: time.Now()}
			if s.skey == key {
				s.items, s.loading = res, false
				s.itemsN++
			}
		})
	}()
}

// cmpRefBuild is the flat navigable rows (kind suggestions, then the
// objects grouped by kind order in browse or kind mode, else as ranked)
// and the groups over them, built again only when their inputs change.
func (s *cmpRefState) build() {
	sig := cmpRefSig{itemsN: s.itemsN, types: len(s.types), kind: s.kind, invalid: s.invalid, grouped: s.dq == "" || s.kind != "", favs: s.favActive(), dq: s.dq, bots: s.botsSig}
	if sig == s.flatSig && s.flat != nil {
		return
	}
	s.flatSig = sig
	s.grouped = sig.grouped
	s.flat = s.flat[:0]
	if s.flat == nil {
		s.flat = make([]cmpRefRow, 0, 32)
	}
	s.groups = s.groups[:0]
	for i := range s.bots {
		s.flat = append(s.flat, cmpRefRow{cand: &s.bots[i]})
	}
	if !sig.favs {
		for _, k := range s.types {
			s.flat = append(s.flat, cmpRefRow{kind: k})
		}
	}
	if s.invalid != "" {
		return
	}
	if !s.grouped {
		for i := range s.items {
			s.flat = append(s.flat, cmpRefRow{cand: &s.items[i]})
		}
		return
	}
	var order []string
	byKind := map[string][]int{}
	for i, c := range s.items {
		if _, ok := byKind[c.Kind]; !ok {
			order = append(order, c.Kind)
		}
		byKind[c.Kind] = append(byKind[c.Kind], i)
	}
	ord := func(kind string) int {
		if k := s.info(kind); k != nil {
			return k.Order
		}
		return 1 << 20
	}
	sort.SliceStable(order, func(i, j int) bool { return ord(order[i]) < ord(order[j]) })
	cap := s.perKind()
	for _, kind := range order {
		g := cmpRefGroup{kind: kind, from: len(s.flat)}
		if u, ok := s.kindUpper[kind]; ok {
			g.label = u
		} else {
			g.label = strings.ToUpper(kind)
		}
		for _, i := range byKind[kind] {
			s.flat = append(s.flat, cmpRefRow{cand: &s.items[i]})
		}
		g.to = len(s.flat)
		if s.kind == "" && g.to-g.from >= cap {
			g.viewAll = i18n.T("references.picker.viewAll", "View all {{kind}} →", "kind", s.label(kind))
		}
		s.groups = append(s.groups, g)
	}
}

// cmpRefKey is the picker's capture-phase keydown while it is open.
func (a *App) cmpRefKey(key string, k ui.TextKey) bool {
	s := a.cmp.refs
	if s == nil || s.key != key || !s.want || !s.p.open {
		return false
	}
	n := len(s.flat)
	ctrl := k.Mods&ui.Ctrl != 0
	switch {
	case k.Key == ui.KeyDown || ctrl && k.Key == ui.KeyN || k.Key == ui.KeyTab && k.Mods&ui.Shift == 0:
		if n > 0 {
			s.sel = (s.sel + 1) % n
			s.scroll = true
		}
	case k.Key == ui.KeyUp || ctrl && k.Key == ui.KeyP || k.Key == ui.KeyTab:
		if n > 0 {
			s.sel = (s.sel - 1 + n) % n
			s.scroll = true
		}
	case k.Key == ui.KeyEnter:
		stale := s.query != s.dq || s.loading
		if s.multi && (n == 0 || stale) {
			// Never a send with the "@query" still in it: nothing matching
			// ends the picking, and rows on their way are waited for.
			if !stale {
				st, _ := k.Selection()
				t, at := a.cmpRefDone(k.Text(), st)
				k.SetText(t)
				a.draft[key] = t
				a.cmp.caret, a.cmp.caretKey = at, key
			}
			break
		}
		if n == 0 {
			return false
		}
		if s.sel >= n {
			s.sel = 0
		}
		row := s.flat[s.sel]
		// Stale candidates from an earlier query (debounce pending or request
		// in flight) must never hijack Enter when typing an ordinary "@word".
		// Synchronous kind suggestions (row.kind != nil) are always fresh.
		if row.cand != nil && row.cand.Kind != cmpRefBotKind && stale {
			return false
		}
		st, _ := k.Selection()
		t, at, ok := "", 0, false
		if row.cand != nil {
			t, at, ok = a.cmpRefEnter(key, *row.cand, k.Text(), st, cmpRefMultiMods(k.Mods))
		} else {
			t, at, ok = a.cmpRefActivate(key, row, k.Text(), st)
		}
		if ok {
			k.SetText(t)
			a.draft[key] = t
			a.cmp.caret, a.cmp.caretKey = at, key
		}
	case k.Key == ui.KeyEscape:
		if st, _ := k.Selection(); s.multi {
			t, at := a.cmpRefDone(k.Text(), st)
			k.SetText(t)
			a.draft[key] = t
			a.cmp.caret, a.cmp.caretKey = at, key
		}
		s.want, s.search = false, ""
	default:
		return false
	}
	a.update(func() {})
	return true
}

// cmpRefActivate picks a row: a kind narrows the picker, an object
// becomes a token. It returns the new text and caret (runes).
func (a *App) cmpRefActivate(key string, row cmpRefRow, text string, caret int) (string, int, bool) {
	if row.kind != nil {
		prefix := row.kind.Kind
		if len(row.kind.Prefixes) > 0 {
			prefix = row.kind.Prefixes[0]
		}
		return a.cmpRefKindPick(prefix, text, caret)
	}
	return a.cmpRefInsert(key, *row.cand, text, caret)
}

// cmpRefKindPick is handleReferenceKindPick: the run becomes "@prefix:"
// and the picker stays open on that kind.
func (a *App) cmpRefKindPick(prefix, text string, caret int) (string, int, bool) {
	s := a.cmpRefS()
	b := cmpRuneByte(text, caret)
	start := b
	if run, _, ok := cmpRefRun(text[:b], true); ok {
		start = run
	}
	head := text[:start] + "@" + prefix + ":"
	next := head + text[b:]
	s.text, s.search, s.want = next, prefix+":", true
	return next, utf8.RuneCountInString(head), true
}

// cmpRefKindClear is handleReferenceKindClear: back to "@" and every kind.
func (a *App) cmpRefKindClear(text string, caret int) (string, int, bool) {
	s := a.cmpRefS()
	b := cmpRuneByte(text, caret)
	run, _, ok := cmpRefRun(text[:b], true)
	if !ok {
		s.search = ""
		return "", 0, false
	}
	head := text[:run] + "@"
	next := head + text[b:]
	s.text, s.search, s.want = next, "", true
	return next, utf8.RuneCountInString(head), true
}

// cmpRefInsert is insertReferenceTokens for one candidate: the run is
// replaced by "@label " (a space before it when needed) and the token is
// registered; a sixth scratch reference is refused with a toast.
func (a *App) cmpRefInsert(key string, c api.CmpRefCandidate, text string, caret int) (string, int, bool) {
	if c.Kind == cmpRefBotKind {
		return a.cmpRefInsertBot(c.ID, text, caret)
	}
	return a.cmpRefInsertOpt(key, c, text, caret, true)
}

// cmpRefBotKind marks a room member in the picker. It is not a reference
// kind: picking one writes a plain "@slug ", which is how a room wakes a
// bot (bots.ExtractMentionedBots), with no token behind it.
const cmpRefBotKind = "bot"

// cmpRefRoomBots lists the members of the room open in key's composer whose
// slug or name holds what was typed after "@", so a bot can be picked
// instead of typed (Discord: fan).
func (a *App) cmpRefRoomBots(s *cmpRefState, key string) {
	s.bots = s.bots[:0]
	if room := a.botRoomFor(key); room != nil && s.kind == "" && s.invalid == "" {
		q := strings.ToLower(strings.TrimSpace(s.query))
		for _, m := range room.Members {
			if !m.Enabled || m.Slug == "" {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(m.Slug), q) && !strings.Contains(strings.ToLower(m.Name), q) {
				continue
			}
			title := m.Name
			if title == "" {
				title = m.Slug
			}
			sub := "@" + m.Slug
			if runs := a.botRoomRuns(room, &m); runs != "" {
				sub += " · " + runs
			}
			s.bots = append(s.bots, api.CmpRefCandidate{Kind: cmpRefBotKind, ID: m.Slug, URI: "bot:" + m.Slug, Title: title, Subtitle: sub})
		}
	}
	var b strings.Builder
	for _, c := range s.bots {
		b.WriteString(c.Subtitle)
		b.WriteByte(' ')
	}
	s.botsSig = b.String()
}

// cmpRefInsertBot replaces the "@query" run before the caret with
// "@slug ".
func (a *App) cmpRefInsertBot(slug, text string, caret int) (string, int, bool) {
	s := a.cmpRefS()
	b := cmpRuneByte(text, caret)
	start := b
	if run, _, ok := cmpRefRun(text[:b], true); ok {
		start = run
	}
	prefix := text[:start]
	ins := "@" + slug + " "
	if prefix != "" && !strings.ContainsAny(prefix[len(prefix)-1:], " \t\n\r\f\v") {
		ins = " " + ins
	}
	next := prefix + ins + strings.TrimLeft(text[b:], " ")
	s.text, s.want, s.multi, s.search = next, false, false, ""
	return next, utf8.RuneCountInString(prefix + ins), true
}

// cmpRefInsertExternal is the pendingReferenceInsert path ("Reference
// this" from the message bar, selection popover, project panels): the
// token goes in at the caret when key's composer has focus, else at the
// end, without swallowing an @query, and the composer is focused there.
func (a *App) cmpRefInsertExternal(key, label, uri string, focus bool) {
	kind := cmpRefURIKind(uri)
	if kind == "" {
		kind = "file"
	}
	text := a.draft[key]
	caret := utf8.RuneCountInString(text)
	if s := a.cmpRefS(); s.key == key && s.focused && s.caret <= caret {
		caret = s.caret
	}
	next, at, ok := a.cmpRefInsertOpt(key, api.CmpRefCandidate{URI: uri, Kind: kind, Title: label}, text, caret, false)
	if !ok {
		return
	}
	a.draft[key] = next
	if focus {
		k := key
		a.cmp.caret, a.cmp.caretKey, a.cmp.refFocus = at, key, &k
	}
}

func (a *App) cmpRefInsertOpt(key string, c api.CmpRefCandidate, text string, caret int, replaceTrigger bool) (string, int, bool) {
	s := a.cmpRefS()
	toks := s.toks[key]
	known := false
	for _, t := range toks {
		if t.uri == c.URI {
			known = true
		}
	}
	if c.Kind == "scratch" && !known {
		n := 0
		seen := map[string]bool{}
		for _, g := range cmpRefSegments(text, toks, nil) {
			if g.tok.kind == "scratch" && !seen[g.tok.uri] {
				seen[g.tok.uri] = true
				n++
			}
		}
		if n >= cmpRefScratchLimit {
			a.showError(i18n.T("references.scratch.limit", "At most 5 temporary references per message"))
			return "", 0, false
		}
	}
	label := cmpRefAllocate(c.Title, c.URI, toks)
	if !known {
		s.toks[key] = append(toks, cmpRefToken{label: label, uri: c.URI, kind: c.Kind})
	}
	b := cmpRuneByte(text, caret)
	start := b
	if run, _, ok := cmpRefRun(text[:b], true); ok && replaceTrigger {
		start = run
	}
	prefix := text[:start]
	ins := "@" + label + " "
	if prefix != "" && !strings.ContainsAny(prefix[len(prefix)-1:], " \t\n\r\f\v") {
		ins = " " + ins
	}
	next := prefix + ins + text[b:]
	s.text, s.want, s.multi, s.search = next, false, false, ""
	return next, utf8.RuneCountInString(prefix + ins), true
}

// cmpRefDeleteSnippet is deleteSnippet: remove it, refetch, toast.
func (a *App) cmpRefDeleteSnippet(c api.CmpRefCandidate) {
	cl := a.client
	if cl == nil {
		return
	}
	s := a.cmpRefS()
	go func() {
		err := cl.CmpDeleteSnippet(a.ctx, c.ID)
		a.update(func() {
			if err != nil {
				a.showError(err.Error())
				return
			}
			s.cache = map[string]*cmpRefRes{}
			s.skey = ""
			a.showSuccess(i18n.T("references.deleteSnippet.deleted", "Snippet deleted"), c.Title)
		})
	}()
}

// cmpRefScope is references.scope.*.
func cmpRefScope(scope string) string {
	switch scope {
	case "thread":
		return i18n.T("references.scope.thread", "this thread")
	case "project":
		return i18n.T("references.scope.project", "this project")
	}
	return i18n.T("references.scope.global", "global")
}

func cmpRefIcon(kind string) *ui.SVG {
	if kind == cmpRefBotKind {
		kind = "agent" // lucide Bot
	}
	if ic := cmpRefKindIcons[kind]; ic != nil {
		return ic
	}
	return cmpRefKindIcons["file"]
}

// cmpRefWorkspace is the picker's project: the home composer's choice,
// or the thread's artifact workspace before its project.
func (a *App) cmpRefWorkspace(key string) string {
	if key == "" {
		return a.cmpWsSelection("").id
	}
	if d := a.cmpThreadData(key); d != nil {
		if d.Thread.ArtifactWorkspaceID != nil && *d.Thread.ArtifactWorkspaceID != "" {
			return *d.Thread.ArtifactWorkspaceID
		}
		return derefStr(d.Thread.WorkspaceID)
	}
	if t := a.threadByID(key); t != nil {
		if t.ArtifactWorkspaceID != nil && *t.ArtifactWorkspaceID != "" {
			return *t.ArtifactWorkspaceID
		}
		return derefStr(t.WorkspaceID)
	}
	return ""
}

// cmpRefPicker builds the picker for the form it is in: the same anchor
// as the slash picker and a 400 wide PopoverContent (side top, sideOffset
// 8) over it.
func (a *App) cmpRefPicker(c *ui.Context, p *theme.Palette, key string, ta ui.Element, text *string) {
	s := a.cmpRefWatch(key, *text, ta)
	a.p2MentionsWatch(key, s) // p2: the draft drives the Mentions tab
	if !s.want && !s.p.open && !s.p.pres.leaving {
		s.p.pres.shown(false)
		return
	}
	a.cmpRefLoadKinds(s)
	s.analyze()
	a.cmpRefRoomBots(s, key)
	if s.kind != "" && s.kind != "thread" {
		s.favs = false
	}
	a.cmpRefDebounce(s)
	a.cmpRefSearch(s, key, a.cmpRefWorkspace(key))
	s.build()
	a.cmpRefMarkPicked(s, key, *text)
	opening := s.want && !s.p.pres.was
	if !s.want && s.p.open {
		s.favs = false
	}
	r := cmpRefReset{n: len(s.flat), dq: s.dq, kind: s.kind, openedOnce: true}
	if opening || r != s.resetAt {
		s.resetAt = r
		s.sel, s.scroll = 0, false // the list opens at its top
	}
	anchor := ui.Box(c).Absolute().Top(0).Left(0).Size(0, 0).PassThrough()
	s.p.top = true
	s.p.open = s.want
	set := func(t string, at int, ok bool) {
		if ok {
			*text = t
			a.draft[key] = t
			a.cmp.caret, a.cmp.caretKey = at, key
		}
	}
	a.cmpCard(c, p, anchor, &s.p, 400, 8, func(panel ui.Element) {
		moved := s.ptr.moved(panel)
		panel.KeepFocus()
		// max-h-80: the list is last frame's content, capped at 320, and
		// the card is the sum of its parts (a popover is laid out from its
		// children's natural heights, which a scroll's cap does not bound).
		listH := float32(320)
		if s.listH > 0 && s.listH+6.5 < listH {
			listH = s.listH + 6.5
		}
		hdrH := float32(13 + 9.75) // "Reference anything"
		if s.info(s.kind) != nil {
			hdrH = 16.25 + 9.75 // the back button
		}
		if s.kind == "" || s.kind == "thread" {
			hdrH = 13.333 + 3.25 + 9.75 // the Favorites toggle
		}
		cardH := 2 + hdrH + listH
		if s.invalid != "" {
			cardH += s.bannerH + 3.25
		}
		if s.kind == "" && s.invalid == "" {
			cardH += 14 + 9.75 + 1 // the footer
		}
		panel.Height(cardH + 2) // inside menuPanel's border
		ui.Column(c).Height(cardH).Radius(radiusMd).Border(1, p.Border).Background(p.Popover).Clip().Children(func() {
			ui.Column(c).Height(hdrH).Shrink(0).Justify(ui.Center).Children(func() { a.cmpRefHeader(c, p, s, key, text, set) })
			if s.invalid != "" {
				bn := ui.Row(c).Shrink(0).Margin(0, 3.25, 3.25, 3.25).Gap(4.875).AlignItems(ui.Center).Radius(radiusSm).
					Background(p.Destructive.Alpha(0.1)).Padding(4.875, 6.5)
				if h := bn.Bounds().H; h > 0 {
					s.bannerH = h
				} else if s.bannerH == 0 {
					s.bannerH = lhXs + 9.75
				}
				bn.Children(func() {
					ui.Icon(c, cmpAlertCircle).Size(12, 12).TextColor(p.Destructive).Shrink(0)
					ui.Text(c, i18n.T("references.picker.unknownType", "No reference type “{{name}}” — pick a type below", "name", s.invalid)).
						FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).Grow(1).Shrink(1).MinWidth(0)
				})
			}
			ui.Scroll(c).Height(listH).Shrink(0).Padding(3.25).Children(func() {
				list := ui.Column(c).Shrink(0)
				defer func() {
					if h := list.Bounds().H; h > 0 {
						s.listH = h
					}
				}()
				list.Children(func() {
					hov := -1
					idx := 0
					if len(s.bots) > 0 {
						cmpRefSection(c, p, i18n.T("bots.sidebar.bots", "Bots"))
						for range s.bots {
							if a.cmpRefObjRow(c, p, s, idx, key, text, set, false) {
								hov = idx
							}
							idx++
						}
						ui.Box(c).Height(3.25).Shrink(0) // mb-1
					}
					if !s.favActive() && len(s.types) > 0 {
						cmpRefSection(c, p, i18n.T("references.picker.types", "Types"))
						for _, k := range s.types {
							if a.cmpRefKindRow(c, p, s, idx, k, text, set) {
								hov = idx
							}
							idx++
						}
						ui.Box(c).Height(3.25).Shrink(0) // mb-1
					}
					if s.invalid == "" {
						if s.grouped {
							for gi := range s.groups {
								g := &s.groups[gi]
								if s.kind == "" {
									a.cmpRefGroupHeader(c, p, s, g)
								}
								for i := g.from; i < g.to; i++ {
									if a.cmpRefObjRow(c, p, s, i, key, text, set, false) {
										hov = i
									}
								}
								if g.viewAll != "" {
									a.cmpRefViewAll(c, p, s, g, text, set)
								}
								if gi < len(s.groups)-1 {
									ui.Box(c).Height(3.25).Shrink(0) // mb-1
								}
							}
						} else {
							for i := idx; i < len(s.flat); i++ {
								if a.cmpRefObjRow(c, p, s, i, key, text, set, true) {
									hov = i
								}
							}
						}
					}
					if len(s.flat) == 0 {
						msg := i18n.T("references.picker.empty", "No matches — try another word or a kind: prefix")
						switch {
						case s.loading:
							msg = i18n.T("references.picker.searching", "Searching…")
						case s.invalid != "":
							msg = i18n.T("references.picker.pickType", "Pick a type")
						}
						ui.Text(c, msg).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).
							Padding(13, 0).TextAlign(ui.Center).FillWidth()
					}
					if hov >= 0 && moved {
						s.sel = hov // a pointermove only (cmpPtrGate)
					}
					s.hov = hov
				})
			})
			if s.kind == "" && s.invalid == "" {
				ui.Row(c).Shrink(0).Gap(6.5).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Padding(4.875, 6.5).Children(func() {
					ui.Text(c, i18n.T("references.picker.filterHint", "Filter:")).FontSize(10).FixedLineHeight(14).TextColor(p.MutedForeground.Alpha(0.7)).Shrink(0)
					for _, qk := range []struct{ kind, prefix string }{
						{"agent", "subagent"},
						{"file", "file"},
						{"skill", "skill"},
						{"thread", "thread"},
					} {
						kinfo := s.info(qk.kind)
						if kinfo != nil && !kinfo.Available {
							continue
						}
						b := ui.ButtonBase(c.Key("qf-"+qk.kind)).Padding(0, 3.25).Radius(3.25).Shrink(0).Label(qk.prefix + ":")
						fg := p.MutedForeground.Alpha(0.8)
						if b.Hovered() {
							b.Background(p.Foreground.Alpha(0.06))
							fg = p.Foreground
						}
						b.Children(func() {
							ui.Text(c, qk.prefix+":").Font(theme.FontMono).FontSize(10).FixedLineHeight(14).TextColor(fg)
						})
						if b.Clicked() {
							set(a.cmpRefKindPick(qk.prefix, *text, s.caret))
						}
					}
				})
			}
		})
	})
	if s.want && !s.p.open { // Escape or a press outside closed it
		if s.multi {
			t, at := a.cmpRefDone(*text, s.caret)
			set(t, at, true)
		}
		s.want, s.search = false, ""
	}
}

// cmpRefHeader is the title (or the way back from a kind) and the
// Favorites toggle with the scope chip or "Searching…".
func (a *App) cmpRefHeader(c *ui.Context, p *theme.Palette, s *cmpRefState, key string, text *string, set func(string, int, bool)) {
	active := s.info(s.kind)
	ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Padding(4.875, 6.5).Children(func() {
		if active != nil {
			b := ui.ButtonBase(c).Margin(0, 0, 0, -3.25).Gap(4.875).Padding(1.625, 3.25).Radius(radiusSm).AlignItems(ui.Center).
				Label(i18n.T("references.picker.back", "Back to all types")).Tooltip(i18n.T("references.picker.back", "Back to all types"))
			fg := p.MutedForeground
			if b.Hovered() {
				b.Background(p.Foreground.Alpha(0.05))
				fg = p.Foreground
			}
			fg = fadeColor(b, cmpRefBackFg{}, fg, hoverDuration)
			b.Transition(colorFade(hoverDuration)).Children(func() {
				ui.Icon(c, cmpChevronLeft).Size(12, 12).TextColor(fg).Shrink(0)
				ui.Icon(c, cmpRefIcon(active.Kind)).Size(12, 12).TextColor(fg)
				ui.Text(c, s.label(active.Kind)).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg)
			})
			if b.Clicked() {
				set(a.cmpRefKindClear(*text, s.caret))
			}
		} else {
			ui.Text(c, i18n.T("references.picker.title", "Reference anything")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground)
		}
		ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
			if active == nil || active.Kind == "thread" {
				on := s.favActive()
				b := ui.ButtonBase(c).Gap(3.25).Radius(3.25).Padding(1.625, 4.875).AlignItems(ui.Center).
					Label(i18n.T("references.picker.favorites", "Favorites"))
				fg, bg := p.MutedForeground, p.Muted
				icon := cmpStar
				if on {
					bg, fg, icon = g5Amber500.Alpha(0.15), g5Amber600, cmpStarFill
					if p.Dark {
						fg = ui.Hex("#d3bb93")
					}
				} else if b.Hovered() {
					fg = p.Foreground
				}
				fg = fadeColor(b, cmpRefFavFg{}, fg, hoverDuration)
				b.Background(bg).Transition(colorFade(hoverDuration)).Children(func() {
					ui.Icon(c, icon).Size(10, 10).TextColor(fg)
					ui.Text(c, i18n.T("references.picker.favorites", "Favorites")).FontSize(10).FixedLineHeight(13.333).TextColor(fg)
				})
				if b.Clicked() {
					s.favs = !s.favs
				}
			}
			switch {
			case active != nil:
				cmpRefChip(c, p, cmpRefScope(active.Scope), p.MutedForeground, 13.333)
			case s.loading:
				ui.Text(c, i18n.T("references.picker.searching", "Searching…")).FontSize(10).FixedLineHeight(13.333).TextColor(p.MutedForeground).Opacity(0.6)
			}
		})
	})
}

type (
	cmpRefBackFg struct{}
	cmpRefFavFg  struct{}
)

// cmpRefChip is the scope chip: rounded bg-muted px-1 text-[10px].
func cmpRefChip(c *ui.Context, p *theme.Palette, label string, fg ui.Color, lh float32) {
	ui.Box(c).Background(p.Muted).Radius(3.25).PaddingX(3.25).Shrink(0).Children(func() {
		ui.Text(c, label).FontSize(10).FixedLineHeight(lh).TextColor(fg)
	})
}

// cmpRefSection is a section header: 10px, medium, uppercase, tracking
// wide, muted/70.
func cmpRefSection(c *ui.Context, p *theme.Palette, label string) {
	ui.Text(c, strings.ToUpper(label)).FontSize(10).FixedLineHeight(14).FontWeight(500).LetterSpacing(0.25).
		TextColor(p.MutedForeground.Alpha(0.7)).Padding(3.25, 6.5, 1.625, 6.5)
}

func (a *App) cmpRefGroupHeader(c *ui.Context, p *theme.Palette, s *cmpRefState, g *cmpRefGroup) {
	fg := p.MutedForeground.Alpha(0.7)
	scope := "global"
	if k := s.info(g.kind); k != nil {
		scope = k.Scope
	}
	ui.Row(c).Gap(4.875).AlignItems(ui.Center).Padding(3.25, 6.5, 1.625, 6.5).Children(func() {
		ui.Icon(c, cmpRefIcon(g.kind)).Size(11, 11).TextColor(fg)
		ui.Text(c, g.label).FontSize(10).FixedLineHeight(14).FontWeight(500).LetterSpacing(0.25).TextColor(fg).Grow(1).Shrink(1).MinWidth(0)
		cmpRefChip(c, p, cmpRefScope(scope), fg, 14)
	})
}

// cmpRefRowBase is a row's ButtonBase with its selected/hover fill.
func cmpRefRowBase(c *ui.Context, p *theme.Palette, s *cmpRefState, i int, label string) (ui.Element, bool) {
	row := ui.ButtonBase(c).Gap(6.5).Padding(4.875, 6.5).Radius(radiusSm).AlignItems(ui.Center).Label(label)
	hovered := row.Hovered()
	switch {
	case i == s.sel:
		row.Background(p.Foreground.Alpha(0.1))
	case hovered:
		row.Background(p.Foreground.Alpha(0.05))
	}
	row.Transition(colorFade(hoverDuration))
	if i == s.sel && s.scroll {
		row.ScrollIntoView()
		s.scroll = false
	}
	return row, hovered
}

func (a *App) cmpRefKindRow(c *ui.Context, p *theme.Palette, s *cmpRefState, i int, k *api.CmpRefKind, text *string, set func(string, int, bool)) bool {
	row, hovered := cmpRefRowBase(c, p, s, i, s.label(k.Kind))
	prefix := k.Kind
	if len(k.Prefixes) > 0 {
		prefix = k.Prefixes[0]
	}
	row.Children(func() {
		ui.Icon(c, cmpRefIcon(k.Kind)).Size(14, 14).TextColor(p.MutedForeground).Shrink(0)
		ui.Text(c, s.label(k.Kind)).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).Grow(1).Shrink(1).MinWidth(0)
		ui.Text(c, prefix+":").Font(theme.FontMono).FontSize(10).FixedLineHeight(14.286).TextColor(p.MutedForeground).Shrink(0)
		cmpRefChip(c, p, cmpRefScope(k.Scope), p.MutedForeground, 14.286)
	})
	if row.Clicked() {
		set(a.cmpRefKindPick(prefix, *text, s.caret))
	}
	return hovered
}

func (a *App) cmpRefObjRow(c *ui.Context, p *theme.Palette, s *cmpRefState, i int, key string, text *string, set func(string, int, bool), showKind bool) bool {
	cd := s.flat[i].cand
	if cd == nil {
		return false
	}
	row, hovered := cmpRefRowBase(c, p, s, i, cd.Title)
	del, box := false, false
	row.Children(func() {
		box = cmpRefCheck(c, p, *cd, s.picked[cd.URI], hovered || s.multi)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, cd.Title).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
			if cd.Subtitle != "" {
				ui.Text(c, cd.Subtitle).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Margin(1.625, 0, 0, 0)
			}
		})
		if showKind {
			l := cd.Kind
			if k := s.info(cd.Kind); k != nil {
				l = k.Label
			}
			ui.Text(c, strings.ToUpper(l)).FontSize(10).FixedLineHeight(14.286).LetterSpacing(0.25).TextColor(p.MutedForeground.Alpha(0.6)).Shrink(0)
		}
		if cd.Kind == "snippet" {
			lbl := i18n.T("references.deleteSnippet.action", "Delete snippet")
			b := ui.ButtonBase(c).Padding(1.625).Radius(3.25).Shrink(0).Label(lbl).Tooltip(lbl)
			fg := p.MutedForeground.Alpha(0.6)
			if b.Hovered() {
				fg = p.Destructive
			}
			op := float32(0)
			if hovered || i == s.sel {
				op = 1
			}
			b.Opacity(op).Children(func() { ui.Icon(c, cmpTrash2).Size(11.375, 11.375).TextColor(fg) })
			if b.Clicked() {
				del = true
				a.cmpRefDeleteSnippet(*cd)
			}
		}
	})
	switch clicked := row.Clicked(); {
	case del:
	case box, clicked && (s.multi || cmpRefMultiMods(row.ClickModifiers())):
		set(a.cmpRefToggle(key, *cd, *text, s.caret))
	case clicked:
		set(a.cmpRefInsert(key, *cd, *text, s.caret))
	}
	return hovered
}

func (a *App) cmpRefViewAll(c *ui.Context, p *theme.Palette, s *cmpRefState, g *cmpRefGroup, text *string, set func(string, int, bool)) {
	b := ui.ButtonBase(c).Gap(4.875).Padding(3.25, 6.5).Radius(radiusSm).AlignItems(ui.Center).Label(g.viewAll)
	fg := p.MutedForeground
	if b.Hovered() {
		b.Background(p.Foreground.Alpha(0.05))
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration)).Children(func() {
		ui.Text(c, g.viewAll).FontSize(11).FixedLineHeight(15).TextColor(fg)
	})
	if b.Clicked() {
		prefix := g.kind
		if k := s.info(g.kind); k != nil && len(k.Prefixes) > 0 {
			prefix = k.Prefixes[0]
		}
		set(a.cmpRefKindPick(prefix, *text, s.caret))
	}
}
