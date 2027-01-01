package app

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	mi18n "github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// e1MentionShown is MentionThreadView's SHOWN: the tail a thread shows.
const e1MentionShown = 40

// e1MentionReminder is SYSTEM_REMINDER_RE.
var e1MentionReminder = lazyre.New(`(?s)<system-reminder>.*?</system-reminder>`)

// e1MentionThreads is the ['mention-thread', id] SWR, per App.
type e1MentionThreads struct {
	byID map[string]*e1MentionThread
	md   markdown.Options
	th   markdown.Theme
	dark bool
	mdOK bool
	x2gn int // x2_codetheme.go: a base46 change rebuilds
}

type e1MentionThread struct {
	thread  *api.ThreadWithMessages
	loading bool
	at      time.Time // the last fetch (dedupingInterval 5s)
}

var e1MentionStores = map[*App]*e1MentionThreads{}

func (a *App) e1MentionS() *e1MentionThreads {
	s := e1MentionStores[a]
	if s == nil {
		s = &e1MentionThreads{byID: map[string]*e1MentionThread{}}
		e1MentionStores[a] = s
	}
	return s
}

// e1MentionLoad fetches the thread once per mount (revalidateOnFocus off,
// a 5s dedupe).
func (a *App) e1MentionLoad(id string) *e1MentionThread {
	s := a.e1MentionS()
	t := s.byID[id]
	if t == nil {
		t = &e1MentionThread{}
		s.byID[id] = t
	}
	if t.loading || a.client == nil || (!t.at.IsZero() && time.Since(t.at) < 5*time.Second) || t.thread != nil {
		return t
	}
	t.loading, t.at = true, time.Now()
	cl, ctx := a.client, a.ctx
	go func() {
		th, err := cl.Thread(ctx, id)
		a.update(func() {
			t.loading = false
			if err == nil {
				t.thread = th
			}
		})
	}()
	return t
}

// e1MentionActions stands where the inspector draws its surface actions:
// a thread gets MentionThreadView (facts, workspace, the actions, then
// the conversation); every other kind its SurfaceActionRow.
func (a *App) e1MentionActions(c *ui.Context, p *theme.Palette, s *artState, r *api.ArtResolvedRef) {
	if r.Kind != "thread" {
		a.artMentionSurfaceActions(c, p, s, r)
		return
	}
	var pl struct {
		Model         string   `json:"model"`
		MessageCount  *float64 `json:"messageCount"`
		UpdatedAt     string   `json:"updatedAt"`
		WorkspacePath string   `json:"workspacePath"`
	}
	_ = json.Unmarshal(r.Payload, &pl)
	loc := fxAppLocale()
	var facts []string
	if pl.Model != "" {
		facts = append(facts, pl.Model[strings.LastIndex(pl.Model, ":")+1:])
	}
	if pl.MessageCount != nil {
		n := int(*pl.MessageCount)
		facts = append(facts, i18n.T("mentions.thread.messages", "{{count}} messages", "count", strconv.Itoa(n)))
	}
	if t, ok := e1MentionTime(pl.UpdatedAt); ok {
		facts = append(facts, mi18n.FormatDate(loc, t, mi18n.DateOptions{Skeleton: "MMMd"}))
	}
	t := a.e1MentionLoad(r.ID)
	st := a.e1MentionS()
	a.applyMarkdownTheme(p)
	if !st.mdOK || st.dark != p.Dark || st.x2gn != a.x2ThemeGen(p) || st.th.CodeFont != a.md.Theme.CodeFont {
		st.x2gn = a.x2ThemeGen(p)
		st.th = *a.md.Theme
		st.th.FontSize = textSm
		fb1StreamdownMd(&st.th, p) // fb1_markdown.go
		st.md.Theme = &st.th
		st.md.CodeBlock, st.md.Code, st.md.OnLink, st.md.LoadImage = a.md.CodeBlock, a.md.Code, a.md.OnLink, a.md.LoadImage
		st.md.OnLinkClick, st.md.CodeClick = a.md.OnLinkClick, a.md.CodeClick
		st.md.Math, st.md.InlineMath = a.md.Math, a.md.InlineMath
		a.w1MentionTxBlock(p, &st.md) // w1_selection.go: translations read in place
		st.mdOK, st.dark = true, p.Dark
	}
	ui.Column(c.Key("e1-mt")).FillWidth().Gap(9.75).Children(func() {
		if len(facts) > 0 || pl.WorkspacePath != "" {
			ui.Column(c.Key("facts")).FillWidth().Children(func() {
				if len(facts) > 0 {
					ui.Text(c, strings.Join(facts, " · ")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).FillWidth()
				}
				if pl.WorkspacePath != "" {
					ui.Text(c, pl.WorkspacePath).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
						SingleLine().FillWidth().MinWidth(0).Tooltip(pl.WorkspacePath)
				}
			})
		}
		a.artMentionSurfaceActions(c, p, s, r)
		if t.loading && t.thread == nil {
			ui.Row(c.Key("ld")).Gap(6.5).AlignItems(ui.Center).Children(func() {
				ic := ui.Icon(c, artXILoader2).Size(9.75, 9.75).TextColor(p.MutedForeground)
				ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
				ui.Text(c, i18n.T("common.loading", "Loading…")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			})
		}
		if t.thread == nil {
			return
		}
		rows, hidden := e1MentionTurns(t.thread.Messages)
		ui.Column(c.Key("turns")).FillWidth().Gap(13).BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.6)).Padding(9.75, 0, 0, 0).Children(func() {
			if hidden > 0 {
				ui.Text(c, i18n.T("mentions.thread.earlier", "{{count}} earlier messages not shown", "count", strconv.Itoa(hidden))).
					FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			}
			lastDay := ""
			for _, row := range rows {
				m := row.m
				author := i18n.T("mentions.thread.assistant", "Alma")
				if m.Role() == "user" {
					author = i18n.T("mentions.thread.you", "You")
					var ta struct {
						Name string `json:"name"`
					}
					if m.Metadata.Get("teamAuthor", &ta) && ta.Name != "" {
						author = ta.Name
					}
				}
				at, valid := e1MentionTime(m.CreatedAt)
				day := ""
				if valid {
					day = mi18n.FormatDate(loc, at.Local(), mi18n.DateOptions{Skeleton: "MMMd"})
				}
				newDay := day != "" && day != lastDay
				lastDay = day
				ui.Column(c.Key("m-" + m.ID)).FillWidth().Children(func() {
					if newDay {
						ui.Text(c, day).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(0, 0, 9.75, 0)
					}
					ui.Row(c.Key("by")).Gap(6.5).AlignItems(ui.Baseline).Children(func() {
						ui.Text(c, author).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Foreground)
						if valid {
							tm := mi18n.FormatDate(loc, at.Local(), mi18n.DateOptions{Skeleton: "jmm"})
							tm = fxOneDigitHour.ReplaceAllString(tm, "${1}0${2}${3}")
							ui.Text(c, tm).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
						}
					})
					ui.Column(c.Key("md")).FillWidth().MinWidth(0).Children(func() {
						defer a.x1TxOwn(m.ID)()                                                // x1_translate.go
						a.w5SelSource(markdown.View(c.Key("v"), row.text, &st.md), r.ID, m.ID) // w5_select.go: data-selection-message-id
					})
				})
			}
		})
	})
}

