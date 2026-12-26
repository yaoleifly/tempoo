package email

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// This file is nodemailer 9's composition of the one message shape Node's
// send() builds — sendMail({from, to, cc, subject, text, inReplyTo,
// references}) — byte for byte: the header order and folding
// (mime-node buildHeaders, mime-funcs foldLines), the RFC 2047 words
// (encodeWord/encodeWords), the address rendering (_convertAddresses), the
// transfer encoding (7bit, quoted-printable as libqp, base64) and the final
// newline (LastNewline). It covers a subset: plain addresses, a subject and
// body without control characters, a body under 16 KB with no CR, an
// In-Reply-To that is one printable ASCII token. compose reports ok=false
// for anything else, and the route leaves the send to Node before it
// connects anywhere (server-go/PLAN.md "B15 result").

// outMail is what EmailChannelManager.send hands sendMail.
type outMail struct {
	From      string   // account.email
	To        []string // draft.to, joined with ', ' by Node
	Cc        []string // draft.cc (nil or empty: no Cc)
	Subject   string
	Text      string
	InReplyTo string // "" is undefined: no In-Reply-To, no References
}

// composed is the message nodemailer would stream, and its envelope.
type composed struct {
	Raw       []byte // headers, blank line, body, final CRLF (before SMTP dot-stuffing)
	From      string // envelope.from
	To        []string
	MessageID string
}

const maxComposeBody = 16 * 1024

var (
	// composeAddr is an address nodemailer leaves as given apart from
	// lowercasing the domain: a dot-atom local part and an LDH domain.
	composeAddr = lazyre.New(`^[A-Za-z0-9_%+-]+(?:\.[A-Za-z0-9_%+-]+)*@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*$`)
	// composeName is a display name addressparser keeps verbatim and
	// _encodeAddressName leaves bare (/^[\w ]*$/): words, single spaces.
	composeName = lazyre.New(`^[A-Za-z0-9_]+(?: [A-Za-z0-9_]+)*$`)
	// composeMsgID is one msg-id token: no whitespace, no control.
	composeMsgID = lazyre.New(`^[\x21-\x7e]+$`)
)

// composeAddress renders one draft entry as _convertAddresses does, with
// its envelope address; ok=false outside the subset.
func composeAddress(entry string) (header, addr string, ok bool) {
	if composeAddr.MatchString(entry) {
		a := lowerDomain(entry)
		return a, a, true
	}
	i := strings.LastIndex(entry, " <")
	if i <= 0 || !strings.HasSuffix(entry, ">") {
		return "", "", false
	}
	name, a := entry[:i], entry[i+2:len(entry)-1]
	if !composeAddr.MatchString(a) {
		return "", "", false
	}
	a = lowerDomain(a)
	switch {
	case composeName.MatchString(name):
		// a name equal to the address is dropped by addressparser; a
		// name here holds no '@', so it never is.
		return name + " <" + a + ">", a, true
	case nonASCIIName(name):
		return encodeWord(name, textEncoding(name)) + " <" + a + ">", a, true
	}
	return "", "", false
}

// nonASCIIName is a name of non-ASCII letters (and ASCII word chars) with
// single spaces, which addressparser keeps as one text token and
// _encodeAddressName mime-encodes whole.
func nonASCIIName(name string) bool {
	if !utf8.ValidString(name) || strings.TrimSpace(name) != name || strings.Contains(name, "  ") {
		return false
	}
	hasWide := false
	for _, r := range name {
		switch {
		case r >= 0x80:
			if r == 0x85 || r == 0xa0 || r == 0x1680 || (r >= 0x2000 && r <= 0x200a) || r == 0x2028 || r == 0x2029 || r == 0x202f || r == 0x205f || r == 0x3000 || r == 0xfeff {
				return false // JS whitespace
			}
			hasWide = true
		case r == ' ', r == '_', r >= '0' && r <= '9', r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z':
		default:
			return false
		}
	}
	return hasWide
}

func lowerDomain(a string) string {
	at := strings.LastIndexByte(a, '@')
	return a[:at+1] + strings.ToLower(a[at+1:])
}

