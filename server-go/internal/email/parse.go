package email

import (
	"bytes"
	"encoding/base64"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// This file is the strict subset of mailparser 3's simpleParser (with
// mailsplit, libmime, libqp and nodemailer's addressparser) that Go parses
// itself. parseMail answers ok=false for anything outside the subset, and
// the message then goes to Node's simpleParser (POST /__alma_go/email
// {op:"parse"}), so the stored row is mailparser's either way.
//
// The subset (each rule below was checked against mailparser's source and
// the B15 corpus):
//
//   - CRLF line ends only; a header block, an empty line, a body.
//   - Header lines `key: value` (key printable ASCII without ':'), folded
//     with SP/HT. decodeHeader's unfold, the binary-string trim (bytes
//     09-0D, 20 and A0 at both ends) and the UTF-8 decode are mailparser's;
//     a relevant header that is not valid UTF-8 after that trim, that is
//     repeated (mailparser keeps the last, or concatenates to/cc) or empty
//     goes to Node.
//   - Structure: a root text/plain (or no Content-Type); a
//     multipart/alternative of exactly text/plain then text/html; a
//     multipart/mixed whose first part is one of those, followed only by
//     `Content-Disposition: attachment; filename=<plain ASCII>` parts of a
//     type other than text/plain, text/html, application/octet-stream
//     (mailparser sniffs that one from the name), multipart/* or message/*.
//     No Content-ID, no format=flowed, no Content-Disposition on a text
//     part, no RFC 2231 or encoded-word parameters.
//   - Text parts: charset absent, us-ascii or utf-8 (no iconv) and the
//     content valid UTF-8 and non-empty; transfer encodings 7bit, 8bit,
//     binary, quoted-printable (ASCII, no trailing whitespace, only `=XX`
//     and soft breaks) and base64 (the plain alphabet in 4-char groups).
//   - Subject and Message-ID: verbatim text, or text around exactly one
//     UTF-8 encoded word (Q or B); Message-ID bracketed like
//     ensureMessageIDFormat.
//   - Addresses: `a@b`, `<a@b>`, `Name Words <a@b>`, `"Quoted" <a@b>` and
//     `=?utf-8?…?= <a@b>`, comma-separated, with a plain dot-atom address.
//   - Date: RFC 5322's `[Day, ]D Mon YYYY HH:MM[:SS] (+hhmm|GMT|UT|UTC)`
//     with real ranges (V8's Date parses those the same); no Date header
//     is "now", as in Node.

// parsedAttachment is one of mailparser's attachments as storeMessage
// reads it.
type parsedAttachment struct {
	Filename    *string
	ContentType *string
	Size        *int64
	Content     []byte
}

// parsedMail is the part of simpleParser's result storeMessage reads.
type parsedMail struct {
	MessageID   *string
	Subject     *string
	From        []string // addressList(parsed.from)
	To          []string
	Cc          []string
	Date        *string // toISOString(); nil is "now"
	Text        string  // parsed.text || ''
	HTML        *string
	Attachments []parsedAttachment
}

// mailHeader is one header block: the decoded value of each key that
// matters here, plus the keys that were present.
type mailHeader map[string]string

// relevantHeaders are the keys mailparser reads for the row; a repeat of
// one of them goes to Node.
var relevantHeaders = map[string]bool{
	"from": true, "to": true, "cc": true, "subject": true, "date": true, "message-id": true,
	"content-type": true, "content-transfer-encoding": true, "content-disposition": true,
	"content-id": true,
}

var reHeaderKey = lazyre.New(`^[!-9;-~]+$`)

// binaryTrim is String.prototype.trim on a binary (latin1) string.
func binaryTrim(b []byte) []byte {
	isWS := func(c byte) bool { return (c >= 0x09 && c <= 0x0d) || c == 0x20 || c == 0xa0 }
	for len(b) > 0 && isWS(b[0]) {
		b = b[1:]
	}
	for len(b) > 0 && isWS(b[len(b)-1]) {
		b = b[:len(b)-1]
	}
	return b
}

// splitEntity splits a part (or the message) into its headers and body.
// The header block ends at the first empty line; a part may start with
// that empty line (no headers).
func splitEntity(b []byte) (mailHeader, []byte, bool) {
	var block []byte
	var body []byte
	if bytes.HasPrefix(b, []byte("\r\n")) {
		body = b[2:]
	} else {
		i := bytes.Index(b, []byte("\r\n\r\n"))
		if i < 0 {
			return nil, nil, false
		}
		block, body = b[:i], b[i+4:]
	}
	if len(block) > 256*1024 {
		return nil, nil, false
	}
	h := mailHeader{}
	var lines [][]byte
	for _, l := range bytes.Split(block, []byte("\r\n")) {
		if len(l) == 0 {
			if len(block) == 0 {
				break
			}
			return nil, nil, false
		}
		if l[0] == ' ' || l[0] == '\t' {
			if len(lines) == 0 {
				return nil, nil, false
			}
			lines[len(lines)-1] = append(lines[len(lines)-1], ' ')
			lines[len(lines)-1] = append(lines[len(lines)-1], bytes.TrimLeft(l, " \t")...)
			continue
		}
		lines = append(lines, append([]byte(nil), l...))
	}
	for _, l := range lines {
		c := bytes.IndexByte(l, ':')
		if c <= 0 || !reHeaderKey.Match(l[:c]) {
			return nil, nil, false
		}
		key := strings.ToLower(string(l[:c]))
		if !relevantHeaders[key] {
			continue
		}
		if _, dup := h[key]; dup {
			return nil, nil, false
		}
		v := binaryTrim(l[c+1:])
		if len(v) == 0 || !utf8.Valid(v) {
			return nil, nil, false
		}
		h[key] = string(v)
	}
	return h, body, true
}

// headerValue is a Content-Type / Content-Disposition value with its
// parameters (libmime.parseHeaderValue on the plain forms).
type headerValue struct {
	Value  string
	Params map[string]string
}

var (
	reMimeType  = lazyre.New(`^[a-z0-9][a-z0-9.+-]*/[a-z0-9][a-z0-9.+-]*$`)
	reParamKey  = lazyre.New(`^[a-z0-9-]+$`)
	reBoundary  = lazyre.New(`^[0-9A-Za-z'()+_,./:=?-]{1,70}$`)
	reFilename  = lazyre.New(`^[ -~]+$`)
	reAddrSpec  = lazyre.New(`^[A-Za-z0-9_%+-]+(\.[A-Za-z0-9_%+-]+)*@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*$`)
	reNameWords = lazyre.New(`^[A-Za-z0-9.'_+-]+( [A-Za-z0-9.'_+-]+)*$`)
	reWord      = lazyre.New(`=\?([\w_\-*]+)\?([QqBb])\?([^?]*)\?=`)
	reWordText  = lazyre.New(`^[A-Za-z0-9+/=_.!-]+$`)
	reB64Text   = lazyre.New(`^([A-Za-z0-9+/]{4})*([A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$`)
	reB64Line   = lazyre.New(`^[A-Za-z0-9+/=]*$`)
)

func parseHeaderValue(v string, typed bool) (headerValue, bool) {
	segs := strings.Split(v, ";")
	hv := headerValue{Value: strings.TrimRight(segs[0], " \t"), Params: map[string]string{}}
	if typed && !reMimeType.MatchString(hv.Value) {
		return hv, false
	}
	for _, seg := range segs[1:] {
		seg = strings.Trim(seg, " \t")
		k, val, ok := strings.Cut(seg, "=")
		if !ok || !reParamKey.MatchString(k) {
			return hv, false
		}
		if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
			val = val[1 : len(val)-1]
		}
		if val == "" || strings.ContainsAny(val, "\"\\\t\r\n") || strings.Contains(val, "=?") ||
			val != strings.TrimSpace(val) {
			return hv, false
		}
		if _, dup := hv.Params[k]; dup {
			return hv, false
		}
		hv.Params[k] = val
	}
	return hv, true
}

