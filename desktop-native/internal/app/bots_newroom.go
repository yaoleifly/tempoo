package app

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// botsNewRoom is the sidebar's "New room" popover: bots pulled into a room
// from the Bots group (its header's +, Rooms' +, or a bot's "New room with
// @slug"). A room is a group chat, as in any messenger: a name, which may
// be left blank, and who is in it; the user is always in it. How the bots
// take turns is not asked: each reads the room and speaks when it has
// something to add.
type botsNewRoom struct {
	open bool
	// anchor is the header it drops from: "bots" or "rooms".
	anchor string
	pres   presence

	title   string
	members []string // bot ids, in the order picked

	// refocus: a bot was picked; the name field takes the keys back, so
	// Enter creates the room rather than pressing the row clicked last.
	refocus bool

	busy bool
	err  string
}

// botsNewRoomMin is how many bots a room needs before it can be created:
// one is a group of two, with the user.
const botsNewRoomMin = 1

// botsNewRoomOpen opens the popover under header anchor ("bots" or
// "rooms"), a fresh form, with bot preselect picked if it is one.
func (a *App) botsNewRoomOpen(anchor, preselect string) {
	if anchor == "rooms" && len(a.bots.rooms) == 0 {
		anchor = "bots"
	}
	nr := &a.bots.newRoom
	*nr = botsNewRoom{pres: nr.pres, open: true, anchor: anchor}
	if preselect != "" && a.botsNewRoomBot(preselect) != nil {
		nr.members = []string{preselect}
	}
	// The popover drops from the header: open its group so the list it
	// talks about is in view.
	if anchor == "bots" && len(a.sbBotsListed()) > 0 && !a.sbBotsOpen("bots") {
		a.sbBotsSetOpen("bots", true)
	}
}

// botsNewRoomClose closes the popover; it plays its exit.
func (a *App) botsNewRoomClose() {
	a.bots.newRoom.open = false
}

// botsNewRoomBot is the enabled bot id, or nil.
func (a *App) botsNewRoomBot(id string) *api.BotProfile {
	for i := range a.bots.bots {
		if b := &a.bots.bots[i]; b.ID == id && b.Enabled {
			return b
		}
	}
	return nil
}

// botsNewRoomPicked is the picked bots still there, in the order picked.
func (a *App) botsNewRoomPicked() []*api.BotProfile {
	var out []*api.BotProfile
	for _, id := range a.bots.newRoom.members {
		if b := a.botsNewRoomBot(id); b != nil {
			out = append(out, b)
		}
	}
	return out
}

func (a *App) botsNewRoomToggle(id string) {
	nr := &a.bots.newRoom
	nr.refocus = true
	for i, m := range nr.members {
		if m == id {
			nr.members = append(nr.members[:i:i], nr.members[i+1:]...)
			return
		}
	}
	nr.members = append(nr.members, id)
}

// botsNewRoomAutoTitle is the title a room left unnamed takes, shown as
// the name field's placeholder: "Designer", "Designer & Writer",
// "Designer, Writer & Coder", "Designer, Writer & 2 more".
func botsNewRoomAutoTitle(names []string) string {
	T := i18n.T
	switch n := len(names); {
	case n == 0:
		return ""
	case n == 1:
		return names[0]
	case n == 2:
		return T("bots.newRoom.autoTwo", "{{a}} & {{b}}", "a", names[0], "b", names[1])
	case n == 3:
		return T("bots.newRoom.autoThree", "{{a}}, {{b}} & {{c}}", "a", names[0], "b", names[1], "c", names[2])
	default:
		return T("bots.newRoom.autoMore", "{{a}}, {{b}} & {{n}} more", "a", names[0], "b", names[1], "n", n-2)
	}
}

// botsNewRoomPlaceholder is the name field's placeholder: the name the
// room takes if the field is left blank, or "Room name" before any pick.
func (a *App) botsNewRoomPlaceholder() string {
	if t := botsNewRoomAutoTitle(a.botsNewRoomNames()); t != "" {
		return t
	}
	return i18n.T("bots.newRoom.namePlaceholder", "Room name")
}

// botsNewRoomNames is the picked bots' names, in the order picked.
func (a *App) botsNewRoomNames() []string {
	var names []string
	for _, b := range a.botsNewRoomPicked() {
		names = append(names, b.Name)
	}
	return names
}

// botsNewRoomBody is the POST /api/rooms body the form makes, and whether
// it can be created: one bot at least.
func (a *App) botsNewRoomBody() (map[string]any, bool) {
	nr := &a.bots.newRoom
	picked := a.botsNewRoomPicked()
	if len(picked) < botsNewRoomMin {
		return nil, false
	}
	ids := make([]string, len(picked))
	names := make([]string, len(picked))
	for i, b := range picked {
		ids[i], names[i] = b.ID, b.Name
	}
	title := strings.TrimSpace(nr.title)
	if title == "" {
		title = botsNewRoomAutoTitle(names)
	}
	return map[string]any{
		"title":        title,
		"memberBotIds": ids,
	}, true
}

// botsNewRoomCreate creates the room and opens its conversation, as
// Settings → Bots' form does (botsCreateRoom).
func (a *App) botsNewRoomCreate() {
	nr := &a.bots.newRoom
	client := a.client
	if client == nil || nr.busy {
		return
	}
	body, ok := a.botsNewRoomBody()
	if !ok {
		return
	}
	nr.busy, nr.err = true, ""
	go func() {
		room, err := client.CreateRoom(a.ctx, body)
		a.update(func() {
			nr.busy = false
			if err != nil {
				nr.err = d6ErrText(err)
				return
			}
			nr.open = false
			// The row shows at once, before the refresh lands.
			known := false
			for _, r := range a.bots.rooms {
				if r.ThreadID == room.ThreadID {
					known = true
					break
				}
			}
			if !known {
				a.bots.rooms = append(a.bots.rooms, *room)
			}
			if !a.sbBotsOpen("rooms") {
				a.sbBotsSetOpen("rooms", true)
			}
			a.fetchThreads()
			a.botsChanged()
			a.d6OpenThread(room.ThreadID)
		})
	}()
}

