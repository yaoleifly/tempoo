package mcpclient

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// OAuth is a remote server's authProvider: Node's MCPServerOAuthProvider,
// reached through the bridge (its tokens are safeStorage-encrypted and its
// PKCE state lives in Node's memory). Nil means no provider.
type OAuth interface {
	// Prepare is connectRemoteServer's proactive refreshTokenIfNeeded (and
	// the needs-reauth notification).
	Prepare(ctx context.Context, name, url string)
	// AccessToken is authProvider.tokens()?.access_token ("" when none).
	AccessToken(ctx context.Context, name, url string) (string, error)
	// Auth is the SDK's auth(provider, …) after a 401: "AUTHORIZED",
	// "REDIRECT", or the error it threw.
	Auth(ctx context.Context, name, url string, headers *jsonx.Object, resourceMetadataURL, scope string) (string, error)
}

// SessionSigner is poppy.Service: a client that adds Poppy Session headers
// when url is a Company's MCP endpoint, else c itself. domain is the
// config's "poppy" ("" = find out from the URL, "off" = never).
type SessionSigner interface {
	MCPClient(ctx context.Context, name, url, domain string, c *http.Client) *http.Client
}

// remote is what both HTTP transports share: the URL, the configured
// headers, the auth provider and the HTTP client (the global dispatcher).
type remote struct {
	name    string
	url     string
	headers *jsonx.Object // config.headers (may be nil)
	oauth   OAuth
	client  *http.Client
	h       handlers

	ctx    context.Context // ends at close (the SDK's AbortController)
	cancel context.CancelFunc
}

func (r *remote) init() {
	r.ctx, r.cancel = context.WithCancel(context.Background())
}

// commonHeaders is _commonHeaders(): Authorization, then the session and
// protocol headers, then the configured ones (which win).
func (r *remote) commonHeaders(ctx context.Context, sessionID, protocolVersion string) (http.Header, error) {
	h := http.Header{}
	if r.oauth != nil {
		tok, err := r.oauth.AccessToken(ctx, r.name, r.url)
		if err != nil {
			return nil, err
		}
		if tok != "" {
			h.Set("Authorization", "Bearer "+tok)
		}
	}
	if sessionID != "" {
		h.Set("mcp-session-id", sessionID)
	}
	if protocolVersion != "" {
		h.Set("mcp-protocol-version", protocolVersion)
	}
	// Alma by name, not Go-http-client, and the chat a call is for as the
	// same x-session-id its model calls carry (X-Magpie-Session too, the one
	// Magpie's MCP routes read), so a gateway such as Magpie files the
	// search an MCP tool runs under the conversation (Discord: xinmm).
	h.Set("User-Agent", "alma")
	if s := sessionOf(ctx); s != "" {
		h.Set("x-session-id", s)
		h.Set("X-Magpie-Session", s)
	}
	if r.headers != nil {
		for _, k := range r.headers.Keys() {
			v := r.headers.Val(k)
			if v == nil {
				continue
			}
			h.Set(k, jsonx.ToString(v))
		}
	}
	return h, nil
}

func (r *remote) do(req *http.Request) (*http.Response, error) {
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, &fetchFailed{cause: err}
	}
	return resp, nil
}

// fetchFailed is undici's TypeError("fetch failed", { cause }).
type fetchFailed struct{ cause error }

func (e *fetchFailed) Error() string { return "fetch failed" }

// flattened is eventsource's flattenError for a fetch rejection:
// "TypeError: fetch failed: <cause>".
func (e *fetchFailed) flattened() string {
	return "TypeError: fetch failed: " + nodeNetError(e.cause)
}

// nodeNetError words a dial error the way Node's net module does.
func nodeNetError(err error) string {
	var dns *net.DNSError
	if errors.As(err, &dns) {
		if dns.IsNotFound {
			return "getaddrinfo ENOTFOUND " + dns.Name
		}
		return "getaddrinfo EAI_AGAIN " + dns.Name
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		addr := ""
		if op.Addr != nil {
			addr = op.Addr.String()
		}
		switch {
		case errors.Is(err, syscall.ECONNREFUSED):
			return "connect ECONNREFUSED " + addr
		case errors.Is(err, syscall.ECONNRESET):
			return "read ECONNRESET"
		case errors.Is(err, syscall.EHOSTUNREACH):
			return "connect EHOSTUNREACH " + addr
		case errors.Is(err, syscall.ENETUNREACH):
			return "connect ENETUNREACH " + addr
		}
	}
	if errors.Is(err, syscall.ECONNRESET) {
		return "read ECONNRESET"
	}
	var ue interface{ Unwrap() error }
	if errors.As(err, &ue) {
		if inner := ue.Unwrap(); inner != nil {
			return inner.Error()
		}
	}
	return err.Error()
}