type e1MentionRow struct {
	m    *api.Message
	text string
}

// e1MentionTurns is MentionThreadView's turns: the visible words of each
// top-level message, failure notices left out, the last SHOWN kept.
func e1MentionTurns(msgs []api.Message) ([]e1MentionRow, int) {
	var rows []e1MentionRow
	for i := range msgs {
		m := &msgs[i]
		if m.ParentToolCallID != nil || strings.HasPrefix(m.Message.ID, "genfail-") || strings.HasPrefix(m.ID, "genfail-") || recoveryInjected(m) {
			continue
		}
		var parts []string
		for _, pt := range m.Message.Parts {
			if pt.Type != "text" {
				continue
			}
			if t := strings.TrimSpace(srcStripInline(e1MentionReminder.ReplaceAllString(pt.Text, ""))); t != "" {
				parts = append(parts, t)
			}
		}
		if t := strings.Join(parts, "\n\n"); t != "" {
			rows = append(rows, e1MentionRow{m: m, text: t})
		}
	}
	hidden := max(0, len(rows)-e1MentionShown)
	return rows[hidden:], hidden
}

func e1MentionTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	for _, l := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(l, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// e1MentionSurface is useSurfaceAction for the dock's own surfaces: files
// goes through the reference router (openReference) with the resolved
// object; browser appends a NEW tab with the URL to the workspace's strip,
// makes it active and opens the dock on Browser. The rest stay with
// artMentionRunSurface.
func (a *App) e1MentionSurface(s *artState, act api.ArtRefSurfaceAction, r *api.ArtResolvedRef) {
	switch act.Surface {
	case "files":
		if r == nil {
			a.artSetTab(artTabFiles)
			return
		}
		if r.Kind == "file" && a.srcOpenFile(r.Payload) {
			return
		}
		if fp, _ := act.Params["filePath"].(string); fp != "" {
			if ws, _ := act.Params["workspaceId"].(string); ws == "" || ws == s.wsID {
				a.artOpenChatFile(fp)
				return
			}
		}
		a.pjOpenReference(r.URI, a.current)
	case "browser":
		u, _ := act.Params["url"].(string)
		if u == "" {
			return
		}
		w := a.bpWorkspace(s.wsID)
		t := a.bpBlank("")
		t.url = u
		w.tabs = append(w.tabs, t)
		w.active = t.id
		s.brw.url, s.brw.address = u, u
		a.artOpen(artTabPreview)
		a.bpEnsureView(w, t)
	default:
		a.artMentionRunSurface(s, act)
	}
}