// compose builds the message; ok=false is "leave it to Node".
func compose(m outMail, now time.Time) (composed, bool) {
	var c composed
	fromHdr, from, ok := composeAddress(m.From)
	if !ok {
		return c, false
	}
	c.From = from
	seen := map[string]bool{}
	list := func(entries []string) (string, bool) {
		var parts []string
		for _, e := range entries {
			h, a, ok := composeAddress(e)
			if !ok {
				return "", false
			}
			parts = append(parts, h)
			if !seen[a] {
				seen[a] = true
				c.To = append(c.To, a)
			}
		}
		return strings.Join(parts, ", "), true
	}
	toHdr, ok := list(m.To)
	if !ok || toHdr == "" {
		return c, false
	}
	ccHdr, ok := list(m.Cc)
	if !ok {
		return c, false
	}
	if !plainHeaderText(m.Subject) || strings.TrimSpace(m.Subject) == "" {
		return c, false
	}
	if m.InReplyTo != "" && !composeMsgID.MatchString(m.InReplyTo) {
		return c, false
	}
	if len(m.Text) > maxComposeBody || m.Text == "" || !utf8.ValidString(m.Text) || strings.ContainsRune(m.Text, '\r') {
		return c, false
	}
	for _, r := range m.Text {
		if r == 0x2028 || r == 0x2029 {
			return c, false // a JS line terminator in the long-line check
		}
	}

	c.MessageID = newMessageID(from)
	var h []string
	add := func(k, v string) { h = append(h, foldLines(k+": "+v, 76)) }
	add("From", fromHdr)
	add("To", toHdr)
	if ccHdr != "" {
		add("Cc", ccHdr)
	}
	if m.InReplyTo != "" {
		id := bracket(m.InReplyTo)
		add("In-Reply-To", id)
		add("References", id)
	}
	add("Subject", encodeHeaderText(m.Subject))
	add("Message-ID", c.MessageID)
	cte, body := transferEncode(m.Text)
	add("Content-Transfer-Encoding", cte)
	add("Date", now.UTC().Format("Mon, 02 Jan 2006 15:04:05 +0000"))
	add("MIME-Version", "1.0")
	add("Content-Type", "text/plain; charset=utf-8")
	raw := strings.Join(h, "\r\n") + "\r\n\r\n" + body
	// LastNewline
	switch {
	case strings.HasSuffix(raw, "\n"):
	case strings.HasSuffix(raw, "\r"):
		raw += "\n"
	default:
		raw += "\r\n"
	}
	c.Raw = []byte(raw)
	return c, true
}

// bracket is the Message-ID / In-Reply-To / References normalization for a
// single token.
func bracket(v string) string {
	if !strings.HasPrefix(v, "<") {
		v = "<" + v
	}
	if !strings.HasSuffix(v, ">") {
		v += ">"
	}
	return v
}

// newMessageID is _generateMessageId: a UUID-like hex id at the envelope
// sender's domain.
func newMessageID(from string) string {
	part := func(n int) string {
		b := make([]byte, n)
		_, _ = rand.Read(b)
		return hex.EncodeToString(b)
	}
	domain := from[strings.LastIndexByte(from, '@')+1:]
	return "<" + part(4) + "-" + part(2) + "-" + part(2) + "-" + part(2) + "-" + part(6) + "@" + domain + ">"
}

// plainHeaderText is a subject with no control character (which nodemailer
// would replace or force into an encoded word) and valid UTF-8.
func plainHeaderText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// encodeHeaderText is _encodeHeaderText for a value with no control char:
// encodeWords(value, enc, 52, encodeAll=true).
func encodeHeaderText(v string) string {
	needs := false
	for _, r := range v {
		if r == '"' || r >= 0x80 {
			needs = true
			break
		}
	}
	if !needs {
		return v
	}
	return encodeWord(v, textEncoding(v))
}

// textEncoding is _getTextEncoding, counted in UTF-16 units.
func textEncoding(v string) byte {
	nonLatin, latin := 0, 0
	for _, r := range v {
		switch {
		case r >= 0x10000:
			nonLatin += 2
		case r <= 0x08, r == 0x0b, r == 0x0c, r >= 0x0e && r <= 0x1f, r >= 0x80:
			nonLatin++
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z':
			latin++
		}
	}
	if nonLatin < latin {
		return 'Q'
	}
	return 'B'
}

