package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestBpgParseCardMetaAndRewriteAssets(t *testing.T) {
	a := &App{client: api.NewClient("http://127.0.0.1:23001")}
	pt := &api.Part{
		Type:       "tool-widgetRenderer",
		ToolCallID: "card_abc_v2",
		State:      "output-available",
		Input:      json.RawMessage(`{"title":"Sugar Frost","description":"New cookie track","html":"<img src=\"./assets/a1b2-track.png\">","cardId":"card_abc","version":2}`),
	}
	in := a.bpgParse("k1", pt)
	if in.title != "Sugar Frost" || in.cardID != "card_abc" || in.version != 2 || in.seamless {
		t.Fatalf("unexpected bpgInput: %+v", in)
	}
	got := a.bpgRewriteCardAssets(in.html, in.cardID)
	want := `<img src="http://127.0.0.1:23001/api/cards/card_abc/assets/a1b2-track.png">`
	if got != want {
		t.Fatalf("rewrote %q, want %q", got, want)
	}
}

func TestBotIMRecognizesWidgetCards(t *testing.T) {
	msg := &api.Message{ID: "m1"}
	msg.Message.Role = "assistant"
	msg.Message.Parts = []api.Part{
		{
			Type:       "tool-widgetRenderer",
			ToolCallID: "card_1_v1",
			State:      "output-available",
			Input:      json.RawMessage(`{"title":"Scene 1","html":"<div>ok</div>","cardId":"card_1","version":1}`),
		},
	}
	if !botIMVisible(msg) {
		t.Fatalf("expected botIMVisible=true for widget-only assistant message")
	}
	if len(botIMWidgets(msg)) != 1 {
		t.Fatalf("expected 1 bot IM widget, got %d", len(botIMWidgets(msg)))
	}
	row := &botIMRow{msg: msg}
	if pct := botIMBodyPct(row); pct != 92 {
		t.Fatalf("botIMBodyPct = %v, want 92", pct)
	}
}

func TestCardSharesOnEventSyncsPublishAndRevoke(t *testing.T) {
	a := &App{}
	a.cardSharesOnEvent(api.Event{
		Type: "card_share_updated",
		Data: json.RawMessage(`{"sourceKey":"card:card_1","slug":"abc12345","revoked":false,"share":{"sourceKey":"card:card_1","slug":"abc12345","shareUrl":"https://share.alma.now/s/abc12345","title":"Scene 1","visibility":"passcode","viewCount":7,"publishedHash":"aaa","currentHash":"bbb"}}`),
	})
	st := a.cardShares()
	got := st.shares["card:card_1"]
	if got == nil || got.ShareURL != "https://share.alma.now/s/abc12345" || got.ViewCount != 7 || got.Visibility != "passcode" || got.CurrentHash != "bbb" {
		t.Fatalf("share missing/mismatched after publish event: %+v", got)
	}
	if len(st.list) != 1 {
		t.Fatalf("list len = %d, want 1", len(st.list))
	}
	a.cardSharesOnEvent(api.Event{
		Type: "card_share_updated",
		Data: json.RawMessage(`{"sourceKey":"card:card_1","slug":"abc12345","revoked":true}`),
	})
	if st.shares["card:card_1"] != nil || len(st.list) != 0 {
		t.Fatalf("share not removed after revoke event: shares=%v list=%v", st.shares, st.list)
	}
}

