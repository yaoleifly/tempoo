//go:build e2e

package app

// Cookie bridges (br_cookies.go): the sign-in window's close sync, and
// Settings > Web Search's Export / Import / Clear, against fake native
// stores (the Tester has no web views) and, when the server has
// server-patches/tool-cookies.patch, its /api/tool-cookies jar.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type brCkFake struct {
	mu sync.Mutex
	m  map[string]mygo.Cookie
}

func newBrCkFake(cs ...mygo.Cookie) *brCkFake {
	f := &brCkFake{m: map[string]mygo.Cookie{}}
	for _, c := range cs {
		_ = f.Set(c)
	}
	return f
}

func (f *brCkFake) List(fl mygo.CookieFilter) ([]mygo.Cookie, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []mygo.Cookie
	for _, c := range f.m {
		d := strings.TrimPrefix(c.Domain, ".")
		want := strings.TrimPrefix(fl.Domain, ".")
		if want != "" && d != want && !strings.HasSuffix(d, "."+want) {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}
func (f *brCkFake) Set(c mygo.Cookie) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.m[brCkKey(c.Domain, c.Path, c.Name)] = c
	return nil
}
func (f *brCkFake) Delete(c mygo.Cookie) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.m, brCkKey(c.Domain, c.Path, c.Name))
	return nil
}
func (f *brCkFake) has(name string) bool {
	cs, _ := f.List(mygo.CookieFilter{})
	for _, c := range cs {
		if c.Name == name {
			return true
		}
	}
	return false
}

