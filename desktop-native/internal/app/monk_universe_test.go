package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTempooHeroIconAndCopy(t *testing.T) {
	if tempooHeroIcon() == nil {
		t.Fatal("tempooHeroIcon() returned nil")
	}
	if tempooHeroTitle() == "" || tempooHeroSubtitle() == "" {
		t.Fatal("tempoo hero copy must not be empty")
	}
	if !strings.Contains(monkProviderDesc(), "monk.party") {
		t.Fatalf("monkProviderDesc() = %q, expected monk.party mention", monkProviderDesc())
	}
	if !strings.Contains(tempooAboutDescription(), "<author>yetone</author>") {
		t.Fatalf("tempooAboutDescription() must preserve upstream author tag: %q", tempooAboutDescription())
	}
}

func TestFetchMonkStatusAndMe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/status":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"overall":"ok","models":[{"id":"monk","status":"ok","success_rate_15m":0.98,"samples_15m":120},{"id":"monk-opus","status":"degraded","success_rate_15m":0.83,"samples_15m":30}]}`))
		case "/v1/me":
			if r.Header.Get("Authorization") != "Bearer sk-monk-test" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"plan":{"name":"月卡","expires_at":"2027-01-24T00:00:00Z"},"opus":{"balance_cny":42.5,"balance_usd":5.9},"notices":[{"code":"info","message":"Monk Pro online"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	st, err := fetchMonkStatus(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("fetchMonkStatus error: %v", err)
	}
	if st.Overall != "ok" || len(st.Models) != 2 || st.Models[0].ID != "monk" {
		t.Fatalf("unexpected status: %+v", st)
	}

	me, err := fetchMonkMe(context.Background(), srv.URL, "sk-monk-test")
	if err != nil {
		t.Fatalf("fetchMonkMe error: %v", err)
	}
	if !strings.Contains(me.PlanLine, "2027-01-24") {
		t.Fatalf("PlanLine = %q, want date", me.PlanLine)
	}
	if !strings.Contains(me.WalletLine, "¥42.50") || me.WalletShort != "¥42.5" || !me.HasWallet {
		t.Fatalf("Wallet = %q / short %q / has=%v, want ¥42.50 / ¥42.5", me.WalletLine, me.WalletShort, me.HasWallet)
	}
	if !me.HasDaysLeft {
		t.Fatalf("expected DaysLeft parsed from expires_at")
	}
	if len(me.Notices) != 1 || me.Notices[0] != "Monk Pro online" {
		t.Fatalf("Notices = %v", me.Notices)
	}
}

func TestMonkLiveApplyMePreservesCachedOnTransientError(t *testing.T) {
	ls := &monkLiveState{keyHash: "sk-monk-a", me: &monkMeSummary{HasWallet: true, WalletShort: "¥42.5"}}
	// Transient error for the same key keeps the cached wallet summary.
	monkLiveApplyMe(ls, "sk-monk-a", nil, context.DeadlineExceeded)
	if ls.me == nil || ls.me.WalletShort != "¥42.5" {
		t.Fatalf("transient error wiped cached wallet: %+v", ls.me)
	}
	// Successful refresh replaces it.
	monkLiveApplyMe(ls, "sk-monk-a", &monkMeSummary{HasWallet: true, WalletShort: "¥38.0"}, nil)
	if ls.me == nil || ls.me.WalletShort != "¥38.0" {
		t.Fatalf("successful refresh did not update wallet: %+v", ls.me)
	}
	// Empty key clears it.
	monkLiveApplyMe(ls, "", nil, nil)
	if ls.me != nil {
		t.Fatalf("empty key did not clear cached wallet: %+v", ls.me)
	}
}