func TestCardShareOutdatedDetection(t *testing.T) {
	rawHTML := "<div>Hello world</div>"
	sum := sha256.Sum256([]byte(rawHTML))
	rawHash := hex.EncodeToString(sum[:])

	if cardShareIsOutdated(nil, &bpgInput{html: rawHTML}, bpgCardMeta{}) {
		t.Fatalf("nil share should not be outdated")
	}
	if cardShareIsOutdated(&api.CardShare{PublishedHash: ""}, &bpgInput{html: rawHTML}, bpgCardMeta{}) {
		t.Fatalf("empty publishedHash should not be outdated")
	}

	// Card with cardId uses CurrentHash vs PublishedHash.
	cardMeta := bpgCardMeta{cardID: "card_123"}
	if cardShareIsOutdated(&api.CardShare{PublishedHash: "h1", CurrentHash: "h1"}, &bpgInput{html: rawHTML}, cardMeta) {
		t.Fatalf("matching currentHash should not be outdated")
	}
	if !cardShareIsOutdated(&api.CardShare{PublishedHash: "h1", CurrentHash: "h2"}, &bpgInput{html: rawHTML}, cardMeta) {
		t.Fatalf("differing currentHash should be outdated")
	}
	if cardShareIsOutdated(&api.CardShare{PublishedHash: "h1"}, &bpgInput{html: rawHTML}, cardMeta) {
		t.Fatalf("card with cardId and empty currentHash should not falsely report outdated")
	}

	// Raw HTML widget without cardId compares SHA-256 of in.html with PublishedHash.
	if cardShareIsOutdated(&api.CardShare{PublishedHash: rawHash}, &bpgInput{html: rawHTML}, bpgCardMeta{}) {
		t.Fatalf("matching raw HTML sha256 should not be outdated")
	}
	if !cardShareIsOutdated(&api.CardShare{PublishedHash: rawHash}, &bpgInput{html: "<div>Updated</div>"}, bpgCardMeta{}) {
		t.Fatalf("changed raw HTML should be outdated")
	}

	// Herdr widget with rewritten asset URLs should not falsely report outdated when CurrentHash is empty.
	herdrHTML := `<img src="http://127.0.0.1:23001/api/cards/herdr/asset?pane=w1&path=a.html&ref=shot.png">`
	if cardShareIsOutdated(&api.CardShare{PublishedHash: "bundlehash"}, &bpgInput{html: herdrHTML}, bpgCardMeta{herdrPath: "a.html"}) {
		t.Fatalf("herdr widget with rewritten local asset URLs should not falsely report outdated")
	}
}

