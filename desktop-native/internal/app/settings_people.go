package app

import (
	"encoding/base64"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The People page: a search, then one group with a row per person, whose
// form opens under it. A new person's form is the group's first row.

func init() { settingsPages["people"] = (*App).settingsPeople }

type peopleEdit struct {
	name, content                        string
	tg, discordID, discordUser, fs, user string
	orig                                 api.PersonFrontmatter // kept keys (team_member_id)
}

type peopleState struct {
	loaded   bool
	loading  bool
	people   []api.PersonProfile
	search   string
	editing  *peopleEdit
	isNew    bool
	delName  string
	del      g5Alert
	avatars  map[string]ui.ImageSource
	avFetch  map[string]bool
	avFailed map[string]bool
}

func (a *App) peopleFetch(st *peopleState) {
	if st.loading {
		return
	}
	st.loading = true
	go func() {
		list, err := a.client.People(a.ctx)
		a.update(func() {
			st.loading, st.loaded = false, true
			if err == nil {
				st.people = list
				// ?t=Date.now(): avatars are fetched again after each load.
				st.avatars, st.avFetch, st.avFailed = nil, nil, nil
			}
		})
	}()
}

func (a *App) settingsPeople(c *ui.Context, p *theme.Palette) {
	st := pageState[peopleState](&a.sw, "people")
	T := i18n.T
	if !st.loaded && !st.loading {
		a.peopleFetch(st)
	}
	var shown []api.PersonProfile
	q := strings.ToLower(strings.TrimSpace(st.search))
	for _, pp := range st.people {
		if strings.Contains(strings.ToLower(pp.Name), q) {
			shown = append(shown, pp)
		}
	}
	count := ""
	if len(st.people) > 0 {
		count = strconv.Itoa(len(st.people))
	}

	sgStack(c, func() {
		if len(st.people) > 0 {
			sgToolbar(c, func() {
				sSearchField(c.Key("people-search"), p, &st.search, T("settings.people.searchPlaceholder", "Search people"))
			})
		}
		sGroupActs(c, p, T("settings.people.title", "People"), count, func() {
			if sActText(c.Key("add"), p, btnGhost, siPeoplePlus, T("settings.people.addPerson", "Add person"), false) {
				st.editing, st.isNew = &peopleEdit{}, true
			}
		}, func() {
			if st.isNew && st.editing != nil {
				sBlock(c.Key("people-new"), p, func() { a.peopleForm(c, p, st, nil) })
			}
			switch {
			case !st.loaded:
				sLoadingRow(c, p)
			case len(st.people) == 0 && !st.isNew:
				sEmptyRow(c, p, T("settings.people.noPeopleYet", "No people yet"),
					T("settings.people.noPeopleHint", "Who is who across your chat apps, and what Alma should know about them"))
			case len(st.people) > 0 && len(shown) == 0:
				sEmptyRow(c, p, T("settings.people.noSearchMatch", "No people match your search"), "")
			}
			for _, pp := range shown {
				a.peopleRow(c.Key(pp.Name), p, st, pp)
			}
		})
	})

	if st.delName != "" {
		st.del.open = true
	}
	name := st.delName
	if g5AlertDialog(c, p, &st.del, T("settings.people.deletePersonTitle", "Delete person"),
		T("settings.people.deletePersonDescription", "", "name", name),
		T("settings.people.cancel", "Cancel"), T("settings.people.delete", "Delete")) {
		a.peopleDelete(st, name)
	}
	if !st.del.open {
		st.delName = ""
	} else {
		st.delName = name
	}
}

// peopleRow is one person: the avatar, the name over where they are
// known. A click opens their form under the row, another closes it.
func (a *App) peopleRow(c *ui.Context, p *theme.Palette, st *peopleState, pp api.PersonProfile) {
	T := i18n.T
	open := st.editing != nil && !st.isNew && st.editing.name == pp.Name
	it := sItem{
		body: func() {
			b := ui.ButtonBase(c.Key("open")).Gap(sgListItemPad).AlignItems(ui.Center).FillWidth().Label(pp.Name)
			b.Children(func() {
				a.peopleAvatar(c, p, st, pp)
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(sgTextY).Children(func() {
					line := func(s string, size, lh float32, fg ui.Color) ui.Element {
						return ui.Text(c, s).FontSize(size).LineHeight(lh).TextColor(fg).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
					}
					line(pp.Name, textSm, lhSm, p.Foreground).FontWeight(500)
					if s := peopleKnownAs(pp.Frontmatter); s != "" {
						line(s, textXs, lhXs, p.MutedForeground)
					}
				})
			})
			if b.Clicked() {
				if open {
					st.editing = nil
				} else {
					a.peopleOpen(st, pp)
				}
			}
		},
		acts: func(op float32) {
			if sItemDel(c.Key("delete"), p, siPeopleTrash2, T("settings.people.delete", "Delete"), op) {
				st.delName = pp.Name
			}
		},
	}
	if open {
		it.below = func() {
			// The click that closes the row has taken the form away by now.
			if st.editing != nil {
				a.peopleForm(c, p, st, &pp)
			}
		}
	}
	sItemRow(c, p, "", it)
}

// peopleAvatar is AvatarThumb: a w-9 rounded-full bg-muted circle with
// the avatar, or the name's initial.
func (a *App) peopleAvatar(c *ui.Context, p *theme.Palette, st *peopleState, pp api.PersonProfile) {
	src := st.avatars[pp.Name]
	if pp.HasAvatar && src == nil && !st.avFetch[pp.Name] && !st.avFailed[pp.Name] {
		if st.avFetch == nil {
			st.avFetch = map[string]bool{}
		}
		st.avFetch[pp.Name] = true
		name := pp.Name
		go func() {
			b, err := a.client.PersonAvatar(a.ctx, name)
			var img ui.ImageSource
			if err == nil {
				img, err = ui.DecodeImage(b)
				if err == nil {
					releaseBitmapPixels(img)
				}
			}
			a.update(func() {
				if err != nil {
					if st.avFailed == nil {
						st.avFailed = map[string]bool{}
					}
					st.avFailed[name] = true
					return
				}
				if st.avatars == nil {
					st.avatars = map[string]ui.ImageSource{}
				}
				st.avatars[name] = img
			})
		}()
	}
	ui.Box(c).Size(29.25, 29.25).Radius(14.625).Background(p.Muted).Clip().Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
		switch {
		case pp.HasAvatar && src != nil:
			ui.Image(c, src).Size(29.25, 29.25).Fit(ui.Cover)
		case pp.HasAvatar && !st.avFailed[pp.Name]:
			// The img is in the DOM while it loads; onError hides it.
		default:
			r, _ := utf8.DecodeRuneInString(pp.Name)
			initial := ""
			if r != utf8.RuneError {
				initial = strings.ToUpper(string(r))
			}
			ui.Text(c, initial).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.MutedForeground)
		}
	})
}