// mimeEntity is a parsed part of the subset.
type mimeEntity struct {
	hdr  mailHeader
	ct   headerValue
	body []byte
}

func entity(b []byte) (*mimeEntity, bool) {
	h, body, ok := splitEntity(b)
	if !ok {
		return nil, false
	}
	if _, has := h["content-id"]; has {
		return nil, false
	}
	e := &mimeEntity{hdr: h, body: body}
	ct, has := h["content-type"]
	if !has {
		e.ct = headerValue{Value: "text/plain", Params: map[string]string{}}
		return e, true
	}
	if e.ct, ok = parseHeaderValue(ct, true); !ok {
		return nil, false
	}
	for k := range e.ct.Params {
		switch k {
		case "charset", "boundary", "name":
		default:
			return nil, false // format=flowed, delsp, … go to Node
		}
	}
	return e, true
}

// decodeBody is the transfer decoding.
func (e *mimeEntity) decodeBody() ([]byte, bool) {
	cte := strings.ToLower(strings.TrimSpace(e.hdr["content-transfer-encoding"]))
	switch cte {
	case "", "7bit", "8bit", "binary":
		return e.body, true
	case "quoted-printable":
		return qpDecode(e.body)
	case "base64":
		return b64Decode(e.body)
	}
	return nil, false
}

