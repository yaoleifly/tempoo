package app

import (
	"strings"
	"testing"
)

func TestParseMonkErrors(t *testing.T) {
	// 402 insufficient_balance on Monk Pro offers Pro top-up + 1-click monk-coding switch.
	h := parseMonkError("Insufficient balance\nProvider monk · Model monk-opus · HTTP 402 · insufficient_balance", "monk:monk-opus")
	if h == nil || h.Code != "insufficient_balance" {
		t.Fatalf("expected insufficient_balance hint, got %+v", h)
	}
	if h.ActionURL != monkProURL || h.SwitchModelID != "monk-coding" {
		t.Fatalf("402 recovery actions unexpected: %+v", h)
	}

	// 401 key_expired offers renewal link + Monk key settings.
	h = parseMonkError("Subscription expired\nProvider monk · HTTP 401 · key_expired", "monk:monk")
	if h == nil || h.Code != "key_expired" || h.ActionURL != monkAccountURL || !h.OpenMonkSettings {
		t.Fatalf("key_expired unexpected: %+v", h)
	}

	// 401 invalid_api_key offers Monk settings without external link.
	h = parseMonkError("Invalid API key\nProvider monk · HTTP 401 · invalid_api_key", "monk:monk")
	if h == nil || h.Code != "invalid_api_key" || !h.OpenMonkSettings {
		t.Fatalf("invalid_api_key unexpected: %+v", h)
	}

	// 429 daily_quota_exceeded mentions UTC reset.
	h = parseMonkError("Daily quota reached\nProvider monk · HTTP 429 · daily_quota_exceeded", "monk:monk-coding")
	if h == nil || h.Code != "daily_quota_exceeded" || !strings.Contains(h.Hint, "00:00") {
		t.Fatalf("daily_quota_exceeded unexpected: %+v", h)
	}

	// 429 burst_limit
	h = parseMonkError("Too many requests\nProvider monk · HTTP 429 · burst_limit", "monk:monk-fast")
	if h == nil || h.Code != "rate_limit" {
		t.Fatalf("burst_limit unexpected: %+v", h)
	}

	// 503 model_not_available extracts suggested_model.
	h = parseMonkError(`Model disabled · HTTP 503 · model_not_available · {"suggested_model":"monk-opus"}`, "monk:monk-neon")
	if h == nil || h.Code != "model_not_available" || h.SwitchModelID != "monk-opus" {
		t.Fatalf("model_not_available unexpected: %+v", h)
	}

	// 503 upstream_busy suggests alternative combo.
	h = parseMonkError("All models busy\nProvider monk · HTTP 503 · upstream_busy", "monk:monk")
	if h == nil || h.Code != "upstream_busy" || h.SwitchModelID != "monk-coding" {
		t.Fatalf("upstream_busy unexpected: %+v", h)
	}

	// Non-Monk provider errors must NOT be hijacked.
	if h := parseMonkError("Invalid API key\nProvider openai · Model gpt-4o · HTTP 401 · invalid_api_key", "openai:gpt-4o"); h != nil {
		t.Fatalf("non-Monk error must return nil, got %+v", h)
	}
}
