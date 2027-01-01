package app

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Settings → Bots → a bot's Memory: its own MEMORY.md (edited in place),
// its daily notes (memory/YYYY-MM-DD.md, opened read-only) and the people
// it keeps profiles of, never mixed with another bot's or the default
// agent's — and a search over that memory only.

// botMemState is the selected bot's memory as the editor shows it.
type botMemState struct {
	botID                  string
	asked, loaded, loading bool
	err                    string
	data                   api.BotMemory
	draft                  string // MEMORY.md as edited; data.Memory is the saved text
	saving                 bool
	allNotes               bool

	q, searched string // the search field, and the query its results are for
	searching   bool
	hits        []api.BotMemoryHit
	searchErr   string

	note        g4Dlg // a daily note, read-only
	noteDate    string
	noteText    string
	noteLoading bool
}

// botMemNotesShown is how many daily notes show before Show all.
const botMemNotesShown = 5

// botsMemory is the selected bot's memory state, fresh when another bot
// is picked; it loads the first time.
func (a *App) botsMemory(st *botsSettingsState, bot *api.BotProfile) *botMemState {
	if st.mem == nil || st.mem.botID != bot.ID {
		st.mem = &botMemState{botID: bot.ID}
	}
	m := st.mem
	if !m.asked && a.client != nil {
		m.asked = true
		a.botMemLoad(m)
	}
	return m
}

func (a *App) botMemLoad(m *botMemState) {
	if m.loading || a.client == nil {
		return
	}
	m.loading, m.err = true, ""
	client, ctx, id := a.client, a.ctx, m.botID
	go func() {
		data, err := client.BotMemory(ctx, id)
		a.update(func() {
			m.loading = false
			if err != nil {
				m.err = d6ErrText(err)
				return
			}
			m.err, m.loaded = "", true
			// An edit in progress stays; an untouched draft follows the file.
			if m.draft == m.data.Memory {
				m.draft = data.Memory
			}
			m.data = *data
		})
	}()
}

func (a *App) botMemSave(m *botMemState) {
	if m.saving || a.client == nil {
		return
	}
	m.saving = true
	client, ctx, id, content := a.client, a.ctx, m.botID, m.draft
	go func() {
		data, err := client.PutBotMemory(ctx, id, content)
		a.update(func() {
			m.saving = false
			if err != nil {
				a.showToast(d6ErrText(err))
				return
			}
			m.data = *data
			m.draft = data.Memory
			a.showToast(i18n.T("settings.bots.memory.saved", "Saved MEMORY.md"))
		})
	}()
}

func (a *App) botMemSearch(m *botMemState) {
	q := strings.TrimSpace(m.q)
	if q == "" {
		m.searched, m.hits, m.searchErr = "", nil, ""
		return
	}
	if a.client == nil {
		return
	}
	m.searching, m.searched = true, q
	client, ctx, id := a.client, a.ctx, m.botID
	go func() {
		hits, err := client.BotMemorySearch(ctx, id, q, 20)
		a.update(func() {
			if m.searched != q {
				return // a newer search
			}
			m.searching = false
			m.searchErr = ""
			if err != nil {
				m.searchErr = d6ErrText(err)
			}
			m.hits = hits
		})
	}()
}

func (a *App) botMemOpenNote(m *botMemState, date string) {
	m.noteDate, m.noteText, m.noteLoading = date, "", true
	m.note.open = true
	if a.client == nil {
		return
	}
	client, ctx, id := a.client, a.ctx, m.botID
	go func() {
		text, err := client.BotMemoryNote(ctx, id, date)
		a.update(func() {
			if m.noteDate != date {
				return
			}
			m.noteLoading = false
			if err != nil {
				text = d6ErrText(err)
			}
			m.noteText = text
		})
	}()
}

// botMemSize is a note's size: "820 B", "1.2 KB".
func botMemSize(n int64) string { return w1FormatBytes(n) }

