package app

import (
	"encoding/json"
	"log"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// 9954ba5b emoji reactions: MessageReactions.tsx (the picker and the
// chips), useMessageReactions.ts (the overlay) and messageReactions.ts
// (the rules the server applies too).

// n3aQuickReactions is QUICK_REACTIONS.
var n3aQuickReactions = []string{"👍", "❤️", "😂", "🎉", "🔥", "👀"}

const (
	n3aMaxReactions = 12               // MAX_REACTIONS_PER_MESSAGE
	n3aReactTTL     = 10 * time.Second // PENDING_TTL_MS
)

// n3aReactOp is one optimistic tap: add or remove, and which tap.
type n3aReactOp struct {
	op string
	at int64
}

type n3aReactReq struct {
	emoji, op string
	at        int64
}

type n3aReaction struct {
	Emoji     string `json:"emoji"`
	ReactedAt string `json:"reactedAt"`
	// By is "assistant" on Alma's own "on it" ack (origin 4b8166d8).
	By string `json:"by,omitempty"`
}

// n3aValidEmoji is isValidReactionEmoji: short, no spaces, with a
// pictographic or regional-indicator code point.
func n3aValidEmoji(s string) bool {
	if s == "" || strings.TrimSpace(s) != s || len([]rune(s)) > 32 || strings.ContainsFunc(s, unicode.IsSpace) {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 0x1F000 && r <= 0x1FAFF, r >= 0x2600 && r <= 0x27BF, r >= 0x2190 && r <= 0x21FF,
			r >= 0x2300 && r <= 0x23FF, r >= 0x2B00 && r <= 0x2BFF, r >= 0x25A0 && r <= 0x25FF,
			r == 0xA9, r == 0xAE, r == 0x203C, r == 0x2049, r == 0x2122, r == 0x2139, r == 0x24C2,
			r == 0x2934, r == 0x2935, r == 0x3030, r == 0x303D, r == 0x3297, r == 0x3299:
			return true
		}
	}
	return false
}

// n3aServerReactions is normalizeReactions(message.metadata.reactions).
func n3aServerReactions(m *api.Message) []n3aReaction {
	var raw []map[string]any
	if v, ok := m.Metadata.Extra["reactions"]; !ok || json.Unmarshal(v, &raw) != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []n3aReaction
	for _, it := range raw {
		e, _ := it["emoji"].(string)
		if !n3aValidEmoji(e) || seen[e] {
			continue
		}
		seen[e] = true
		at, _ := it["reactedAt"].(string)
		r := n3aReaction{Emoji: e, ReactedAt: at}
		if by, _ := it["by"].(string); by == "assistant" {
			r.By = by
		}
		out = append(out, r)
	}
	return out
}

func n3aHas(list []n3aReaction, e string) bool {
	for _, r := range list {
		if r.Emoji == e {
			return true
		}
	}
	return false
}

// n3aApplyOp is applyReactionOp; ok false when an add is over the cap.
func n3aApplyOp(list []n3aReaction, e, op string) ([]n3aReaction, bool) {
	has := n3aHas(list, e)
	if op == "remove" {
		if !has {
			return list, true
		}
		out := make([]n3aReaction, 0, len(list))
		for _, r := range list {
			if r.Emoji != e {
				out = append(out, r)
			}
		}
		return out, true
	}
	if has {
		return list, true
	}
	if len(list) >= n3aMaxReactions {
		return list, false
	}
	return append(append([]n3aReaction(nil), list...), n3aReaction{Emoji: e, ReactedAt: time.Now().UTC().Format(time.RFC3339Nano)}), true
}