// qpDecode is libqp's decode for input with no trailing whitespace and no
// stray '='.
func qpDecode(b []byte) ([]byte, bool) {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case c == '=':
			if i+2 < len(b) && b[i+1] == '\r' && b[i+2] == '\n' {
				i += 2
				continue
			}
			if i+2 < len(b) && isHex(b[i+1]) && isHex(b[i+2]) {
				n, _ := strconv.ParseUint(string(b[i+1:i+3]), 16, 8)
				out = append(out, byte(n))
				i += 2
				continue
			}
			return nil, false
		case c == '\r':
			if i > 0 && (b[i-1] == ' ' || b[i-1] == '\t') {
				return nil, false
			}
			out = append(out, c)
		case c == '\t' || c == '\n' || (c >= 0x20 && c < 0x7f):
			out = append(out, c)
		default:
			return nil, false
		}
	}
	if n := len(b); n > 0 && (b[n-1] == ' ' || b[n-1] == '\t') {
		return nil, false
	}
	return out, true
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func b64Decode(b []byte) ([]byte, bool) {
	var clean []byte
	for _, line := range bytes.Split(b, []byte("\r\n")) {
		if !reB64Line.Match(line) {
			return nil, false
		}
		clean = append(clean, line...)
	}
	if !reB64Text.Match(clean) {
		return nil, false
	}
	out, err := base64.StdEncoding.DecodeString(string(clean))
	return out, err == nil
}

// textOf is a text part's string: the transfer decoding, the charset
// check, then mailparser's `.replace(/\r?\n/g, '\n')`.
func textOf(e *mimeEntity) (string, bool) {
	if _, has := e.hdr["content-disposition"]; has {
		return "", false
	}
	if cs, has := e.ct.Params["charset"]; has {
		var n []byte
		for _, c := range []byte(strings.ToLower(cs)) {
			if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
				n = append(n, c)
			}
		}
		switch string(n) {
		case "ascii", "usascii", "utf8":
		default:
			return "", false
		}
	}
	if _, has := e.ct.Params["name"]; has {
		return "", false
	}
	b, ok := e.decodeBody()
	if !ok || len(b) == 0 || !utf8.Valid(b) {
		return "", false
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n"), true
}

