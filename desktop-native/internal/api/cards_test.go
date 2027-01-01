package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCardShareClientEndpoints(t *testing.T) {
	var method, path, query string
	var body map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, query = r.Method, r.URL.Path, r.URL.RawQuery
		body = nil
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &body)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/cards/shares":
			_ = json.NewEncoder(w).Encode(CardShareList{
				ServerURL: "https://share.alma.now",
				Shares: []*CardShare{{
					SourceKey:     "card:c1",
					CardID:        "c1",
					Slug:          "s1",
					ShareURL:      "https://share.alma.now/s/s1",
					PublishedHash: "h1",
					CurrentHash:   "h2",
					Visibility:    "passcode",
					ViewCount:     9,
				}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/cards/share":
			_ = json.NewEncoder(w).Encode(CardShare{
				SourceKey:  "card:c1",
				Slug:       "s1",
				ShareURL:   "https://share.alma.now/s/s1",
				Visibility: "passcode",
				ViewCount:  0,
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/cards/share":
			_ = json.NewEncoder(w).Encode(CardShare{
				SourceKey:  "card:c1",
				Slug:       "s1",
				ShareURL:   "https://share.alma.now/s/s1",
				Visibility: "unlisted",
				ViewCount:  9,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/cards/config":
			_ = json.NewEncoder(w).Encode(CardShareConfig{
				ShareServerURL:        "https://share.alma.now",
				DefaultShareServerURL: "https://share.alma.now",
				HasToken:              false,
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/cards/config":
			_ = json.NewEncoder(w).Encode(CardShareConfig{
				ShareServerURL:        "https://custom.example",
				DefaultShareServerURL: "https://share.alma.now",
				HasToken:              true,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	ctx := context.Background()

	list, err := c.ListCardSharesRefresh(ctx, true)
	if err != nil {
		t.Fatalf("ListCardSharesRefresh: %v", err)
	}
	if method != http.MethodGet || path != "/api/cards/shares" || query != "refresh=1" {
		t.Fatalf("unexpected request %s %s?%s", method, path, query)
	}
	if len(list.Shares) != 1 || list.Shares[0].ViewCount != 9 || list.Shares[0].CurrentHash != "h2" || list.Shares[0].Visibility != "passcode" {
		t.Fatalf("unexpected shares: %+v", list.Shares)
	}

	days := 7
	pass := "1234"
	if _, err := c.ShareCard(ctx, CardShareReq{SourceKey: "card:c1", HTML: "<p>x</p>", ExpiresInDays: &days, Passcode: &pass}); err != nil {
		t.Fatalf("ShareCard: %v", err)
	}
	if body["passcode"] != "1234" || body["expiresInDays"] != float64(7) {
		t.Fatalf("ShareCard body = %#v", body)
	}

	if _, err := c.UpdateCardSharePasscode(ctx, "card:c1", "s1", ""); err != nil {
		t.Fatalf("UpdateCardSharePasscode: %v", err)
	}
	if v, ok := body["passcode"]; !ok || v != "" {
		t.Fatalf("clear passcode body = %#v", body)
	}
	if _, hasExp := body["expiresInDays"]; hasExp {
		t.Fatalf("passcode patch unexpectedly sent expiresInDays: %#v", body)
	}

	cfg, err := c.GetCardShareConfig(ctx)
	if err != nil || cfg.DefaultShareServerURL != "https://share.alma.now" || cfg.HasToken {
		t.Fatalf("GetCardShareConfig: cfg=%+v err=%v", cfg, err)
	}

	u := "https://custom.example"
	tok := "secret-tok"
	cfg, err = c.UpdateCardShareConfig(ctx, CardShareConfigUpdate{ShareServerURL: &u, ShareToken: &tok})
	if err != nil || cfg.ShareServerURL != u || !cfg.HasToken {
		t.Fatalf("UpdateCardShareConfig: cfg=%+v err=%v", cfg, err)
	}
	if body["shareServerUrl"] != u || body["shareToken"] != tok {
		t.Fatalf("UpdateCardShareConfig body = %#v", body)
	}
}
