package providers

// The web tools (WebFetch, WebSearch) open addresses a page or a search
// result can have suggested, and nobody is asked first. So their requests
// (NetWebGet) are held to three rules that Alma's other requests are not:
//
//   - never one of Alma's own servers on this computer: its API answers
//     every program here, API keys included;
//   - never a link-local address: cloud machines hand out credentials there;
//   - a page out on the internet cannot redirect one to this computer or to
//     the local network.
//
// Opening a development server or a page on the local network by its own
// address still works. The rules look at each address before a request and
// each redirect, and once more at the address the connection really goes to
// (a name can answer differently the second time).
// electron/tools/webGuard.ts is the Node side; testdata/web_guard.json holds
// the cases both run.

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yetone/alma/server-go/internal/ownports"
)

const (
	webOwnMsg      = "This address is Alma's own server on this computer. The web tools do not open it."
	webMetaMsg     = "This is a link-local address, where cloud machines keep their credentials. The web tools do not open it."
	webRedirectMsg = "The page redirects to an address on this computer or the local network. The web tools do not follow that."
)

// webMetaAddrs are the metadata services that are not link-local.
var webMetaAddrs = map[netip.Addr]bool{
	netip.MustParseAddr("fd00:ec2::254"):   true, // AWS
	netip.MustParseAddr("fd20:ce::254"):    true, // Google Cloud
	netip.MustParseAddr("100.100.100.200"): true, // Alibaba Cloud
	netip.MustParseAddr("192.0.0.192"):     true, // Oracle Cloud
	netip.MustParseAddr("168.63.129.16"):   true, // Azure
}

var webMetaNames = map[string]bool{"metadata.google.internal": true, "metadata": true, "instance-data": true}

var webShared = netip.MustParsePrefix("100.64.0.0/10") // Tailscale's addresses too

// webLookup resolves a name; tests replace it.
var webLookup = func(ctx context.Context, host string) []netip.Addr {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	as, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil // the proxy, or nobody, knows it
	}
	return as
}

func webMeta(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	return a.IsLinkLocalUnicast() || webMetaAddrs[a]
}

// webLocal: this computer, or a network that is not the internet.
func webLocal(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	return a.IsLoopback() || a.IsUnspecified() || a.IsPrivate() || a.IsLinkLocalUnicast() || webShared.Contains(a)
}

// webOwn: an address of this computer.
func webOwn(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	if a.IsLoopback() || a.IsUnspecified() {
		return true
	}
	ifs, _ := net.InterfaceAddrs()
	for _, i := range ifs {
		if n, ok := i.(*net.IPNet); ok {
			if own, ok := netip.AddrFromSlice(n.IP); ok && own.Unmap() == a {
				return true
			}
		}
	}
	return false
}

// webGuard follows one request through its redirects.
type webGuard struct {
	mu     sync.Mutex
	public bool   // a page on the internet was on the way
	refuse string // why it stopped
	passed string // why the dial left an address out; the name may have others
}

type webGuardKey struct{}

func (g *webGuard) stop(msg string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.refuse == "" {
		g.refuse = msg
	}
	return errors.New(g.refuse)
}

func (g *webGuard) pass(msg string) error {
	g.mu.Lock()
	g.passed = msg
	g.mu.Unlock()
	return errors.New(msg)
}

// refused is why a request that failed did, when the guard is the reason.
func (g *webGuard) refused() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.refuse != "" {
		return g.refuse
	}
	return g.passed
}

func (g *webGuard) fromPublic() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.public
}

func webHost(u *url.URL) string { return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".") }

// webAddrs are the addresses of a URL's host; none when nobody here knows.
func webAddrs(ctx context.Context, host string) []netip.Addr {
	if a, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{a}
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return []netip.Addr{netip.IPv6Loopback()}
	}
	return webLookup(ctx, host)
}

var webAddrsOf = webAddrs // tests replace it

// allLocal: every address of a name is local. One public address is enough
// to go on: the dial then refuses the others (a proxy's made-up IPv6
// answers are in the private range).
func allLocal(as []netip.Addr) bool {
	for _, a := range as {
		if !webLocal(a) {
			return false
		}
	}
	return len(as) > 0
}

// check is the look before a request to u.
func (g *webGuard) check(ctx context.Context, u *url.URL) error {
	host := webHost(u)
	if webMetaNames[host] {
		return g.stop(webMetaMsg)
	}
	port, _ := strconv.Atoi(effPort(u))
	own, public := ownports.Has(port), g.fromPublic()
	_, err := netip.ParseAddr(host)
	if err != nil && !own && !public {
		return nil // the dial looks at what the name turns out to be
	}
	as := webAddrsOf(ctx, host)
	if own && len(as) == 0 {
		return g.stop(webOwnMsg) // a proxy may know the name, and as this computer
	}
	for _, a := range as {
		if webMeta(a) {
			return g.stop(webMetaMsg)
		}
		if own && webOwn(a) {
			return g.stop(webOwnMsg)
		}
	}
	if public && allLocal(as) {
		return g.stop(webRedirectMsg)
	}
	return nil
}

// redirect is checkRedirect with the look at where it goes.
func (g *webGuard) redirect(req *http.Request, via []*http.Request) error {
	if err := checkRedirect(req, via); err != nil {
		return err
	}
	if !g.fromPublic() && !allLocal(webAddrsOf(req.Context(), webHost(via[len(via)-1].URL))) {
		g.mu.Lock()
		g.public = true
		g.mu.Unlock()
	}
	return g.check(req.Context(), req.URL)
}

// webDialControl is the last look: at the address a direct connection goes
// to. Another request's guard never answers here, as the guarded transports
// carry nothing else.
func webDialControl(ctx context.Context, _, address string, _ syscall.RawConn) error {
	g, _ := ctx.Value(webGuardKey{}).(*webGuard)
	ap, err := netip.ParseAddrPort(address)
	if g == nil || err != nil {
		return nil
	}
	switch {
	case webMeta(ap.Addr()):
		return g.pass(webMetaMsg)
	case ownports.Has(int(ap.Port())) && webOwn(ap.Addr()):
		return g.stop(webOwnMsg)
	case g.fromPublic() && webLocal(ap.Addr()):
		return g.pass(webRedirectMsg)
	}
	return nil
}

type webDial = func(ctx context.Context, network, addr string) (net.Conn, error)

// webProxyLeg is the way round by the proxy (LAN fallback) for an address a
// direct connection could not reach: not for one the guard kept it from.
func webProxyLeg(next webDial) webDial {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if g, _ := ctx.Value(webGuardKey{}).(*webGuard); g != nil {
			if why := g.refused(); why != "" {
				return nil, errors.New(why)
			}
		}
		return next(ctx, network, addr)
	}
}

// NetWebGet is NetForwardVia's GET for the web tools, inside the guard.
func NetWebGet(ctx context.Context, db func() *sql.DB, proxy, url string, headers []Header) (*FetchResult, error) {
	res, err := (&netFetcher{DB: db, Cancelable: true, Proxy: proxy, Web: true}).Do(ctx, http.MethodGet, url, headers, nil)
	if errors.Is(err, errUnported) || errors.Is(err, errSystemProxy) {
		return nil, ErrUnportedFetch
	}
	return res, err
}
