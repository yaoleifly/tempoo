package email

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"net"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// This file is the SMTP client of nodemailer 9 (smtp-connection, as
// smtp-transport drives it for verify() and sendMail()) for what Node's
// testAccount and send do: connect (TLS when secure), greeting, EHLO (HELO
// when refused), opportunistic STARTTLS, AUTH PLAIN or LOGIN with the
// first method the server offers, then QUIT (verify) or MAIL / RCPT /
// DATA (send). The errors carry nodemailer's messages where the cause is
// one nodemailer reports itself — a reply it rejects, a refused connection
// to an IP literal, a name that does not resolve, missing credentials.
// Anything else (a TLS failure, a timeout, CRAM-MD5 or XOAUTH2 first in
// the server's list) is unmapped: the routes then leave the request to
// Node where they still can (nothing was sent yet).

// smtpConfig is the transport's options.
type smtpConfig struct {
	Host   string
	Port   int
	Secure bool
	User   string
	Pass   string
}

// mailError is a failure with nodemailer's (or imapflow's) message when
// Mapped; Sent is set once the MAIL command went out (send can no longer
// be handed to Node).
type mailError struct {
	Msg    string
	Mapped bool
	Sent   bool
	Err    error
}

func (e *mailError) Error() string { return e.Msg }
func (e *mailError) Unwrap() error { return e.Err }

func mapped(msg string) *mailError { return &mailError{Msg: msg, Mapped: true} }
func unmapped(err error) *mailError {
	return &mailError{Msg: err.Error(), Err: err}
}

const (
	smtpConnectTimeout = 2 * time.Minute
	smtpGreetTimeout   = 30 * time.Second
	smtpSocketTimeout  = 10 * time.Minute
)

// dialError maps a dial failure to Node's message: `connect ECONNREFUSED
// ip:port` for an IPv4 literal, `getaddrinfo ENOTFOUND host` for a name
// that does not resolve.
func dialError(host string, port int, err error) *mailError {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound && net.ParseIP(host) == nil && host != "" {
		return &mailError{Msg: "getaddrinfo ENOTFOUND " + host, Mapped: true, Err: err}
	}
	if ip := net.ParseIP(host); ip != nil && ip.To4() != nil && strings.Count(host, ".") == 3 && connRefused(err) {
		return &mailError{Msg: "connect ECONNREFUSED " + host + ":" + strconv.Itoa(port), Mapped: true, Err: err}
	}
	return unmapped(err)
}

// wsaeConnRefused is Windows' WSAECONNREFUSED, which syscall.Errno.Is does
// not equate with syscall.ECONNREFUSED there.
const wsaeConnRefused = syscall.Errno(10061)

func connRefused(err error) bool {
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	var errno syscall.Errno
	return runtime.GOOS == "windows" && errors.As(err, &errno) && errno == wsaeConnRefused
}

func dialMail(ctx context.Context, host string, port int, secure bool) (net.Conn, *mailError) {
	if host == "" || port <= 0 || port > 65535 {
		return nil, unmapped(errors.New("unsupported host or port"))
	}
	d := &net.Dialer{Timeout: smtpConnectTimeout}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	var c net.Conn
	var err error
	if secure {
		td := &tls.Dialer{NetDialer: d, Config: tlsConfig(host)}
		c, err = td.DialContext(ctx, "tcp", addr)
	} else {
		c, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, dialError(host, port, err)
	}
	return c, nil
}

func tlsConfig(host string) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}
}

type smtpConn struct {
	c      net.Conn
	r      *bufio.Reader
	secure bool
	host   string

	allowsAuth bool
	auth       []string // supported, in nodemailer's order
	pipelining bool
	stop       func() bool // undoes the context watch
}