func brCkServerNames(base, domain string) (names []string, ok bool) {
	resp, err := http.Get(base + "/api/tool-cookies?domain=" + domain)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	var out struct {
		Success bool `json:"success"`
		Cookies []struct {
			Name string `json:"name"`
		} `json:"cookies"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&out) != nil || !out.Success {
		return nil, false
	}
	for _, c := range out.Cookies {
		names = append(names, c.Name)
	}
	return names, true
}

func TestE2EBrCookies(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	_, jar := brCkServerNames(base, "capability.invalid")
	t.Logf("server tool cookie jar: %v", jar)

	exp := time.Now().Add(48 * time.Hour).Truncate(time.Second)
	signIn := newBrCkFake(
		mygo.Cookie{Name: "a1", Value: "x", Domain: ".xiaohongshu.com", Path: "/", Secure: true, HTTPOnly: true, Expires: exp},
		mygo.Cookie{Name: "web_session", Value: "y", Domain: "www.xiaohongshu.com", Path: "/", SameSite: mygo.CookieSameSiteLax},
		mygo.Cookie{Name: "SID", Value: "g", Domain: ".google.com", Path: "/", Secure: true},
		mygo.Cookie{Name: "other", Value: "o", Domain: "example.com", Path: "/"},
	)
	tool := newBrCkFake()
	var clipMu sync.Mutex
	clip := ""

	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	ck := a.brCk()
	ck.signIn, ck.tool = signIn, tool
	ck.writeClip = func(s string) error { clipMu.Lock(); clip = s; clipMu.Unlock(); return nil }
	tt := ui.NewTester(a.SettingsView, 980, 740)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "settings", 20*time.Second, tt, func() bool { return a.settingsTree != nil })
	a.sw.tab, a.settingsTab = "websearch", "websearch"
	for i := 0; i < 30; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	sAdvOpen["websearch"] = true // the cookie row is under Advanced
	defer delete(sAdvOpen, "websearch")
	for i := 0; i < 30; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	shot(t, tt, "brck-page")

	// The Google sign-in window closing copies google.com only.
	a.brCkSyncOnClose("google")
	p.until(t, "google sync", 10*time.Second, tt, func() bool { return tool.has("SID") })
	if tool.has("a1") || tool.has("other") {
		t.Fatalf("google sync copied other domains: %v", tool.m)
	}
	// The Xiaohongshu / WebFetch windows copy everything.
	a.brCkSyncOnClose("xiaohongshu")
	p.until(t, "full sync", 10*time.Second, tt, func() bool {
		return tool.has("a1") && tool.has("web_session") && tool.has("other")
	})
	if jar {
		p.until(t, "server jar synced", 10*time.Second, tt, func() bool {
			n, _ := brCkServerNames(base, "xiaohongshu.com")
			return len(n) == 2
		})
		// A cookie only the server holds (e.g. from an earlier run) exports too.
		body := `{"cookies":[{"name":"srv_only","value":"s","domain":".xiaohongshu.com","path":"/","secure":true}]}`
		if resp, err := http.Post(base+"/api/tool-cookies", "application/json", bytes.NewReader([]byte(body))); err != nil || resp.StatusCode != 200 {
			t.Fatalf("seed jar: %v %v", resp, err)
		}
	}

	status := func(want string) {
		t.Helper()
		st := pageState[webSearchState](&a.sw, "websearch")
		deadline := time.Now().Add(10 * time.Second)
		for !(!st.busy && strings.Contains(st.message, want)) {
			if time.Now().After(deadline) {
				r, found := tt.Find("Export")
				t.Fatalf("status %q: have %q busy=%v (Export at %v %v)", want, st.message, st.busy, r, found)
			}
			select {
			case fn := <-p.ch:
				fn()
			case <-time.After(8 * time.Millisecond):
				tt.Frame()
			}
		}
	}

	// Export: the tool partition's xiaohongshu cookies, cookie-editor JSON.
	if err := tt.Click("Export"); err != nil {
		t.Fatal(err)
	}
	wantN := 2
	if jar {
		wantN = 3
	}
	status(fmt.Sprintf("Exported %d cookies to clipboard", wantN))
	tt.Move(1, 1)
	tt.Frame()
	shot(t, tt, "brck-export")
	clipMu.Lock()
	var exported []map[string]any
	err := json.Unmarshal([]byte(clip), &exported)
	clipMu.Unlock()
	if err != nil || len(exported) != wantN {
		t.Fatalf("export clipboard: %v %q", err, clip)
	}
	for _, c := range exported {
		if c["storeId"] != "0" || c["sameSite"] == "unspecified" || c["sameSite"] == nil {
			t.Fatalf("export shape: %v", c)
		}
		if c["name"] == "a1" && (c["hostOnly"] != false || c["session"] != false || c["expirationDate"] != float64(exp.Unix()) || c["httpOnly"] != true) {
			t.Fatalf("export a1: %v", c)
		}
		if c["name"] == "web_session" && (c["hostOnly"] != true || c["session"] != true || c["sameSite"] != "lax") {
			t.Fatalf("export web_session: %v", c)
		}
	}

	// Import with nothing on the clipboard.
	tt.SetClipboard("  ")
	if err := tt.Click("Import"); err != nil {
		t.Fatal(err)
	}
	status("No cookies found in clipboard")
	// Not an array.
	tt.SetClipboard(`{"name":"x"}`)
	_ = tt.Click("Import")
	status("Invalid cookie format: expected an array")
	// One valid cookie, one without a domain (skipped).
	tt.SetClipboard(`[{"name":"imp","value":"v","domain":".xiaohongshu.com","path":"/","secure":true,"sameSite":"no_restriction","expirationDate":1999999999.5},{"name":"bad","value":"z"}]`)
	_ = tt.Click("Import")
	status("Imported 1 cookies successfully")
	if !signIn.has("imp") || !tool.has("imp") || signIn.has("bad") {
		t.Fatalf("import stores: signIn=%v tool=%v", signIn.m, tool.m)
	}
	if c := tool.m[brCkKey(".xiaohongshu.com", "/", "imp")]; c.SameSite != mygo.CookieSameSiteNone || c.Expires.Unix() != 1999999999 {
		t.Fatalf("import mapping: %+v", c)
	}
	if jar {
		if n, _ := brCkServerNames(base, "xiaohongshu.com"); !strings.Contains(strings.Join(n, ","), "imp") {
			t.Fatalf("import did not reach the jar: %v", n)
		}
	}

	// Clear: xiaohongshu's cookies out of every store; others stay.
	_ = tt.Click("Clear")
	// signIn has a1, web_session, imp (3); tool has the same 3 (+ the jar's srv_only: max(3, 4)).
	wantClear := "6"
	if jar {
		wantClear = "7"
	}
	status("Cleared " + wantClear + " cookies")
	tt.Frame()
	shot(t, tt, "brck-clear")
	if signIn.has("a1") || tool.has("imp") || !tool.has("SID") || !signIn.has("other") {
		t.Fatalf("clear stores: signIn=%v tool=%v", signIn.m, tool.m)
	}
	if jar {
		if n, _ := brCkServerNames(base, "xiaohongshu.com"); len(n) != 0 {
			t.Fatalf("jar after clear: %v", n)
		}
		if n, _ := brCkServerNames(base, "google.com"); len(n) != 1 {
			t.Fatalf("jar lost google.com: %v", n)
		}
	}
}
