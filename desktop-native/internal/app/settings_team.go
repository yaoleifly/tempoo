package app

import (
	"errors"
	"fmt"
	"io"
	"net/http"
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

	// host form ('' / nil: the status's value)
	port, hostName string
	hostEmail      *string
	teamName       *string
	// join form
	link, myName, myEmail string
	// profile
	meName, meEmail *string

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
	policySynced              *api.TeamPolicy
	topicsText                string
	perMember, perChannel     string
	topicsFocus, pmFocus      bool
	pcFocus                   bool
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

	effPort := st.port
	if effPort == "" {
		effPort = strconv.Itoa(status.Host.Port)
		if status.Host.Port == 0 {
			effPort = "23111"
		}
	}
	effName := st.hostName
	if effName == "" {
		effName = status.Host.Name
	}
	effEmail := status.Host.Email
	if st.hostEmail != nil {
		effEmail = *st.hostEmail
	}
	effTeam := status.Host.TeamName
	if st.teamName != nil {
		effTeam = *st.teamName
	}
	// The team name field: empty reads as the organizer's name.
	teamNameField := func(placeholder string) ui.Element {
		return teamField(c.Key("f-team"), p, T("team.settings.teamNameLabel", ""), func() {
			v := effTeam
			g5Input(c.Key("tm-team-name"), p, &v, placeholder)
			if v != effTeam {
				st.teamName = &v
			}
		})
	}

	// The Card's children after the intro, each a Section; the last one
	// has no bottom padding (last:pb-0).
	var sections []func(last bool)

	if !isMember {
		sections = append(sections, func(last bool) {
			title := T("team.landing.hostTeam", "")
			hint := T("team.settings.hostHint", "")
			if isHost {
				title = T("team.settings.hostingAs", "", "name", status.Host.Name)
				hint = T("team.settings.portValue", "", "port", status.Host.Port)
				if len(status.Host.LanAddresses) > 0 {
					hint += " · " + T("team.settings.lanValue", "", "addresses", strings.Join(status.Host.LanAddresses, ", "))
				}
			}
			action := func() {
				if isHost {
					if g5Button(c.Key("tm-stop"), p, g5Btn{v: g5DestructiveOutline, sm: true, disabled: st.busy}, T("team.settings.stopHosting", "")).Clicked() {
						a.teamRun(st, func() error { return client.TeamDisableHost(a.ctx) }, nil)
					}
					return
				}
				if teamBusyButton(c.Key("tm-start"), p, st.busy, st.busy, T("team.common.startHosting", "")).Clicked() {
					port, _ := strconv.Atoi(effPort)
					name, email, team := effName, effEmail, strings.TrimSpace(effTeam)
					a.teamRun(st, func() error { return client.TeamEnableHost(a.ctx, port, name, email, &team) }, func() { st.teamName = nil })
				}
			}
			var body func()
			if isHost {
				body = func() {
					dirty := st.teamName != nil && strings.TrimSpace(*st.teamName) != status.Host.TeamName
					ui.Row(c).Gap(sgStackY).AlignItems(ui.End).Children(func() {
						teamNameField(status.Host.Name).Grow(1).MinWidth(0)
						if g5Button(c.Key("tm-team-save"), p, g5Btn{v: g5Outline, sm: true, disabled: st.busy || !dirty},
							T("common.save", "Save")).Clicked() {
							team := strings.TrimSpace(effTeam)
							a.teamRun(st, func() error { return client.TeamSetName(a.ctx, team) }, func() { st.teamName = nil })
						}
					})
				}
			} else {
				body = func() {
					ui.Column(c).Gap(sgStackY).Children(func() {
						teamNameField(effName)
						ui.Row(c).Gap(sgStackY).Children(func() {
							teamField(c.Key("f-name"), p, T("team.landing.yourName", ""), func() {
								v := effName
								g5Input(c.Key("tm-host-name"), p, &v, T("team.settings.shownAsOrganizer", ""))
								if v != effName {
									st.hostName = v
								}
							}).Basis(0).Grow(1)
							teamField(c.Key("f-email"), p, T("team.settings.emailLabel", ""), func() {
								v := effEmail
								g5Input(c.Key("tm-host-email"), p, &v, T("team.settings.staysOnMachine", ""))
								if v != effEmail {
									st.hostEmail = &v
								}
							}).Basis(0).Grow(1)
							teamField(c.Key("f-port"), p, T("team.settings.port", ""), func() {
								v := effPort
								g5Input(c.Key("tm-host-port"), p, &v, "")
								if v != effPort {
									st.port = teamDigits(v)
								}
							}).Width(91).Shrink(0)
						})
					})
				}
			}
			teamSection(c.Key("s-host"), p, last, title, hint, action, body)
		})
	}

	if (isHost || isMember) && status.Me != nil {
		sections = append(sections, func(last bool) { a.teamProfile(c, p, st, status, last) })
	}

	if isHost {
		sections = append(sections,
			func(last bool) { a.teamRelay(c, p, st, status, last) },
			func(last bool) { a.teamInvite(c, p, st, last) },
			func(last bool) { a.teamMembers(c, p, st, status, true, last) },
		)
		if st.policy != nil {
			sections = append(sections, func(last bool) { a.teamPolicy(c, p, st, last) })
		}
		sections = append(sections, func(last bool) { a.teamChannels(c, p, st, last) })
	}

	if !isHost {
		sections = append(sections, func(last bool) {
			title := T("team.settings.joinTeam", "")
			hint := T("team.settings.joinHint", "")
			if isMember {
				team := teamStr(status.Client.TeamName)
				if team == "" {
					team = T("team.settings.aTeam", "")
				}
				title = T("team.settings.memberOf", "", "team", team)
				hint = ""
				if n := teamStr(status.Client.Name); n != "" {
					hint = T("team.settings.asName", "", "name", n) + " · "
				}
				state := T("team.settings.clientState."+status.Client.State, "")
				if status.Client.State == "connecting" && teamStr(status.Client.LastError) != "" {
					state = T("team.settings.clientState.reconnecting", "")
				}
				hint += teamStr(status.Client.HostURL) + " · " + state
				if e := teamStr(status.Client.LastError); e != "" {
					hint += " · " + e
				}
			}
			action := func() {
				if isMember {
					if g5Button(c.Key("tm-leave"), p, g5Btn{v: g5DestructiveOutline, sm: true, disabled: st.busy}, T("team.settings.leave", "")).Clicked() {
						a.teamRun(st, func() error { return client.TeamLeave(a.ctx) }, nil)
					}
					return
				}
				pasted := teamInviteLinkRE.MatchString(strings.TrimSpace(st.link))
				if teamBusyButton(c.Key("tm-join"), p, st.busy, st.busy || !pasted, T("team.common.join", "")).Clicked() {
					link, name, email := strings.TrimSpace(st.link), strings.TrimSpace(st.myName), strings.TrimSpace(st.myEmail)
					a.teamRun(st, func() error { return client.TeamJoinWithLink(a.ctx, link, name, email) }, nil)
				}
			}
			var body func()
			if !isMember {
				body = func() {
					ui.Column(c).Gap(sgStackY).Children(func() {
						ui.Row(c).Gap(sgStackY).Children(func() {
							teamField(c.Key("f-link"), p, T("team.invite.link", ""), func() {
								g5Input(c.Key("tm-link"), p, &st.link, "https://relay.alma.now/c/…#code")
							}).Basis(0).Grow(1)
							teamField(c.Key("f-myname"), p, T("team.landing.yourName", ""), func() {
								g5Input(c.Key("tm-myname"), p, &st.myName, T("team.settings.howTeamSeesYou", ""))
							}).Width(156).Shrink(0)
						})
						teamField(c.Key("f-myemail"), p, T("team.settings.emailLabel", ""), func() {
							g5Input(c.Key("tm-myemail"), p, &st.myEmail, T("team.settings.staysOnMachineLong", ""))
						})
					})
				}
			}
			teamSection(c.Key("s-join"), p, last, title, hint, action, body)
		})
	}
	if isMember {
		sections = append(sections, func(last bool) { a.teamMembers(c, p, st, status, false, last) })
	}
	// n1: 0af7f614 DefaultModelSection, always the Card's last section
	sections = append(sections, func(last bool) { a.n1TeamDefaultModel(c, p, last) })

	sgStack(c, func() {
		sCard(c.Key("tm-card"), p, func() {
			ui.Column(c).Gap(sgFieldY).Children(func() {
				g5Hdr(c, p, siTeamUsers, T("team.settings.title", ""), sgInlineX)
				webSearchText(c, p, T("team.settings.intro", ""))
			})
			if st.err != "" {
				ui.Text(c, st.err).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
			}
			for i, sec := range sections {
				sec(i == len(sections)-1)
			}
		})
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

// teamSection is Section: border-t border-border/60 py-4 (last:pb-0); a
// title and truncating hint left, one action right, the body mt-3 below.
func teamSection(c *ui.Context, p *theme.Palette, last bool, title, hint string, action, body func()) {
	pb := float32(sgStackY)
	if last {
		pb = 0
	}
	ui.Column(c).Padding(sgStackY, 0, pb, 0).Border(1, p.Border.Alpha(0.6)).BorderWidth(1, 0, 0, 0).Children(func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Start).Gap(sgRowGapX).Children(func() {
			ui.Column(c).MinWidth(0).Shrink(1).Children(func() {
				ui.Text(c, title).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
				if hint != "" {
					ui.Text(c, hint).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
						MaxLines(1).Ellipsis("…").Margin(sgTextY, 0, 0, 0)
				}
			})
			if action != nil {
				ui.Row(c).Shrink(0).Children(action)
			}
		})
		if body != nil {
			ui.Column(c).Margin(sgStackY, 0, 0, 0).Children(body)
		}
	})
}

// teamField is Field: label.block.space-y-1, an xs muted caption over
// its control.
func teamField(c *ui.Context, p *theme.Palette, label string, fn func()) ui.Element {
	return ui.Column(c).Gap(sgFieldY).MinWidth(0).Children(func() {
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		fn()
	})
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
		resp, err := http.Get(fmt.Sprintf("https://gravatar.com/avatar/%s?s=%d&d=404", hash, px))
		if err == nil {
			if resp.StatusCode == 200 {
				if b, err := io.ReadAll(resp.Body); err == nil {
					img, _ = ui.DecodeImage(b)
					releaseBitmapPixels(img)
				}
			}
			resp.Body.Close()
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

func (a *App) teamProfile(c *ui.Context, p *theme.Palette, st *teamState, status *api.TeamStatus, last bool) {
	T := i18n.T
	me := status.Me
	curName, curEmail := me.Name, me.Email
	if st.meName != nil {
		curName = *st.meName
	}
	if st.meEmail != nil {
		curEmail = *st.meEmail
	}
	dirty := (st.meName != nil && strings.TrimSpace(*st.meName) != me.Name) || (st.meEmail != nil && strings.TrimSpace(*st.meEmail) != me.Email)
	action := func() {
		if g5Button(c.Key("tm-me-save"), p, g5Btn{v: g5Outline, sm: true, disabled: st.busy || !dirty || strings.TrimSpace(curName) == ""},
			T("common.save", "Save")).Clicked() {
			name, email := strings.TrimSpace(curName), strings.TrimSpace(curEmail)
			client := a.client
			a.teamRun(st, func() error { return client.TeamUpdateMe(a.ctx, name, email) }, func() { st.meName, st.meEmail = nil, nil })
		}
	}
	teamSection(c.Key("s-me"), p, last, T("team.settings.profileTitle", ""), T("team.settings.profileHint", ""), action, func() {
		// The avatar is as tall as the inputs and sits level with them,
		// below their labels.
		ui.Row(c).Gap(sgStackY).AlignItems(ui.End).Children(func() {
			n := curName
			if n == "" {
				n = "?"
			}
			a.teamAvatar(c.Key("me-av"), st, n, me.Avatar, swControlH)
			ui.Row(c).Grow(1).MinWidth(0).Gap(sgStackY).Children(func() {
				teamField(c.Key("f-me-name"), p, T("team.settings.name", ""), func() {
					v := curName
					g5Input(c.Key("tm-me-name"), p, &v, "")
					if v != curName {
						st.meName = &v
					}
				}).Basis(0).Grow(1)
				teamField(c.Key("f-me-email"), p, T("team.settings.emailLabel", ""), func() {
					v := curEmail
					g5Input(c.Key("tm-me-email"), p, &v, T("team.settings.staysOnMachine", ""))
					if v != curEmail {
						st.meEmail = &v
					}
				}).Basis(0).Grow(1)
			})
		})
	})
}

func (a *App) teamRelay(c *ui.Context, p *theme.Palette, st *teamState, status *api.TeamStatus, last bool) {
	T := i18n.T
	relay := status.Host.Relay
	client := a.client
	var hint string
	switch {
	case !relay.Enabled:
		hint = T("team.settings.relayOff", "")
	case !relay.SignedIn:
		hint = T("team.settings.relaySignInHint", "")
	case relay.State == "error":
		hint = T("team.settings.relayError", "")
		if e := teamStr(relay.LastError); e != "" {
			hint += " · " + e
		}
	case teamStr(relay.URL) != "":
		hint = teamStr(relay.AccountEmail)
		if relay.AccountEmail == nil {
			hint = T("team.settings.clientState.connected", "")
		}
	default:
		hint = T("team.common.connectingRelay", "")
	}
	action := func() {
		if sSwitch(c.Key("tm-relay"), p, T("team.settings.reachAnywhere", ""), relay.Enabled) && !st.busy {
			on := !relay.Enabled
			a.teamRun(st, func() error { return client.TeamSetRelay(a.ctx, on) }, nil)
		}
	}
	var body func()
	if relay.Enabled && !relay.SignedIn {
		body = func() {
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
	} else if u := teamStr(relay.URL); relay.Enabled && relay.SignedIn && u != "" {
		body = func() { a.teamCopyLine(c.Key("relay-url"), p, st, u, T("team.settings.copyRelayUrl", "")) }
	}
	teamSection(c.Key("s-relay"), p, last, T("team.settings.reachAnywhere", ""), hint, action, body)
}

func (a *App) teamInvite(c *ui.Context, p *theme.Palette, st *teamState, last bool) {
	T := i18n.T
	client := a.client
	teamSection(c.Key("s-invite"), p, last, T("team.settings.inviteTitle", ""), T("team.settings.inviteHint", ""), nil, func() {
		submit := func() {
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
		ui.Row(c).Gap(sgInlineX).Children(func() {
			in := g5Input(c.Key("tm-invite-name"), p, &st.inviteName, T("team.settings.inviteForPlaceholder", "")).Grow(1).MaxWidth(260)
			b := g5Button(c.Key("tm-invite-new"), p, g5Btn{v: g5Outline, sm: true, disabled: st.busy}, T("team.settings.newInvite", "")).Height(swControlH)
			if (in.Submitted() || b.Clicked()) && !st.busy {
				submit()
			}
		})
		// The open invites come last, under the new link (if any) — run on
		// every way out of this body.
		defer a.teamOpenInvites(c, p, st)
		inv := st.invite
		if inv == nil {
			return
		}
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
			if st.details {
				// grid-cols-[4rem_1fr] items-center gap-x-2, inside pt-1.
				ui.Column(c).Padding(sgTextY, 0, 0, 0).Children(func() {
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
		}).Margin(sgFieldY, 0, 0, 0)
	})
}

func (a *App) teamRefreshInvites(st *teamState) {
	if r, err := a.client.TeamInvites(a.ctx); err == nil {
		a.update(func() { st.invites = r })
	}
}

// teamOpenInvites lists the invites nobody has used yet, each with Revoke:
// a link handed out by mistake stops working at once (Discord: Lifesign).
func (a *App) teamOpenInvites(c *ui.Context, p *theme.Palette, st *teamState) {
	T := i18n.T
	client := a.client
	now := time.Now()
	var open []api.TeamInviteRow
	for _, inv := range st.invites {
		if inv.UsedBy != nil {
			continue
		}
		if t, err := time.Parse(time.RFC3339, inv.ExpiresAt); err == nil && t.Before(now) {
			continue
		}
		open = append(open, inv)
	}
	if len(open) == 0 {
		return
	}
	ui.Column(c.Key("open-invites")).Gap(sgTextY).Margin(sgFieldY, 0, 0, 0).Children(func() {
		ui.Text(c, T("team.settings.openInvites", "")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground)
		for _, inv := range open {
			inv := inv
			ui.Row(c.Key("oi-" + inv.ID)).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
				name := teamStr(inv.Name)
				fg := p.Foreground
				if name == "" {
					name, fg = T("team.settings.unnamedInvite", ""), p.MutedForeground
				}
				ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).TextColor(fg).MaxLines(1).Shrink(1)
				ui.Text(c, T("team.settings.inviteExpires", "", "date", teamShortDate(inv.ExpiresAt))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
				ui.Spacer(c)
				label := T("team.settings.revoke", "")
				b := ui.ButtonBase(c.Key("revoke")).Label(label).Disabled(st.busy)
				if b.Clicked() && !st.busy {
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
				}
				b.Children(func() {
					t := ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
					if b.Hovered() {
						t.Underline()
					}
				})
			})
		}
	})
}

func (a *App) teamMembers(c *ui.Context, p *theme.Palette, st *teamState, status *api.TeamStatus, organizer, last bool) {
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
	hint := T("team.settings.noMembers", "")
	if active > 0 {
		hint = teamPlural("team.settings.membersOnline", active, "online", online)
	}
	myID := teamStr(status.Client.MemberID)
	teamSection(c.Key("s-members"), p, last, T("team.members.title", ""), hint, nil, func() {
		sStack(c, sgTextY, func() {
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
			note := T("team.members.organizer", "")
			if organizer {
				note = T("team.members.organizerYou", "")
			}
			a.teamMemberRow(c.Key("org"), p, st, name, avatar, true, false, note, func(hover bool) {
				if !organizer && data != nil {
					a.teamSavePerson(c.Key("save"), p, st, data.Organizer.ID, data.Organizer.Name, hover)
				}
			})
			for _, m := range members {
				m := m
				revoked := m.Status == "revoked"
				var note string
				switch {
				case revoked:
					note = T("team.settings.revoked", "")
				case !organizer && m.ID == myID:
					note = T("team.members.you", "")
				case m.Online:
					note = T("team.members.online", "")
				default:
					note = T("team.members.away", "")
				}
				a.teamMemberRow(c.Key("m-"+m.ID), p, st, m.Name, m.Avatar, m.Online, revoked, note, func(hover bool) {
					if organizer || m.ID != myID {
						a.teamSavePerson(c.Key("save"), p, st, m.ID, m.Name, hover)
					}
					if organizer && m.Status == "active" {
						label := T("team.settings.revoke", "")
						b := ui.ButtonBase(c.Key("revoke")).Label(label).Disabled(st.busy)
						op := float32(0)
						if hover || b.Focused() {
							op = 1
						}
						b.Opacity(fadeValue(b, teamOpacityKey{}, op, hoverDuration))
						if b.Clicked() && !st.busy {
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
						b.Children(func() {
							t := ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
							if b.Hovered() {
								t.Underline()
							}
						})
					}
				})
			}
		})
	})
}

type teamOpacityKey struct{}

// teamMemberRow is MemberRow: avatar 22, the name, presence, the note and
// the row's actions, with the group hover's muted/40 background.
func (a *App) teamMemberRow(c *ui.Context, p *theme.Palette, st *teamState, name string, avatar *string, online, revoked bool, note string, action func(hover bool)) {
	row := ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Padding(sgIconX, sgInlineX).Margin(0, -sgInlineX).Radius(swCardRadius)
	hover := row.Hovered()
	if hover {
		row.Background(rowHover(p))
	}
	row.Children(func() {
		av := a.teamAvatar(c.Key("av"), st, name, avatar, 22)
		if revoked {
			av.Opacity(0.4)
		}
		nt := ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").MinWidth(0).Shrink(1)
		if revoked {
			nt.TextColor(p.MutedForeground).Strikethrough()
		}
		teamPresence(c, p, online && !revoked)
		ui.Text(c, note).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
		ui.Box(c).Grow(1)
		ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Shrink(0).Children(func() { action(hover) })
	})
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
// already a person record, else a hover-revealed UserPlus that saves them.
func (a *App) teamSavePerson(c *ui.Context, p *theme.Palette, st *teamState, memberID, name string, hover bool) {
	T := i18n.T
	if !st.peopleLoaded {
		return
	}
	for _, pp := range st.people {
		if pp.Frontmatter.TeamMemberID == memberID || pp.Name == name {
			ui.Icon(c, siTeamUserRoundCheck).Size(13, 13).TextColor(p.MutedForeground.Alpha(0.7)).Shrink(0).
				Tooltip(T("team.savePerson.inPeople", ""))
			return
		}
	}
	busy, errMsg := st.saving[memberID], st.saveErr[memberID]
	tip := T("team.savePerson.saveToPeople", "")
	if errMsg != "" {
		tip = errMsg
	}
	b := ui.ButtonBase(c).Label(T("team.savePerson.saveToPeople", "")).Radius(3.25).Tooltip(tip).Shrink(0)
	op := float32(0)
	if hover || b.Focused() || busy || errMsg != "" {
		op = 1
	}
	b.Opacity(fadeValue(b, teamOpacityKey{}, op, hoverDuration))
	fg := p.MutedForeground
	if b.Hovered() {
		fg = p.Foreground
	}
	if errMsg != "" {
		fg = p.Destructive
	}
	if b.Clicked() && !busy && a.client != nil {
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
	b.Children(func() {
		if busy {
			g5Spin(ui.Icon(c, siTeamLoaderCircle).Size(13, 13).TextColor(fg))
			return
		}
		ui.Icon(c, siTeamUserPlus).Size(13, 13).TextColor(fg)
	})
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

func (a *App) teamPolicy(c *ui.Context, p *theme.Palette, st *teamState, last bool) {
	T := i18n.T
	pol := st.policy
	if st.policySynced != pol {
		// useEffect([policy]): the fields follow each new policy.
		st.policySynced = pol
		st.topicsText = strings.Join(pol.Topics, "\n")
		st.perMember, st.perChannel = teamRateText(pol.Rate.PerMember), teamRateText(pol.Rate.PerChannel)
	}
	rate := func(pm, pc *int) map[string]any {
		return map[string]any{"rate": map[string]any{"perMember": pm, "perChannel": pc}}
	}
	modes := []struct{ mode, label, help string }{
		{"silent", "team.settings.modes.silent.label", "team.settings.modes.silent.help"},
		{"on_mention", "team.settings.modes.onMention.label", "team.settings.modes.onMention.help"},
		{"topics", "team.settings.modes.topics.label", "team.settings.modes.topics.help"},
	}
	teamSection(c.Key("s-policy"), p, last, T("team.settings.teamAlma", ""), T("team.settings.teamAlmaHint", ""), nil, func() {
		sStack(c, sgFieldY, func() {
			for _, m := range modes {
				m := m
				on := pol.Mode == m.mode
				b := ui.ButtonBase(c.Key("mode-" + m.mode)).Label(T(m.label, "")).Row().Gap(sgInlineX).AlignItems(ui.Start).Justify(ui.Start)
				if b.Clicked() && !on {
					a.teamSavePolicy(st, map[string]any{"mode": m.mode})
				}
				b.Children(func() {
					teamRadio(c, p, on).Margin(sgTextY, 0, 0, 0)
					ui.Column(c).MinWidth(0).Shrink(1).Children(func() {
						fg := p.Foreground.Alpha(0.8)
						if on {
							fg = p.Foreground
						}
						ui.Text(c, T(m.label, "")).FontSize(textSm).LineHeight(lhSm).TextColor(fg)
						ui.Text(c, T(m.help, "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					})
				})
			}
		})
		sStack(c, sgStackY, func() {
			teamField(c.Key("f-topics"), p, T("team.settings.topicsLabel", ""), func() {
				ta := ui.TextAreaBase(c.Key("tm-topics"), &st.topicsText).Placeholder("onboarding\nalma://project/…").
					PlaceholderColor(p.MutedForeground.Alpha(0.6)).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).
					MinHeight(2*16.25+13+2).Padding(sgFieldY, sgInputPadX).Radius(radiusMd).Border(1, p.Input)
				if p.Dark {
					ta.Background(p.Input.Alpha(0.3))
				}
				f := ta.Focused()
				if st.topicsFocus && !f {
					next := teamTopicsOf(st.topicsText)
					if strings.Join(next, "\n") != strings.Join(pol.Topics, "\n") {
						if next == nil {
							next = []string{}
						}
						a.teamSavePolicy(st, map[string]any{"topics": next})
					}
				}
				st.topicsFocus = f
			})
			ui.Column(c).Gap(sgFieldY).Children(func() {
				ui.Text(c, T("team.settings.answersPerHour", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
					rateIn := func(key string, v *string, focus *bool, aria string, blur func()) ui.Element {
						in := g5Input(c.Key(key), p, v, "∞").Width(65).Tooltip("")
						_ = aria
						*v = teamDigits(*v)
						f := in.Focused()
						if *focus && !f {
							blur()
						}
						*focus = f
						return in
					}
					muted := func(s string) {
						ui.Text(c, s).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
					}
					rateIn("tm-pm", &st.perMember, &st.pmFocus, T("team.settings.answersPerMemberAria", ""), func() {
						if v := teamRateOf(st.perMember); !teamRateEq(v, pol.Rate.PerMember) {
							a.teamSavePolicy(st, rate(v, pol.Rate.PerChannel))
						}
					})
					muted(T("team.settings.perMember", ""))
					rateIn("tm-pc", &st.perChannel, &st.pcFocus, T("team.settings.answersPerChannelAria", ""), func() {
						if v := teamRateOf(st.perChannel); !teamRateEq(v, pol.Rate.PerChannel) {
							a.teamSavePolicy(st, rate(pol.Rate.PerMember, v))
						}
					}).Margin(0, 0, 0, sgStackY)
					muted(T("team.settings.perChannel", ""))
				})
			})
		}).Margin(sgStackY, 0, 0, 0)
	})
}

// teamRadio is RadioGroupItem: size-4 rounded-full border-input
// shadow-xs, a size-2 fill-primary dot when checked.
func teamRadio(c *ui.Context, p *theme.Palette, on bool) ui.Element {
	r := ui.Box(c).Size(13, 13).Radius(6.5).Border(1, p.Input).
		Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
	if p.Dark {
		r.Background(p.Input.Alpha(0.3))
	}
	return r.Children(func() {
		if on {
			// lucide Circle r=10 with its 2px stroke, at size-2.
			ui.Box(c).Size(5.96, 5.96).Radius(2.98).Background(p.Primary)
		}
	})
}

func (a *App) teamChannels(c *ui.Context, p *theme.Palette, st *teamState, last bool) {
	T := i18n.T
	client := a.client
	teamSection(c.Key("s-channels"), p, last, T("team.rail.channels", ""), T("team.settings.channelsHint", ""), nil, func() {
		sStack(c, sgTextY, func() {
			for _, ch := range st.channels {
				ui.Row(c.Key(ch.ThreadID)).Gap(sgInlineX).AlignItems(ui.Center).Padding(sgIconX, sgInlineX).Margin(0, -sgInlineX).Children(func() {
					ui.Text(c, "#"+ch.Name).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").MinWidth(0).Shrink(1)
					ui.Text(c, teamPlural("team.settings.posts", ch.MessageCount)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
				})
			}
		})
		ui.Row(c).Gap(sgInlineX).Margin(sgFieldY, 0, 0, 0).Children(func() {
			name := strings.TrimSpace(st.channelName)
			in := g5Input(c.Key("tm-channel"), p, &st.channelName, T("team.settings.newChannelPlaceholder", "")).Grow(1).MaxWidth(260)
			b := g5Button(c.Key("tm-channel-create"), p, g5Btn{v: g5Outline, sm: true, disabled: st.busy || name == ""}, T("common.create", "Create")).
				Height(swControlH)
			if (in.Submitted() || b.Clicked()) && name != "" && !st.busy {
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
