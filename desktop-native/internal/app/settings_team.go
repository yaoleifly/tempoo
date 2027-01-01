package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// TeamSettings.tsx: host a team from this Alma (name, email, port; the
// relay, invites, members, the team Alma policy and channels while
// hosting) or join one with an invite link, plus "You" (name and
// Gravatar) in either role. /api/team/status is polled every 5s, the
// members every 5s.

func init() {
	settingsPages["team"] = (*App).settingsTeam
}

var (
	teamInviteLinkRE = lazyre.New(`^https?://\S+#\S+$`)
	teamGravatarRE   = lazyre.New(`^[a-f0-9]{64}$`)
	teamTints        = []ui.Color{ui.Hex("#be9790"), ui.Hex("#b29f80"), ui.Hex("#92aa8d"), ui.Hex("#7eacae"), ui.Hex("#91a3c1"), ui.Hex("#b098b5")}
	teamOnline       = ui.Hex("#87ad8e") // oklch(0.72 0.17 150)
)

type teamState struct {
	poll, membersPoll g5Poller
	status            *api.TeamStatus
	members           *api.TeamMembers
	busy              bool
	err               string

	// what is typed before hosting or joining ('' / nil: the status's value)
	port, teamName, link string
	hostName, hostEmail  *string
	// what is typed while hosting or a member, saved when a field is left
	nameDraft, emailDraft, teamDraft sDraft

	// invite
	invite      *api.TeamInvite
	inviteName  string
	invites     []api.TeamInviteRow // open and used, by hash
	invitesPoll g5Poller
	details     bool
	copied      string
	copyGen     int

	// policy
	policy                    *api.TeamPolicy
	policyBusy, policyLoaded  bool
	topicsDraft               string
	topicsFocus               bool
	perMember, perChannel     sDraft
	channels                  []api.TeamChannel
	channelsBusy, channelsSet bool
	channelName               string

	// people records, for Save to People
	people       []api.PersonProfile
	peopleLoaded bool
	peopleBusy   bool
	saving       map[string]bool
	saveErr      map[string]string

	// Gravatars by hash; missing are the ones that answered 404.
	gravatars map[string]ui.ImageSource
	gvFetch   map[string]bool
	gvMissing map[string]bool
}

// teamErr is error.error || `HTTP ${status}`.
func teamErr(err error) string {
	var e *api.Error
	if errors.As(err, &e) {
		if e.Message == "" || e.Message[0] == '{' || e.Message[0] == '<' {
			return fmt.Sprintf("HTTP %d", e.Status)
		}
		return e.Message
	}
	return err.Error()
}

func teamStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// teamPlural is i18next's count plural (key_one / key_other).
func teamPlural(key string, count int, args ...any) string {
	args = append([]any{"count", count}, args...)
	if count == 1 && i18n.Has(key+"_one") {
		return i18n.T(key+"_one", "", args...)
	}
	return i18n.T(key+"_other", "", args...)
}

// teamShortDate is toLocaleDateString(undefined, {month:'short', day:'numeric'}).
func teamShortDate(iso string) string {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return ""
	}
	return fxSysShortDay(t.Local(), false) // system locale (fx_sysdates.go)
}

// teamRun is run(fn): busy, the error shown, and the status refetched.
func (a *App) teamRun(st *teamState, fn func() error, then func()) {
	if a.client == nil {
		return
	}
	st.busy, st.err = true, ""
	client := a.client
	go func() {
		err := fn()
		var r *api.TeamStatus
		if err == nil {
			r, _ = client.TeamStatus(a.ctx)
		}
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = teamErr(err)
				return
			}
			if r != nil {
				st.status = r
			}
			if then != nil {
				then()
			}
		})
	}()
}

