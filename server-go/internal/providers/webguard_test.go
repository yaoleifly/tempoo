package providers

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/ownports"
)

// webNames answers the names of testdata/web_guard.json.
func webNames(t *testing.T, more map[string]string) {
	t.Helper()
	names := map[string]string{
		"example.com": "93.184.216.34", "www.example.com": "93.184.216.34", "nas.test": "192.168.1.20",
		"loop.test": "127.0.0.1", "meta.test": "169.254.169.254", "fakeip.test": "fdfe:dcba:9876::5 198.18.0.5",
	}
	for k, v := range more {
		names[k] = v
	}
	was := webLookup
	webLookup = func(_ context.Context, host string) (as []netip.Addr) {
		for _, f := range strings.Fields(names[host]) {
			as = append(as, netip.MustParseAddr(f))
		}
		return as
	}
	t.Cleanup(func() { webLookup = was })
}

func TestWebGuardCases(t *testing.T) {
	webNames(t, nil)
	t.Setenv("ALMA_PORT", "23001")
	data, err := os.ReadFile("testdata/web_guard.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ Name, From, URL, Refuse string }
	if err := json.Unmarshal(data, &cases); err != nil || len(cases) < 30 {
		t.Fatalf("%d cases: %v", len(cases), err)
	}
	msgs := map[string]string{"": "", "own": webOwnMsg, "meta": webMetaMsg, "redirect": webRedirectMsg}
	for _, c := range cases {
		g := &webGuard{}
		ctx := context.WithValue(context.Background(), webGuardKey{}, g)
		req := httptest.NewRequestWithContext(ctx, "GET", c.URL, nil)
		if c.From == "" {
			err = g.check(ctx, req.URL)
		} else {
			err = g.redirect(req, []*http.Request{httptest.NewRequestWithContext(ctx, "GET", c.From, nil)})
		}
		if err == nil { // as the dialer: an address that is refused, then the next
			for _, a := range webAddrs(ctx, webHost(req.URL)) {
				if err = webDialControl(ctx, "tcp", net.JoinHostPort(a.String(), effPort(req.URL)), nil); err == nil {
					break
				}
			}
		}
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != msgs[c.Refuse] {
			t.Errorf("%s: %q, want %q", c.Name, got, msgs[c.Refuse])
		}
	}
}

func portOfURL(t *testing.T, s string) int {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(u.Port())
	return n
}

// The whole way: real servers, a redirect between them, and one of them
// Alma's own.
func TestNetWebGet(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "api key") }))
	defer api.Close()
	ownports.Add(portOfURL(t, api.URL))
	hits := 0
	dev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/alma":
			http.Redirect(w, r, api.URL+"/api/providers", http.StatusFound)
		case "/meta":
			hits++
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		case "/on":
			http.Redirect(w, r, "/", http.StatusFound)
		default:
			io.WriteString(w, "dev page")
		}
	}))
	defer dev.Close()
	get := func(proxy, u string) string {
		t.Helper()
		res, err := NetWebGet(context.Background(), nil, proxy, u, nil)
		if err != nil {
			if !IsFetchError(err) {
				t.Errorf("%s: not a fetch error: %v", u, err)
			}
			return err.Error()
		}
		return string(res.Body)
	}
	for u, want := range map[string]string{
		dev.URL + "/":              "dev page",
		dev.URL + "/on":            "dev page",
		dev.URL + "/alma":          webOwnMsg,
		dev.URL + "/meta":          webMetaMsg,
		api.URL + "/api/providers": webOwnMsg,
		strings.Replace(api.URL, "127.0.0.1", "localhost", 1): webOwnMsg,
	} {
		if got := get("", u); got != want {
			t.Errorf("%s: %q, want %q", u, got, want)
		}
	}
	if hits != 1 {
		t.Errorf("a refused page was asked for %d times", hits)
	}
	// Alma's other requests keep reaching every address.
	if _, err := NetForward(context.Background(), nil, "GET", api.URL, nil, nil); err != nil {
		t.Fatal(err)
	}

	// A proxy does not get round it: every target ends at dev's server here.
	addr, targets := connectProxy(t, strings.TrimPrefix(dev.URL, "http://"))
	webNames(t, nil)
	if got := get("http://"+addr, "http://example.com/"); got != "dev page" {
		t.Errorf("through the proxy: %q", got)
	}
	if got := get("http://"+addr, "http://example.com/alma"); got != webOwnMsg {
		t.Errorf("a redirect to Alma behind the proxy: %q", got)
	}
	if got := get("http://"+addr, "http://unknown.test:"+strconv.Itoa(portOfURL(t, api.URL))+"/"); got != webOwnMsg {
		t.Errorf("Alma by a name only the proxy knows: %q", got)
	}
	for _, s := range targets() {
		if !strings.HasPrefix(s, "example.com") {
			t.Errorf("the proxy was asked for %s", s)
		}
	}
}

// A name whose answer changes after the look is refused at the connection.
func TestWebGuardLooksAtTheConnection(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "api key") }))
	defer api.Close()
	port := portOfURL(t, api.URL)
	ownports.Add(port)
	webNames(t, map[string]string{"localhost": "93.184.216.34"})
	was := webAddrsOf
	webAddrsOf = func(ctx context.Context, host string) []netip.Addr { return webLookup(ctx, host) }
	defer func() { webAddrsOf = was }()
	_, err := NetWebGet(context.Background(), nil, "", "http://localhost:"+strconv.Itoa(port)+"/", nil)
	if err == nil || err.Error() != webOwnMsg {
		t.Fatalf("got %v", err)
	}
}
