package email

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-sasl"
)

// This file is the part of imapflow 1.x that EmailAccountRunner and
// testAccount drive: connect (TLS when secure, else opportunistic
// STARTTLS), authenticate as imapflow does (AUTHENTICATE PLAIN, or LOGIN,
// when the server offers either; LOGIN otherwise), SELECT INBOX, STATUS
// UIDNEXT, UID FETCH n:* BODY.PEEK[], IDLE (a NOOP every two minutes
// where the server has no IDLE) and the EXISTS event. The protocol runs on
// go-imap v2's imapclient; only the greeting and STARTTLS are done here,
// because imapclient's STARTTLS is all or nothing and imapflow's is
// opportunistic.
//
// The errors carry imapflow's messages where imapflow sets them itself:
// "Command failed" for a NO or BAD to LOGIN / AUTHENTICATE / SELECT, "No
// password configured", "Login is disabled", and the dial errors of
// dialError. Anything else (a TLS failure, a timeout, a dropped
// connection) is unmapped.

const (
	imapGreetTimeout = 16 * time.Second
	imapCmdTimeout   = 5 * time.Minute
	imapNoopInterval = 2 * time.Minute
)

type imapConfig struct {
	Host   string
	Port   int
	Secure bool
	User   string
	Pass   string
}

// imapConn is one authenticated connection.
type imapConn struct {
	c    *imapclient.Client
	raw  net.Conn
	caps imap.CapSet

	// exists gets a token when the server reports a new message count
	// (imapflow's 'exists' event); it never blocks the reader.
	exists chan struct{}
	mu     sync.Mutex
	count  uint32
	known  bool
}

// prefixedConn reads r (already-read bytes, then the connection).
type prefixedConn struct {
	net.Conn
	r io.Reader
}

func (p prefixedConn) Read(b []byte) (int, error) { return p.r.Read(b) }