// statusText is the reason phrase as received.
func statusText(resp *http.Response) string {
	p := strconv.Itoa(resp.StatusCode)
	if resp.Status == p {
		return ""
	}
	return strings.TrimPrefix(resp.Status, p+" ")
}

// readText is response.text() (UTF-8, invalid bytes replaced).
func readText(resp *http.Response) string {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	return strings.ToValidUTF8(strings.TrimPrefix(string(b), "\uFEFF"), "�")
}

var (
	wwwResourceMetadata = lazyre.New(`resource_metadata=(?:"([^"]+)"|([^\s,]+))`)
	wwwScope            = lazyre.New(`scope=(?:"([^"]+)"|([^\s,]+))`)
	wwwError            = lazyre.New(`error=(?:"([^"]+)"|([^\s,]+))`)
)

// wwwAuthenticate is extractWWWAuthenticateParams.
func wwwAuthenticate(resp *http.Response) (resourceMetadataURL, scope, errCode string) {
	h := resp.Header.Get("WWW-Authenticate")
	if h == "" {
		return
	}
	typ, rest, _ := strings.Cut(h, " ")
	if !strings.EqualFold(typ, "bearer") || rest == "" {
		return
	}
	field := func(re *lazyre.Regexp) string {
		m := re.FindStringSubmatch(h)
		if m == nil {
			return ""
		}
		if m[1] != "" {
			return m[1]
		}
		return m[2]
	}
	return field(wwwResourceMetadata), field(wwwScope), field(wwwError)
}

// --- Server-Sent Events (eventsource-parser) ---

type sseEvent struct {
	event string
	data  string
	id    string
}

// readSSE parses an event stream; onRetry gets each valid retry: field.
// It returns the read error (io.EOF at a clean end).
func readSSE(body io.Reader, onEvent func(sseEvent), onRetry func(ms int)) error {
	br := bufio.NewReaderSize(body, 64*1024)
	var data strings.Builder
	var event, id string
	first := true
	for {
		line, err := br.ReadString('\n')
		if err != nil && line == "" {
			return err
		}
		line = strings.TrimSuffix(line, "\n")
		line = strings.TrimSuffix(line, "\r")
		if first {
			line = strings.TrimPrefix(line, "\uFEFF")
			first = false
		}
		if line == "" {
			if data.Len() > 0 {
				d := strings.TrimSuffix(data.String(), "\n")
				onEvent(sseEvent{event: event, data: d, id: id})
			}
			data.Reset()
			event = ""
		} else if !strings.HasPrefix(line, ":") {
			field, value, found := strings.Cut(line, ":")
			if found {
				value = strings.TrimPrefix(value, " ")
			}
			switch field {
			case "event":
				event = value
			case "data":
				data.WriteString(value)
				data.WriteByte('\n')
			case "id":
				if !strings.Contains(value, "\x00") {
					id = value
				}
			case "retry":
				if n, e := strconv.Atoi(value); e == nil && value != "" && strings.Trim(value, "0123456789") == "" {
					if onRetry != nil {
						onRetry(n)
					}
				}
			}
		}
		if err != nil {
			return err
		}
	}
}

// parseMessage is JSONRPCMessageSchema.parse on an event's data; ok=false
// for anything that is not a JSON-RPC 2.0 object.
func parseMessage(data string) (*jsonx.Object, bool) {
	v, err := jsonx.Parse([]byte(data))
	if err != nil {
		return nil, false
	}
	msg, ok := jsonx.AsObject(v)
	if !ok || msg.Val("jsonrpc") != "2.0" {
		return nil, false
	}
	return msg, true
}

// rpcErrorIn is the JSON-RPC error object in an HTTP error body, or nil.
func rpcErrorIn(body string) *McpError {
	v, err := jsonx.Parse([]byte(strings.TrimSpace(body)))
	if err != nil {
		return nil
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil
	}
	e, ok := jsonx.AsObject(o.Val("error"))
	if !ok {
		return nil
	}
	code, _ := e.Val("code").(float64)
	msg, _ := e.Val("message").(string)
	return &McpError{Code: code, Message: msg, Data: e.Val("data")}
}

type sessionKey struct{}

// WithSession is ctx with session as the chat the MCP calls made under it
// are for: their requests name it (commonHeaders).
func WithSession(ctx context.Context, session string) context.Context {
	if session == "" {
		return ctx
	}
	return context.WithValue(ctx, sessionKey{}, session)
}

func sessionOf(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	s, _ := ctx.Value(sessionKey{}).(string)
	return s
}