func (a *App) settingsTeam(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[teamState](s, "team")
	T := i18n.T
	client := a.client
	st.poll.poll(a, 5*time.Second, func() func() {
		r, err := client.TeamStatus(a.ctx)
		if err != nil {
			return nil
		}
		return func() { st.status = r }
	})
	status := st.status
	if status == nil {
		sgStack(c, func() {
			sGroup(c.Key("s-wait"), p, "", func() { sLoadingRow(c, p) })
		})
		return
	}
	isHost, isMember := status.Mode == "host", status.Mode == "member"
	if isHost || isMember {
		st.membersPoll.poll(a, 5*time.Second, func() func() {
			r, err := client.TeamMembers(a.ctx)
			if err != nil {
				return nil
			}
			return func() { st.members = r }
		})
		a.teamLoadPeople(st)
	}
	if isHost {
		st.invitesPoll.poll(a, 5*time.Second, func() func() {
			r, err := client.TeamInvites(a.ctx)
			if err != nil {
				return nil
			}
			return func() { st.invites = r }
		})
		a.teamLoadPolicy(st)
		a.teamLoadChannels(st)
	}

	sgStack(c, func() {
		if st.err != "" {
			sDesc(c.Key("tm-err"), p, st.err, 0).TextColor(p.Destructive)
		}
		switch {
		case isHost:
			sGroup(c.Key("s-host"), p, "", func() {
				a.teamHosting(c, p, st, status)
				a.teamRelay(c, p, st, status)
			})
		case isMember:
			sGroup(c.Key("s-member"), p, "", func() { a.teamMembership(c, p, st, status) })
		default:
			a.teamStart(c, p, st, status)
		}
		if (isHost || isMember) && status.Me != nil {
			a.teamProfile(c, p, st, status)
		}
		if isHost {
			a.teamInvite(c, p, st)
		}
		if isHost || isMember {
			a.teamMembers(c, p, st, status, isHost)
		}
		if isHost && st.policy != nil {
			a.teamPolicy(c, p, st)
		}
		if isHost {
			a.teamChannels(c, p, st)
		}
		sGroup(c.Key("s-model"), p, "", func() { a.n1TeamDefaultModel(c, p) })
		if !isHost && !isMember {
			sAdvanced(c, p, "team", nil, func() {
				sRow(c.Key("port"), p, T("team.settings.port", "Port"), "", func() {
					v := teamPort(st, status)
					g3ShellInput(c.Key("tm-host-port"), p, &v, "").Label(T("team.settings.port", "Port")).Width(sNumW).TextAlign(ui.End)
					if v != teamPort(st, status) {
						st.port = teamDigits(v)
					}
				})
			})
		}
	})
}

func teamDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// teamBusyButton is an outline sm Button with {busy && <Loader2/>}.
func teamBusyButton(c *ui.Context, p *theme.Palette, busy, disabled bool, label string) ui.Element {
	o := g5Btn{v: g5Outline, sm: true, disabled: disabled}
	if busy {
		o.icon, o.spin = siTeamLoaderCircle, true
	}
	return g5Button(c, p, o, label)
}

// teamCopy is useCopy's copy(): the copied value for 1.5s.
func (a *App) teamCopy(c *ui.Context, st *teamState, v string) {
	c.WriteClipboard(v)
	st.copyGen++
	gen := st.copyGen
	st.copied = v
	time.AfterFunc(1500*time.Millisecond, func() {
		a.update(func() {
			if st.copyGen == gen {
				st.copied = ""
			}
		})
	})
}

// teamCopyLine is CopyLine: a truncating mono value and its icon-xs
// ghost copy button.
func (a *App) teamCopyLine(c *ui.Context, p *theme.Palette, st *teamState, value, label string) ui.Element {
	return ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).MinWidth(0).Children(func() {
		ui.Text(c, value).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).
			MaxLines(1).Ellipsis("…").MinWidth(0).Shrink(1).Tooltip(value)
		b := ui.ButtonBase(c.Key("copy")).Size(19.5, 19.5).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).
			Label(label).Shrink(0)
		if b.Hovered() {
			b.Background(hoverFill(p))
		}
		b.Transition(colorFade(hoverDuration))
		if b.Clicked() {
			a.teamCopy(c, st, value)
		}
		icon := siTeamCopy
		if st.copied == value {
			icon = siTeamCheck
		}
		b.Children(func() { ui.Icon(c, icon).Size(13, 13).TextColor(p.MutedForeground) })
	})
}

// teamAvatar is PersonAvatar: the Gravatar when the avatar is a hash
// that has one, else initials on the name's tint.
func (a *App) teamAvatar(c *ui.Context, st *teamState, name string, avatar *string, size float32) ui.Element {
	var h uint32
	for _, u := range teamUTF16Units(name) {
		h = h*31 + uint32(u)
	}
	tint := teamTints[h%uint32(len(teamTints))]
	box := ui.Box(c).Size(size, size).Radius(size / 2).Background(tint.Alpha(0.16)).Justify(ui.Center).AlignItems(ui.Center).
		Clip().Shrink(0)
	hash := teamStr(avatar)
	if !teamGravatarRE.MatchString(hash) || st.gvMissing[hash] {
		hash = ""
	}
	if hash != "" {
		a.teamFetchGravatar(st, hash, int(size*2))
	}
	return box.Children(func() {
		if img := st.gravatars[hash]; hash != "" && img != nil {
			ui.Image(c, img).Size(size, size).Fit(ui.Cover)
			return
		}
		ui.Text(c, teamInitials(name)).FontSize(float32(int(size*0.42 + 0.5))).FontWeight(500).LineHeight(1).TextColor(tint)
	})
}

func teamUTF16Units(s string) []uint16 {
	var out []uint16
	for _, r := range s {
		if r >= 0x10000 {
			r -= 0x10000
			out = append(out, uint16(0xd800+(r>>10)), uint16(0xdc00+(r&0x3ff)))
			continue
		}
		out = append(out, uint16(r))
	}
	return out
}