func TestCardSharePatchPayloadShapingAndRefresh(t *testing.T) {
	type captured struct {
		method string
		path   string
		query  string
		body   map[string]any
	}
	var last captured
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last = captured{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery}
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &last.body)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPatch && r.URL.Path == "/api/cards/share":
			vis := "unlisted"
			if p, ok := last.body["passcode"].(string); ok && p != "" {
				vis = "passcode"
			}
			_ = json.NewEncoder(w).Encode(api.CardShare{
				SourceKey:  "card:1",
				Slug:       "slug1",
				ShareURL:   "https://share.alma.now/s/slug1",
				Visibility: vis,
				ViewCount:  5,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/cards/shares":
			_ = json.NewEncoder(w).Encode(api.CardShareList{
				ServerURL: "https://share.alma.now",
				Shares: []*api.CardShare{{
					SourceKey:     "card:1",
					Slug:          "slug1",
					ShareURL:      "https://share.alma.now/s/slug1",
					PublishedHash: "pub",
					CurrentHash:   "cur",
					Visibility:    "passcode",
					ViewCount:     12,
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := api.NewClient(srv.URL)
	ctx := context.Background()

	// 1. Set passcode: includes "passcode", omits "expiresInDays".
	sh, err := client.UpdateCardSharePasscode(ctx, "card:1", "slug1", "secret123")
	if err != nil {
		t.Fatalf("UpdateCardSharePasscode set: %v", err)
	}
	if sh.Visibility != "passcode" {
		t.Fatalf("visibility = %q, want passcode", sh.Visibility)
	}
	if last.body["passcode"] != "secret123" {
		t.Fatalf("passcode payload = %#v", last.body)
	}
	if _, hasExp := last.body["expiresInDays"]; hasExp {
		t.Fatalf("set passcode should omit expiresInDays, got %#v", last.body)
	}

	// 2. Remove passcode: includes "passcode": "", omits "expiresInDays".
	sh, err = client.UpdateCardSharePasscode(ctx, "card:1", "slug1", "")
	if err != nil {
		t.Fatalf("UpdateCardSharePasscode clear: %v", err)
	}
	if sh.Visibility != "unlisted" {
		t.Fatalf("visibility = %q, want unlisted", sh.Visibility)
	}
	val, hasPass := last.body["passcode"]
	if !hasPass || val != "" {
		t.Fatalf("clear passcode must explicitly send empty string, got %#v", last.body)
	}
	if _, hasExp := last.body["expiresInDays"]; hasExp {
		t.Fatalf("clear passcode should omit expiresInDays, got %#v", last.body)
	}

	// 3. Set expiry = 0 (never): includes "expiresInDays": 0, omits "passcode".
	if _, err := client.UpdateCardShareExpiry(ctx, "card:1", "slug1", 0); err != nil {
		t.Fatalf("UpdateCardShareExpiry(0): %v", err)
	}
	expVal, hasExp := last.body["expiresInDays"]
	if !hasExp || expVal != float64(0) {
		t.Fatalf("expiresInDays=0 must be explicitly serialized, got %#v", last.body)
	}
	if _, hasPass := last.body["passcode"]; hasPass {
		t.Fatalf("update expiry should omit passcode, got %#v", last.body)
	}

	// 4. Refresh shares passes ?refresh=1 and parses viewCount/currentHash/visibility.
	list, err := client.ListCardSharesRefresh(ctx, true)
	if err != nil {
		t.Fatalf("ListCardSharesRefresh(true): %v", err)
	}
	if last.query != "refresh=1" {
		t.Fatalf("query = %q, want refresh=1", last.query)
	}
	if len(list.Shares) != 1 || list.Shares[0].ViewCount != 12 || list.Shares[0].CurrentHash != "cur" || list.Shares[0].Visibility != "passcode" {
		t.Fatalf("unexpected share list: %+v", list.Shares)
	}

	// 5. Non-refresh omits query parameter.
	if _, err := client.ListCardSharesRefresh(ctx, false); err != nil {
		t.Fatalf("ListCardSharesRefresh(false): %v", err)
	}
	if last.query != "" {
		t.Fatalf("query = %q, want empty", last.query)
	}
}

func TestCardShareConfigAPIClient(t *testing.T) {
	var gotMethod string
	var gotBody map[string]any
	cfg := api.CardShareConfig{
		ShareServerURL:        "https://share.alma.now",
		DefaultShareServerURL: "https://share.alma.now",
		HasToken:              false,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/cards/config" {
			http.NotFound(w, r)
			return
		}
		gotMethod = r.Method
		gotBody = nil
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &gotBody)
		}
		if r.Method == http.MethodPut {
			if u, ok := gotBody["shareServerUrl"].(string); ok {
				if u == "" {
					cfg.ShareServerURL = cfg.DefaultShareServerURL
				} else {
					cfg.ShareServerURL = u
				}
			}
			if tok, ok := gotBody["shareToken"].(string); ok && tok != "" {
				cfg.HasToken = true
			}
			if clr, ok := gotBody["clearToken"].(bool); ok && clr {
				cfg.HasToken = false
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cfg)
	}))
	defer srv.Close()

	client := api.NewClient(srv.URL)
	ctx := context.Background()

	got, err := client.GetCardShareConfig(ctx)
	if err != nil {
		t.Fatalf("GetCardShareConfig: %v", err)
	}
	if gotMethod != http.MethodGet || got.DefaultShareServerURL != "https://share.alma.now" || got.HasToken {
		t.Fatalf("unexpected initial config: %+v", got)
	}

	custom := "https://cards.example.com"
	tok := "tok_live_abc"
	got, err = client.UpdateCardShareConfig(ctx, api.CardShareConfigUpdate{
		ShareServerURL: &custom,
		ShareToken:     &tok,
	})
	if err != nil {
		t.Fatalf("UpdateCardShareConfig save: %v", err)
	}
	if gotMethod != http.MethodPut || got.ShareServerURL != custom || !got.HasToken {
		t.Fatalf("unexpected updated config: %+v", got)
	}
	if _, hasClear := gotBody["clearToken"]; hasClear {
		t.Fatalf("save should omit clearToken, got %#v", gotBody)
	}

	got, err = client.UpdateCardShareConfig(ctx, api.CardShareConfigUpdate{ClearToken: true})
	if err != nil {
		t.Fatalf("UpdateCardShareConfig clearToken: %v", err)
	}
	if got.HasToken || gotBody["clearToken"] != true {
		t.Fatalf("clearToken failed: cfg=%+v body=%#v", got, gotBody)
	}
	if _, hasURL := gotBody["shareServerUrl"]; hasURL {
		t.Fatalf("clearToken should omit shareServerUrl, got %#v", gotBody)
	}

	empty := ""
	got, err = client.UpdateCardShareConfig(ctx, api.CardShareConfigUpdate{ShareServerURL: &empty})
	if err != nil {
		t.Fatalf("UpdateCardShareConfig reset: %v", err)
	}
	if got.ShareServerURL != "https://share.alma.now" {
		t.Fatalf("reset config URL = %q", got.ShareServerURL)
	}
	if v, ok := gotBody["shareServerUrl"]; !ok || v != "" {
		t.Fatalf("reset should send empty shareServerUrl, got %#v", gotBody)
	}
}

func TestCardOpenLinksInAppAndAltModifier(t *testing.T) {
	a := &App{
		settingsTree: map[string]any{
			"chat": map[string]any{"openLinksInApp": true},
		},
	}
	if !a.cardShouldOpenInApp(0) {
		t.Fatalf("expected cardShouldOpenInApp=true when chat.openLinksInApp is enabled")
	}
	if a.cardShouldOpenInApp(ui.Alt) {
		t.Fatalf("expected cardShouldOpenInApp=false when Alt is held")
	}
	if a.cardShouldOpenInApp(ui.Super) || a.cardShouldOpenInApp(ui.Ctrl) {
		t.Fatalf("expected cardShouldOpenInApp=false when Cmd/Ctrl is held")
	}
	a.settingsTree = map[string]any{"chat": map[string]any{"openLinksInApp": false}}
	if a.cardShouldOpenInApp(0) {
		t.Fatalf("expected cardShouldOpenInApp=false when setting disabled")
	}

	// Alt-clicking ↗ on an already shared card opens share.ShareURL externally directly.
	prevOpen := cardOpenExternal
	t.Cleanup(func() { cardOpenExternal = prevOpen })
	var opened []string
	cardOpenExternal = func(u string) { opened = append(opened, u) }

	share := &api.CardShare{ShareURL: "https://share.alma.now/s/direct123"}
	a.cardOpenButtonAction("k1", &bpgInput{html: "<div>hi</div>"}, bpgCardMeta{}, false, share, ui.Alt)
	if len(opened) != 1 || opened[0] != "https://share.alma.now/s/direct123" {
		t.Fatalf("Alt-click on shared card opened %v, want [https://share.alma.now/s/direct123]", opened)
	}
}

func TestCardClassifyShareError(t *testing.T) {
	prev := i18n.Tag()
	t.Cleanup(func() { i18n.SetLanguage(prev) })
	i18n.SetLanguage("en")

	kind, msg := cardClassifyShareError(&api.Error{Status: 401, Message: "unauthorized"})
	if kind != cardErrAuth || !strings.Contains(msg, "Settings") {
		t.Fatalf("401 classified as (%v, %q)", kind, msg)
	}
	kind, msg = cardClassifyShareError(&api.Error{Status: 503, Message: "upstream unavailable"})
	if kind != cardErrUnreachable || !strings.Contains(msg, "share server") {
		t.Fatalf("503 classified as (%v, %q)", kind, msg)
	}
	kind, _ = cardClassifyShareError(errors.New("Post https://share.alma.now: dial tcp: connection refused"))
	if kind != cardErrUnreachable {
		t.Fatalf("dial error classified as %v, want cardErrUnreachable", kind)
	}
	kind, msg = cardClassifyShareError(&api.Error{Status: 400, Message: "card exceeds 15 MB"})
	if kind != cardErrOther || msg != "card exceeds 15 MB" {
		t.Fatalf("400 classified as (%v, %q)", kind, msg)
	}
}

func TestCardI18nParityAllEightLocales(t *testing.T) {
	prev := i18n.Tag()
	t.Cleanup(func() { i18n.SetLanguage(prev) })

	locales := []string{"en", "zh", "zh-TW", "ja", "ko", "ru", "tr", "vi"}
	placeholderRe := regexp.MustCompile(`\{\{[^}]+\}\}`)
	placeholders := func(s string) []string {
		m := placeholderRe.FindAllString(s, -1)
		slices.Sort(m)
		return slices.Compact(m)
	}

	readLocale := func(code string) (cards map[string]string, sharedPages map[string]string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", "i18n", "locales", code+".json"))
		if err != nil {
			t.Fatalf("read %s.json: %v", code, err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("%s.json invalid JSON: %v", code, err)
		}
		cards = map[string]string{}
		if cm, ok := doc["cards"].(map[string]any); ok {
			for k, v := range cm {
				if s, ok := v.(string); ok {
					cards[k] = s
				}
			}
		}
		sharedPages = map[string]string{}
		if sm, ok := doc["settings"].(map[string]any); ok {
			if dm, ok := sm["data"].(map[string]any); ok {
				if sp, ok := dm["sharedPages"].(map[string]any); ok {
					for k, v := range sp {
						if s, ok := v.(string); ok {
							sharedPages[k] = s
						}
					}
				}
			}
		}
		return cards, sharedPages
	}

	enCards, enSP := readLocale("en")
	if len(enCards) < 30 || len(enSP) < 13 {
		t.Fatalf("expected full en cards (%d) and sharedPages (%d) keys", len(enCards), len(enSP))
	}

	for _, code := range locales {
		cMap, spMap := readLocale(code)
		for k, enVal := range enCards {
			got, ok := cMap[k]
			if !ok || strings.TrimSpace(got) == "" {
				t.Errorf("%s.json missing cards.%s", code, k)
				continue
			}
			if !slices.Equal(placeholders(got), placeholders(enVal)) {
				t.Errorf("%s.json cards.%s placeholders %v != en %v", code, k, placeholders(got), placeholders(enVal))
			}
		}
		for k, enVal := range enSP {
			got, ok := spMap[k]
			if !ok || strings.TrimSpace(got) == "" {
				t.Errorf("%s.json missing settings.data.sharedPages.%s", code, k)
				continue
			}
			if !slices.Equal(placeholders(got), placeholders(enVal)) {
				t.Errorf("%s.json settings.data.sharedPages.%s placeholders %v != en %v", code, k, placeholders(got), placeholders(enVal))
			}
		}
	}

	// Verify Russian CLDR plurals for view counts.
	i18n.SetLanguage("ru-RU")
	if got := cardViewsLabel(1); got != "1 просмотр" {
		t.Errorf("ru cardViewsLabel(1) = %q, want %q", got, "1 просмотр")
	}
	if got := cardViewsLabel(3); got != "3 просмотра" {
		t.Errorf("ru cardViewsLabel(3) = %q, want %q", got, "3 просмотра")
	}
	if got := cardViewsLabel(5); got != "5 просмотров" {
		t.Errorf("ru cardViewsLabel(5) = %q, want %q", got, "5 просмотров")
	}
}

func TestCardSettingsDataSharedPagesRender(t *testing.T) {
	prev := i18n.Tag()
	t.Cleanup(func() { i18n.SetLanguage(prev) })
	i18n.SetLanguage("en")

	sh := newSettingsHarness(t, "data", 2400)
	sh.frames(2)
	sh.a.client = nil // keep seeded share state instead of overwriting from stub server
	cs := sh.a.cardShares()
	cs.loaded, cs.cfgLoaded = true, true
	cs.applyConfig(&api.CardShareConfig{
		ShareServerURL:        "https://cards.example.com",
		DefaultShareServerURL: "https://share.alma.now",
		HasToken:              true,
	})
	cs.upsert(&api.CardShare{
		SourceKey:     "card:demo1",
		CardID:        "demo1",
		Slug:          "demo1234",
		ShareURL:      "https://cards.example.com/s/demo1234",
		Title:         "Quarterly Metrics",
		PublishedHash: "hash_old",
		CurrentHash:   "hash_new",
		Visibility:    "passcode",
		ViewCount:     12,
		ExpiresAt:     "2027-01-15T12:00:00Z",
	})
	sh.frames(3)

	if !a2AnchorDrawn(sh, dataSharedPagesAnchor) {
		t.Errorf("expected Data settings page to draw anchor %q", dataSharedPagesAnchor)
	}
	for _, want := range []string{
		"Shared web pages",
		"Quarterly Metrics",
		"Update available",
		"12 views · Expires 2027-01-15 · Passcode",
		"Share server",
	} {
		if !sh.tt.HasText(want) {
			t.Errorf("shared pages: no %q\ntexts: %q", want, sh.tt.Texts())
		}
	}
	if sh.tt.HasText("API token") {
		t.Error("the share server's rows show before anybody opens them")
	}
	sh.click(t, "Share server")
	sh.frames(6)
	for _, want := range []string{"Address", "API token", "Remove token"} {
		if len(sh.tt.FindAll(want)) == 0 {
			t.Errorf("share server: no %q\ntexts: %q", want, sh.tt.Texts())
		}
	}
	if n := len(sh.tt.FindAll("Reset to default")); n == 0 {
		t.Error("an address of one's own has no reset")
	}
}

func TestCardFrameExpandedManagementBarAndAuthError(t *testing.T) {
	prev := i18n.Tag()
	t.Cleanup(func() { i18n.SetLanguage(prev) })
	i18n.SetLanguage("en")

	a := New()
	st := a.cardShares()
	st.loaded = true
	meta := bpgCardMeta{sourceKey: "card:c1", cardID: "c1", version: 2}
	in := &bpgInput{title: "Revenue Dashboard", html: "<div>v2</div>", cardID: "c1", version: 2}
	st.upsert(&api.CardShare{
		SourceKey:     "card:c1",
		CardID:        "c1",
		Slug:          "rev123",
		ShareURL:      "https://share.alma.now/s/rev123",
		Title:         "Revenue Dashboard",
		PublishedHash: "old_hash",
		CurrentHash:   "new_hash",
		Visibility:    "passcode",
		ViewCount:     12,
	})
	st.setErr("card:c1", &api.Error{Status: 401, Message: "unauthorized"})
	st.openKey = "card:c1"

	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Padding(16).Width(720).Background(p.Background).Children(func() {
			a.bpCardFrame(c, p, "k1", in, meta, false, func() {
				ui.Box(c).Height(60).FillWidth()
			})
		})
	}, 760, 420)
	tt.Frame()

	for _, want := range []string{
		"Revenue Dashboard",
		"Shared",
		"Update available",
		"12 views",
		"Sync update",
		"Locked",
		"Change",
		"Remove",
		"Share settings",
		"Save HTML",
		"Stop sharing",
	} {
		if !tt.HasText(want) {
			t.Errorf("bpCardFrame missing %q\ntexts: %q", want, tt.Texts())
		}
	}

	// Clicking "Share settings" opens Settings → Data with the Shared Web Pages anchor.
	if err := tt.Click("Share settings"); err != nil {
		t.Fatalf("Click Share settings: %v", err)
	}
	tt.Frame()
	if !a.settingsOpen || a.settingsTab != "data" || a.settingsAnchor != dataSharedPagesAnchor {
		t.Fatalf("expected Settings → Data#%s, got open=%v tab=%q anchor=%q",
			dataSharedPagesAnchor, a.settingsOpen, a.settingsTab, a.settingsAnchor)
	}
}

func TestHdcRewriteLocalAssets(t *testing.T) {
	a := &App{client: api.NewClient("http://127.0.0.1:23001")}
	src := hdcWidgetSrc{pane: "w1:p1", path: "/tmp/demo/card.html"}
	got := a.hdcRewriteLocalAssets(`<img src="./shot.png"><img src="https://cdn.example/x.png">`, src)
	if !strings.Contains(got, "http://127.0.0.1:23001/api/cards/herdr/asset?") || !strings.Contains(got, "shot.png") {
		t.Fatalf("local image not rewritten: %s", got)
	}
	if !strings.Contains(got, "https://cdn.example/x.png") {
		t.Fatalf("remote image modified: %s", got)
	}
}
