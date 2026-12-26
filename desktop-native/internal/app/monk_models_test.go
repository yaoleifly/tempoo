package app

import (
	"strings"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestMonkModelSortAndMetadata(t *testing.T) {
	icon := provMonkIconID
	ms := []*api.CmpModel{
		{ProviderID: "monk", ProviderIcon: &icon, ID: "monk-free"},
		{ProviderID: "monk", ProviderIcon: &icon, ID: "monk-astra"},
		{ProviderID: "monk", ProviderIcon: &icon, ID: "monk-fast"},
		{ProviderID: "monk", ProviderIcon: &icon, ID: "monk-neon"},
		{ProviderID: "monk", ProviderIcon: &icon, ID: "monk-opus"},
		{ProviderID: "monk", ProviderIcon: &icon, ID: "monk-coding"},
		{ProviderID: "monk", ProviderIcon: &icon, ID: "monk"},
	}
	monkSortGroup(ms)
	want := []string{"monk", "monk-coding", "monk-fast", "monk-opus", "monk-astra", "monk-neon", "monk-free"}
	for i, id := range want {
		if ms[i].ID != id {
			t.Fatalf("pos %d: got %q, want %q", i, ms[i].ID, id)
		}
	}

	if !isMonkProModelID("monk-opus") || !isMonkProModelID("monk-astra") || !isMonkProModelID("monk-neon") {
		t.Fatal("expected monk-opus/monk-astra/monk-neon to be flagged as Pro")
	}
	if isMonkProModelID("monk") || isMonkProModelID("monk-coding") {
		t.Fatal("monthly combos should not be flagged as Pro")
	}

	if desc := monkModelDesc(ms[3]); !strings.Contains(desc, "Opus") {
		t.Fatalf("monk-opus role desc = %q, expected Opus mention", desc)
	}
	nonMonk := &api.CmpModel{ProviderID: "openai", ID: "monk-opus"}
	if monkModelDesc(nonMonk) != "" {
		t.Fatalf("non-Monk provider should not receive Monk role desc")
	}
	if route := monkModelRouteSummary("monk-coding"); route == "" {
		t.Fatal("expected non-empty route summary for monk-coding")
	}
	if route := monkModelRouteSummary("gpt-4o"); route != "" {
		t.Fatalf("expected empty route summary for non-Monk model, got %q", route)
	}

	monthly, pro := monkSplitBillingTiers(ms)
	if len(monthly) != 4 || len(pro) != 3 {
		t.Fatalf("monkSplitBillingTiers: got %d monthly, %d pro; want 4, 3", len(monthly), len(pro))
	}
	if monthly[0].ID != "monk" || pro[0].ID != "monk-opus" {
		t.Fatalf("unexpected tier ordering: monthly[0]=%q pro[0]=%q", monthly[0].ID, pro[0].ID)
	}
	flat := make([]api.CmpModel, len(ms))
	for i, m := range ms {
		flat[i] = *m
	}
	if got := monkPreferredMonthlyModel(flat, "monk:monk-opus"); got != "monk:monk" {
		t.Fatalf("monkPreferredMonthlyModel = %q, want monk:monk", got)
	}
}