// imapLine reads one response line (without CRLF).
func imapLine(c net.Conn, br *bufio.Reader, d time.Duration) (string, error) {
	_ = c.SetReadDeadline(time.Now().Add(d))
	line, err := br.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// imapCaps is the capability list of a "* CAPABILITY ..." line or a
// "[CAPABILITY ...]" response code.
func imapCaps(line string) []string {
	up := strings.ToUpper(line)
	if i := strings.Index(up, "[CAPABILITY "); i >= 0 {
		rest := line[i+len("[CAPABILITY "):]
		if j := strings.IndexByte(rest, ']'); j >= 0 {
			return strings.Fields(rest[:j])
		}
		return nil
	}
	if strings.HasPrefix(up, "* CAPABILITY ") {
		return strings.Fields(line[len("* CAPABILITY "):])
	}
	return nil
}

func hasCap(caps []string, name string) bool {
	for _, c := range caps {
		if strings.EqualFold(c, name) {
			return true
		}
	}
	return false
}

// imapTagged sends a command and reads up to its tagged reply; untagged
// lines go to seen.
func imapTagged(c net.Conn, br *bufio.Reader, tag, cmd string, seen func(string)) (string, error) {
	_ = c.SetWriteDeadline(time.Now().Add(imapGreetTimeout))
	if _, err := io.WriteString(c, tag+" "+cmd+"\r\n"); err != nil {
		return "", err
	}
	for {
		line, err := imapLine(c, br, imapGreetTimeout)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(line, tag+" ") {
			return line[len(tag)+1:], nil
		}
		seen(line)
	}
}

// imapOpen is new ImapFlow({...}).connect(): connected and authenticated.
func imapOpen(ctx context.Context, cfg imapConfig) (*imapConn, *mailError) {
	conn, merr := dialMail(ctx, cfg.Host, cfg.Port, cfg.Secure)
	if merr != nil {
		return nil, merr
	}
	// The context bounds the whole connect; afterwards the caller owns
	// the connection's lifetime.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	ic, merr := imapHandshake(conn, cfg)
	if !stop() {
		if ic != nil {
			ic.c.Close()
		}
		if merr == nil {
			merr = unmapped(ctx.Err())
		}
		return nil, merr
	}
	if merr != nil {
		conn.Close()
		return nil, merr
	}
	return ic, nil
}

func imapHandshake(conn net.Conn, cfg imapConfig) (*imapConn, *mailError) {
	br := bufio.NewReader(conn)
	greeting, err := imapLine(conn, br, imapGreetTimeout)
	if err != nil {
		return nil, unmapped(err)
	}
	up := strings.ToUpper(greeting)
	if !strings.HasPrefix(up, "* OK") {
		// PREAUTH or BYE: imapflow's handling is not ported.
		return nil, unmapped(fmt.Errorf("unexpected greeting %q", greeting))
	}
	var r io.Reader = br
	if !cfg.Secure {
		caps := imapCaps(greeting)
		if caps == nil {
			st, err := imapTagged(conn, br, "A0", "CAPABILITY", func(l string) {
				if c := imapCaps(l); c != nil {
					caps = c
				}
			})
			if err != nil {
				return nil, unmapped(err)
			}
			if !strings.HasPrefix(strings.ToUpper(st), "OK") {
				return nil, unmapped(fmt.Errorf("CAPABILITY: %s", st))
			}
		}
		if hasCap(caps, "STARTTLS") {
			st, err := imapTagged(conn, br, "A1", "STARTTLS", func(string) {})
			if err != nil {
				return nil, unmapped(err)
			}
			if strings.HasPrefix(strings.ToUpper(st), "OK") {
				tc := tls.Client(prefixedConn{conn, br}, tlsConfig(cfg.Host))
				_ = conn.SetDeadline(time.Now().Add(imapGreetTimeout))
				if err := tc.Handshake(); err != nil {
					return nil, unmapped(err)
				}
				conn = tc
				r = tc
			}
		}
	}
	_ = conn.SetDeadline(time.Time{})
	// imapclient starts at the greeting: hand it a plain one (it asks for
	// the capabilities itself) and what follows on the wire.
	wrapped := prefixedConn{conn, io.MultiReader(strings.NewReader("* OK ready\r\n"), r)}
	ic := &imapConn{raw: conn, exists: make(chan struct{}, 1)}
	ic.c = imapclient.New(wrapped, &imapclient.Options{
		UnilateralDataHandler: &imapclient.UnilateralDataHandler{Mailbox: ic.mailboxUpdate},
	})
	if err := ic.c.WaitGreeting(); err != nil {
		ic.c.Close()
		return nil, unmapped(err)
	}
	if merr := ic.auth(cfg); merr != nil {
		ic.c.Close()
		return nil, merr
	}
	ic.caps = ic.c.Caps()
	if ic.caps.Has(imap.CapID) {
		// NetEase rejects SELECT without a post-login ID (RFC 2971).
		// Other servers may advertise ID but reject it with NO or BAD.
		var status *imap.Error
		if _, err := ic.c.ID(&imap.IDData{Name: "Alma"}).Wait(); err != nil && !errors.As(err, &status) {
			ic.c.Close()
			return nil, unmapped(err)
		}
	}
	return ic, nil
}

// commandFailed maps a tagged NO / BAD to imapflow's "Command failed".
func commandFailed(err error) *mailError {
	var ie *imap.Error
	if errors.As(err, &ie) {
		return &mailError{Msg: "Command failed", Mapped: true, Err: err}
	}
	return unmapped(err)
}

func (ic *imapConn) auth(cfg imapConfig) *mailError {
	if cfg.Pass == "" {
		return mapped("No password configured")
	}
	caps := ic.c.Caps()
	// imapflow forces LOGIN for an MS-style domain\user or a slash.
	forceLogin := strings.ContainsAny(cfg.User, `\/`)
	var err error
	switch {
	case caps.Has(imap.AuthCap(sasl.Plain)) && !forceLogin:
		err = ic.c.Authenticate(sasl.NewPlainClient("", cfg.User, cfg.Pass))
	case caps.Has(imap.AuthCap(sasl.Login)) && !forceLogin:
		err = ic.c.Authenticate(sasl.NewLoginClient(cfg.User, cfg.Pass))
	case caps.Has(imap.CapLoginDisabled):
		return mapped("Login is disabled")
	default:
		err = ic.c.Login(cfg.User, cfg.Pass).Wait()
	}
	if err != nil {
		return commandFailed(err)
	}
	return nil
}

func (ic *imapConn) mailboxUpdate(d *imapclient.UnilateralDataMailbox) {
	if d.NumMessages == nil {
		return
	}
	ic.mu.Lock()
	changed := ic.known && *d.NumMessages != ic.count
	ic.count, ic.known = *d.NumMessages, true
	ic.mu.Unlock()
	if changed {
		select {
		case ic.exists <- struct{}{}:
		default:
		}
	}
}

// selectInbox is mailboxOpen('INBOX'); it returns String(uidValidity ?? "").
func (ic *imapConn) selectInbox() (string, *mailError) {
	d, err := ic.c.Select("INBOX", nil).Wait()
	if err != nil {
		return "", commandFailed(err)
	}
	ic.mu.Lock()
	ic.count, ic.known = d.NumMessages, true
	ic.mu.Unlock()
	if d.UIDValidity == 0 {
		return "", nil
	}
	return strconv.FormatUint(uint64(d.UIDValidity), 10), nil
}

// uidNext is Number(status('INBOX', {uidNext: true}).uidNext ?? 1).
func (ic *imapConn) uidNext() (uint32, error) {
	d, err := ic.c.Status("INBOX", &imap.StatusOptions{UIDNext: true}).Wait()
	if err != nil {
		return 0, err
	}
	if d.UIDNext == 0 {
		return 1, nil
	}
	return uint32(d.UIDNext), nil
}

// fetchSince is fetch(`${since + 1}:*`, {uid, source}, {uid: true}): fn
// sees each message's UID and source (nil when the server sent none).
func (ic *imapConn) fetchSince(since uint32, fn func(uid uint32, source []byte) error) error {
	set := imap.UIDSet{imap.UIDRange{Start: imap.UID(since + 1), Stop: 0}}
	section := &imap.FetchItemBodySection{Peek: true}
	cmd := ic.c.Fetch(set, &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{section}})
	var ferr error
	for {
		msg := cmd.Next()
		if msg == nil {
			break
		}
		buf, err := msg.Collect()
		if err != nil {
			ferr = err
			break
		}
		if ferr = fn(uint32(buf.UID), buf.FindBodySection(section)); ferr != nil {
			break
		}
	}
	if err := cmd.Close(); err != nil && ferr == nil {
		ferr = err
	}
	return ferr
}

// close is logout().catch(() => close()).
func (ic *imapConn) close() {
	done := make(chan struct{})
	go func() {
		_ = ic.c.Logout().Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	ic.c.Close()
}