// sbBotsAddButton is a header's + (New room), there while the pointer is
// on the header (hov) or its popover is open, as Projects' Add Project is.
func (a *App) sbBotsAddButton(c *ui.Context, p *theme.Palette, key string, hov bool) {
	label := i18n.T("bots.sidebar.newRoom", "New room")
	b := sbHeadButton(c, p, "sb-bots-add-"+key, sbIPlus, label).Tooltip(label)
	if key == "bots" { // Manage ends that header
		b.MarginEnd(0)
	}
	nr := &a.bots.newRoom
	o := float32(0)
	if hov || (nr.open && nr.anchor == key) {
		o = 1
	}
	b.Opacity(fadeValue(b, sbHoverKey{}, o, 200*time.Millisecond))
	if b.Clicked() {
		if nr.open && nr.anchor == key {
			a.botsNewRoomClose()
		} else {
			a.botsNewRoomOpen(key, "")
		}
	}
}

// botsNewRoomPopover draws the popover under header (the "bots" or
// "rooms" one) while it is that one's.
func (a *App) botsNewRoomPopover(c *ui.Context, p *theme.Palette, header ui.Element, key string) {
	nr := &a.bots.newRoom
	if nr.anchor != key {
		return
	}
	open := nr.open
	shown := nr.pres.shown(open)
	if !shown {
		return
	}
	T := i18n.T
	_, valid := a.botsNewRoomBody()
	placeholder := a.botsNewRoomPlaceholder()
	submit := func() {
		if valid {
			a.botsNewRoomCreate()
		}
	}
	ui.PopoverBase(c.Key("sb-newroom-"+key), header, &shown, func(panel ui.Element) {
		panel.AttachTo(header, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(4, 0, 0, 0).MarginStart(4)
		nr.pres.menuPop(panel, open, 0, -4, 0, 0)
		popShadow(panel.Width(320).Radius(radiusXl).Background(p.Popover).Border(1, p.Border).Clip(), p)
		panel.Role(ui.RoleDialog).Label(T("bots.newRoom.title", "New room"))
		panel.Children(func() {
			ui.Column(c).FillWidth().Padding(12, 12, 10, 12).Gap(10).Children(func() {
				ui.Text(c, T("bots.newRoom.title", "New room")).FontSize(textSm).FontWeight(600).LineHeight(lhSm).TextColor(p.Foreground)

				in := artGInputSz(c.Key("nr-name"), p, &nr.title, placeholder, 30, textSm, lhSm).
					FillWidth().OnSubmit(submit)
				if open && (nr.pres.entering || nr.refocus) {
					in.Focus()
					nr.refocus = false
				}

				a.botsNewRoomList(c, p)

				if nr.err != "" {
					ui.Text(c, nr.err).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).MaxLines(3)
				}

				ui.Row(c).FillWidth().Justify(ui.End).Gap(6).Padding(2, 0, 0, 0).Children(func() {
					if d6SmButton(c.Key("nr-cancel"), p, btnGhost, T("common.cancel", "Cancel"), false).Clicked() {
						a.botsNewRoomClose()
					}
					label := T("bots.newRoom.create", "Create room")
					if d6SmButton(c.Key("nr-create"), p, btnPrimary, label, !valid || nr.busy).Clicked() {
						submit()
					}
				})
			})
		})
		if open {
			switch {
			case panel.OverlayShortcut(0, ui.KeyEscape), panel.PressedOutside():
				a.botsNewRoomClose()
			case panel.OverlayShortcut(0, ui.KeyEnter):
				submit()
			}
		}
	})
}

// botsNewRoomList is every enabled bot, a check on the picked ones.
func (a *App) botsNewRoomList(c *ui.Context, p *theme.Palette) {
	nr := &a.bots.newRoom
	picked := map[string]bool{}
	for _, id := range nr.members {
		picked[id] = true
	}
	ui.Scroll(c.Key("nr-bots")).FillWidth().MaxHeight(196).Children(func() {
		ui.Column(c).FillWidth().Gap(1).Children(func() {
			for i := range a.bots.bots {
				b := &a.bots.bots[i]
				if !b.Enabled {
					continue
				}
				id := b.ID
				on := picked[id]
				row := ui.ButtonBase(c.Key("nr-bot-"+id)).FillWidth().Height(28).Padding(0, 6).Gap(7).AlignItems(ui.Center).Radius(radiusMd).Label(b.Name)
				row.Role(ui.RoleCheckBox).Checked(on)
				if row.Hovered() {
					row.Background(sbHoverFill(p))
				}
				row.Transition(colorFade(hoverDuration))
				row.Children(func() {
					botAvatar(c.Key("av"), p, b.Avatar, b.Color, b.Slug, 18, false)
					ui.Text(c, b.Name).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Grow(1).MinWidth(0)
					box := ui.Box(c.Key("ck")).Size(14, 14).Shrink(0).Radius(4).Justify(ui.Center).AlignItems(ui.Center)
					if on {
						box.Background(p.Primary)
					} else {
						box.Border(1, p.Input)
					}
					box.Children(func() {
						if on {
							ui.Icon(c, luCheck).Size(10, 10).TextColor(p.PrimaryForeground)
						}
					})
				})
				if row.Clicked() {
					a.botsNewRoomToggle(id)
				}
			}
		})
	})
}