// n3aReactions is the overlay over the server's list: ops the server
// already reflects retire, the rest apply in order.
func (a *App) n3aReactions(m *api.Message) []n3aReaction {
	s := a.n3aS()
	list := n3aServerReactions(m)
	ops := s.react[m.ID]
	if len(ops) == 0 {
		return list
	}
	for e, op := range ops {
		if (op.op == "add") == n3aHas(list, e) {
			delete(ops, e)
		}
	}
	// Map order is random: apply in tap order.
	var order []string
	for e := range ops {
		order = append(order, e)
	}
	for i := 1; i < len(order); i++ {
		for j := i; j > 0 && ops[order[j]].at < ops[order[j-1]].at; j-- {
			order[j], order[j-1] = order[j-1], order[j]
		}
	}
	for _, e := range order {
		if l, ok := n3aApplyOp(list, e, ops[e].op); ok {
			list = l
		}
	}
	if len(ops) == 0 {
		delete(s.react, m.ID)
	}
	return list
}

// n3aToggle removes a present emoji, adds an absent one (not past the
// cap), and sends it after the message's earlier requests.
func (a *App) n3aToggle(m *api.Message, emoji string) {
	s := a.n3aS()
	list := a.n3aReactions(m)
	op := "add"
	if n3aHas(list, emoji) {
		op = "remove"
	}
	if _, ok := n3aApplyOp(list, emoji, op); !ok {
		return // at the cap
	}
	s.reactAt++
	at := s.reactAt
	if s.react[m.ID] == nil {
		s.react[m.ID] = map[string]n3aReactOp{}
	}
	s.react[m.ID][emoji] = n3aReactOp{op: op, at: at}
	s.reactQ[m.ID] = append(s.reactQ[m.ID], n3aReactReq{emoji: emoji, op: op, at: at})
	a.n3aReactPump(m.ID)
}

func (a *App) n3aReactRetire(id, emoji string, at int64) {
	s := a.n3aS()
	if ops := s.react[id]; ops != nil && ops[emoji].at == at {
		delete(ops, emoji)
		if len(ops) == 0 {
			delete(s.react, id)
		}
	}
}

// n3aReactPump sends the message's next request when none is in flight.
func (a *App) n3aReactPump(id string) {
	s := a.n3aS()
	if s.reactOn[id] || len(s.reactQ[id]) == 0 || a.client == nil {
		return
	}
	req := s.reactQ[id][0]
	s.reactQ[id] = s.reactQ[id][1:]
	if len(s.reactQ[id]) == 0 {
		delete(s.reactQ, id)
	}
	s.reactOn[id] = true
	cl := a.client
	go func() {
		err := cl.N3aSetMessageReaction(a.ctx, id, req.emoji, req.op)
		a.update(func() {
			delete(s.reactOn, id)
			if err != nil {
				log.Printf("[reactions] failed to save: %v", err)
				a.n3aReactRetire(id, req.emoji, req.at)
				a.showError(i18n.T("chat.messageMenu.reactionFailed", "Couldn't save the reaction"))
			} else {
				time.AfterFunc(n3aReactTTL, func() { a.update(func() { a.n3aReactRetire(id, req.emoji, req.at) }) })
			}
			a.n3aReactPump(id)
		})
	}()
}

// n3aCanReact is canReact: not streaming, not being deleted, stored.
func (a *App) n3aCanReact(m *api.Message) bool {
	return a.mp.smoke[m.ID] == nil && !strings.HasPrefix(m.ID, "optimistic")
}

// n3aPickerOpen keeps the hover toolbar shown while the picker is open.
func (a *App) n3aPickerOpen(id string) bool { return a.n3aS().picker == id }

