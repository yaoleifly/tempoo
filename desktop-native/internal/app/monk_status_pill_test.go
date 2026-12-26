package app

import (
	"strings"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestMonkPillSummary(t *testing.T) {
	// Healthy with Pro wallet -> wallet short label + accent icon, no alert dot.
	lbl, alert, acc := monkPillSummary(
		&monkStatusResp{Overall: "ok"},
		&monkMeSummary{HasWallet: true, WalletShort: "¥42.5", HasDaysLeft: true, DaysLeft: 20},
		"monk",
	)
	if lbl != "¥42.5" || alert != "" || !acc {
		t.Fatalf("wallet case: got (%q, %q, %v)", lbl, alert, acc)
	}

	// Expiring soon (<=5 days) takes precedence over wallet.
	lbl, alert, _ = monkPillSummary(
		&monkStatusResp{Overall: "ok"},
		&monkMeSummary{HasWallet: true, WalletShort: "¥42.5", HasDaysLeft: true, DaysLeft: 3},
		"monk",
	)
	if alert != "degraded" || (!strings.Contains(lbl, "3")) {
		t.Fatalf("expiring case: got (%q, %q)", lbl, alert)
	}

	// Healthy without wallet -> quiet icon-only.
	lbl, alert, acc = monkPillSummary(&monkStatusResp{Overall: "ok"}, &monkMeSummary{HasDaysLeft: true, DaysLeft: 25}, "monk-coding")
	if lbl != "" || alert != "" || acc {
		t.Fatalf("quiet idle case: got (%q, %q, %v)", lbl, alert, acc)
	}

	// Active Pro model without wallet info still tints emblem.
	_, _, acc = monkPillSummary(&monkStatusResp{Overall: "ok"}, nil, "monk-opus")
	if !acc {
		t.Fatal("expected accent icon when active model is monk-opus")
	}

	// Degraded overall with no wallet shows anomaly label.
	lbl, alert, _ = monkPillSummary(&monkStatusResp{Overall: "degraded"}, nil, "monk")
	if lbl != "Monk" || alert != "degraded" {
		t.Fatalf("degraded case: got (%q, %q)", lbl, alert)
	}
}

func TestMonkConfiguredProviderID(t *testing.T) {
	a := New()
	if got := a.monkConfiguredProviderID(); got != "" {
		t.Fatalf("empty app should report no Monk provider, got %q", got)
	}
	a.cmp.models = []api.CmpModel{{ProviderID: "openai", ID: "gpt-4o"}}
	if got := a.monkConfiguredProviderID(); got != "" {
		t.Fatalf("non-Monk app should report no Monk provider, got %q", got)
	}
	icon := provMonkIconID
	a.cmp.models = append(a.cmp.models, api.CmpModel{ProviderID: "monk", ProviderIcon: &icon, ID: "monk-coding"})
	if got := a.monkConfiguredProviderID(); got != "monk" {
		t.Fatalf("expected monk provider ID, got %q", got)
	}
}

func TestMonkWalletThresholdAndPrefs(t *testing.T) {
	// Low CNY wallet triggers degraded alert when threshold is set.
	lowMe := &monkMeSummary{HasWallet: true, HasWalletCNY: true, WalletCNY: 8.5, WalletShort: "¥8.5", HasDaysLeft: true, DaysLeft: 20}
	lbl, alert, acc := monkPillSummaryWithThreshold(&monkStatusResp{Overall: "ok"}, lowMe, "monk-opus", 10)
	if lbl != "¥8.5" || alert != "degraded" || !acc {
		t.Fatalf("low wallet case: got (%q, %q, %v)", lbl, alert, acc)
	}

	// Threshold 0 disables low-wallet alert.
	lbl, alert, _ = monkPillSummaryWithThreshold(&monkStatusResp{Overall: "ok"}, lowMe, "monk-opus", 0)
	if lbl != "¥8.5" || alert != "" {
		t.Fatalf("disabled threshold should clear alert, got (%q, %q)", lbl, alert)
	}

	// Prefs persist to disk and reload cleanly.
	tmp := t.TempDir()
	origPath := monkPrefsPath
	t.Cleanup(func() {
		monkPrefsPath = origPath
		monkPrefsMu.Lock()
		monkPrefsLoaded = false
		monkPrefs = monkLocalPrefs{ProAlertCNY: monkDefaultProAlertCNY}
		monkPrefsMu.Unlock()
	})
	monkPrefsPath = func() string { return tmp + "/tempoo-monk-prefs.json" }
	monkSetProAlertCNY(30)

	monkPrefsMu.Lock()
	monkPrefsLoaded = false
	monkPrefs = monkLocalPrefs{ProAlertCNY: 0}
	monkPrefsMu.Unlock()
	if got := monkGetProAlertCNY(); got != 30 {
		t.Fatalf("expected persisted threshold 30, got %v", got)
	}

	// New-chat monthly guard defaults to true and persists toggle cleanly.
	if !monkGetNewChatMonthlyGuard() {
		t.Fatal("expected NewChatMonthlyGuard to default true")
	}
	a := New()
	icon := provMonkIconID
	a.cmp.models = []api.CmpModel{
		{ProviderID: "monk", ProviderIcon: &icon, ID: "monk-opus"},
		{ProviderID: "monk", ProviderIcon: &icon, ID: "monk-coding"},
	}
	a.draftModel = "monk:monk-opus"
	a.monkApplyNewChatMonthlyGuard()
	if a.draftModel != "monk:monk-coding" {
		t.Fatalf("expected monthly guard to reset draftModel to monk:monk-coding, got %q", a.draftModel)
	}

	monkSetNewChatMonthlyGuard(false)
	a.draftModel = "monk:monk-opus"
	a.monkApplyNewChatMonthlyGuard()
	if a.draftModel != "monk:monk-opus" {
		t.Fatalf("expected disabled monthly guard to preserve monk:monk-opus, got %q", a.draftModel)
	}
}
