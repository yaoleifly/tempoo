package app

import (
	"net/http"
	"net/url"
	"testing"
)

func TestMagpieDownloadLinkHasAnalyticsParams(t *testing.T) {
	u, err := url.Parse(magpieDownloadURL)
	if err != nil {
		t.Fatalf("parse magpieDownloadURL: %v", err)
	}
	if u.Scheme != "https" || u.Host != "usemagpie.ai" || u.Path != "/" {
		t.Fatalf("unexpected base URL: %s", magpieDownloadURL)
	}
	q := u.Query()
	want := map[string]string{
		"utm_source":   "alma",
		"utm_medium":   "app",
		"utm_campaign": "providers",
		"utm_content":  "get_magpie",
	}
	for k, v := range want {
		if got := q.Get(k); got != v {
			t.Errorf("query %s = %q, want %q", k, got, v)
		}
	}

	var opened []string
	prev := provOpenExternal
	provOpenExternal = func(raw string) { opened = append(opened, raw) }
	t.Cleanup(func() { provOpenExternal = prev })

	sh := newSettingsHarnessWith(t, "providers", 760, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "GET" && r.URL.Path == "/api/providers" {
			_, _ = w.Write([]byte(`[]`))
			return true
		}
		return false
	})
	sh.frames(10)

	if r, ok := sh.tt.Find("Magpie"); ok {
		sh.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		sh.frames(5)
	}
	linkLabel := provT("settings.providersUi.getMagpie")
	r, ok := sh.tt.Find(linkLabel)
	if !ok {
		t.Fatalf("no %q link on Magpie provider card", linkLabel)
	}
	sh.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	sh.frames(3)

	if len(opened) != 1 || opened[0] != magpieDownloadURL {
		t.Fatalf("opened = %q, want [%q]", opened, magpieDownloadURL)
	}
}
