package app

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// pjMsgRefsState is MessageReferencesDialog's state.
type pjMsgRefsState struct {
	open      bool
	pres      presence
	uri       string
	threadID  string
	backlinks []api.PjBacklink
	related   []api.PjRelated
	gotBack   bool
	gotRel    bool
	seq       int
}

// pjLinkState is ReferenceLinkDialog's state.
type pjLinkState struct {
	open      bool
	pres      presence
	fromURI   string
	fromTitle string
	threadID  string
	onLinked  func(string)
	query     string
	asked     string // the query the results answer
	results   []api.CmpRefCandidate
	loading   bool
	seq       int
	changed   time.Time
	active    int
	busyURI   string
	focused   bool
}

// pjOpenMessageRefs opens "References to this message" for a message URI.
func (a *App) pjOpenMessageRefs(uri, threadID string) {
	st := &a.pj().msgRefs
	st.seq++
	*st = pjMsgRefsState{open: true, pres: st.pres, uri: uri, threadID: threadID, seq: st.seq}
	if a.client == nil {
		return
	}
	cl, seq := a.client, st.seq
	go func() {
		b, err := cl.PjBacklinks(a.ctx, uri, 50)
		a.update(func() {
			if st.seq == seq && err == nil {
				st.backlinks, st.gotBack = b, true
			}
		})
	}()
	go func() {
		r, err := cl.PjRelatedRefs(a.ctx, uri)
		a.update(func() {
			if st.seq == seq && err == nil {
				st.related, st.gotRel = r, true
			}
		})
	}()
}

// pjOpenRefLink opens "Link from “title” to…"; onLinked is optional.
func (a *App) pjOpenRefLink(fromURI, fromTitle, threadID string, onLinked func(string)) {
	st := &a.pj().link
	*st = pjLinkState{open: true, pres: st.pres, fromURI: fromURI, fromTitle: fromTitle, threadID: threadID, onLinked: onLinked, asked: "\x00", seq: st.seq}
}

// pjSectionLabel is a section's head.
func pjSectionLabel(c *ui.Context, p *theme.Palette, s string) {
	mgLabelText(c, p, s).Padding(3.25, 6.5)
}

func (a *App) pjMsgRefsDialog(c *ui.Context, p *theme.Palette) {
	st := &a.pj().msgRefs
	T := i18n.T
	close := func() { st.open = false }
	go_ := func(uri string) {
		st.open = false
		a.pjOpenReference(uri, st.threadID)
	}
	pjDialog(c, p, "pj-msg-refs", &st.pres, st.open, close, pjDlgOpts{w: 480, top: -1}, func() {
		pjDlgTitleIcon(c, p, pjiLink2, T("references.messageRefs.title", "References to this message"), 19.5, 19.5, 6.5, 19.5)
		ui.Scroll(c.Key("body")).MaxHeight(400).FillWidth().Children(func() {
			ui.Column(c).Padding(0, 13, 13, 13).Children(func() {
				if st.gotBack && st.gotRel && len(st.backlinks) == 0 && len(st.related) == 0 {
					ui.Text(c, T("references.messageRefs.empty", "Nothing references this message yet")).Padding(26, 0).FillWidth().TextAlign(ui.Center).
						FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				}
				if len(st.related) > 0 {
					ui.Column(c.Key("rel")).Margin(0, 0, 6.5, 0).Children(func() {
						pjSectionLabel(c, p, T("references.chip.related", "Related"))
						for _, r := range st.related {
							b := ui.ButtonBase(c.Key(r.URI+r.Source)).AlignItems(ui.Center).Gap(6.5).Padding(4.875, 6.5).Radius(radiusSm).Label(r.Title)
							if b.Hovered() {
								b.Background(p.Muted)
							}
							b.Children(func() {
								ar := ui.Icon(c, pjiArrowRight).Size(10.5, 10.5).TextColor(p.MutedForeground).Shrink(0)
								if r.Direction != "out" {
									ar.Rotate(180)
								}
								ui.Icon(c, cmpRefIcon(r.Kind)).Size(11.375, 11.375).TextColor(p.MutedForeground).Shrink(0)
								t := ui.Text(c, r.Title).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
								if !r.Exists {
									t.Strikethrough().Opacity(0.6)
								}
								ui.Text(c, cvCrewMode(r.Source)).FontSize(mgTextLabel).LineHeight(1.43).TextColor(p.MutedForeground.Alpha(0.8)).Shrink(0)
							})
							if b.Clicked() {
								go_(r.URI)
							}
						}
					})
				}
				if len(st.backlinks) > 0 {
					ui.Column(c.Key("back")).Children(func() {
						pjSectionLabel(c, p, T("references.messageRefs.mentionedBy", "Mentioned by"))
						for _, bl := range st.backlinks {
							b := ui.ButtonBase(c.Key(bl.FromURI)).AlignItems(ui.Start).Gap(6.5).Padding(4.875, 6.5).Radius(radiusSm).Label(bl.ThreadTitle)
							if b.Hovered() {
								b.Background(p.Muted)
							}
							b.Children(func() {
								ui.Icon(c, pjiMessageSquareText).Size(11.375, 11.375).TextColor(p.MutedForeground).Shrink(0).Margin(1.625, 0, 0, 0)
								ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
									title := bl.ThreadTitle
									if title == "" {
										title = bl.ThreadID
									}
									spans := []ui.Span{{Text: title, Weight: 500}}
									if st.threadID != "" && bl.ThreadID == st.threadID {
										spans = append(spans, ui.Span{Text: " · " + T("references.chip.thisThread", "this thread"), Weight: 400, Color: p.MutedForeground})
									}
									ui.RichText(c, spans...).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
									ui.Text(c, bl.Excerpt).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
								})
							})
							if b.Clicked() {
								go_(bl.FromURI)
							}
						}
					})
				}
			})
		})
	})
}