// splitMultipart is mailsplit's part split for exact delimiter lines: the
// preamble is dropped, the CRLF before a delimiter belongs to it, and the
// epilogue may only be line ends. active are the enclosing boundaries.
func splitMultipart(body []byte, boundary string, active []string) ([][]byte, bool) {
	if !reBoundary.MatchString(boundary) || strings.Contains(boundary, "=?") {
		return nil, false
	}
	for _, a := range active {
		if strings.HasPrefix(a, boundary) || strings.HasPrefix(boundary, a) {
			return nil, false
		}
	}
	all := append([]string{boundary}, active...)
	delim, end := "--"+boundary, "--"+boundary+"--"
	lines := strings.Split(string(body), "\r\n")
	var parts [][]byte
	var cur []string
	state := 0 // 0 preamble, 1 in part, 2 epilogue
	for _, l := range lines {
		switch {
		case l == delim || l == end:
			if state == 2 {
				return nil, false
			}
			if state == 1 {
				parts = append(parts, []byte(strings.Join(cur, "\r\n")))
			}
			cur = nil
			state = 1
			if l == end {
				state = 2
			}
			continue
		}
		for _, a := range all {
			if strings.HasPrefix(l, "--"+a) {
				return nil, false
			}
		}
		switch state {
		case 0:
			if strings.HasPrefix(l, "--") {
				return nil, false
			}
		case 1:
			cur = append(cur, l)
		case 2:
			if l != "" {
				return nil, false
			}
		}
	}
	if state != 2 || len(parts) == 0 {
		return nil, false
	}
	return parts, true
}

// bodyOf reads a text/plain or a multipart/alternative of text/plain +
// text/html into the result.
func bodyOf(e *mimeEntity, p *parsedMail, active []string) bool {
	switch e.ct.Value {
	case "text/plain":
		t, ok := textOf(e)
		if !ok {
			return false
		}
		p.Text = t
		return true
	case "multipart/alternative":
		if !multipartOK(e) {
			return false
		}
		b := e.ct.Params["boundary"]
		parts, ok := splitMultipart(e.body, b, active)
		if !ok || len(parts) != 2 {
			return false
		}
		tp, ok1 := entity(parts[0])
		hp, ok2 := entity(parts[1])
		if !ok1 || !ok2 || tp.ct.Value != "text/plain" || hp.ct.Value != "text/html" {
			return false
		}
		t, ok1 := textOf(tp)
		h, ok2 := textOf(hp)
		if !ok1 || !ok2 {
			return false
		}
		p.Text, p.HTML = t, &h
		return true
	}
	return false
}

func multipartOK(e *mimeEntity) bool {
	if _, has := e.hdr["content-disposition"]; has {
		return false
	}
	for k := range e.ct.Params {
		if k != "boundary" {
			return false
		}
	}
	switch strings.ToLower(strings.TrimSpace(e.hdr["content-transfer-encoding"])) {
	case "", "7bit", "8bit", "binary":
		return true
	}
	return false
}

// attachmentOf is one attachment part of a multipart/mixed.
func attachmentOf(e *mimeEntity) (parsedAttachment, bool) {
	var a parsedAttachment
	t := e.ct.Value
	if t == "text/plain" || t == "text/html" || t == "application/octet-stream" ||
		strings.HasPrefix(t, "multipart/") || strings.HasPrefix(t, "message/") {
		return a, false
	}
	if _, has := e.ct.Params["charset"]; has {
		return a, false
	}
	cd, has := e.hdr["content-disposition"]
	if !has {
		return a, false
	}
	hv, ok := parseHeaderValue(cd, false)
	if !ok || hv.Value != "attachment" || len(hv.Params) != 1 {
		return a, false
	}
	name, ok := hv.Params["filename"]
	if !ok || !reFilename.MatchString(name) || name != strings.TrimSpace(name) || name == "." || name == ".." ||
		strings.ContainsAny(name, `<>:"|?*`) || strings.HasSuffix(name, ".") {
		return a, false
	}
	if n, has := e.ct.Params["name"]; has && n != name {
		return a, false
	}
	b, ok := e.decodeBody()
	if !ok {
		return a, false
	}
	size := int64(len(b))
	a.Filename, a.ContentType, a.Size, a.Content = &name, &t, &size, b
	return a, true
}

