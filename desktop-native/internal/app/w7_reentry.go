package app

// w7: re-entry reloads for Channels (Email, ChannelWorkspaceBindings) and
// People. Origin keys each Settings section by tab and Radix TabsContent
// unmounts the inactive channel tab, so entering Channels, switching its
// sub-tab, or following a channels#<tab> deep link mounts the shown tab
// afresh: component state (forms, filter, expanded row, binding inputs)
// starts over and its SWR data revalidates while the cached data stays.

// w7ChTrack is what the Channels page drew last frame.
type w7ChTrack struct {
	tab     string
	remount bool
}

var w7ChSeen = map[*chState]*w7ChTrack{}

func w7ChTrackOf(st *chState) *w7ChTrack {
	t := w7ChSeen[st]
	if t == nil {
		t = &w7ChTrack{}
		w7ChSeen[st] = t
	}
	return t
}

// w7ChainEnter adds fn to tab's a2Enter hook, after any hook already there.
func w7ChainEnter(tab string, fn func(a *App)) {
	prev := a2Enter[tab]
	a2Enter[tab] = func(a *App) {
		if prev != nil {
			prev(a)
		}
		fn(a)
	}
}

func init() {
	// ChannelsSettings: useState(() => peekPendingChannelTab() ?? 'telegram')
	// on every mount; a deep link (a2TakeAnchor, after this) picks the tab.
	w7ChainEnter("channels", func(a *App) {
		if !a.a2Visited("channels") {
			return
		}
		st := pageState[chState](&a.sw, "channels")
		st.tab = "telegram"
		w7ChTrackOf(st).remount = true
	})
	// PeopleSettings keeps its list in useState: a remount shows the
	// loading state and fetches again.
	w7ChainEnter("people", func(a *App) {
		if a.a2Visited("people") {
			delete(a.sw.pages, "people")
		}
	})
}

// w7ChAnchor is a2TakeAnchor's channels#<tab> deep link: the tab mounts
// afresh even when it is already the one shown.
func (a *App) w7ChAnchor(id string) {
	if a2ChannelAnchors[id] {
		w7ChTrackOf(pageState[chState](&a.sw, "channels")).remount = true
	}
}

// w7ChFrame runs at the top of settingsChannels: a sub-tab that was just
// switched to (or re-entered) remounts.
func (a *App) w7ChFrame(st *chState) {
	t := w7ChTrackOf(st)
	if t.tab == st.tab && !t.remount {
		return
	}
	first := t.tab == "" && !t.remount
	t.tab, t.remount = st.tab, false
	if first {
		return // the first mount loads on its own
	}
	a.w7ChRemount(st, st.tab)
}

// w7ChRemount starts the shown channel tab over.
func (a *App) w7ChRemount(st *chState, tab string) {
	// ChannelWorkspaceBindings: fresh inputs; useWorkspaces and the
	// known-channels SWR (10s dedupe) revalidate.
	st.wsAsked = false
	for platform, b := range st.binds {
		if platform != tab {
			continue
		}
		b.input, b.workspace, b.prompt = "", "", ""
		b.editKey, b.editDraft = "", ""
		b.chanOpen, b.chanSearch, b.chanFocused = false, "", false
		b.adding = false
		if b.asked {
			a.chLoadKnown(b, platform)
		}
	}
	if tab != "email" {
		return
	}
	em := &st.em
	if !em.formInit {
		return // never drawn: chEmail sets up and loads on its own
	}
	em.showAdd, em.form = false, chNewEmailForm()
	em.formBusy, em.formError, em.formResult, em.checkingID = "", "", "", ""
	em.expanded, em.detail, em.itemBusy, em.itemError = "", nil, "", ""
	if em.filter != "pending" {
		// useState('pending'): a different SWR key, loading until it lands.
		em.filter, em.inboxLoading = "pending", true
	}
	if em.asked && a.client != nil {
		a.chEmailLoadAccounts(em)
		a.chEmailLoadInbox(em)
	}
}