// n3aReactButton is ReactionPickerButton: a ghost size-7 Smile button
// (its tooltip only while closed) and the quick-pick popover above it.
func (a *App) n3aReactButton(c *ui.Context, p *theme.Palette, m *api.Message, g ghostIcon) {
	if !a.n3aCanReact(m) {
		return
	}
	s := a.n3aS()
	open := s.picker == m.ID
	label := i18n.T("chat.messageMenu.react", "React")
	b := ui.ButtonBase(c.Key("n3a-react")).Size(g.w, g.w).Radius(g.radius).Label(label).Justify(ui.Center).AlignItems(ui.Center)
	if !open {
		b.Tooltip(label)
	}
	if b.Hovered() {
		b.Background(g.hoverBg)
	}
	b.Transition(colorFade(hoverDuration))
	fg := fadeColor(b, fgKey{}, g.fg, hoverDuration)
	b.Children(func() {
		ui.Icon(c, n3aIcSmile).Size(g.icon, g.icon).TextColor(fg)
	})
	if b.Clicked() {
		if open {
			s.picker = ""
		} else {
			s.picker = m.ID
		}
		open = !open
	}
	pres := s.pickerPres[m.ID]
	if pres == nil {
		if !open {
			return
		}
		pres = &presence{}
		s.pickerPres[m.ID] = pres
	}
	shown := pres.shown(open)
	if !shown {
		delete(s.pickerPres, m.ID)
		return
	}
	list := a.n3aReactions(m)
	ui.PopoverBase(c.Key("n3a-picker"), b, &shown, func(panel ui.Element) {
		// side="top" sideOffset=4, align center.
		panel.AttachTo(b, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, 4, 0)
		pres.radix(panel, open, 0, slide, .5, 1)
		tipShadow(panel.Radius(999).Padding(3.25).Background(p.Popover).Border(1, p.Border), p)
		panel.Children(func() {
			ui.Row(c).Gap(1.625).AlignItems(ui.Center).Label(label).Children(func() {
				for _, e := range n3aQuickReactions {
					active := n3aHas(list, e)
					key := "chat.messageMenu.addReaction"
					def := "React with {{emoji}}"
					if active {
						key, def = "chat.messageMenu.removeReaction", "Remove {{emoji}}"
					}
					eb := ui.ButtonBase(c.Key("n3a-pick-"+e)).Size(26, 26).Radius(13).Justify(ui.Center).AlignItems(ui.Center).
						Label(i18n.T(key, def, "emoji", e))
					hov := eb.Hovered()
					if hov || active {
						eb.Background(p.Muted)
					}
					sc := float32(1)
					switch {
					case eb.Pressed():
						sc = .95
					case hov:
						sc = 1.25
					}
					if sc = eb.AnimateWith(scaleKey{}, sc, 100*time.Millisecond, cssEase); sc != 1 {
						eb.TransformOrigin(.5, .5).Scale(sc, sc)
					}
					eb.Children(func() { polTwemoji(c, e, 16.25) })
					if eb.Clicked() && open {
						a.n3aToggle(m, e)
						s.picker = ""
					}
				}
			})
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			s.picker = ""
		}
	})
}

// n3aReactionChips is ReactionChips: `mt-1.5 flex flex-wrap gap-1 px-2`,
// each chip `h-6 rounded-full border-primary/30 bg-primary/10 px-2`.
func (a *App) n3aReactionChips(c *ui.Context, p *theme.Palette, m *api.Message, alignEnd bool) {
	list := a.n3aReactions(m)
	if len(list) == 0 {
		return
	}
	wrap := ui.Row(c.Key("n3a-chips")).Wrap().Margin(chatTight, 0, 0, 0).Padding(0, 0, 0, chatInset).Gap(3.25).AlignItems(ui.Center)
	if alignEnd {
		wrap.Justify(ui.End)
	} else {
		wrap.Justify(ui.Start)
	}
	wrap.Children(func() {
		for _, r := range list {
			e := r.Emoji
			label := i18n.T("chat.messageMenu.removeReaction", "Remove {{emoji}}", "emoji", e)
			b := ui.ButtonBase(c.Key("n3a-chip-"+e)).Height(19.5).Radius(999).Border(1, p.Primary.Alpha(.3)).Padding(0, 6.5).
				AlignItems(ui.Center).Label(label).Tooltip(label)
			b.Transition(colorFade(hoverDuration))
			bg := p.Primary.Alpha(.1)
			if b.Hovered() {
				bg = p.Primary.Alpha(.2)
			}
			b.Background(bg)
			if b.Pressed() {
				b.TransformOrigin(.5, .5).Scale(.95, .95)
			}
			b.Children(func() { polTwemoji(c, e, 13) })
			if b.Clicked() {
				a.n3aToggle(m, e)
			}
		}
	})
}
