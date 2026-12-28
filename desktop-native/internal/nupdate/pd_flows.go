package nupdate

// The connections of a parallel download (GitHub: #372). Go speaks HTTP/2 to
// the CDN and puts every request to a host on one connection, so the pieces
// of fd1_parallel.go shared one throttled flow and the six workers were
// worth one. Over HTTP/1.1 each worker has a connection of its own.

import (
	"crypto/tls"
	"net/http"
)

// pdFlows is c for the pieces of one download, and what to call when it is
// over. A transport that isn't net/http's own is left as it is.
func pdFlows(c *http.Client) (*http.Client, func()) {
	rt := c.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	t, ok := rt.(*http.Transport)
	if !ok {
		return c, func() {}
	}
	t = t.Clone()
	t.Protocols = new(http.Protocols)
	t.Protocols.SetHTTP1(true)
	t.ForceAttemptHTTP2 = false
	// a transport used before hands its clone the HTTP/2 it had set up
	t.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	if t.TLSClientConfig != nil {
		t.TLSClientConfig.NextProtos = nil
	}
	// net/http keeps two idle connections a host: the other workers would
	// shake hands anew for every piece
	t.MaxIdleConnsPerHost = pdWorkers
	n := *c
	n.Transport = t
	return &n, t.CloseIdleConnections
}