func teamInitials(name string) string {
	words := strings.Fields(name)
	if len(words) == 0 {
		return "?"
	}
	if r := []rune(words[0]); r[0] >= 0x3400 && r[0] <= 0x9fff || unicode.Is(unicode.Han, r[0]) {
		return string(r[0])
	}
	var b strings.Builder
	for i, w := range words {
		if i == 2 {
			break
		}
		b.WriteString(strings.ToUpper(string([]rune(w)[0])))
	}
	return b.String()
}

func (a *App) teamFetchGravatar(st *teamState, hash string, px int) {
	if st.gvFetch[hash] || st.gravatars[hash] != nil {
		return
	}
	if st.gvFetch == nil {
		st.gvFetch, st.gvMissing, st.gravatars = map[string]bool{}, map[string]bool{}, map[string]ui.ImageSource{}
	}
	st.gvFetch[hash] = true
	go func() {
		var img ui.ImageSource
		if b := avatarBytes(gravatarURL(hash, px), avatarTimeout); b != nil {
			img, _ = ui.DecodeImage(b)
			releaseBitmapPixels(img)
		}
		a.update(func() {
			if img != nil {
				st.gravatars[hash] = img
			} else {
				st.gvMissing[hash] = true
			}
		})
	}()
}

// teamPresence is PresenceDot: size-1.5, online green or muted/40.
func teamPresence(c *ui.Context, p *theme.Palette, online bool) ui.Element {
	col := p.MutedForeground.Alpha(0.4)
	if online {
		col = teamOnline
	}
	return ui.Box(c).Size(4.875, 4.875).Radius(2.4375).Background(col).Shrink(0)
}

func (a *App) teamProfile(c *ui.Context, p *theme.Palette, st *teamState, status *api.TeamStatus) {
	T := i18n.T
	me, client := status.Me, a.client
	// Both go up together, as they stand in the fields: the status read
	// last may still hold the one saved a moment ago.
	save := func() {
		name, email := strings.TrimSpace(st.nameDraft.text), strings.TrimSpace(st.emailDraft.text)
		if name != "" {
			a.teamRun(st, func() error { return client.TeamUpdateMe(a.ctx, name, email) }, nil)
		}
	}
	sGroup(c.Key("s-me"), p, T("team.settings.profileTitle", "You"), func() {
		teamYouRows(c, p, func() {
			n := me.Name
			if n == "" {
				n = "?"
			}
			a.teamAvatar(c.Key("me-av"), st, n, me.Avatar, swControlH)
			if _, ok := sDraftField(c.Key("tm-me-name"), p, &st.nameDraft, me.Name, T("team.settings.name", ""), ""); ok {
				save()
			}
		}, func() {
			if _, ok := sDraftField(c.Key("tm-me-email"), p, &st.emailDraft, me.Email, T("team.settings.emailLabel", ""), ""); ok {
				save()
			}
		})
	})
}

func (a *App) teamRelay(c *ui.Context, p *theme.Palette, st *teamState, status *api.TeamStatus) {
	T := i18n.T
	relay := status.Host.Relay
	client := a.client
	title := T("team.settings.reachAnywhere", "")
	spec := sRowSpec{title: title, control: func() {
		if sSwitch(c.Key("tm-relay"), p, title, relay.Enabled) && !st.busy {
			on := !relay.Enabled
			a.teamRun(st, func() error { return client.TeamSetRelay(a.ctx, on) }, nil)
		}
	}}
	switch {
	case !relay.Enabled:
		spec.desc = T("team.settings.relayOff", "")
	case !relay.SignedIn:
		spec.desc = T("team.settings.relaySignInHint", "")
		spec.below = func() {
			ui.Row(c).Children(func() {
				if g5Button(c.Key("tm-relay-signin"), p, g5Btn{v: g5Outline, sm: true, disabled: st.busy}, T("settings.mobileRelay.signInGoogle", "Sign in with Google")).Clicked() {
					a.teamRun(st, func() error {
						u, err := client.TeamBeginRelaySignIn(a.ctx)
						if err == nil {
							openExternal(u)
						}
						return err
					}, nil)
				}
			})
		}
	case relay.State == "error":
		spec.alert = T("team.settings.relayError", "")
		if e := teamStr(relay.LastError); e != "" {
			spec.alert += " · " + e
		}
	case teamStr(relay.URL) != "":
		spec.desc = teamStr(relay.AccountEmail)
		if relay.AccountEmail == nil {
			spec.desc = T("team.settings.clientState.connected", "")
		}
	default:
		spec.desc = T("team.common.connectingRelay", "")
	}
	if u := teamStr(relay.URL); relay.Enabled && relay.SignedIn && u != "" {
		spec.below = func() { a.teamCopyLine(c.Key("relay-url"), p, st, u, T("team.settings.copyRelayUrl", "")) }
	}
	sRowOf(c.Key("s-relay"), p, spec)
}