// encodeWord is mimeFuncs.encodeWord(data, enc, 52).
func encodeWord(data string, enc byte) string {
	const maxLen = 52 - 7 - 5 // 'UTF-8'
	var str string
	if enc == 'Q' {
		var b strings.Builder
		for _, ch := range []byte(qpEncode([]byte(data))) {
			switch {
			case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9', strings.IndexByte("!*+-/=", ch) >= 0:
				b.WriteByte(ch)
			case ch == ' ':
				b.WriteByte('_')
			default:
				b.WriteString("=" + strings.ToUpper(hex.EncodeToString([]byte{ch})))
			}
		}
		str = b.String()
		if len(str) > maxLen {
			str = strings.Join(splitMimeEncoded(str, maxLen), "?= =?UTF-8?Q?")
		}
	} else {
		bmax := max(3, (maxLen-maxLen%4)/4*3)
		full := base64.StdEncoding.EncodeToString([]byte(data))
		if len(full) > bmax {
			var parts []string
			lpart := ""
			i := 0
			for _, r := range data {
				chr := string(r)
				if len(lpart)+len(chr) <= bmax || i == 0 {
					lpart += chr
				} else {
					parts = append(parts, base64.StdEncoding.EncodeToString([]byte(lpart)))
					lpart = chr
				}
				i += len(utf16.Encode([]rune{r}))
			}
			if lpart != "" {
				parts = append(parts, base64.StdEncoding.EncodeToString([]byte(lpart)))
			}
			str = strings.Join(parts, "?= =?UTF-8?B?")
		} else {
			str = full
		}
	}
	out := "=?UTF-8?" + string(enc) + "?" + str
	if !strings.HasSuffix(str, "?=") {
		out += "?="
	}
	return out
}

var (
	splitTailEsc = lazyre.New(`(?i)=[0-9A-F]?$`)
	splitHeadEsc = lazyre.New(`(?i)^=([0-9A-F]{2})`)
)

// splitMimeEncoded is mimeFuncs.splitMimeEncodedString (ASCII input).
func splitMimeEncoded(str string, maxlen int) []string {
	maxlen = max(maxlen, 12)
	var lines []string
	for len(str) > 0 {
		cur := str
		if len(cur) > maxlen {
			cur = cur[:maxlen]
		}
		if loc := splitTailEsc.FindStringIndex(cur); loc != nil {
			cur = cur[:loc[0]]
		}
		for {
			m := splitHeadEsc.FindStringSubmatch(str[len(cur):])
			if m == nil {
				break
			}
			b, _ := hex.DecodeString(m[1])
			if b[0] < 0xc2 && b[0] > 0x7f {
				cur = cur[:len(cur)-3]
				continue
			}
			break
		}
		if len(cur) > 0 {
			lines = append(lines, cur)
		}
		str = str[len(cur):]
	}
	return lines
}

func isJSSpaceASCII(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r'
}

// foldLines is mimeFuncs.foldLines(str, lineLength, false) for an ASCII
// header line.
func foldLines(str string, lineLength int) string {
	pos, n := 0, len(str)
	var res strings.Builder
	for pos < n {
		line := str[pos:min(n, pos+lineLength)]
		if len(line) < lineLength {
			res.WriteString(line)
			break
		}
		if i := strings.IndexAny(line, "\r\n"); i >= 0 {
			end := i + 1
			if line[i] == '\r' && i+1 < len(line) && line[i+1] == '\n' {
				end = i + 2
			}
			line = line[:end]
			res.WriteString(line)
			pos += len(line)
			continue
		}
		// /(\s+)[^\s]*$/
		j := len(line)
		for j > 0 && !isJSSpaceASCII(line[j-1]) {
			j--
		}
		k := j
		for k > 0 && isJSSpaceASCII(line[k-1]) {
			k--
		}
		if j > 0 && k > 0 {
			line = line[:k]
		} else if rest := str[pos+len(line):]; rest != "" && !isJSSpaceASCII(rest[0]) {
			e := 0
			for e < len(rest) && !isJSSpaceASCII(rest[e]) {
				e++
			}
			line += rest[:e]
		}
		res.WriteString(line)
		pos += len(line)
		if pos < n {
			res.WriteString("\r\n")
		}
	}
	return res.String()
}

