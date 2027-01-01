package app

// SkillExtractionCard: a skill being extracted from the reply, from the
// skill_extraction_progress frames or the persisted metadata.extractedSkill.

import (
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var (
	msgIcWand2      = lucide(`<path d="m21.64 3.64-1.28-1.28a1.21 1.21 0 0 0-1.72 0L2.36 18.64a1.21 1.21 0 0 0 0 1.72l1.28 1.28a1.2 1.2 0 0 0 1.72 0L21.64 5.36a1.2 1.2 0 0 0 0-1.72"/><path d="m14 7 3 3"/><path d="M5 6v4"/><path d="M19 14v4"/><path d="M10 2v2"/><path d="M7 8H3"/><path d="M21 16h-4"/><path d="M11 3H9"/>`)
	msgIcSparkles   = lucide(`<path d="M9.937 15.5A2 2 0 0 0 8.5 14.063l-6.135-1.582a.5.5 0 0 1 0-.962L8.5 9.936A2 2 0 0 0 9.937 8.5l1.582-6.135a.5.5 0 0 1 .963 0L14.063 8.5A2 2 0 0 0 15.5 9.937l6.135 1.581a.5.5 0 0 1 0 .964L15.5 14.063a2 2 0 0 0-1.437 1.437l-1.582 6.135a.5.5 0 0 1-.963 0z"/><path d="M20 3v4"/><path d="M22 5h-4"/><path d="M4 17v2"/><path d="M5 18H3"/>`)
	msgIcArrowRight = lucide(`<path d="M5 12h14"/><path d="m12 5 7 7-7 7"/>`)
)

type msgExtractedSkill struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Action      string `json:"action"` // created | updated
	// A suggestion (skillExtraction.autoSave off): nothing saved yet; the
	// card's Create saves Content, Dismiss marks it Dismissed.
	Suggested bool   `json:"suggested"`
	Dismissed bool   `json:"dismissed"`
	Content   string `json:"content"`
}

// msgSkillProgress is SkillExtractionProgress.
type msgSkillProgress struct {
	ThreadID  string             `json:"threadId"`
	MessageID string             `json:"messageId"`
	Stage     string             `json:"stage"` // analyzing | extracting | saving | done | skipped
	Message   string             `json:"message"`
	Skill     *msgExtractedSkill `json:"extractedSkill"`
	dismissed bool
	preview   bool // the suggestion's SKILL.md is shown
	busy      bool // Create / Dismiss is on its way
}

func (a *App) msgSkillOnEvent(data json.RawMessage) {
	var d msgSkillProgress
	if json.Unmarshal(data, &d) != nil || d.MessageID == "" {
		return
	}
	s := a.msgTools()
	if old := s.skill[d.MessageID]; old != nil {
		d.dismissed = old.dismissed
	}
	s.skill[d.MessageID] = &d
}