// teamInvite makes an invite for one person: the link just made, then the
// ones nobody has used yet, each of which can be taken back: a link handed
// out by mistake stops working at once (Discord: Lifesign).
func (a *App) teamInvite(c *ui.Context, p *theme.Palette, st *teamState) {
	T := i18n.T
	client := a.client
	sGroup(c.Key("s-invite"), p, T("team.settings.inviteTitle", ""), func() {
		sRow(c.Key("new"), p, T("team.settings.newInvite", ""), T("team.settings.inviteHint", ""), func() {
			in := g3ShellInput(c.Key("tm-invite-name"), p, &st.inviteName, T("team.settings.inviteForPlaceholder", "")).Label(T("team.settings.inviteForPlaceholder", "")).Width(sTextW)
			b := g5Button(c.Key("tm-invite-new"), p, g5Btn{v: g5Outline, sm: true, disabled: st.busy}, T("common.create", "Create"))
			if (in.Submitted() || b.Clicked()) && !st.busy {
				name := strings.TrimSpace(st.inviteName)
				var inv *api.TeamInvite
				a.teamRun(st, func() error {
					var err error
					inv, err = client.TeamCreateInvite(a.ctx, name)
					if err == nil {
						a.teamRefreshInvites(st)
					}
					return err
				}, func() { st.invite, st.inviteName, st.details = inv, "", false })
			}
		})
		if st.invite != nil {
			sBlock(c.Key("made"), p, func() { a.teamInviteMade(c, p, st, st.invite) })
		}
		a.teamOpenInvites(c, p, st)
	})
}

func (a *App) teamRefreshInvites(st *teamState) {
	if r, err := a.client.TeamInvites(a.ctx); err == nil {
		a.update(func() { st.invites = r })
	}
}

// teamOpenInvites lists the invites nobody has used yet, each with Revoke.
func (a *App) teamOpenInvites(c *ui.Context, p *theme.Palette, st *teamState) {
	T := i18n.T
	client := a.client
	now := time.Now()
	for _, inv := range st.invites {
		if inv.UsedBy != nil {
			continue
		}
		if t, err := time.Parse(time.RFC3339, inv.ExpiresAt); err == nil && t.Before(now) {
			continue
		}
		name := teamStr(inv.Name)
		if name == "" {
			name = T("team.settings.unnamedInvite", "")
		}
		sItemRow(c, p, "oi-"+inv.ID, sItem{name: name,
			sub: T("team.settings.openInvites", "") + " · " + T("team.settings.inviteExpires", "", "date", teamShortDate(inv.ExpiresAt)),
			acts: func(op float32) {
				if !sItemDel(c, p, siWsTrash2, T("team.settings.revoke", ""), op) || st.busy {
					return
				}
				id := inv.ID
				a.teamRun(st, func() error {
					if err := client.TeamRevokeInvite(a.ctx, id); err != nil {
						return err
					}
					a.teamRefreshInvites(st)
					return nil
				}, func() {
					if st.invite != nil && st.invite.ID == id {
						st.invite = nil
					}
				})
			}})
	}
}

func (a *App) teamMembers(c *ui.Context, p *theme.Palette, st *teamState, status *api.TeamStatus, organizer bool) {
	T := i18n.T
	client := a.client
	data := st.members
	var members []api.TeamMember
	if data != nil {
		members = data.Members
	}
	active, online := 0, 0
	for _, m := range members {
		if m.Status == "active" {
			active++
			if m.Online {
				online++
			}
		}
	}
	note := T("team.settings.noMembers", "")
	if active > 0 {
		note = teamPlural("team.settings.membersOnline", active, "online", online)
	}
	myID := teamStr(status.Client.MemberID)
	sGroupNote(c.Key("s-members"), p, T("team.members.title", ""), note, func() {
		name := ""
		var avatar *string
		if data != nil {
			name, avatar = data.Organizer.Name, data.Organizer.Avatar
		} else if organizer {
			name, avatar = status.Host.Name, status.Host.Avatar
		} else {
			name = teamStr(status.Client.TeamName)
			if name == "" {
				name = T("team.members.organizer", "")
			}
		}
		what := T("team.members.organizer", "")
		if organizer {
			what = T("team.members.organizerYou", "")
		}
		a.teamMemberRow(c, p, st, "org", name, avatar, true, false, what, func(op float32) {
			if !organizer && data != nil {
				a.teamSavePerson(c.Key("save"), p, st, data.Organizer.ID, data.Organizer.Name, op)
			}
		})
		for _, m := range members {
			revoked := m.Status == "revoked"
			what := T("team.members.away", "")
			switch {
			case revoked:
				what = T("team.settings.revoked", "")
			case !organizer && m.ID == myID:
				what = T("team.members.you", "")
			case m.Online:
				what = T("team.members.online", "")
			}
			a.teamMemberRow(c, p, st, "m-"+m.ID, m.Name, m.Avatar, m.Online, revoked, what, func(op float32) {
				if organizer || m.ID != myID {
					a.teamSavePerson(c.Key("save"), p, st, m.ID, m.Name, op)
				}
				if organizer && m.Status == "active" && sItemDel(c.Key("revoke"), p, siWsTrash2, T("team.settings.revoke", ""), op) && !st.busy {
					id := m.ID
					a.teamRun(st, func() error {
						if err := client.TeamRevokeMember(a.ctx, id); err != nil {
							return err
						}
						r, err := client.TeamMembers(a.ctx)
						if err == nil {
							a.update(func() { st.members = r })
						}
						return nil
					}, nil)
				}
			})
		}
	})
}

