// Package proxy forwards a request to the Node server unchanged: streaming
// bodies flushed as they arrive (SSE, chunked text), WebSocket upgrades
// spliced full duplex (frames, pings and close codes pass through as bytes),
// the client's Host header kept, and nothing added that Node did not see
// before (no X-Forwarded-For, no gzip negotiation, no User-Agent).
package proxy

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/originguard"
)

// LiveMessageHeader carries a Node-less Go turn's live assistant message
// storage ID when Go defers a thread delivery request (e.g. on-device TTS
// send-voice or a relative path) to Node. Stripped from all incoming client
// requests via InternalHeaders and accepted by Node only with X-Alma-Go-Secret.
const LiveMessageHeader = "X-Alma-Go-Live-Message-Id"

// InternalHeaders are the Go↔Node bridge headers; a client's copies are
// dropped so they never reach Node from outside.
var InternalHeaders = []string{"X-Alma-Go-Secret", "X-Alma-Go-Ptc", "X-Alma-Go-Ptc-Call", LiveMessageHeader}

// Proxy is the reverse proxy to the Node child.
type Proxy struct {
	// Target returns the Node server's host:port ("" while it is down).
	Target func() string
	// WaitReady blocks until the Node server answers (or ctx ends).
	WaitReady func(ctx context.Context) error
	// ReadyTimeout bounds how long a request waits for a restarting child.
	ReadyTimeout time.Duration
	// Demand, when set, asks for the Node server before the wait (G19:
	// a lazy child starts on the first request it must answer).
	Demand func(r *http.Request)
	// Track, when set, is told of each request before it is forwarded; the
	// func it gives back (nil: none) runs once the answer is done (G245:
	// the parker leaves a Node that is answering up).
	Track func(r *http.Request) func()
	// ExtraHeaders, when set, returns trusted Go→Node headers to attach to
	// the proxied request AFTER InternalHeaders have been stripped from the
	// incoming client headers.
	ExtraHeaders func(r *http.Request) http.Header

	rp *httputil.ReverseProxy
}

// New returns a proxy to the Node server.
func New(target func() string, waitReady func(ctx context.Context) error) *Proxy {
	p := &Proxy{Target: target, WaitReady: waitReady, ReadyTimeout: 30 * time.Second}
	p.rp = &httputil.ReverseProxy{
		Rewrite:       p.rewrite,
		FlushInterval: -1, // flush every write: SSE, chunked streams, long polls
		Transport:     NewTransport(),
		// originguard set the CORS header already; twice is no header at all
		// to a browser. It sealed the API's answers too.
		ModifyResponse: func(res *http.Response) error {
			res.Header.Del("Access-Control-Allow-Origin")
			if originguard.Sealed(res.Request.URL.Path) {
				res.Header.Del("X-Content-Type-Options")
				res.Header.Del("Content-Security-Policy")
			}
			return nil
		},
		ErrorHandler: p.errorHandler,
		ErrorLog:     log.New(log.Writer(), "[proxy] ", log.LstdFlags),
	}
	return p
}

// NewTransport is the transport to the loopback Node server.
func NewTransport() *http.Transport {
	return &http.Transport{
		Proxy:       nil, // HTTP(S)_PROXY must not catch loopback traffic
		DialContext: (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		// Node closes idle keep-alive sockets after 5s (server.keepAliveTimeout);
		// reusing one it is closing fails a non-idempotent request outright.
		IdleConnTimeout:     4 * time.Second,
		MaxIdleConns:        256,
		MaxIdleConnsPerHost: 256,
		DisableCompression:  true, // pass Accept-Encoding through untouched
		ForceAttemptHTTP2:   false,
	}
}

func (p *Proxy) rewrite(pr *httputil.ProxyRequest) {
	pr.Out.URL.Scheme = "http"
	pr.Out.URL.Host = p.Target()
	pr.Out.Host = pr.In.Host
	// ReverseProxy drops the client's X-Forwarded-* before Rewrite; Node saw
	// them when it owned the port, so they go through as sent.
	for _, k := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
		if v, ok := pr.In.Header[k]; ok {
			pr.Out.Header[k] = v
		}
	}
	for _, k := range InternalHeaders {
		pr.Out.Header.Del(k)
	}
	if p.ExtraHeaders != nil {
		for k, vs := range p.ExtraHeaders(pr.In) {
			pr.Out.Header[k] = append([]string(nil), vs...)
		}
	}
}

func (p *Proxy) errorHandler(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) || r.Context().Err() != nil {
		return // the client went away
	}
	log.Printf("[proxy] %s %s: %v", r.Method, r.URL.RequestURI(), err)
	httpx.Error(w, r, http.StatusBadGateway, "Alma server unavailable: "+err.Error())
}

// ServeHTTP forwards r to Node, first waiting (bounded) for a child that is
// starting or restarting.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Context().Err() != nil {
		// G347: the client is gone (a phone's dropped link) before Go
		// handed the request over; forwarding it fails on the context
		// anyway, so it must not wake a parked Node.
		return
	}
	if p.Track != nil {
		if done := p.Track(r); done != nil {
			defer done()
		}
	}
	if p.Demand != nil {
		p.Demand(r)
	}
	if p.WaitReady != nil {
		ctx, cancel := context.WithTimeout(r.Context(), p.ReadyTimeout)
		err := p.WaitReady(ctx)
		cancel()
		if err != nil {
			if r.Context().Err() != nil {
				return
			}
			httpx.Error(w, r, http.StatusServiceUnavailable, "Alma server is starting")
			return
		}
	}
	p.rp.ServeHTTP(w, r)
}