// pjLinkKind is parsePickerQuery's "kind:" prefix.
func pjLinkKind(q string) (kind, bare string) {
	if k, rest, ok := strings.Cut(q, ":"); ok && !strings.ContainsAny(k, " \t") {
		if _, known := cmpRefKindIcons[strings.ToLower(k)]; known {
			return strings.ToLower(k), strings.TrimSpace(rest)
		}
	}
	return "", q
}

func (a *App) pjLinkDialog(c *ui.Context, p *theme.Palette) {
	st := &a.pj().link
	T := i18n.T
	close := func() { st.open = false }
	now := c.Now()
	if st.open && st.query != st.asked && a.client != nil {
		// useDebounced(query, 150).
		if wait := 150*time.Millisecond - now.Sub(st.changed); wait > 0 && st.asked != "\x00" {
			c.After(wait)
		} else {
			q := st.query
			st.asked = q
			st.seq++
			seq := st.seq
			st.loading = true
			kind, bare := pjLinkKind(q)
			ws := ""
			if strings.HasPrefix(st.fromURI, "alma://file/") {
				ws, _, _ = strings.Cut(strings.TrimPrefix(st.fromURI, "alma://file/"), "/")
			}
			per := 5
			if kind != "" {
				per = 30
			}
			cl, th := a.client, st.threadID
			go func() {
				res, err := cl.CmpRefSearch(a.ctx, bare, kind, th, ws, per, false)
				a.update(func() {
					if st.seq != seq {
						return
					}
					st.loading = false
					if err == nil {
						st.results = res
					}
				})
			}()
		}
	}
	var results []api.CmpRefCandidate
	for _, r := range st.results {
		if r.URI != st.fromURI {
			results = append(results, r)
		}
	}
	if st.active > len(results)-1 {
		st.active = max(0, len(results)-1)
	}
	pick := func(r api.CmpRefCandidate) {
		if st.busyURI != "" || a.client == nil {
			return
		}
		st.busyURI = r.URI
		cl, from := a.client, st.fromURI
		go func() {
			err := cl.C2LinkRefs(a.ctx, from, r.URI, r.Title) // label: the candidate's title
			a.update(func() {
				st.busyURI = ""
				if err != nil {
					a.showError(pjErr(err))
					return
				}
				a.showSuccess(T("references.link.linked", "Linked to {{title}}", "title", r.Title), "")
				if st.onLinked != nil {
					st.onLinked(r.URI)
				}
				st.open = false
			})
		}()
	}
	pjDialog(c, p, "pj-ref-link", &st.pres, st.open, close, pjDlgOpts{w: 480, top: -1}, func() {
		pjDlgTitleIcon(c, p, nil, T("references.link.title", "Link from “{{title}}” to…", "title", st.fromTitle), 19.5, 19.5, 6.5, 19.5)
		ui.Box(c).Padding(0, 19.5, 6.5, 19.5).Children(func() {
			prev := st.query
			in := g3Input(c.Key("q"), p, &st.query, T("references.link.searchPlaceholder", "Search objects to link…")).FillWidth()
			if st.query != prev {
				st.changed = now
			}
			if !st.focused && st.open {
				in.Focus()
				st.focused = true
			}
			in.OnTextKey(func(k ui.TextKey) bool {
				switch k.Key {
				case ui.KeyDown:
					st.active = min(st.active+1, len(results)-1)
				case ui.KeyUp:
					st.active = max(st.active-1, 0)
				case ui.KeyEnter:
					if k.Composing() { // IME: Enter commits the composition
						return false
					}
					if st.active < len(results) && st.busyURI == "" {
						pick(results[st.active])
					}
				default:
					return false
				}
				return true
			})
		})
		ui.Scroll(c.Key("list")).MaxHeight(320).FillWidth().Children(func() {
			ui.Column(c).Padding(0, 6.5, 9.75, 6.5).Children(func() {
				if len(results) == 0 {
					msg := T("references.picker.empty", "No matches — try another word or a kind: prefix")
					if st.loading {
						msg = T("references.picker.searching", "Searching…")
					}
					ui.Text(c, msg).Padding(19.5, 0).FillWidth().TextAlign(ui.Center).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
					return
				}
				for i, r := range results {
					b := ui.ButtonBase(c.Key(r.URI)).AlignItems(ui.Center).Gap(6.5).Padding(6.5, 9.75).Radius(radiusSm).Label(r.Title).
						Disabled(st.busyURI != "")
					if st.busyURI == r.URI || (st.busyURI == "" && i == st.active) {
						b.Background(p.Muted)
					}
					if b.Hovered() && st.active != i {
						st.active = i
					}
					b.Transition(colorFade(hoverDuration))
					b.Children(func() {
						ui.Icon(c, cmpRefIcon(r.Kind)).Size(11.375, 11.375).TextColor(p.MutedForeground).Shrink(0)
						ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
							ui.Text(c, r.Title).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
							if r.Subtitle != "" {
								ui.Text(c, r.Subtitle).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
							}
						})
						if st.busyURI == r.URI {
							pjSpinner(c, 9.75, p.MutedForeground)
						} else {
							ui.Text(c, T("references.kinds."+r.Kind, cvCrewMode(r.Kind))).FontSize(mgTextLabel).LineHeight(1.43).
								TextColor(p.MutedForeground.Alpha(0.8)).Shrink(0)
						}
					})
					if b.Clicked() {
						pick(r)
					}
				}
			})
		})
	})
}