type teamOpacityKey struct{}

// teamMemberRow is a person on the team: their picture, name and presence,
// what they are to you, and the row's actions.
func (a *App) teamMemberRow(c *ui.Context, p *theme.Palette, st *teamState, key, name string, avatar *string, online, revoked bool, what string, acts func(op float32)) {
	sItemRow(c, p, key, sItem{lead: func() {
		av := a.teamAvatar(c.Key("av"), st, name, avatar, 22)
		if revoked {
			av.Opacity(0.4)
		}
	}, body: func() {
		ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).MinWidth(0).Children(func() {
			nt := ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").MinWidth(0).Shrink(1)
			if revoked {
				nt.TextColor(p.MutedForeground).Strikethrough()
			}
			teamPresence(c, p, online && !revoked)
			ui.Text(c, what).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
		})
	}, acts: acts})
}

func (a *App) teamLoadPeople(st *teamState) {
	if st.peopleLoaded || st.peopleBusy || a.client == nil {
		return
	}
	st.peopleBusy = true
	client := a.client
	go func() {
		ps, err := client.People(a.ctx)
		a.update(func() {
			st.peopleBusy, st.peopleLoaded = false, true
			if err == nil {
				st.people = ps
			}
		})
	}()
}

// teamSavePerson is SavePersonButton: a quiet check for a member who is
// already a person record, else a button, shown op, that saves them.
func (a *App) teamSavePerson(c *ui.Context, p *theme.Palette, st *teamState, memberID, name string, op float32) {
	T := i18n.T
	if !st.peopleLoaded {
		return
	}
	for _, pp := range st.people {
		if pp.Frontmatter.TeamMemberID == memberID || pp.Name == name {
			ui.Row(c).Size(n1WsIconSm, n1WsIconSm).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, siTeamUserRoundCheck).Size(13, 13).TextColor(p.MutedForeground.Alpha(0.7)).Shrink(0).
					Tooltip(T("team.savePerson.inPeople", ""))
			})
			return
		}
	}
	busy, errMsg := st.saving[memberID], st.saveErr[memberID]
	if busy {
		ui.Row(c).Size(n1WsIconSm, n1WsIconSm).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			g5Spin(ui.Icon(c, siTeamLoaderCircle).Size(13, 13).TextColor(p.MutedForeground))
		})
		return
	}
	tip, fg := T("team.savePerson.saveToPeople", ""), p.MutedForeground
	if errMsg != "" {
		tip, fg, op = errMsg, p.Destructive, 1
	}
	if !n1WsIconBtn(c, p, siTeamUserPlus, tip, fg, p.Foreground, n1WsIconSm, op).Clicked() || a.client == nil {
		return
	}
	if st.saving == nil {
		st.saving, st.saveErr = map[string]bool{}, map[string]string{}
	}
	st.saving[memberID], st.saveErr[memberID] = true, ""
	client := a.client
	go func() {
		err := client.TeamSavePerson(a.ctx, memberID)
		var ps []api.PersonProfile
		if err == nil {
			ps, _ = client.People(a.ctx)
		}
		a.update(func() {
			st.saving[memberID] = false
			if err != nil {
				st.saveErr[memberID] = teamErr(err)
			} else if ps != nil {
				st.people = ps
			}
		})
	}()
}

func (a *App) teamLoadPolicy(st *teamState) {
	if st.policyLoaded || st.policyBusy || a.client == nil {
		return
	}
	st.policyBusy = true
	client := a.client
	go func() {
		pol, err := client.TeamPolicy(a.ctx)
		a.update(func() {
			st.policyBusy, st.policyLoaded = false, true
			if err == nil {
				st.policy = pol
			}
		})
	}()
}