// qpEncode is libqp encode().
func qpEncode(b []byte) string {
	var out strings.Builder
	for i, c := range b {
		in := c == 0x09 || c == 0x0a || c == 0x0d || (c >= 0x20 && c <= 0x3c) || (c >= 0x3e && c <= 0x7e)
		if in && (c == 0x20 || c == 0x09) && (i == len(b)-1 || b[i+1] == 0x0a || b[i+1] == 0x0d) {
			in = false
		}
		if in {
			out.WriteByte(c)
			continue
		}
		out.WriteString("=" + strings.ToUpper(hex.EncodeToString([]byte{c})))
	}
	return out.String()
}

var (
	qpSoftBreak = lazyre.New(`[ \t.,!?][^ \t.,!?]*$`)
	qpEscTail   = lazyre.New(`(?i)=[\da-f]{0,2}$`)
	qpEscTail1  = lazyre.New(`(?i)=[\da-f]?$`)
	qpEscOnly   = lazyre.New(`(?i)^(?:=[\da-f]{2}){1,4}$`)
	qpEsc2      = lazyre.New(`(?i)=[\da-f]{2}$`)
)

// qpWrap is libqp wrap(str, 76) for ASCII input.
func qpWrap(str string, lineLength int) string {
	if len(str) <= lineLength {
		return str
	}
	pos, n := 0, len(str)
	margin := lineLength / 3
	var res strings.Builder
	for pos < n {
		line := str[pos:min(n, pos+lineLength)]
		if i := strings.Index(line, "\r\n"); i >= 0 {
			line = line[:i+2]
			res.WriteString(line)
			pos += len(line)
			continue
		}
		if strings.HasSuffix(line, "\n") {
			res.WriteString(line)
			pos += len(line)
			continue
		}
		tail := line[max(0, len(line)-margin):]
		if i := strings.IndexByte(tail, '\n'); i >= 0 {
			// /\n.*?$/ — '.' stops at a line terminator, so the match is
			// from the last \n of the tail.
			last := strings.LastIndexByte(tail, '\n')
			if strings.ContainsAny(tail[last+1:], "\r") {
				last = -1
			}
			if last >= 0 {
				mlen := len(tail) - last
				line = line[:len(line)-(mlen-1)]
				res.WriteString(line)
				pos += len(line)
				continue
			}
		}
		if loc := qpSoftBreak.FindStringIndex(tail); len(line) > lineLength-margin && loc != nil {
			mlen := len(tail) - loc[0]
			line = line[:len(line)-(mlen-1)]
		} else if qpEscTail.MatchString(line) {
			if loc := qpEscTail1.FindStringIndex(line); loc != nil {
				line = line[:loc[0]]
			}
			for len(line) > 3 && len(line) < n-pos && !qpEscOnly.MatchString(line) {
				loc := qpEsc2.FindStringIndex(line)
				if loc == nil {
					break
				}
				code, _ := hex.DecodeString(line[loc[0]+1:])
				if code[0] < 128 {
					break
				}
				line = line[:len(line)-3]
				if code[0] >= 0xc0 {
					break
				}
			}
		}
		if pos+len(line) < n && !strings.HasSuffix(line, "\n") {
			if len(line) == lineLength && qpEsc2.MatchString(line) {
				line = line[:len(line)-3]
			} else if len(line) == lineLength {
				line = line[:len(line)-1]
			}
			pos += len(line)
			line += "=\r\n"
		} else {
			pos += len(line)
		}
		res.WriteString(line)
	}
	return res.String()
}

// transferEncode is getTransferEncoding plus the content stream for a text
// body (one chunk: the body is under 16 KB).
func transferEncode(text string) (string, string) {
	plain := true
	for _, r := range text {
		if r <= 0x08 || r == 0x0b || r == 0x0c || (r >= 0x0e && r <= 0x1f) || r >= 0x80 {
			plain = false
			break
		}
	}
	if plain {
		long := false
		for _, l := range strings.Split(text, "\n") {
			if len(l) >= 77 {
				long = true
				break
			}
		}
		if !long {
			return "7bit", text
		}
	}
	if textEncoding(text) == 'Q' {
		return "quoted-printable", qpWrap(qpEncode([]byte(text)), 76)
	}
	b64 := base64.StdEncoding.EncodeToString([]byte(text))
	var lines []string
	for len(b64) > 76 {
		lines = append(lines, b64[:76])
		b64 = b64[76:]
	}
	lines = append(lines, b64)
	return "base64", strings.Join(lines, "\r\n")
}