// read is one server response: the lines of a multi-line reply joined with
// "\n", as nodemailer's _processResponse hands them over.
func (s *smtpConn) read(timeout time.Duration) (string, error) {
	_ = s.c.SetReadDeadline(time.Now().Add(timeout))
	var lines []string
	for {
		line, err := s.r.ReadString('\n')
		if err != nil {
			return "", err
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines = append(lines, line)
		if !smtpContinued.MatchString(line) {
			break
		}
	}
	str := strings.Join(lines, "\n")
	if !utf8.ValidString(str) {
		str = strings.ToValidUTF8(str, "�")
	}
	return str, nil
}

var smtpContinued = lazyre.New(`^\d+-`)

func (s *smtpConn) cmd(line string) (string, error) {
	_ = s.c.SetWriteDeadline(time.Now().Add(smtpSocketTimeout))
	if _, err := s.c.Write([]byte(line + "\r\n")); err != nil {
		return "", err
	}
	return s.read(smtpSocketTimeout)
}

// ehloName is nodemailer's _getHostname: the machine's name when it is a
// FQDN, else the [127.0.0.1] literal.
func ehloName() string {
	h, err := os.Hostname()
	if err != nil || !strings.Contains(h, ".") {
		return "[127.0.0.1]"
	}
	if ip := net.ParseIP(h); ip != nil && ip.To4() != nil {
		return "[" + h + "]"
	}
	return h
}

var (
	reSTARTTLS   = lazyre.New(`(?im)[ -]STARTTLS\b`)
	rePIPELINING = lazyre.New(`(?im)[ -]PIPELINING\b`)
	reAUTH       = lazyre.New(`(?i)[ -]AUTH\b`)
	reAuthMech   = func(m string) *lazyre.Regexp {
		return lazyre.New(`(?i)[ -]AUTH(?:(\s+|=)[^\n]*\s+|\s+|=)` + regexp.QuoteMeta(m))
	}
	authMechs = []struct {
		name string
		re   *lazyre.Regexp
	}{{"PLAIN", reAuthMech("PLAIN")}, {"LOGIN", reAuthMech("LOGIN")}, {"CRAM-MD5", reAuthMech("CRAM-MD5")}, {"XOAUTH2", reAuthMech("XOAUTH2")}}
)

// smtpOpen connects, reads the greeting and says EHLO (with STARTTLS when
// offered on a plain connection): nodemailer's connect().
func smtpOpen(ctx context.Context, cfg smtpConfig) (*smtpConn, *mailError) {
	c, merr := dialMail(ctx, cfg.Host, cfg.Port, cfg.Secure)
	if merr != nil {
		return nil, merr
	}
	s := &smtpConn{c: c, r: bufio.NewReader(c), secure: cfg.Secure, host: cfg.Host}
	s.stop = context.AfterFunc(ctx, func() { s.c.Close() })
	greet, err := s.read(smtpGreetTimeout)
	if err != nil {
		s.close()
		return nil, unmapped(err)
	}
	if !strings.HasPrefix(greet, "220") {
		s.close()
		return nil, mapped("Invalid greeting. response=" + greet + ": " + greet)
	}
	if merr := s.hello(); merr != nil {
		s.close()
		return nil, merr
	}
	return s, nil
}

func (s *smtpConn) hello() *mailError {
	name := ehloName()
	str, err := s.cmd("EHLO " + name)
	if err != nil {
		return unmapped(err)
	}
	if strings.HasPrefix(str, "421") {
		return mapped("Server terminates connection. response=" + str + ": " + str)
	}
	if !strings.HasPrefix(str, "2") {
		h, err := s.cmd("HELO " + name)
		if err != nil {
			return unmapped(err)
		}
		if !strings.HasPrefix(h, "2") {
			return mapped("Invalid HELO. response=" + h + ": " + h)
		}
		s.allowsAuth = true
		return nil
	}
	if !s.secure && reSTARTTLS.MatchString(str) {
		t, err := s.cmd("STARTTLS")
		if err != nil {
			return unmapped(err)
		}
		if !strings.HasPrefix(t, "2") {
			return mapped("Error upgrading connection with STARTTLS: " + t)
		}
		tc := tls.Client(s.c, tlsConfig(s.host))
		_ = tc.SetDeadline(time.Now().Add(smtpConnectTimeout))
		if err := tc.Handshake(); err != nil {
			return unmapped(err) // "Error initiating TLS - " + Node's TLS text
		}
		_ = tc.SetDeadline(time.Time{})
		s.c, s.r, s.secure = tc, bufio.NewReader(tc), true
		return s.hello()
	}
	s.pipelining = rePIPELINING.MatchString(str)
	s.allowsAuth = reAUTH.MatchString(str)
	s.auth = nil
	for _, m := range authMechs {
		if m.re.MatchString(str) {
			s.auth = append(s.auth, m.name)
		}
	}
	return nil
}

// login is smtp-connection login() with the transport's user/pass auth.
func (s *smtpConn) login(user, pass string) *mailError {
	method := "PLAIN"
	if len(s.auth) > 0 {
		method = s.auth[0]
	}
	if method != "PLAIN" && method != "LOGIN" {
		return unmapped(errors.New("unsupported AUTH method " + method))
	}
	if user == "" || pass == "" {
		return mapped(`Missing credentials for "` + method + `"`)
	}
	b64 := func(v string) string { return base64.StdEncoding.EncodeToString([]byte(v)) }
	var str string
	var err error
	if method == "PLAIN" {
		str, err = s.cmd("AUTH PLAIN " + b64("\x00"+user+"\x00"+pass))
	} else {
		str, err = s.cmd("AUTH LOGIN")
		if err != nil {
			return unmapped(err)
		}
		if !reLogin334.MatchString(str) {
			return mapped(`Invalid login sequence while waiting for "334 VXNlcm5hbWU6": ` + str)
		}
		str, err = s.cmd(b64(user))
		if err != nil {
			return unmapped(err)
		}
		if !reLogin334.MatchString(str) {
			return mapped(`Invalid login sequence while waiting for "334 UGFzc3dvcmQ6": ` + str)
		}
		str, err = s.cmd(b64(pass))
	}
	for err == nil && strings.HasPrefix(str, "334") {
		// _actionAUTHComplete: a challenge after the credentials is
		// answered with an empty line.
		str, err = s.cmd("")
	}
	if err != nil {
		return unmapped(err)
	}
	if !strings.HasPrefix(str, "2") {
		return mapped("Invalid login: " + str)
	}
	return nil
}

var reLogin334 = lazyre.New(`^334[ -]`)

func (s *smtpConn) close() {
	if s.stop != nil {
		s.stop()
	}
	s.c.Close()
}

// smtpVerify is transporter.verify().
func smtpVerify(ctx context.Context, cfg smtpConfig) *mailError {
	s, merr := smtpOpen(ctx, cfg)
	if merr != nil {
		return merr
	}
	defer s.close()
	if s.allowsAuth {
		if merr := s.login(cfg.User, cfg.Pass); merr != nil {
			return merr
		}
	}
	_, _ = s.cmd("QUIT")
	return nil
}

// smtpSend is transporter.sendMail() of a composed message.
func smtpSend(ctx context.Context, cfg smtpConfig, m composed) *mailError {
	s, merr := smtpOpen(ctx, cfg)
	if merr != nil {
		return merr
	}
	defer s.close()
	if s.allowsAuth {
		if merr := s.login(cfg.User, cfg.Pass); merr != nil {
			return merr
		}
	}
	sent := func(e *mailError) *mailError { e.Sent = true; return e }
	str, err := s.cmd("MAIL FROM:<" + m.From + ">")
	if err != nil {
		return sent(unmapped(err))
	}
	if !strings.HasPrefix(str, "2") {
		return sent(mapped("Mail command failed: " + str))
	}
	rejected := 0
	for _, to := range m.To {
		str, err = s.cmd("RCPT TO:<" + to + ">")
		if err != nil {
			return sent(unmapped(err))
		}
		if !strings.HasPrefix(str, "2") {
			rejected++
		}
	}
	if rejected >= len(m.To) {
		return sent(mapped("Can't send mail - all recipients were rejected: " + str))
	}
	str, err = s.cmd("DATA")
	if err != nil {
		return sent(unmapped(err))
	}
	if !strings.HasPrefix(str, "2") && !strings.HasPrefix(str, "3") {
		return sent(mapped("Data command failed: " + str))
	}
	_ = s.c.SetWriteDeadline(time.Now().Add(smtpSocketTimeout))
	if _, err := s.c.Write(dotStuff(m.Raw)); err != nil {
		return sent(unmapped(err))
	}
	str, err = s.read(smtpSocketTimeout)
	if err != nil {
		return sent(unmapped(err))
	}
	if !strings.HasPrefix(str, "2") {
		return sent(mapped("Message failed: " + str))
	}
	return nil
}

// dotStuff is smtp-connection's DataStream: a '.' at the start of a line
// doubled, a bare LF made CRLF, and the terminating dot.
func dotStuff(b []byte) []byte {
	out := make([]byte, 0, len(b)+len(b)/32+5)
	var prev byte = '\n'
	for _, c := range b {
		if c == '.' && prev == '\n' {
			out = append(out, '.')
		} else if c == '\n' && prev != '\r' {
			out = append(out, '\r')
		}
		out = append(out, c)
		prev = c
	}
	switch {
	case len(b) > 0 && b[len(b)-1] == '\n':
		out = append(out, ".\r\n"...)
	case len(b) > 0 && b[len(b)-1] == '\r':
		out = append(out, "\n.\r\n"...)
	default:
		out = append(out, "\r\n.\r\n"...)
	}
	return out
}
