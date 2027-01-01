package app

import (
	"bytes"
	"fmt"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// TestSidebarDeduplicatesRoomsAndBotDMs verifies that room threads and enabled
// non-default bot 1:1 DM threads are excluded from the sidebar chat lists
// (Simple, Projects/Chats, GTD) so they are not duplicated beneath Bots/Rooms,
// while disabled bot DMs and ordinary chats stay visible (aligned with iOS
// BotsSidebar.cardThreadIds).
func TestSidebarDeduplicatesRoomsAndBotDMs(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	strPtr := func(s string) *string { return &s }
	now := time.Now().UTC()
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	for _, mode := range []string{"", "project", "gtd"} {
		a, _ := liveApp()
		a.client = api.NewClient(srv.URL)
		a.sidebarMode = mode
		a.sidebarShown = true
		a.settingsTree = map[string]any{
			"ui": map[string]any{sbBotsUIKey: map[string]any{"bots": true, "rooms": true}},
		}
		a.sb.workspaces = []api.Workspace{
			{ID: "ws-default", Name: "Default", IsDefault: true},
		}
		a.sb.wsAsked, a.sb.wsLoaded = true, true
		a.sb.pers = sbPersonal{id: "t-alma", asked: true}
		a.threads = []api.Thread{
			{ID: "t-alma", Title: "Alma", WorkspaceID: strPtr("ws-default"), UpdatedAt: at(1 * time.Minute)},
			{ID: "t-room-1", Title: "Alma、Designer 和 Product Manager", WorkspaceID: strPtr("ws-default"), UpdatedAt: at(2 * time.Minute)},
			{ID: "t-room-2", Title: "all", WorkspaceID: strPtr("ws-default"), UpdatedAt: at(3 * time.Minute)},
			{ID: "t-dm-pm", Title: "Product Manager", WorkspaceID: strPtr("ws-default"), UpdatedAt: at(4 * time.Minute)},
			{ID: "t-dm-off", Title: "Archived Bot DM", WorkspaceID: strPtr("ws-default"), UpdatedAt: at(5 * time.Minute)},
			{ID: "t-tg", Title: "Telegram: yetone", WorkspaceID: strPtr("ws-default"), UpdatedAt: at(6 * time.Minute)},
		}
		a.bots.loaded = true
		a.bots.bots = []api.BotProfile{
			{ID: "b-alma", Slug: "alma", Name: "Alma", IsDefault: true, Enabled: true, DmThreadID: strPtr("t-alma")},
			{ID: "b-designer", Slug: "designer", Name: "Designer", Enabled: true},
			{ID: "b-pm", Slug: "pm", Name: "Product Manager", Enabled: true, DmThreadID: strPtr("t-dm-pm")},
			{ID: "b-off", Slug: "off", Name: "Disabled Bot", Enabled: false, DmThreadID: strPtr("t-dm-off")},
		}
		a.bots.rooms = []api.BotRoom{
			{ThreadID: "t-room-1", Title: "Alma、Designer 和 Product Manager"},
			{ThreadID: "t-room-2", Title: "all"},
		}
		a.sbTouch()

		vis := a.sbVisible()
		got := map[string]bool{}
		for _, ti := range vis {
			got[a.threads[ti].ID] = true
		}
		for _, hidden := range []string{"t-alma", "t-room-1", "t-room-2", "t-dm-pm"} {
			if got[hidden] {
				t.Fatalf("mode %q: %s should be hidden from sbVisible(), got %v", mode, hidden, got)
			}
		}
		for _, kept := range []string{"t-tg", "t-dm-off"} {
			if !got[kept] {
				t.Fatalf("mode %q: %s should remain in sbVisible(), got %v", mode, kept, got)
			}
		}

		// When Project mode renders, Chats only lists non-duplicate threads;
		// each room and bot name appears once (in Bots/Rooms), not twice.
		if mode == "project" {
			tt := ui.NewTester(a.View, 1100, 900)
			for range 6 {
				tt.Advance(16 * time.Millisecond)
				tt.Frame()
			}
			// FindAll returns [button-label, text-node] = 2 hits per row.
			if rs := tt.FindAll("all"); len(rs) > 2 {
				t.Fatalf("room 'all' rendered more than once: %d hits (%v)", len(rs), rs)
			}
			if rs := tt.FindAll("Product Manager"); len(rs) > 2 {
				t.Fatalf("bot 'Product Manager' rendered more than once: %d hits (%v)", len(rs), rs)
			}
			if !tt.HasText("Telegram: yetone") {
				t.Fatalf("expected regular chat 'Telegram: yetone' in Chats group")
			}
		}
	}
}

// TestSidebarWholeListScrollsAndStickyNeverOverlaps reproduces the screen
// recording: Alma card, Bots and Rooms must scroll out of view with the list
// instead of staying pinned on top, and the sticky project header must stay
// horizontally aligned with list headers and push up cleanly above the next
// project header (diag-test) instead of overlapping it.
func TestSidebarWholeListScrollsAndStickyNeverOverlaps(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	strPtr := func(s string) *string { return &s }
	now := time.Now().UTC()
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	a, _ := liveApp()
	a.client = api.NewClient(srv.URL)
	a.sidebarMode = "project"
	a.sidebarShown = true
	a.themeSetting = "dark"
	a.settingsTree = map[string]any{
		"general": map[string]any{"theme": "dark"},
		"ui": map[string]any{
			sbBotsUIKey:           map[string]any{"bots": true, "rooms": true},
			"projectSidebarOrder": []any{sbUncat, "ws-diag", "ws-default", "ws-extra"},
		},
	}
	a.sb.workspaces = []api.Workspace{
		{ID: "ws-diag", Name: "diag-test"},
		{ID: "ws-default", Name: "Default", IsDefault: true},
		{ID: "ws-extra", Name: "alma-docs"},
		{ID: "ws-site", Name: "alma-site"},
		{ID: "ws-relay", Name: "alma-relay"},
	}
	a.sb.projCollapsed = map[string]bool{"ws-diag": true}
	a.sb.wsAsked, a.sb.wsLoaded = true, true
	a.sb.pers = sbPersonal{id: "t-alma", asked: true}
	a.current = "t-alma"

	a.threads = []api.Thread{
		{ID: "t-alma", Title: "Alma", UpdatedAt: at(1 * time.Minute)},
		{ID: "t-u1", Title: "alma-server CPU spike", UpdatedAt: at(2 * time.Hour)},
		{ID: "t-u2", Title: "funny issue", UpdatedAt: at(4 * time.Hour)},
		{ID: "t-u3", Title: "keychain-db lock fix", UpdatedAt: at(6 * time.Hour)},
		{ID: "t-u4", Title: "restore 3 tabs", UpdatedAt: at(8 * time.Hour)},
		{ID: "t-u5", Title: "test", UpdatedAt: at(10 * time.Hour)},
		{ID: "t-u6", Title: "older thread 6", UpdatedAt: at(12 * time.Hour)},
		{ID: "t-u7", Title: "older thread 7", UpdatedAt: at(14 * time.Hour)},
		{ID: "t-u8", Title: "older thread 8", UpdatedAt: at(16 * time.Hour)},
		{ID: "t-diag-1", Title: "diag thread", WorkspaceID: strPtr("ws-diag"), UpdatedAt: at(20 * time.Hour)},
		{ID: "t-room-1", Title: "Alma、Designer 和 Product Manager", WorkspaceID: strPtr("ws-default"), UpdatedAt: at(3 * time.Hour)},
		{ID: "t-room-2", Title: "all", WorkspaceID: strPtr("ws-default"), UpdatedAt: at(5 * time.Hour)},
		{ID: "t-room-3", Title: "All", WorkspaceID: strPtr("ws-default"), UpdatedAt: at(7 * time.Hour)},
		{ID: "t-dm-pm", Title: "Product Manager", WorkspaceID: strPtr("ws-default"), UpdatedAt: at(9 * time.Hour)},
		{ID: "t-tg", Title: "Telegram: yetone", WorkspaceID: strPtr("ws-default"), UpdatedAt: at(5 * time.Hour)},
		{ID: "t-chat-2", Title: "Weekend notes", WorkspaceID: strPtr("ws-default"), UpdatedAt: at(13 * time.Hour)},
		{ID: "t-chat-3", Title: "Travel checklist", WorkspaceID: strPtr("ws-default"), UpdatedAt: at(15 * time.Hour)},
		{ID: "t-e1", Title: "Sidebar guide", WorkspaceID: strPtr("ws-extra"), UpdatedAt: at(17 * time.Hour)},
		{ID: "t-e2", Title: "Release notes", WorkspaceID: strPtr("ws-extra"), UpdatedAt: at(18 * time.Hour)},
		{ID: "t-e3", Title: "Icon audit", WorkspaceID: strPtr("ws-extra"), UpdatedAt: at(19 * time.Hour)},
		{ID: "t-e4", Title: "Dark theme tokens", WorkspaceID: strPtr("ws-extra"), UpdatedAt: at(21 * time.Hour)},
		{ID: "t-e5", Title: "Shortcut map", WorkspaceID: strPtr("ws-extra"), UpdatedAt: at(22 * time.Hour)},
	}
	// Projects enough below diag-test for it to reach the top of the list.
	for i := range 10 {
		a.threads = append(a.threads, api.Thread{ID: fmt.Sprintf("t-p%d", i), Title: fmt.Sprintf("project chat %d", i),
			WorkspaceID: strPtr([]string{"ws-site", "ws-relay"}[i%2]), UpdatedAt: at(time.Duration(30+i) * time.Hour)})
	}
	a.bots.loaded = true
	a.bots.bots = []api.BotProfile{
		{ID: "b-alma", Slug: "alma", Name: "Alma", Color: "#888888", IsDefault: true, Enabled: true, DmThreadID: strPtr("t-alma")},
		{ID: "b-designer", Slug: "designer", Name: "Designer", Color: "#e879a8", Enabled: true},
		{ID: "b-pm", Slug: "pm", Name: "Product Manager", Color: "#7c8cf8", Enabled: true, DmThreadID: strPtr("t-dm-pm")},
	}
	a.bots.rooms = []api.BotRoom{
		{ThreadID: "t-room-1", Title: "Alma、Designer 和 Product Manager", Members: make([]api.BotRoomMember, 3)},
		{ThreadID: "t-room-2", Title: "all", Members: make([]api.BotRoomMember, 3)},
		{ThreadID: "t-room-3", Title: "All", Members: make([]api.BotRoomMember, 3)},
	}
	a.sbTouch()

	// Compact window height (520) so sidebar must scroll through Bots, Rooms,
	// Chats, diag-test, and the other projects.
	tt := ui.NewTester(a.View, 1000, 520)
	tt.SetScale(2)
	tt.SetDark(true)
	step := func(n int) {
		for range n {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	step(10)

	shotDir := os.Getenv("ALMA_SIDEBAR_SHOTS")
	saveShot := func(name string) {
		if shotDir == "" {
			return
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(shotDir, name+".png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	botsAtTop, ok := tt.Find("Bots")
	if !ok {
		t.Fatal("Bots header not found at scroll Y=0")
	}
	uncatBefore, ok := tt.Find("Chats")
	if !ok {
		t.Fatal("Chats header not found at scroll Y=0")
	}
	saveShot("sidebar-scroll-0-top")

	// 1) Scrolling with the pointer directly over Bots must scroll the sidebar
	// and move Bots upward (not stay pinned!).
	tt.Scroll(botsAtTop.X+botsAtTop.W/2, botsAtTop.Y+botsAtTop.H/2, 0, 140)
	step(6)
	if a.sb.mo.projScroll.Y <= 0 {
		t.Fatalf("scrolling over Bots did not scroll sidebar (projScroll.Y=%.1f)", a.sb.mo.projScroll.Y)
	}
	if botsAfter, ok := tt.Find("Bots"); ok && botsAfter.Y >= botsAtTop.Y-50 {
		t.Fatalf("Bots stayed pinned instead of scrolling up: before=%.1f after=%.1f", botsAtTop.Y, botsAfter.Y)
	}
	if a.sb.mo.x.sticky != "" {
		t.Fatalf("sticky header %q activated while Bots/Rooms were still scrolling out", a.sb.mo.x.sticky)
	}

	// 2) Scroll down into Chats so Bots & Rooms scroll completely off
	// the top and Chats pins as sticky header — horizontally aligned
	// with its unpinned X (no 8px left shift).
	a.sb.mo.projScroll.Y = uncatBefore.Y - a.sb.mo.x.listB.Y + 45
	step(8)
	listTop := a.sb.mo.x.listB.Y
	if r, ok := tt.Find("Bots"); ok && r.Y+r.H > listTop {
		t.Fatalf("Bots still visible inside viewport: bottom=%.1f > listTop=%.1f (scrollY=%.1f)", r.Y+r.H, listTop, a.sb.mo.projScroll.Y)
	}
	if r, ok := tt.Find("Rooms"); ok && r.Y+r.H > listTop {
		t.Fatalf("Rooms still visible inside viewport: bottom=%.1f > listTop=%.1f (scrollY=%.1f)", r.Y+r.H, listTop, a.sb.mo.projScroll.Y)
	}
	if a.sb.mo.x.sticky != "ws-default" {
		t.Fatalf("expected Chats sticky, got %q", a.sb.mo.x.sticky)
	}
	uncatSticky, ok := tt.Find("Chats")
	if !ok {
		t.Fatal("sticky Chats header not found")
	}
	if math.Abs(float64(uncatSticky.X-uncatBefore.X)) > 1.0 {
		t.Fatalf("sticky header shifted horizontally: unpinned X=%.1f, sticky X=%.1f", uncatBefore.X, uncatSticky.X)
	}
	if !tt.HasText("Telegram: yetone") {
		t.Fatalf("Chats should list the channel chat; texts=%q", tt.Texts())
	}
	saveShot("sidebar-scroll-1-sticky")

	// 3) Scroll further so diag-test approaches the top edge — sticky
	// Chats must push up and NEVER overlap diag-test.
	diagR, ok := tt.Find("diag-test")
	if !ok {
		t.Fatal("diag-test not found")
	}
	// Put diag-test ~16px below list top (halfway through sticky header height).
	a.sb.mo.projScroll.Y += (diagR.Y - a.sb.mo.x.listB.Y) - 16
	step(8)
	diagMid, ok := tt.Find("diag-test")
	if !ok {
		t.Fatal("diag-test missing during sticky push")
	}
	if a.sb.mo.x.sticky != "ws-default" || a.sb.mo.x.stickyPush <= 0 {
		t.Fatalf("expected sticky=Chats with stickyPush > 0 when diag-test (y=%.1f) enters sticky band (listTop=%.1f), got sticky=%q push=%.1f", diagMid.Y, a.sb.mo.x.listB.Y, a.sb.mo.x.sticky, a.sb.mo.x.stickyPush)
	}
	if uncatPushed, ok := tt.Find("Chats"); ok {
		if uncatPushed.Y+uncatPushed.H > diagMid.Y+1 {
			t.Fatalf("sticky Chats (bottom=%.1f) overlaps diag-test (top=%.1f)", uncatPushed.Y+uncatPushed.H, diagMid.Y)
		}
	}
	saveShot("sidebar-scroll-2-push")

	// 4) Scroll to the bottom: the last project shows, with zero duplicated
	// room/bot rows.
	a.sb.mo.projScroll.Y = 10000
	step(8)
	if !tt.HasText("alma-relay") {
		t.Fatalf("expected the last project at bottom; texts=%q", tt.Texts())
	}
	for _, dup := range []string{"all", "Product Manager"} {
		if r, ok := tt.Find(dup); ok && r.Y+r.H > a.sb.mo.x.listB.Y {
			t.Fatalf("room or bot DM %q duplicated in viewport at bottom (rect=%+v, listTop=%.1f)", dup, r, a.sb.mo.x.listB.Y)
		}
	}
	saveShot("sidebar-scroll-3-bottom")
}

// TestSidebarScrollsTopSectionInSimpleAndGTD checks that Simple and GTD modes
// also scroll Alma card, Bots and Rooms with the rest of the list.
func TestSidebarScrollsTopSectionInSimpleAndGTD(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	now := time.Now().UTC()
	for _, mode := range []string{"", "gtd"} {
		a, _ := liveApp()
		a.client = api.NewClient(srv.URL)
		a.sidebarMode = mode
		a.sidebarShown = true
		a.settingsTree = map[string]any{
			"ui": map[string]any{
				sbBotsUIKey:          map[string]any{"bots": true, "rooms": true},
				"gtdSidebarSections": map[string]any{"inbox": true},
			},
		}
		a.sbInit()
		a.sb.gtdOpen["inbox"] = true
		a.sb.pers = sbPersonal{id: "t-alma", asked: true}
		a.threads = []api.Thread{{ID: "t-alma", Title: "Alma", UpdatedAt: now.Format(time.RFC3339)}}
		for i := range 25 {
			a.threads = append(a.threads, api.Thread{
				ID:        "th-" + string(rune('a'+i)),
				Title:     "Chat " + string(rune('A'+i)),
				UpdatedAt: now.Add(-time.Duration(i+1) * time.Minute).Format(time.RFC3339),
			})
		}
		a.bots.loaded = true
		a.bots.bots = []api.BotProfile{
			{ID: "b-alma", Slug: "alma", Name: "Alma", IsDefault: true, Enabled: true},
			{ID: "b-writer", Slug: "writer", Name: "Writer", Enabled: true},
		}
		a.bots.rooms = []api.BotRoom{{ThreadID: "r1", Title: "Design room"}}
		a.sbTouch()

		tt := ui.NewTester(a.View, 1000, 480)
		for range 6 {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
		botsBefore, ok := tt.Find("Bots")
		if !ok {
			t.Fatalf("mode %q: Bots not found", mode)
		}
		tt.Scroll(botsBefore.X+botsBefore.W/2, botsBefore.Y+botsBefore.H/2, 0, 260)
		for range 6 {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
		if botsAfter, ok := tt.Find("Bots"); ok && botsAfter.Y >= botsBefore.Y-50 {
			t.Fatalf("mode %q: Bots stayed pinned instead of scrolling up (before=%.1f after=%.1f)", mode, botsBefore.Y, botsAfter.Y)
		}
	}
}