// parseMail is simpleParser(source) for the subset; ok=false hands the
// message to Node.
func parseMail(raw []byte) (*parsedMail, bool) {
	// CRLF only: a bare CR or LF goes to Node.
	for i, c := range raw {
		if c == '\n' && (i == 0 || raw[i-1] != '\r') {
			return nil, false
		}
		if c == '\r' && (i+1 >= len(raw) || raw[i+1] != '\n') {
			return nil, false
		}
	}
	root, ok := entity(raw)
	if !ok {
		return nil, false
	}
	if _, has := root.hdr["content-disposition"]; has {
		return nil, false
	}
	p := &parsedMail{}
	switch root.ct.Value {
	case "text/plain", "multipart/alternative":
		if !bodyOf(root, p, nil) {
			return nil, false
		}
	case "multipart/mixed":
		if !multipartOK(root) {
			return nil, false
		}
		b := root.ct.Params["boundary"]
		parts, ok := splitMultipart(root.body, b, nil)
		if !ok {
			return nil, false
		}
		first, ok := entity(parts[0])
		if !ok || !bodyOf(first, p, []string{b}) {
			return nil, false
		}
		for _, raw := range parts[1:] {
			e, ok := entity(raw)
			if !ok {
				return nil, false
			}
			a, ok := attachmentOf(e)
			if !ok {
				return nil, false
			}
			p.Attachments = append(p.Attachments, a)
		}
	default:
		return nil, false
	}
	h := root.hdr
	if v, has := h["subject"]; has {
		s, ok := decodeWords(v)
		if !ok {
			return nil, false
		}
		p.Subject = &s
	}
	if v, has := h["message-id"]; has {
		s, ok := decodeWords(v)
		if !ok || s == "" {
			return nil, false
		}
		if !strings.HasPrefix(s, "<") {
			s = "<" + s
		}
		if !strings.HasSuffix(s, ">") {
			s += ">"
		}
		p.MessageID = &s
	}
	for _, f := range []struct {
		key string
		out *[]string
	}{{"from", &p.From}, {"to", &p.To}, {"cc", &p.Cc}} {
		*f.out = []string{}
		if v, has := h[f.key]; has {
			list, ok := parseAddresses(v)
			if !ok {
				return nil, false
			}
			*f.out = list
		}
	}
	if v, has := h["date"]; has {
		d, ok := parseDate(v)
		if !ok {
			return nil, false
		}
		p.Date = &d
	}
	return p, true
}

// decodeWords is libmime.decodeWords for text with at most one encoded
// word, a UTF-8 one.
func decodeWords(v string) (string, bool) {
	switch strings.Count(v, "=?") {
	case 0:
		return v, true
	case 1:
	default:
		return "", false
	}
	loc := reWord.FindStringSubmatchIndex(v)
	if loc == nil || v[loc[0]:loc[0]+2] != "=?" || strings.Index(v, "=?") != loc[0] {
		return "", false
	}
	word, ok := decodeWord(v[loc[2]:loc[3]], v[loc[4]:loc[5]], v[loc[6]:loc[7]])
	if !ok {
		return "", false
	}
	return v[:loc[0]] + word + v[loc[1]:], true
}

func decodeWord(charset, enc, text string) (string, bool) {
	switch strings.ToLower(charset) {
	case "utf-8", "utf8":
	default:
		return "", false
	}
	if text == "" || !reWordText.MatchString(text) {
		return "", false
	}
	var b []byte
	switch enc {
	case "Q", "q":
		for i := 0; i < len(text); i++ {
			c := text[i]
			switch {
			case c == '_':
				b = append(b, ' ')
			case c == '=':
				if i+2 >= len(text) || !isHex(text[i+1]) || !isHex(text[i+2]) {
					return "", false
				}
				n, _ := strconv.ParseUint(text[i+1:i+3], 16, 8)
				b = append(b, byte(n))
				i += 2
			default:
				b = append(b, c)
			}
		}
	default:
		if !reB64Text.MatchString(text) {
			return "", false
		}
		var err error
		if b, err = base64.StdEncoding.DecodeString(text); err != nil {
			return "", false
		}
	}
	if len(b) == 0 || !utf8.Valid(b) {
		return "", false
	}
	return string(b), true
}