// peopleForm is a person's fields; pp is the person being edited (nil
// when new).
func (a *App) peopleForm(c *ui.Context, p *theme.Palette, st *peopleState, pp *api.PersonProfile) {
	T := i18n.T
	e := st.editing
	label := func(s string) { ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground) }
	field := func(labelKey, fb string, v *string, phKey string) ui.Element {
		return ui.Column(c.Key(labelKey)).MinWidth(0).Gap(sgTight).Children(func() {
			label(T("settings.people."+labelKey, fb))
			g5Input(c, p, v, T("settings.people."+phKey, ""))
		})
	}
	ui.Column(c.Key("people-form")).Gap(sgStackY).Padding(sgTight, 0).Children(func() {
		if pp == nil {
			field("name", "Name", &e.name, "namePlaceholder")
		} else {
			ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
				if sButtonIcon(c.Key("upload"), p, btnOutlineSm, siPeopleUpload, false, T("settings.people.uploadImage", "Upload image"), false).Clicked() {
					a.peopleUploadAvatar(st, pp.Name)
				}
				if pp.HasAvatar && sButton(c.Key("rm-avatar"), p, btnGhost, T("settings.people.removeAvatar", "Remove image"), false).Clicked() {
					name := pp.Name
					go func() {
						_ = a.client.DeletePersonAvatar(a.ctx, name)
						a.update(func() { a.peopleFetch(st) })
					}()
				}
			})
		}
		ui.Grid(c).Columns(2).GapX(sgStackY).GapY(sgStackY).Children(func() {
			field("username", "Username", &e.user, "usernamePlaceholder")
			field("telegramId", "Telegram ID", &e.tg, "telegramIdPlaceholder")
			field("discordId", "Discord ID", &e.discordID, "discordIdPlaceholder")
			field("discordUsername", "Discord username", &e.discordUser, "discordUsernamePlaceholder")
			field("feishuId", "Feishu ID", &e.fs, "feishuIdPlaceholder")
		})
		ui.Column(c).Gap(sgTight).Children(func() {
			label(T("settings.people.profileContent", "About"))
			g5Textarea(c, p, &e.content, T("settings.people.profileContentPlaceholder", "What Alma should know about them, in Markdown"), 120)
		})
		ui.Row(c).Gap(sgInlineX).Justify(ui.End).Children(func() {
			if sButton(c.Key("cancel"), p, btnGhost, T("settings.people.cancel", "Cancel"), false).Clicked() {
				st.editing, st.isNew = nil, false
			}
			save := T("settings.people.save", "Save")
			if pp == nil {
				save = T("settings.people.create", "Create")
			}
			if sButton(c.Key("save"), p, btnPrimary, save, strings.TrimSpace(e.name) == "").Clicked() {
				a.peopleSave(st)
			}
		})
	})
}