// msgSkillExtraction is SkillExtractionCard: `mt-2 max-w-[min(85%,640px)]
// rounded-lg border px-3.5 py-3`.
func (a *App) msgSkillExtraction(c *ui.Context, p *theme.Palette, m *api.Message) {
	s := a.msgTools()
	pr := s.skill[m.ID]
	if pr == nil {
		var noModel bool
		if msgMeta(m, "skillExtractionNoToolModel", &noModel) && noModel {
			pr = &msgSkillProgress{MessageID: m.ID, Stage: "no_tool_model"}
			s.skill[m.ID] = pr
		}
	}
	if pr == nil {
		var sk msgExtractedSkill
		if !msgMeta(m, "extractedSkill", &sk) || sk.Name == "" || sk.Dismissed {
			return
		}
		stage := "done"
		if sk.Suggested {
			stage = "suggested"
		}
		pr = &msgSkillProgress{MessageID: m.ID, Stage: stage, Skill: &sk}
		s.skill[m.ID] = pr
		s.typedAt[m.ID] = time.Time{} // persisted: no typewriter
	}
	if pr.dismissed || pr.Stage == "skipped" {
		return
	}
	if pr.Stage == "no_tool_model" {
		a.msgSkillNoToolModel(c, p, pr)
		return
	}
	if pr.Stage == "suggested" && pr.Skill != nil {
		a.msgSkillSuggestion(c, p, m, pr)
		return
	}
	done := pr.Stage == "done" && pr.Skill != nil
	border, bg := p.Border.Alpha(.6), p.Muted.Alpha(.15)
	if done {
		border, bg = p.Border, p.Muted.Alpha(.3)
	}
	ui.Row(c).MaxWidth(640).AlignSelf(ui.Start).
		Radius(8.125).Border(1, border).Background(bg).Padding(9.75, 11.375).Gap(9.75).AlignItems(ui.Start).Children(func() {
		box := ui.Box(c).Size(22.75, 22.75).Radius(radiusMd).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
		if done {
			box.Background(p.Foreground).Children(func() { ui.Icon(c, msgIcCheck).Size(13, 13).TextColor(p.Background) })
		} else {
			box.Background(p.Muted).Children(func() { ui.Icon(c, msgIcWand2).Size(13, 13).TextColor(p.MutedForeground) })
		}
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(3.25).Children(func() {
			if !done {
				msg := pr.Message
				if msg == "" {
					msg = i18n.T("chat.skillExtraction."+pr.Stage, pr.Stage)
				}
				ui.Text(c, msg).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				w := float32(.3)
				switch pr.Stage {
				case "extracting":
					w = .75
				case "saving":
					w = .92
				}
				bar := ui.Box(c).Height(2).Radius(99).Background(p.Border.Alpha(.6)).Clip().Margin(3.25, 0, 0, 0)
				fill := bar.AnimateWith("w", w, 500*time.Millisecond, twDefault)
				bar.Children(func() { ui.Box(c).Height(2).WidthPercent(fill * 100).Background(p.Foreground.Alpha(.2)) })
				return
			}
			sk := pr.Skill
			mgLabelText(c, p, i18n.T("chat.skillExtraction.title", "Skill Extracted")).Unselectable()
			name := sk.Name
			if at, ok := s.typedAt[m.ID]; !ok {
				s.typedAt[m.ID] = time.Now()
				name = ""
			} else if !at.IsZero() {
				n := int(time.Since(at) / (35 * time.Millisecond))
				if n < utf8.RuneCountInString(name) {
					name = string([]rune(name)[:n])
					c.After(35 * time.Millisecond)
				}
			}
			ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, msgIcSparkles).Size(11.375, 11.375).TextColor(p.Foreground.Alpha(.7)).Shrink(0)
				ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).FontWeight(600).TextColor(p.Foreground).MaxLines(1).Shrink(1).MinWidth(0)
				badge := i18n.T("chat.skillExtraction.created", "New")
				if sk.Action == "updated" {
					badge = i18n.T("chat.skillExtraction.updated", "Updated")
				}
				ui.Text(c, badge).FontSize(10).LineHeight(1.4).FontWeight(500).TextColor(p.MutedForeground).
					Padding(0, 4.875).Radius(radiusSm).Background(p.Foreground.Alpha(.05)).Shrink(0)
			})
			if sk.Description != "" {
				ui.Text(c, sk.Description).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(2).Ellipsis("…")
			}
			b := ui.ButtonBase(c).Gap(3.25).AlignItems(ui.Center).AlignSelf(ui.Start).Margin(3.25, 0, 0, 0).
				Label(i18n.T("chat.skillExtraction.viewSkill", "View Skill"))
			fg := p.MutedForeground
			if b.Hovered() {
				fg = p.Foreground
			}
			if b.Clicked() {
				a.openSettingsTab("skills", "")
			}
			b.Children(func() {
				ui.Text(c, i18n.T("chat.skillExtraction.viewSkill", "View Skill")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg)
				ui.Icon(c, msgIcArrowRight).Size(9.75, 9.75).TextColor(fg)
			})
		})
		if done {
			if (ghostIcon{w: 19.5, radius: radiusSm, icon: 11.375, fg: p.MutedForeground, hoverBg: p.Muted}).build(c, p, msgIcX, i18n.T("common.dismiss", "Dismiss")).Clicked() {
				pr.dismissed = true
			}
		}
	})
}