// botMemHitWhere names where a search hit is: "MEMORY.md:12", or
// "Memory · 83%" for a stored memory.
func botMemHitWhere(h api.BotMemoryHit) string {
	if h.Source == "memory" {
		s := i18n.T("settings.bots.memory.title", "Memory")
		if h.Score > 0 {
			s += " · " + strconv.Itoa(int(h.Score*100+.5)) + "%"
		}
		return s
	}
	where := filepath.Base(h.Path)
	if h.Path == "" {
		where = ""
	}
	if h.Line > 0 {
		where += ":" + strconv.Itoa(h.Line)
	}
	return where
}

// botMemHitText is a hit's text on one line.
func botMemHitText(h api.BotMemoryHit) string {
	s := h.Text
	if h.Source == "memory" || s == "" {
		s = h.Content
	}
	return strings.Join(strings.Fields(s), " ")
}

// botsMemorySection is the bot's own memory: MEMORY.md, its daily notes and
// the people it keeps a profile of.
func (a *App) botsMemorySection(c *ui.Context, p *theme.Palette, st *botsSettingsState, bot *api.BotProfile) {
	T := i18n.T
	m := a.botsMemory(st, bot)
	title := T("settings.bots.memory.title", "Memory")
	sGroupNote(c, p, title, "MEMORY.md", func() {
		if !m.loaded {
			// Not read is not empty: a Save would replace what is there.
			if m.err == "" || m.loading {
				sLoadingRow(c, p)
				return
			}
			sRowOf(c.Key("err"), p, sRowSpec{title: title, alert: m.err, control: func() {
				if sButton(c.Key("retry"), p, btnOutline, T("common.retry", "Retry"), false).Clicked() {
					a.botMemLoad(m)
				}
			}})
			return
		}
		a.botsMemoryText(c.Key("text"), p, m)
		if len(m.data.Notes)+len(m.data.People) > 0 || strings.TrimSpace(m.data.Memory) != "" {
			a.botsMemorySearch(c.Key("search"), p, m)
		}
		a.botsMemoryNotes(c, p, m)
		if len(m.data.People) > 0 {
			sAreaRow(c.Key("people"), p, T("settings.bots.memory.people", "People"), "", func() {
				ui.Row(c).Gap(sgStep6).Wrap().Children(func() {
					for _, pr := range m.data.People {
						ui.Row(c.Key("mem-person-"+pr.Name)).Height(sgChipH).Padding(0, sgStep8).AlignItems(ui.Center).
							Radius(mgBadgeRadius).Background(p.Muted).Tooltip(pr.Path).Children(func() {
							ui.Text(c, pr.Name).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).MaxLines(1)
						})
					}
				})
			})
		}
	})
}

// botsMemoryHits lists a search's results under the field.
func (a *App) botsMemoryHits(c *ui.Context, p *theme.Palette, m *botMemState) {
	T := i18n.T
	ui.Column(c.Key("mem-hits")).Gap(sgStep6).Children(func() {
		switch {
		case m.searching:
			sgSpinner(c, p, 13)
			return
		case m.searchErr != "":
			ui.Text(c, m.searchErr).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
			return
		case len(m.hits) == 0:
			ui.Text(c, T("settings.bots.memory.noResults", "Nothing found.")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			return
		}
		for i, h := range m.hits {
			ui.Row(c.Key("hit-" + strconv.Itoa(i))).Gap(sgInlineX).AlignItems(ui.Start).Children(func() {
				ui.Text(c, botMemHitWhere(h)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0).Width(110).MaxLines(1).Ellipsis("…")
				ui.Text(c, botMemHitText(h)).Selectable().FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).
					Grow(1).Shrink(1).MinWidth(0).MaxLines(2).Ellipsis("…")
			})
		}
	})
}