// parseAddresses is addressparser + decodeAddresses + email-manager's
// addressList for the plain forms.
func parseAddresses(v string) ([]string, bool) {
	if strings.ContainsAny(v, ":;()\\[]") {
		return nil, false
	}
	var entries []string
	inQ := false
	start := 0
	for i := 0; i < len(v); i++ {
		switch v[i] {
		case '"':
			inQ = !inQ
		case ',':
			if !inQ {
				entries = append(entries, v[start:i])
				start = i + 1
			}
		}
	}
	if inQ {
		return nil, false
	}
	entries = append(entries, v[start:])
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		e = strings.Trim(e, " \t")
		if e == "" {
			return nil, false
		}
		name, addr, ok := addressEntry(e)
		if !ok {
			return nil, false
		}
		if name != "" {
			out = append(out, name+" <"+addr+">")
		} else {
			out = append(out, addr)
		}
	}
	return out, true
}

func addressEntry(e string) (name, addr string, ok bool) {
	if !strings.HasSuffix(e, ">") {
		if !reAddrSpec.MatchString(e) || strings.Contains(strings.ToLower(e), "xn--") {
			return "", "", false
		}
		return "", e, true
	}
	lt := strings.LastIndexByte(e, '<')
	if lt < 0 || strings.Count(e, "<") != 1 || strings.Count(e, ">") != 1 {
		return "", "", false
	}
	addr = e[lt+1 : len(e)-1]
	if !reAddrSpec.MatchString(addr) || strings.Contains(strings.ToLower(addr), "xn--") {
		return "", "", false
	}
	raw := strings.TrimRight(e[:lt], " \t")
	switch {
	case raw == "":
		return "", addr, true
	case strings.HasPrefix(raw, `"`):
		if len(raw) < 3 || !strings.HasSuffix(raw, `"`) {
			return "", "", false
		}
		q := raw[1 : len(raw)-1]
		if strings.ContainsAny(q, "\"\\@<>") || strings.Contains(q, "=?") || q != strings.TrimSpace(q) || hasControl(q) {
			return "", "", false
		}
		return q, addr, true
	case strings.HasPrefix(raw, "=?"):
		m := reWord.FindStringSubmatch(raw)
		if m == nil || m[0] != raw {
			return "", "", false
		}
		n, ok := decodeWord(m[1], m[2], m[3])
		if !ok || n != strings.TrimSpace(n) || hasControl(n) {
			return "", "", false
		}
		return n, addr, true
	case reNameWords.MatchString(raw):
		if strings.Contains(raw, "@") {
			return "", "", false
		}
		return raw, addr, true
	}
	return "", "", false
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == 0x2028 || r == 0x2029 {
			return true
		}
	}
	return false
}

var reDate = lazyre.New(`^(?:(?:Mon|Tue|Wed|Thu|Fri|Sat|Sun), )?(\d{1,2}) (Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) (\d{4}) (\d{2}):(\d{2})(?::(\d{2}))? ([+-]\d{4}|GMT|UT|UTC)$`)

var months = map[string]time.Month{
	"Jan": 1, "Feb": 2, "Mar": 3, "Apr": 4, "May": 5, "Jun": 6, "Jul": 7, "Aug": 8, "Sep": 9, "Oct": 10, "Nov": 11, "Dec": 12,
}

// parseDate is new Date(value).toISOString() for the RFC 5322 form.
func parseDate(v string) (string, bool) {
	m := reDate.FindStringSubmatch(v)
	if m == nil {
		return "", false
	}
	atoi := func(s string) int { n, _ := strconv.Atoi(s); return n }
	day, mon, year := atoi(m[1]), months[m[2]], atoi(m[3])
	hh, mm, ss := atoi(m[4]), atoi(m[5]), 0
	if m[6] != "" {
		ss = atoi(m[6])
	}
	if year < 1900 || year > 2999 || hh > 23 || mm > 59 || ss > 59 || day < 1 ||
		day > time.Date(year, mon+1, 0, 0, 0, 0, 0, time.UTC).Day() {
		return "", false
	}
	off := 0
	if z := m[7]; z[0] == '+' || z[0] == '-' {
		zh, zm := atoi(z[1:3]), atoi(z[3:5])
		if zh > 14 || zm > 59 {
			return "", false
		}
		off = zh*3600 + zm*60
		if z[0] == '-' {
			off = -off
		}
	}
	t := time.Date(year, mon, day, hh, mm, ss, 0, time.FixedZone("", off))
	return t.UTC().Format("2006-01-02T15:04:05.000Z"), true
}