func (a *App) peopleSave(st *peopleState) {
	e := st.editing
	if e == nil || strings.TrimSpace(e.name) == "" {
		return
	}
	ed := *e
	// { ...person.frontmatter, … }: keys the form does not show survive.
	fm := ed.orig
	fm.TelegramID, fm.DiscordID, fm.DiscordUsername, fm.FeishuID, fm.Username = ed.tg, ed.discordID, ed.discordUser, ed.fs, ed.user
	go func() {
		err := a.client.SavePerson(a.ctx, ed.name, ed.content, fm)
		a.update(func() {
			if err != nil {
				return
			}
			st.editing, st.isNew = nil, false
			a.peopleFetch(st)
		})
	}()
}

func (a *App) peopleDelete(st *peopleState, name string) {
	go func() {
		err := a.client.DeletePerson(a.ctx, name)
		a.update(func() {
			if err != nil {
				return
			}
			if st.editing != nil && st.editing.name == name {
				st.editing, st.isNew = nil, false
			}
			a.peopleFetch(st)
		})
	}()
}

// peopleUploadAvatar is the hidden accept="image/*" file input: the file
// goes up as a data: URL (FileReader.readAsDataURL).
func (a *App) peopleUploadAvatar(st *peopleState, name string) {
	win := a.sw.win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Filters: []mygo.FileFilter{
			{Name: "Images", Extensions: []string{"png", "jpg", "jpeg", "gif", "webp", "bmp", "svg", "avif", "heic"}},
		}})
		if err != nil || len(paths) == 0 {
			return
		}
		b, err := os.ReadFile(paths[0])
		if err != nil {
			return
		}
		mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(paths[0])))
		if mt == "" {
			mt = http.DetectContentType(b)
		}
		data := "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(b)
		if a.client.UploadPersonAvatar(a.ctx, name, data) == nil {
			a.update(func() { a.peopleFetch(st) })
		}
	}()
}

// peopleOpen opens a person's form.
func (a *App) peopleOpen(st *peopleState, pp api.PersonProfile) {
	fm := pp.Frontmatter
	st.editing = &peopleEdit{name: pp.Name, content: pp.Content, tg: fm.TelegramID, discordID: fm.DiscordID,
		discordUser: fm.DiscordUsername, fs: fm.FeishuID, user: fm.Username, orig: fm}
	st.isNew = false
}

// peopleKnownAs is the line under a name: the username and the apps the
// person is known on.
func peopleKnownAs(fm api.PersonFrontmatter) string {
	var on []string
	if fm.Username != "" {
		on = append(on, "@"+fm.Username)
	}
	if fm.TelegramID != "" {
		on = append(on, "Telegram")
	}
	if fm.DiscordID != "" || fm.DiscordUsername != "" {
		on = append(on, "Discord")
	}
	if fm.FeishuID != "" {
		on = append(on, i18n.T("settings.people.feishu", "Feishu"))
	}
	return strings.Join(on, " · ")
}