func (a *App) teamLoadChannels(st *teamState) {
	if st.channelsSet || st.channelsBusy || a.client == nil {
		return
	}
	st.channelsBusy = true
	client := a.client
	go func() {
		chs, err := client.TeamChannels(a.ctx)
		a.update(func() {
			st.channelsBusy, st.channelsSet = false, true
			if err == nil {
				st.channels = chs
			}
		})
	}()
}

func teamRateText(v *int) string {
	if v == nil {
		return ""
	}
	return strconv.Itoa(*v)
}

func teamRateOf(s string) *int {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return nil
	}
	return &n
}

func teamRateEq(a, b *int) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func teamTopicsOf(s string) []string {
	var out []string
	for _, t := range strings.Split(s, "\n") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// teamSavePolicy is save(patch): setPolicy and the result kept.
func (a *App) teamSavePolicy(st *teamState, patch map[string]any) {
	if a.client == nil {
		return
	}
	st.err = ""
	client := a.client
	go func() {
		pol, err := client.TeamSetPolicy(a.ctx, patch)
		a.update(func() {
			if err != nil {
				st.err = teamErr(err)
				return
			}
			st.policy = pol
		})
	}()
}

// teamPolicy is when the team's Alma answers members, and how often.
func (a *App) teamPolicy(c *ui.Context, p *theme.Palette, st *teamState) {
	T := i18n.T
	pol := st.policy
	modes := []selOpt{
		{"silent", T("team.settings.modes.silent.label", "")},
		{"on_mention", T("team.settings.modes.onMention.label", "")},
		{"topics", T("team.settings.modes.topics.label", "")},
	}
	help := map[string]string{
		"silent":     T("team.settings.modes.silent.help", ""),
		"on_mention": T("team.settings.modes.onMention.help", ""),
		"topics":     T("team.settings.modes.topics.help", ""),
	}
	sGroupNote(c.Key("s-policy"), p, T("team.settings.teamAlma", ""), T("team.settings.teamAlmaHint", ""), func() {
		sRow(c.Key("mode"), p, T("team.settings.answers", "Answers members"), help[pol.Mode], func() {
			if v, ok := a.sw.rowSelect(c, p, "tm-mode", pol.Mode, modes); ok && v != pol.Mode {
				a.teamSavePolicy(st, map[string]any{"mode": v})
			}
		})
		title := T("team.settings.topicsLabel", "Topics")
		sAreaRow(c.Key("topics"), p, title, T("team.settings.topicsHint", ""), func() {
			saved := strings.Join(pol.Topics, "\n")
			if !st.topicsFocus {
				st.topicsDraft = saved
			}
			f := g3Textarea(c.Key("tm-topics"), p, &st.topicsDraft, "onboarding\nalma://project/…", 8).Label(title).Focused()
			if st.topicsFocus && !f {
				if next := teamTopicsOf(st.topicsDraft); strings.Join(next, "\n") != saved {
					a.teamSavePolicy(st, map[string]any{"topics": append([]string{}, next...)})
				}
			}
			st.topicsFocus = f
		})
		// A blank number is no limit, which a number row can't say: these
		// are short text fields that take digits.
		rate := func(key, title string, d *sDraft, now *int, save func(*int) (perMember, perChannel *int)) {
			sRow(c.Key(key), p, title, "", func() {
				sNumUnit(c, p, T("team.settings.perHour", "per hour"), 1e6, func() ui.Element {
					in, v, ok := sDraftInput(c.Key("in"), p, d, teamRateText(now), title, "∞")
					d.text = teamDigits(d.text)
					if n := teamRateOf(v); ok && !teamRateEq(n, now) {
						pm, pc := save(n)
						a.teamSavePolicy(st, map[string]any{"rate": map[string]any{"perMember": pm, "perChannel": pc}})
					}
					return in
				})
			})
		}
		rate("pm", T("team.settings.answersPerMember", ""), &st.perMember, pol.Rate.PerMember, func(n *int) (*int, *int) { return n, pol.Rate.PerChannel })
		rate("pc", T("team.settings.answersPerChannel", ""), &st.perChannel, pol.Rate.PerChannel, func(n *int) (*int, *int) { return pol.Rate.PerMember, n })
	})
}

func (a *App) teamChannels(c *ui.Context, p *theme.Palette, st *teamState) {
	T := i18n.T
	client := a.client
	sGroupNote(c.Key("s-channels"), p, T("team.rail.channels", ""), T("team.settings.channelsHint", ""), func() {
		for _, ch := range st.channels {
			sItemRow(c, p, ch.ThreadID, sItem{name: "#" + ch.Name, tail: func() {
				ui.Text(c, teamPlural("team.settings.posts", ch.MessageCount)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			}})
		}
		title := T("team.settings.newChannelPlaceholder", "")
		sRow(c.Key("new"), p, title, "", func() {
			name := strings.TrimSpace(st.channelName)
			off := st.busy || name == ""
			in := g3ShellInput(c.Key("tm-channel"), p, &st.channelName, T("team.settings.name", "")).Label(title).Width(sTextW)
			b := g5Button(c.Key("tm-channel-create"), p, g5Btn{v: g5Outline, sm: true, disabled: off}, T("common.create", "Create"))
			if (in.Submitted() || b.Clicked()) && !off {
				a.teamRun(st, func() error {
					if err := client.TeamCreateChannel(a.ctx, name); err != nil {
						return err
					}
					chs, err := client.TeamChannels(a.ctx)
					if err == nil {
						a.update(func() { st.channels = chs })
					}
					return nil
				}, func() { st.channelName = "" })
			}
		})
	})
}

// teamHostTeamName is the name members see: the host's team name, else
// the organizer's name.
func teamHostTeamName(h api.TeamHostStatus) string {
	if h.TeamName != "" {
		return h.TeamName
	}
	return h.Name
}

// teamPort is the port to host on: the one typed, else the last used.
func teamPort(st *teamState, status *api.TeamStatus) string {
	switch {
	case st.port != "":
		return st.port
	case status.Host.Port != 0:
		return strconv.Itoa(status.Host.Port)
	}
	return "23111"
}

// teamStart is the page with no team yet: who you are, then a team of your
// own or a teammate's.
func (a *App) teamStart(c *ui.Context, p *theme.Palette, st *teamState, status *api.TeamStatus) {
	T := i18n.T
	client := a.client
	name, email := status.Host.Name, status.Host.Email
	if st.hostName != nil {
		name = *st.hostName
	}
	if st.hostEmail != nil {
		email = *st.hostEmail
	}
	sGroup(c.Key("s-me"), p, T("team.settings.profileTitle", "You"), func() {
		teamYouRows(c, p, func() {
			v := name
			g3ShellInput(c.Key("tm-host-name"), p, &v, "").Label(T("team.landing.yourName", "")).Width(sTextW)
			if v != name {
				st.hostName = &v
			}
		}, func() {
			v := email
			g3ShellInput(c.Key("tm-host-email"), p, &v, "").Label(T("team.settings.emailLabel", "")).Width(sTextW)
			if v != email {
				st.hostEmail = &v
			}
		})
	})
	name, email = strings.TrimSpace(name), strings.TrimSpace(email)
	sGroupNote(c.Key("s-start"), p, T("team.settings.title", "Team"), T("team.settings.intro", ""), func() {
		sRow(c.Key("host"), p, T("team.landing.hostTeam", ""), T("team.settings.hostHint", ""), func() {
			in := g3ShellInput(c.Key("tm-team-name"), p, &st.teamName, T("team.settings.teamNameLabel", "")).Label(T("team.settings.teamNameLabel", "")).Width(sTextW)
			b := teamBusyButton(c.Key("tm-start"), p, st.busy, st.busy, T("team.common.startHosting", ""))
			if (b.Clicked() || in.Submitted()) && !st.busy {
				port, _ := strconv.Atoi(teamPort(st, status))
				team := strings.TrimSpace(st.teamName)
				if team == "" {
					team = status.Host.TeamName
				}
				a.teamRun(st, func() error { return client.TeamEnableHost(a.ctx, port, name, email, &team) }, func() { st.teamName = "" })
			}
		})
		sRow(c.Key("join"), p, T("team.settings.joinTeam", ""), T("team.settings.joinHint", ""), func() {
			link := strings.TrimSpace(st.link)
			off := st.busy || !teamInviteLinkRE.MatchString(link)
			in := g3ShellInput(c.Key("tm-link"), p, &st.link, T("team.invite.link", "")).Label(T("team.invite.link", "")).Width(sTextW)
			b := teamBusyButton(c.Key("tm-join"), p, st.busy, off, T("team.common.join", ""))
			if (b.Clicked() || in.Submitted()) && !off {
				a.teamRun(st, func() error { return client.TeamJoinWithLink(a.ctx, link, name, email) }, func() { st.link = "" })
			}
		})
	})
}

// teamYouRows is how the team sees you: your name, and the email your
// picture comes from.
func teamYouRows(c *ui.Context, p *theme.Palette, name, email func()) {
	T := i18n.T
	sRow(c.Key("name"), p, T("team.settings.name", "Name"), "", name)
	sRow(c.Key("email"), p, T("team.settings.emailLabel", "Email"), T("team.settings.emailHint", ""), email)
}

// teamHosting is the team you host: where it is, and its name.
func (a *App) teamHosting(c *ui.Context, p *theme.Palette, st *teamState, status *api.TeamStatus) {
	T := i18n.T
	client := a.client
	where := T("team.settings.portValue", "", "port", status.Host.Port)
	if len(status.Host.LanAddresses) > 0 {
		where += " · " + T("team.settings.lanValue", "", "addresses", strings.Join(status.Host.LanAddresses, ", "))
	}
	sRow(c.Key("hosting"), p, T("team.settings.hostingAs", "", "name", status.Host.Name), where, func() {
		if g5Button(c.Key("tm-stop"), p, g5Btn{v: g5DestructiveOutline, sm: true, disabled: st.busy}, T("team.settings.stopHosting", "")).Clicked() {
			a.teamRun(st, func() error { return client.TeamDisableHost(a.ctx) }, nil)
		}
	})
	sRow(c.Key("team-name"), p, T("team.settings.teamNameLabel", ""), "", func() {
		// Empty reads as the organizer's name.
		if v, ok := sDraftField(c.Key("tm-team-name"), p, &st.teamDraft, status.Host.TeamName, T("team.settings.teamNameLabel", ""), status.Host.Name); ok {
			a.teamRun(st, func() error { return client.TeamSetName(a.ctx, v) }, nil)
		}
	})
}

// teamMembership is the team you joined and how the link to it is.
func (a *App) teamMembership(c *ui.Context, p *theme.Palette, st *teamState, status *api.TeamStatus) {
	T := i18n.T
	client := a.client
	team := teamStr(status.Client.TeamName)
	if team == "" {
		team = T("team.settings.aTeam", "")
	}
	failed := teamStr(status.Client.LastError)
	state := T("team.settings.clientState."+status.Client.State, "")
	if status.Client.State == "connecting" && failed != "" {
		state = T("team.settings.clientState.reconnecting", "")
	}
	sRowOf(c.Key("member"), p, sRowSpec{title: T("team.settings.memberOf", "", "team", team),
		desc: state + " · " + teamStr(status.Client.HostURL), alert: failed, control: func() {
			if g5Button(c.Key("tm-leave"), p, g5Btn{v: g5DestructiveOutline, sm: true, disabled: st.busy}, T("team.settings.leave", "")).Clicked() {
				a.teamRun(st, func() error { return client.TeamLeave(a.ctx) }, nil)
			}
		}})
}

// teamInviteMade is the invite just made: its link to copy, why it only
// works nearby when it does, and the code and addresses to type instead.
func (a *App) teamInviteMade(c *ui.Context, p *theme.Palette, st *teamState, inv *api.TeamInvite) {
	T := i18n.T
	xs := func(s string) ui.Element {
		return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
	}
	sStack(c, sgFieldY, func() {
		if l := teamStr(inv.Link); l != "" {
			a.teamCopyLine(c.Key("inv-link"), p, st, l, T("team.settings.copyInviteLink", ""))
		}
		if !inv.ViaRelay {
			lead := T("team.settings.noAddress", "")
			if teamStr(inv.Link) != "" {
				lead = T("team.settings.linkNetworkOnly", "")
			}
			var why string
			switch teamStr(inv.Reason) {
			case "relay_off":
				why = T("team.settings.reasonRelayOff", "")
			case "sign_in":
				why = T("team.settings.reasonSignIn", "")
			case "error":
				why = T("team.settings.reasonError", "")
				if e := teamStr(inv.RelayError); e != "" {
					why = T("team.settings.reasonErrorDetail", "", "error", e)
				}
			default:
				why = T("team.settings.reasonConnecting", "")
			}
			xs(lead + " " + why)
		}
		ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
			xs(T("team.settings.singleUseExpires", "", "date", teamShortDate(inv.ExpiresAt)))
			xs("·")
			label := T("team.settings.codeAndAddresses", "")
			b := ui.ButtonBase(c.Key("inv-details")).Label(label).Row().Gap(sgTextY).AlignItems(ui.Center)
			if b.Clicked() {
				st.details = !st.details
			}
			fg := p.MutedForeground
			if b.Hovered() {
				fg = p.Foreground
			}
			b.Children(func() {
				ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).Transition(colorFade(hoverDuration))
				chev := siTeamChevronRight
				if st.details {
					chev = siTeamChevronDown
				}
				ui.Icon(c, chev).Size(12, 12).TextColor(fg).Shrink(0)
			})
		})
		if !st.details {
			return
		}
		row := func(key, label string, fn func()) {
			ui.Row(c.Key(key)).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
				xs(label).Width(52).Shrink(0)
				ui.Row(c).Grow(1).MinWidth(0).Children(fn)
			})
		}
		row("code", T("team.settings.code", ""), func() {
			a.teamCopyLine(c.Key("inv-code"), p, st, inv.Code, T("team.settings.copyCode", ""))
		})
		for i, u := range inv.HostURLs {
			label := ""
			if i == 0 {
				label = T("team.settings.address", "")
			}
			row("u"+strconv.Itoa(i), label, func() {
				a.teamCopyLine(c.Key("inv-u"), p, st, u, T("team.settings.copyHostAddress", ""))
			})
		}
	})
}