// botsMemoryNoteDialog shows a daily note, read-only.
func (a *App) botsMemoryNoteDialog(c *ui.Context, p *theme.Palette, m *botMemState) {
	T := i18n.T
	m.note.w, m.note.maxH = 560, .8
	a.g4Modal(c, p, "bot-mem-note", &m.note, true, func(panel ui.Element) {
		g4AlertHeader(c, p, m.noteDate, nil)
		ui.Scroll(c.Key("mem-note-body")).AlignSelf(ui.Stretch).Shrink(1).MinHeight(0).Children(func() {
			if m.noteLoading {
				sgSpinner(c, p, 13)
				return
			}
			ui.Text(c, m.noteText).Selectable().FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).FillWidth()
		})
		g4AlertFooter(c, func() {
			if g4Btn(c.Key("mem-note-close"), p, g4B{v: g4Outline, px: 13, label: T("common.close", "Close")}).Clicked() {
				m.note.open = false
			}
		})
	})
}

// botsMemoryText is MEMORY.md, with its Save once it differs.
func (a *App) botsMemoryText(c *ui.Context, p *theme.Palette, m *botMemState) {
	T := i18n.T
	sBlock(c, p, func() {
		ui.Column(c).Gap(sgFieldY).Children(func() {
			if m.err != "" {
				ui.Text(c, m.err).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
			}
			botsArea(c.Key("mem-md"), p, &m.draft, T("settings.bots.memory.placeholder", "What this bot should always remember…")).Label("MEMORY.md")
			if m.draft == m.data.Memory {
				return
			}
			ui.Row(c).Justify(ui.End).Children(func() {
				if sButton(c.Key("mem-save"), p, btnPrimary, T("settings.bots.memory.save", "Save MEMORY.md"), m.saving).Clicked() {
					a.botMemSave(m)
				}
			})
		})
	})
}

// botsMemorySearch looks through this bot's memory only.
func (a *App) botsMemorySearch(c *ui.Context, p *theme.Palette, m *botMemState) {
	T := i18n.T
	sBlock(c, p, func() {
		ui.Column(c).Gap(sgFieldY).Children(func() {
			in := g3ShellInput(c.Key("mem-q"), p, &m.q, T("settings.bots.memory.searchPlaceholder", "Search this bot's memory")).FillWidth()
			if in.Submitted() {
				a.botMemSearch(m)
			}
			if strings.TrimSpace(m.q) == "" && m.searched != "" {
				m.searched, m.hits, m.searchErr = "", nil, ""
			}
			if m.searched != "" {
				a.botsMemoryHits(c, p, m)
			}
		})
	})
}

// botsMemoryNotes is the daily notes, newest first; a click reads one.
func (a *App) botsMemoryNotes(c *ui.Context, p *theme.Palette, m *botMemState) {
	T := i18n.T
	notes := m.data.Notes
	if len(notes) == 0 {
		sRow(c.Key("notes"), p, T("settings.bots.memory.notes", "Daily notes"), "", func() {
			sValue(c, p, T("settings.bots.memory.noNotes", "None yet"))
		})
		return
	}
	sAreaRow(c.Key("notes"), p, T("settings.bots.memory.notes", "Daily notes"), "", func() {
		shown := notes
		if !m.allNotes && len(shown) > botMemNotesShown {
			shown = shown[:botMemNotesShown]
		}
		ui.Column(c).Margin(0, -sgStep8).Children(func() {
			for _, n := range shown {
				it := ui.ButtonBase(c.Key("mem-note-"+n.Date)).FillWidth().Padding(sgStep4, sgStep8).Radius(radiusMd).AlignItems(ui.Center).
					Justify(ui.SpaceBetween).Gap(sgInlineX).Label(n.Date)
				if it.Hovered() {
					it.Background(rowHover(p))
				}
				it.Transition(colorFade(hoverDuration))
				it.Children(func() {
					ui.Text(c, n.Date).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
					ui.Text(c, botMemSize(n.Size)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				})
				if it.Clicked() {
					a.botMemOpenNote(m, n.Date)
				}
			}
		})
		if len(shown) < len(notes) {
			ui.Row(c).Children(func() {
				if sButton(c.Key("mem-notes-all"), p, btnGhost, T("settings.bots.memory.showAll", "Show all ({{count}})", "count", len(notes)), false).Clicked() {
					m.allNotes = true
				}
			})
		}
	})
}
