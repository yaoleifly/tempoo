package app

import (
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The slash picker is PromptsPicker, as ChatComposer wires it: a "/"
// at the start or after a space opens it over the form, filtered by what
// follows; built-in commands, skills and saved prompts, picked with the
// arrows (or Ctrl+N/P, Tab) and Enter, or the mouse.
//
// ACP agent commands and plugin commands come from tk_slash.go; running
// a plugin command is a stub there (no server route).

var (
	cmpSparkles = lucide(`<path d="M11.017 2.814a1 1 0 0 1 1.966 0l1.051 5.558a2 2 0 0 0 1.594 1.594l5.558 1.051a1 1 0 0 1 0 1.966l-5.558 1.051a2 2 0 0 0-1.594 1.594l-1.051 5.558a1 1 0 0 1-1.966 0l-1.051-5.558a2 2 0 0 0-1.594-1.594l-5.558-1.051a1 1 0 0 1 0-1.966l5.558-1.051a2 2 0 0 0 1.594-1.594z"></path><path d="M20 2v4"></path><path d="M22 4h-4"></path><circle cx="4" cy="20" r="2"></circle>`)

	// cmpSlashTrigger is ChatComposer's /(?:^|\s)\/(\S*)$/, matched
	// against the text before the caret, so a "/" typed at a line's start
	// or between words opens the picker too (Discord: sukkk); a CJK
	// full-width space counts as the space before it.
	cmpSlashTrigger = lazyre.New(`(?:^|[\s\p{Z}])/(\S*)$`)
	cmpSlashSpaces  = lazyre.New(`\s{2,}`)
	cmpGray500      = ui.Hex("#6a7282")
)

// cmpSlashTail is the end of text cmpSlashTrigger can match in: from the
// last \s before it, or all of it. The "/" it looks for is followed by no
// \s, so it is in the text's last run of non-\s runes, and the regexp
// matches the same there without scanning a long draft on every keystroke.
func cmpSlashTail(text string) string {
	if i := strings.LastIndexAny(text, "\t\n\f\r "); i > 0 {
		return text[i:]
	}
	return text
}

const (
	cmpSlashBuiltIn = iota
	cmpSlashSkill
	cmpSlashPrompt
	cmpSlashACP
	cmpSlashPlugin
	cmpSlashMoreSkills
	cmpSlashMoreCmds
	cmpSlashMorePrompts
)

const (
	cmpSlashSecNone = iota
	cmpSlashSecSkills
	cmpSlashSecCommands
	cmpSlashSecPrompts
)

const (
	cmpSlashCapSkills  = 4
	cmpSlashCapCmds    = 5
	cmpSlashCapPrompts = 4
)

type cmpSlashItem struct {
	kind    int
	sec     int // section header bucket (Skills, Commands, Prompts)
	id      string
	name    string
	label   string // "/compact", "/skills:name", "/prompts:name"
	desc    string
	content string
	hint    string // an ACP command's input hint
}

type cmpSlashState struct {
	key, text      string
	tail           string    // the text after the caret, kept by a pick
	at             int       // the caret, in runes
	sig            time.Time // the lists' load time the items were built from
	tkGen          int       // a.tk.slashGen the items were built from
	expandRev      int       // bumped when "All skills / commands / prompts" is toggled
	showAllSkills  bool
	showAllCmds    bool
	showAllPrompts bool
	match          bool
	dismissed      bool
	header         string
	items          []cmpSlashItem
	sel, hov       int
	scroll         bool
	p              cmpHover
	ptr            cmpPtrGate
}

func (a *App) cmpSlashS() *cmpSlashState {
	if a.cmp.slash == nil {
		a.cmp.slash = &cmpSlashState{hov: -1}
	}
	return a.cmp.slash
}

// cmpSlashRefresh finds the trigger and filters the items again, only
// when the text, the thread, expansion toggles, or the lists changed.
func (a *App) cmpSlashRefresh(key, text string) *cmpSlashState {
	s := a.cmpSlashS()
	a.tkSlashLoad(key, text)
	if s.key == key && s.text == text && s.sig.Equal(a.cmp.listsAt) && s.tkGen == a.tk.slashGen && s.items != nil && s.expandRev == 0 {
		return s
	}
	if s.key != key || s.text != text {
		// Another query orders the rows anew: the row that was picked out
		// can be another one now, and Enter would take that.
		s.dismissed, s.sel, s.scroll = false, 0, true
		s.showAllSkills, s.showAllCmds, s.showAllPrompts = false, false, false
	}
	s.expandRev = 0
	s.key, s.text, s.sig, s.tkGen = key, text, a.cmp.listsAt, a.tk.slashGen
	n := len(s.items)
	s.items = s.items[:0]
	if s.items == nil {
		s.items = make([]cmpSlashItem, 0, 16)
	}
	m := cmpSlashTrigger.FindStringSubmatch(cmpSlashTail(text))
	s.match = m != nil
	search := ""
	if m != nil {
		search = m[1]
	}
	lower := strings.ToLower(search)
	builtIn := key != "" // Chat.tsx passes /compact; Main.tsx has no built-ins
	var skills int
	for _, sk := range a.cmp.skillList {
		if sk.Enabled {
			skills++
		}
	}
	prompts := len(a.cmp.prompts)
	acpN, plugN := a.tkSlashCounts(key)
	// composer_fast_cmd.go; typed out in full it is offered for any model
	// (it then says the model has none), or Enter took a skill whose
	// description says "faster" (Discord: Sloan)
	fast := a.cmpFastOffered(key) || lower == "fast" && !a.cmpFastOwned(key)
	hasCmds, hasPrompts, hasSkills := builtIn || fast || acpN > 0 || plugN > 0, prompts > 0, skills > 0
	switch {
	case hasSkills && hasCmds && hasPrompts:
		s.header = i18n.T("chat.skillsCommandsAndPrompts", "Skills, Commands & Prompts")
	case hasSkills && hasCmds:
		s.header = i18n.T("chat.skillsAndCommands", "Skills & Commands")
	case hasSkills && hasPrompts:
		s.header = i18n.T("chat.skillsAndPrompts", "Skills & Prompts")
	case hasCmds && hasPrompts:
		s.header = i18n.T("chat.commandsAndPrompts", "Commands & Prompts")
	case hasSkills:
		s.header = i18n.T("chat.skills.title", "Skills")
	case hasCmds:
		s.header = i18n.T("chat.commands", "Commands")
	default:
		s.header = i18n.T("settings.prompts.title", "Prompts")
	}
	if !hasCmds && !hasPrompts && !hasSkills {
		s.match = false
	}
	if !s.match {
		s.sel = 0
		return s
	}

	// 1. Skills (first-class citizens in Alma's skill-first architecture).
	var skillItems []cmpSlashItem
	var skScore []int
	for _, sk := range a.cmp.skillList {
		if !sk.Enabled {
			continue
		}
		sc := ux26SkillScore(sk.Name, sk.Description, search, lower) // ux26_slashq.go
		if sc < 0 {
			continue
		}
		skillItems = append(skillItems, cmpSlashItem{
			kind: cmpSlashSkill, sec: cmpSlashSecSkills,
			id: sk.ID, name: sk.Name, label: "/skills:" + sk.Name,
			desc: strings.Join(strings.Fields(sk.Description), " "),
		})
		skScore = append(skScore, sc)
	}
	sort.Stable(cmpSlashByScore{skillItems, skScore})

	// 2. Commands (built-in + ACP agent + plugin commands).
	var cmdItems []cmpSlashItem
	if builtIn {
		desc := i18n.T("chat.compact.commandDescription", "Compress conversation history to save tokens")
		if search == "" || strings.Contains("compact", lower) || strings.Contains(strings.ToLower(desc), lower) {
			cmdItems = append(cmdItems, cmpSlashItem{kind: cmpSlashBuiltIn, sec: cmpSlashSecCommands, id: "compact", name: "compact", label: "/compact", desc: desc})
		}
		if sd := i18n.T("chat.sideChat.commandDescription", "Ask a side question with this chat's context, apart from it"); ux34Of(key) == nil && !ux34IsDraftKey(key) &&
			(search == "" || strings.Contains("side", lower) || strings.Contains("btw", lower) || strings.Contains(strings.ToLower(sd), lower)) {
			cmdItems = append(cmdItems, cmpSlashItem{kind: cmpSlashBuiltIn, sec: cmpSlashSecCommands, id: "side", name: "side", label: "/side", desc: sd})
		}
		if nd := i18n.T("bots.newChat.command", "Start over with this bot in a new chat; this one is archived"); a.botDMFor(key) != nil &&
			(search == "" || strings.Contains("new", lower) || strings.Contains(strings.ToLower(nd), lower)) {
			cmdItems = append(cmdItems, cmpSlashItem{kind: cmpSlashBuiltIn, sec: cmpSlashSecCommands, id: "new", name: "new", label: "/new", desc: nd})
		}
		if fd := i18n.T("chat.forkCommand.description", "Fork this chat into a new one from its latest message"); !a.cmpCmdOwned(key, "fork") &&
			(search == "" || strings.Contains("fork", lower) || strings.Contains(strings.ToLower(fd), lower)) {
			cmdItems = append(cmdItems, cmpSlashItem{kind: cmpSlashBuiltIn, sec: cmpSlashSecCommands, id: "fork", name: "fork", label: "/fork", desc: fd})
		}
	}
	if fd := i18n.T("chat.fastCommand.description", "Turn Fast on or off for this model"); fast &&
		(search == "" || strings.Contains("fast", lower) || strings.Contains(strings.ToLower(fd), lower)) {
		cmdItems = append(cmdItems, cmpSlashItem{kind: cmpSlashBuiltIn, sec: cmpSlashSecCommands, id: "fast", name: "fast", label: "/fast", desc: fd})
	}
	tkStart := len(cmdItems)
	cmdItems = a.tkSlashItems(cmdItems, key, search, lower)
	for i := tkStart; i < len(cmdItems); i++ {
		cmdItems[i].sec = cmpSlashSecCommands
	}

	// 3. Saved prompts (name prefix > name substring > body).
	bare := strings.TrimPrefix(lower, "prompts:")
	var promptItems []cmpSlashItem
	prScore := make([]int, 0, prompts)
	for _, pr := range a.cmp.prompts {
		sc := 0
		if search != "" {
			n := strings.ToLower(pr.Name)
			ns := "prompts:" + n
			body := strings.ToLower(pr.Content)
			switch {
			case strings.HasPrefix(n, bare):
				sc = 0
			case strings.Contains(n, bare):
				sc = 1
			case strings.Contains(ns, lower) || strings.Contains(body, lower) || strings.Contains(body, bare):
				sc = 2
			default:
				continue
			}
		}
		promptItems = append(promptItems, cmpSlashItem{
			kind: cmpSlashPrompt, sec: cmpSlashSecPrompts,
			id: pr.ID, name: pr.Name, label: "/prompts:" + pr.Name,
			desc: strings.Join(strings.Fields(pr.Content), " "), content: pr.Content,
		})
		prScore = append(prScore, sc)
	}
	sort.Stable(cmpSlashByScore{promptItems, prScore})

	// Assemble sections: Skills first, then Commands, then Prompts.
	// When browsing empty "/" with multiple sections, cap previews with an inline
	// "All … ›" row so Skills never push Commands/Prompts out of view.
	// When typing a query, show all matches and promote exact name/label matches
	// to the top so typing "/compact" or "/review" + Enter always runs it.
	secCount := 0
	if len(skillItems) > 0 {
		secCount++
	}
	if len(cmdItems) > 0 {
		secCount++
	}
	if len(promptItems) > 0 {
		secCount++
	}
	capEmpty := search == "" && secCount > 1

	appendSec := func(list []cmpSlashItem, capN int, showAll bool, moreKind int, sec int, moreLabel string) {
		if len(list) == 0 {
			return
		}
		if capEmpty && !showAll && len(list) > capN {
			s.items = append(s.items, list[:capN]...)
			s.items = append(s.items, cmpSlashItem{
				kind:  moreKind,
				sec:   sec,
				id:    moreLabel,
				name:  moreLabel,
				label: moreLabel,
			})
			return
		}
		s.items = append(s.items, list...)
	}

	if search != "" {
		isExact := func(it cmpSlashItem) bool {
			return it.kind != cmpSlashPlugin && strings.EqualFold(it.name, search) || strings.EqualFold(it.label, "/"+search)
		}
		var exact, restSkills, restCmds, restPrompts []cmpSlashItem
		for _, it := range skillItems {
			if isExact(it) {
				exact = append(exact, it)
			} else {
				restSkills = append(restSkills, it)
			}
		}
		for _, it := range cmdItems {
			if isExact(it) {
				exact = append(exact, it)
			} else {
				restCmds = append(restCmds, it)
			}
		}
		for _, it := range promptItems {
			if isExact(it) {
				exact = append(exact, it)
			} else {
				restPrompts = append(restPrompts, it)
			}
		}
		s.items = append(s.items, exact...)
		s.items = append(s.items, restSkills...)
		s.items = append(s.items, restCmds...)
		s.items = append(s.items, restPrompts...)
	} else {
		appendSec(skillItems, cmpSlashCapSkills, s.showAllSkills, cmpSlashMoreSkills, cmpSlashSecSkills, i18n.T("chat.slash.allSkills", "All skills"))
		appendSec(cmdItems, cmpSlashCapCmds, s.showAllCmds, cmpSlashMoreCmds, cmpSlashSecCommands, i18n.T("chat.slash.allCommands", "All commands"))
		appendSec(promptItems, cmpSlashCapPrompts, s.showAllPrompts, cmpSlashMorePrompts, cmpSlashSecPrompts, i18n.T("chat.slash.allPrompts", "All prompts"))
	}

	if len(s.items) != n {
		s.sel = 0
	}
	if s.sel >= len(s.items) {
		s.sel = 0
	}
	return s
}

func cmpSlashIsMore(kind int) bool {
	return kind == cmpSlashMoreSkills || kind == cmpSlashMoreCmds || kind == cmpSlashMorePrompts
}

func (a *App) cmpSlashExpand(s *cmpSlashState, kind int) {
	switch kind {
	case cmpSlashMoreSkills:
		s.showAllSkills = true
	case cmpSlashMoreCmds:
		s.showAllCmds = true
	case cmpSlashMorePrompts:
		s.showAllPrompts = true
	}
	s.expandRev++
	s.dismissed = false
}

func cmpSlashSecTitle(sec int) string {
	switch sec {
	case cmpSlashSecSkills:
		return i18n.T("chat.skills.title", "Skills")
	case cmpSlashSecCommands:
		return i18n.T("chat.commands", "Commands")
	case cmpSlashSecPrompts:
		return i18n.T("settings.prompts.title", "Prompts")
	}
	return ""
}

type cmpSlashByScore struct {
	items []cmpSlashItem
	score []int
}

func (b cmpSlashByScore) Len() int           { return len(b.items) }
func (b cmpSlashByScore) Less(i, j int) bool { return b.score[i] < b.score[j] }
func (b cmpSlashByScore) Swap(i, j int) {
	b.items[i], b.items[j] = b.items[j], b.items[i]
	b.score[i], b.score[j] = b.score[j], b.score[i]
}

// cmpSlashKey is PromptsPicker's capture-phase keydown while it is open
// with items: move, pick, close.
func (a *App) cmpSlashKey(key string, k ui.TextKey, submit func(string) bool) bool {
	s := a.cmp.slash
	if s == nil || s.key != key || !s.p.open || len(s.items) == 0 {
		return false
	}
	n := len(s.items)
	ctrl := k.Mods&ui.Ctrl != 0
	switch {
	case k.Key == ui.KeyDown || ctrl && k.Key == ui.KeyN || k.Key == ui.KeyTab && k.Mods&ui.Shift == 0:
		s.sel = (s.sel + 1) % n
		s.scroll = true
	case k.Key == ui.KeyUp || ctrl && k.Key == ui.KeyP || k.Key == ui.KeyTab:
		s.sel = (s.sel - 1 + n) % n
		s.scroll = true
	case k.Key == ui.KeyEnter:
		it := s.items[s.sel]
		if cmpSlashIsMore(it.kind) {
			a.cmpSlashExpand(s, it.kind)
			a.update(func() {})
			return true
		}
		st, _ := k.Selection()
		t, at := a.cmpSlashPick(key, it, k.Text(), st, submit)
		k.SetText(t)
		a.draft[key] = t
		a.cmp.caret, a.cmp.caretKey = at, key
		a.cmpPromptSlot(it, t, at)
	case k.Key == ui.KeyEscape:
		s.dismissed = true
	default:
		return false
	}
	a.update(func() {})
	return true
}

// cmpSlashPick is handleSlashSelect: the trigger comes out, then a prompt's
// text goes in or a command is sent, and a skill's <name> token is toggled
// with the skill selection. It returns the composer's new text.
func (a *App) cmpSlashPick(key string, it cmpSlashItem, input string, caret int, submit func(string) bool) (string, int) {
	head, tail := cmpSlashSplit(input, caret)
	wrap := func(h string) (string, int) {
		if h == "" && tail == "" {
			return "", 0
		}
		return cmpSlashJoinTail(h, tail), utf8.RuneCountInString(h)
	}
	sent := false
	sub := func(t string) bool {
		t, _ = wrap(t)
		sent = submit(t)
		return sent
	}
	h := a.cmpSlashPickHead(key, it, head, sub)
	if sent {
		return "", 0
	}
	return wrap(h)
}

// cmpSlashSplit cuts the text at the caret (in runes); a caret past the
// end is the end.
func cmpSlashSplit(text string, caret int) (head, tail string) {
	if caret < 0 {
		return text, ""
	}
	b := cmpRuneByte(text, caret)
	if b > len(text) {
		b = len(text)
	}
	return text[:b], text[b:]
}

// cmpSlotRe is a blank in a prompt's text to fill in when it is used:
// "清理 {{branch name}} 分支".
var cmpSlotRe = lazyre.New(`\{\{[^{}\n]{1,80}\}\}`)

// cmpPromptSlot selects the first {{blank}} of the prompt just picked into
// text (it ends before rune at), so typing fills it in (Discord:
// IceCodeNew).
func (a *App) cmpPromptSlot(it cmpSlashItem, text string, at int) {
	if s, e, ok := cmpPromptSlotAt(it, text, at); ok {
		a.cmp.caret, a.cmp.caretEnd = s, e
	}
}

func cmpPromptSlotAt(it cmpSlashItem, text string, at int) (int, int, bool) {
	body := strings.TrimSpace(it.content)
	if it.kind != cmpSlashPrompt || body == "" || !cmpSlotRe.MatchString(body) {
		return 0, 0, false
	}
	head, _ := cmpSlashSplit(text, at)
	i := strings.LastIndex(head, body)
	if i < 0 {
		return 0, 0, false
	}
	m := cmpSlotRe.FindStringIndex(head[i:])
	if m == nil {
		return 0, 0, false
	}
	return utf8.RuneCountInString(head[:i+m[0]]), utf8.RuneCountInString(head[:i+m[1]]), true
}

// cmpSlashJoinTail puts the text that followed the caret back after a
// pick, a space between them unless one is there.
func cmpSlashJoinTail(head, tail string) string {
	if tail == "" || head == "" {
		return head + tail
	}
	if r, _ := utf8.DecodeLastRuneInString(head); unicode.IsSpace(r) {
		// A pick ends in a space; the text after the caret may start with one.
		if t, _ := utf8.DecodeRuneInString(tail); r == ' ' && unicode.IsSpace(t) {
			return head[:len(head)-1] + tail
		}
		return head + tail
	}
	if r, _ := utf8.DecodeRuneInString(tail); unicode.IsSpace(r) {
		return head + tail
	}
	return head + " " + tail
}

// cmpSlashPickHead picks it into the text before the caret.
func (a *App) cmpSlashPickHead(key string, it cmpSlashItem, input string, submit func(string) bool) string {
	s := a.cmpSlashS()
	s.dismissed = true
	base := strings.TrimSpace(cmpSlashTrigger.ReplaceAllString(input, ""))
	join := func(x string) string {
		if base == "" {
			return x
		}
		return base + " " + x
	}
	switch it.kind {
	case cmpSlashPrompt:
		// A prompt fills the composer, as on iOS and Android, so it can be
		// edited or used as a template with other prompts (Discord:
		// humorce). It ends in a space, the caret after it, so another "/"
		// opens the picker again.
		t := join(it.content)
		if r, _ := utf8.DecodeLastRuneInString(t); t != "" && !unicode.IsSpace(r) {
			t += " "
		}
		return t
	case cmpSlashBuiltIn:
		t := join("/" + it.id)
		if submit(t) {
			return ""
		}
		return t
	}
	if t, ok := a.tkSlashPick(it, base); ok {
		return t
	}
	tok := "<" + it.name + ">"
	on := !cmpHasToken(base, tok)
	sel := a.cmpSkills(key)
	var ids []string
	if sel.auto {
		if on {
			ids = []string{it.id}
		}
	} else {
		for _, id := range sel.ids {
			if id != it.id {
				ids = append(ids, id)
			}
		}
		if on {
			ids = append(ids, it.id)
			if cmpHasID(sel.ids, it.id) {
				ids = sel.ids
			}
		}
	}
	if ids == nil {
		ids = []string{}
	}
	a.cmpSetSkills(key, cmpSel{ids: ids})
	if on {
		return join(tok) + " "
	}
	return strings.TrimSpace(cmpSlashSpaces.ReplaceAllString(cmpDropToken(base, tok), " "))
}

func cmpHasID(ids []string, id string) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// cmpTokenAt reports whether tok at i stands alone: (?:^|\s)tok(?=\s|$).
func cmpTokenAt(s, tok string, i int) bool {
	if i > 0 && !strings.ContainsAny(s[i-1:i], " \t\n\r\f\v") {
		return false
	}
	j := i + len(tok)
	return j == len(s) || strings.ContainsAny(s[j:j+1], " \t\n\r\f\v")
}

func cmpHasToken(s, tok string) bool {
	for i := 0; ; {
		k := strings.Index(s[i:], tok)
		if k < 0 {
			return false
		}
		if cmpTokenAt(s, tok, i+k) {
			return true
		}
		i += k + 1
	}
}

// cmpDropToken replaces each standalone tok (and the space before it)
// with one space.
func cmpDropToken(s, tok string) string {
	var b strings.Builder
	for i := 0; ; {
		k := strings.Index(s[i:], tok)
		if k < 0 {
			b.WriteString(s[i:])
			return b.String()
		}
		at := i + k
		if !cmpTokenAt(s, tok, at) {
			b.WriteString(s[i : at+1])
			i = at + 1
			continue
		}
		from := at
		if from > i && from > 0 {
			from-- // the \s the match starts with
		}
		b.WriteString(s[i:from])
		b.WriteByte(' ')
		i = at + len(tok)
	}
}

// cmpSlashPicker builds the picker for the form it is in: an anchor at
// the form's top start (PopoverAnchor's absolute bottom-full left-0 span)
// and the PopoverContent over it (side top, sideOffset 8, w-[320px]).
func (a *App) cmpSlashPicker(c *ui.Context, p *theme.Palette, key string, ta ui.Element, text *string, submit func(string) bool) {
	at := -1
	if ta.Focused() {
		at, _ = ta.TextSelection()
	}
	head, tail := cmpSlashSplit(*text, at)
	s := a.cmpSlashRefresh(key, head)
	s.tail, s.at = tail, utf8.RuneCountInString(head)
	want := s.match && !s.dismissed
	if !want && !s.p.open && !s.p.pres.leaving {
		s.p.pres.shown(false)
		return
	}
	anchor := ui.Box(c).Absolute().Top(0).Left(0).Size(0, 0).PassThrough()
	s.p.top = true
	s.p.open = want
	if want && !s.p.pres.was {
		s.sel, s.scroll = 0, true // reset as the picker opens
	}
	a.cmpCard(c, p, anchor, &s.p, 320, 8, func(panel ui.Element) {
		panel.KeepFocus()
		moved := s.ptr.moved(panel)
		ui.Column(c).Radius(radiusMd).Border(1, p.Border).Background(p.Popover).Clip().Children(func() {
			ui.Scroll(c).MaxHeight(280).Padding(4).Children(func() {
				if len(s.items) == 0 {
					ui.Text(c, i18n.T("settings.prompts.noPrompts", "No prompts yet")).FontSize(textSm).LineHeight(lhSm).
						TextColor(cmpGray500).Padding(13, 0).TextAlign(ui.Center).FillWidth()
					return
				}
				hov := -1
				lastSec := cmpSlashSecNone
				for i := range s.items {
					sec := s.items[i].sec
					if sec != cmpSlashSecNone && sec != lastSec {
						if lastSec != cmpSlashSecNone {
							ui.Box(c.Key("sec-div-"+itoa(i))).Height(1).Shrink(0).Margin(4, 6).Background(p.Border.Alpha(0.55))
						}
						if title := cmpSlashSecTitle(sec); title != "" {
							ui.Text(c, title).FontSize(textXs).LineHeight(lhXs).FontWeight(500).
								TextColor(p.MutedForeground).Padding(3.5, 6.5, 2.5, 6.5)
						}
						lastSec = sec
					}
					if a.cmpSlashRow(c, p, s, i, key, text, submit) {
						hov = i
					}
				}
				if hov >= 0 && moved {
					s.sel = hov // a pointermove, not a row scrolled under a still pointer
				}
				s.hov = hov
			})
		})
	})
	if want && !s.p.open {
		s.dismissed = true // Escape or a press outside closed it
	}
}

// cmpSlashRow is one item: a 14px icon, the mono command in primary and
// its truncated description in gray-500. It reports whether it is hovered.
func (a *App) cmpSlashRow(c *ui.Context, p *theme.Palette, s *cmpSlashState, i int, key string, text *string, submit func(string) bool) bool {
	it := s.items[i]
	if cmpSlashIsMore(it.kind) {
		row := ui.ButtonBase(c).Gap(6.5).Padding(4.5, 6.5).Radius(radiusSm).AlignItems(ui.Center).Label(it.label)
		hovered := row.Hovered()
		switch {
		case i == s.sel:
			row.Background(p.Foreground.Alpha(0.1))
		case hovered:
			row.Background(p.Foreground.Alpha(0.05))
		}
		row.Transition(colorFade(150 * time.Millisecond)).Children(func() {
			ui.Text(c, it.label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground).Grow(1).TextAlign(ui.Start)
			ui.Icon(c, luChevronRight).Size(12, 12).TextColor(p.MutedForeground.Alpha(0.75)).Shrink(0)
		})
		if i == s.sel && s.scroll {
			row.ScrollIntoView()
			s.scroll = false
		}
		if row.Clicked() {
			a.cmpSlashExpand(s, it.kind)
		}
		return hovered
	}
	row := ui.ButtonBase(c).Gap(6.5).Padding(4.875, 6.5).Radius(radiusSm).AlignItems(ui.Center).Label(it.label)
	hovered := row.Hovered()
	switch {
	case i == s.sel:
		row.Background(p.Foreground.Alpha(0.1))
	case hovered:
		row.Background(p.Foreground.Alpha(0.05))
	}
	icon, fg := cmpSparkles, g5Yellow500
	switch it.kind {
	case cmpSlashBuiltIn:
		icon, fg = luTerminal, g5Green500
	case cmpSlashSkill:
		icon, fg = cmpWand2, g5Purple500
	case cmpSlashACP:
		icon, fg = luTerminal, p.MutedForeground
	case cmpSlashPlugin:
		icon, fg = tkPlug, g5Blue500
	}
	row.Transition(colorFade(150 * time.Millisecond)).Children(func() {
		ui.Icon(c, icon).Size(14, 14).TextColor(fg).Shrink(0)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			a.tkSlashLabel(c, p, it)
			// The highlighted row shows its description whole (to three
			// lines), so a long skill description can be read before it is
			// picked (T3Code #27414); the others keep to one line.
			lines := 1
			if i == s.sel {
				lines = 3
			}
			ui.Text(c, it.desc).FontSize(textXs).LineHeight(lhXs).TextColor(cmpGray500).MaxLines(lines).Ellipsis("…").Margin(1.625, 0, 0, 0)
		})
	})
	if i == s.sel && s.scroll {
		row.ScrollIntoView()
		s.scroll = false
	}
	if row.Clicked() {
		t, at := a.cmpSlashPick(key, it, *text, s.at, submit)
		*text = t
		a.draft[key] = t
		a.cmp.caret, a.cmp.caretKey = at, key
		a.cmpPromptSlot(it, t, at)
	}
	return hovered
}

// cmpPtrGate tells a pointer that moved over a picker from rows that
// scrolled under a still one: ↓ held with the mouse resting over the list
// scrolled a new row under it each step, and that row took the selection
// back (cmdk selects on pointermove only).
type cmpPtrGate struct {
	x, y  float32
	known bool
}

// moved reports whether the pointer is over el and has moved, in window
// space, since the last frame it was.
func (g *cmpPtrGate) moved(el ui.Element) bool {
	x, y, over := el.PointerPosition()
	if !over {
		g.known = false
		return false
	}
	b := el.Bounds()
	x, y = x+b.X, y+b.Y
	m := g.known && (x != g.x || y != g.y)
	g.x, g.y, g.known = x, y, true
	return m
}