// msgSkillSuggestion is the card of a skill extraction found but did not
// save (Discord: Lifesign — it used to create the skill unasked): its name
// and description, Create, the SKILL.md on Preview, and Dismiss.
func (a *App) msgSkillSuggestion(c *ui.Context, p *theme.Palette, m *api.Message, pr *msgSkillProgress) {
	sk := pr.Skill
	answer := func(accept bool) {
		cl := a.client
		if cl == nil || pr.busy {
			return
		}
		pr.busy = true
		id := m.ID
		card := map[string]any{"suggested": true, "name": sk.Name, "description": sk.Description, "content": sk.Content}
		go func() {
			err := cl.SkillSuggestion(a.ctx, id, accept, card)
			a.update(func() {
				pr.busy = false
				if err != nil {
					a.showError(err.Error())
					return
				}
				if !accept {
					pr.dismissed = true
				}
			})
		}()
	}
	ui.Row(c).MaxWidth(640).AlignSelf(ui.Start).
		Radius(8.125).Border(1, p.Border).Background(p.Muted.Alpha(.3)).Padding(9.75, 11.375).Gap(9.75).AlignItems(ui.Start).Children(func() {
		ui.Box(c).Size(22.75, 22.75).Radius(radiusMd).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Background(p.Muted).
			Children(func() { ui.Icon(c, msgIcWand2).Size(13, 13).TextColor(p.MutedForeground) })
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(3.25).Children(func() {
			mgLabelText(c, p, i18n.T("chat.skillExtraction.suggestedTitle", "Suggested Skill")).Unselectable()
			ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, msgIcSparkles).Size(11.375, 11.375).TextColor(p.Foreground.Alpha(.7)).Shrink(0)
				ui.Text(c, sk.Name).FontSize(textSm).LineHeight(lhSm).FontWeight(600).TextColor(p.Foreground).MaxLines(1).Shrink(1).MinWidth(0)
				if sk.Action == "updated" {
					ui.Text(c, i18n.T("chat.skillExtraction.updated", "Updated")).FontSize(10).LineHeight(1.4).FontWeight(500).TextColor(p.MutedForeground).
						Padding(0, 4.875).Radius(radiusSm).Background(p.Foreground.Alpha(.05)).Shrink(0)
				}
			})
			if sk.Description != "" {
				ui.Text(c, sk.Description).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(2).Ellipsis("…")
			}
			if pr.preview && sk.Content != "" {
				ui.Scroll(c.Key("skill-preview")).MaxHeight(220).Margin(3.25, 0, 0, 0).Radius(radiusSm).Background(p.Background).
					Border(1, p.Border.Alpha(.6)).Children(func() {
					ui.Text(c, sk.Content).Selectable().Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).Padding(6.5, 8.125)
				})
			}
			ui.Row(c).Gap(4.875).AlignItems(ui.Center).Margin(4.875, 0, 0, 0).Children(func() {
				create := i18n.T("chat.skillExtraction.create", "Create Skill")
				if sk.Action == "updated" {
					create = i18n.T("chat.skillExtraction.update", "Update Skill")
				}
				b := ui.ButtonBase(c.Key("create")).Padding(3.25, 9.75).Radius(radiusSm).Background(p.Foreground).Label(create)
				if pr.busy {
					b.Opacity(.6)
				}
				b.Children(func() {
					ui.Text(c, create).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Background).NoWrap()
				})
				if b.Clicked() {
					answer(true)
				}
				text := func(key, label string) bool {
					t := ui.ButtonBase(c.Key(key)).Padding(3.25, 6.5).Radius(radiusSm).Label(label)
					if t.Hovered() {
						t.Background(p.Muted)
					}
					t.Children(func() {
						ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground).NoWrap()
					})
					return t.Clicked()
				}
				if sk.Content != "" {
					lbl := i18n.T("chat.skillExtraction.preview", "Preview")
					if pr.preview {
						lbl = i18n.T("chat.skillExtraction.hidePreview", "Hide")
					}
					if text("preview", lbl) {
						pr.preview = !pr.preview
					}
				}
				if text("dismiss", i18n.T("common.dismiss", "Dismiss")) {
					answer(false)
				}
			})
		})
	})
}

// msgSkillNoToolModel: the skill analysis was due but there is no tool model
// to run it with; said on the reply, with the way to set one, instead of a
// silent skip (Discord: Taichi94).
func (a *App) msgSkillNoToolModel(c *ui.Context, p *theme.Palette, pr *msgSkillProgress) {
	ui.Row(c).MaxWidth(640).AlignSelf(ui.Start).
		Radius(8.125).Border(1, p.Border.Alpha(.6)).Background(p.Muted.Alpha(.15)).Padding(9.75, 11.375).Gap(9.75).AlignItems(ui.Start).Children(func() {
		ui.Box(c).Size(22.75, 22.75).Radius(radiusMd).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Background(p.Muted).
			Children(func() { ui.Icon(c, msgIcWand2).Size(13, 13).TextColor(p.MutedForeground) })
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(3.25).Children(func() {
			ui.Text(c, i18n.T("chat.skillExtraction.noToolModel", "No tool model is set, so this conversation wasn't checked for a reusable skill")).
				FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			label := i18n.T("chat.skillExtraction.setToolModel", "Set tool model")
			b := ui.ButtonBase(c).Gap(3.25).AlignItems(ui.Center).AlignSelf(ui.Start).Label(label)
			fg := p.MutedForeground
			if b.Hovered() {
				fg = p.Foreground
			}
			if b.Clicked() {
				a.showSettings("general", "settings-general-tool-model")
			}
			b.Children(func() {
				ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg)
				ui.Icon(c, msgIcArrowRight).Size(9.75, 9.75).TextColor(fg)
			})
		})
		if (ghostIcon{w: 19.5, radius: radiusSm, icon: 11.375, fg: p.MutedForeground, hoverBg: p.Muted}).build(c, p, msgIcX, i18n.T("common.dismiss", "Dismiss")).Clicked() {
			pr.dismissed = true
		}
	})
}
