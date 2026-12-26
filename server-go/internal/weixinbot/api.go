package weixinbot

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const cdnBaseURL = "https://novac2c.cdn.weixin.qq.com/c2c"

// baseInfo is BASE_INFO.
func baseInfo() *jsonx.Object { return obj("channel_version", "0.1.0") }

func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

func randomWechatUIN() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	n := binary.LittleEndian.Uint32(b[:])
	return base64.StdEncoding.EncodeToString([]byte(strconv.FormatUint(uint64(n), 10)))
}

// errFetch is undici's message for a request that never got an answer.
var errFetch = errors.New("fetch failed")

// apiPost is weixin-bot.ts apiPost: the parsed answer (ids kept exact), or
// "HTTP n: body".
func (b *Bot) apiPost(ctx context.Context, baseURL, endpoint string, body *jsonx.Object, token string) (any, error) {
	verbose := !strings.Contains(endpoint, "getupdates")
	if verbose {
		b.logf("[WeixinAPI] POST %s", endpoint)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+endpoint, bytes.NewReader(jsonx.Marshal(body)))
	if err != nil {
		return nil, errFetch
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("AuthorizationType", "ilink_bot_token")
	req.Header.Set("X-WECHAT-UIN", randomWechatUIN())
	req.Header.Set("Content-Type", "application/json")
	res, err := b.client().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errFetch
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	text := toWellFormed(data)
	if verbose {
		b.logf("[WeixinAPI] POST %s -> %d %s", endpoint, res.StatusCode, prefix(text, 300))
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, fmt.Errorf("HTTP %d: %s", res.StatusCode, text)
	}
	v, err := parseWeixinJSON(text)
	if err != nil {
		return nil, errors.New(jsonSyntaxMessage(text))
	}
	return v, nil
}

// jsonSyntaxMessage approximates V8's JSON.parse SyntaxError message.
func jsonSyntaxMessage(text string) string {
	if strings.TrimSpace(text) == "" {
		return "Unexpected end of JSON input"
	}
	return "Unexpected token in JSON: " + strconv.Quote(prefix(text, 32)) + " is not valid JSON"
}

// toWellFormed is res.text(): invalid UTF-8 becomes U+FFFD.
func toWellFormed(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	return strings.ToValidUTF8(string(b), "�")
}

// prefix is s.substring(0, n) (UTF-16 units approximated by runes).
func prefix(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// weixinSendError is weixinSendError: the error a sendmessage answer
// carries (ret / errcode not 0), or "".
func weixinSendError(resp any) string {
	o, ok := jsonx.AsObject(resp)
	if !ok {
		return ""
	}
	ret, _ := o.Val("ret").(float64)
	errcode, _ := o.Val("errcode").(float64)
	if ret == 0 && errcode == 0 {
		return ""
	}
	s := "sendmessage failed: ret=" + jsonx.ToString(ret) + " errcode=" + jsonx.ToString(errcode)
	if m := o.Val("errmsg"); jsonx.Truthy(m) {
		s += " " + jsonx.ToString(m)
	}
	return s
}

// expiredHint ends the error of a send WeChat refuses for an expired
// session, with or without a context token.
const expiredHint = "WeChat needs a new message from this user before the bot can write to them again / 微信会话已过期，请先给机器人发一条消息"

// staleContextToken: WeChat refused the send for its context — ret -2
// ("prepare failed") or -14 (session timeout), which an expired
// context_token answers.
func staleContextToken(resp any) bool {
	o, ok := jsonx.AsObject(resp)
	if !ok {
		return false
	}
	ret, _ := o.Val("ret").(float64)
	errcode, _ := o.Val("errcode").(float64)
	return ret == -2 || ret == -14 || errcode == -14
}

// ── AES-128-ECB (PKCS7), the CDN's encryption ──

var hex32 = lazyre.New(`^[0-9a-fA-F]{32}$`)

// nodeBase64 is Buffer.from(s, 'base64'): lenient (URL-safe letters,
// missing padding and stray characters accepted).
func nodeBase64(s string) []byte {
	var b strings.Builder
	for _, c := range s {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '+', c == '/':
			b.WriteRune(c)
		case c == '-':
			b.WriteByte('+')
		case c == '_':
			b.WriteByte('/')
		case c == '=':
			goto done
		}
	}
done:
	t := b.String()
	if len(t)%4 == 1 {
		t = t[:len(t)-1]
	}
	out, _ := base64.RawStdEncoding.DecodeString(t)
	return out
}

// parseAesKey is parseAesKey: a hex key, base64 of 16 bytes, or base64 of
// a hex string.
func parseAesKey(raw string) ([]byte, error) {
	if hex32.MatchString(raw) {
		return hex.DecodeString(raw)
	}
	d := nodeBase64(raw)
	if len(d) == 16 {
		return d, nil
	}
	if len(d) == 32 && hex32.Match(d) {
		return hex.DecodeString(string(d))
	}
	return nil, errors.New("Invalid AES key: " + raw)
}

func encryptAesEcb(plain, key []byte) []byte {
	c, err := aes.NewCipher(key)
	if err != nil {
		return nil
	}
	pad := 16 - len(plain)%16
	buf := make([]byte, len(plain)+pad)
	copy(buf, plain)
	for i := len(plain); i < len(buf); i++ {
		buf[i] = byte(pad)
	}
	for i := 0; i < len(buf); i += 16 {
		c.Encrypt(buf[i:i+16], buf[i:i+16])
	}
	return buf
}

var errBadDecrypt = errors.New("bad decrypt")

func decryptAesEcb(ct, key []byte) ([]byte, error) {
	c, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(ct) == 0 || len(ct)%16 != 0 {
		return nil, errors.New("wrong final block length")
	}
	out := make([]byte, len(ct))
	for i := 0; i < len(ct); i += 16 {
		c.Decrypt(out[i:i+16], ct[i:i+16])
	}
	pad := int(out[len(out)-1])
	if pad == 0 || pad > 16 {
		return nil, errBadDecrypt
	}
	for _, p := range out[len(out)-pad:] {
		if int(p) != pad {
			return nil, errBadDecrypt
		}
	}
	return out[:len(out)-pad], nil
}

// ── MIME and Markdown ──

var mimeMap = map[string]string{
	"jpg": "image/jpeg", "jpeg": "image/jpeg", "png": "image/png", "gif": "image/gif", "webp": "image/webp",
	"mp4": "video/mp4", "mov": "video/quicktime", "avi": "video/x-msvideo", "webm": "video/webm",
	"mp3": "audio/mpeg", "wav": "audio/wav", "ogg": "audio/ogg", "m4a": "audio/mp4",
	"pdf": "application/pdf", "doc": "application/msword",
	"docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	"xls":  "application/vnd.ms-excel",
	"xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	"ppt":  "application/vnd.ms-powerpoint",
	"pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	"txt":  "text/plain", "csv": "text/csv", "json": "application/json", "xml": "application/xml",
	"zip": "application/zip", "rar": "application/x-rar-compressed", "7z": "application/x-7z-compressed",
}

// mimeFromFilename is getMimeFromFilename: what follows the last '.' of
// the whole string.
func mimeFromFilename(name string) string {
	if name == "" {
		return "application/octet-stream"
	}
	ext := strings.ToLower(name[strings.LastIndexByte(name, '.')+1:])
	if m, ok := mimeMap[ext]; ok {
		return m
	}
	return "application/octet-stream"
}

// jsS is JS's `\s` as a regexp class body.
const jsS = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

var mdSteps = []struct {
	re  *lazyre.Regexp
	rep string
}{
	{lazyre.New("(?m)^```[a-zA-Z]*[" + jsS + "]*$"), ""},
	{lazyre.New(`(?m)^#{1,6}[` + jsS + `]+([^\n\r\x{2028}\x{2029}]+)$`), "${1}"},
	{lazyre.New(`\*{1,3}([^*]+)\*{1,3}`), "${1}"},
	{lazyre.New(`_{1,3}([^_]+)_{1,3}`), "${1}"},
	{lazyre.New("`([^`]+)`"), "${1}"},
	{lazyre.New(`\[([^\]]+)\]\(([^)]+)\)`), "${1} (${2})"},
	{lazyre.New(`!\[([^\]]*)\]\([^)]+\)`), "${1}"},
	{lazyre.New(`\n{3,}`), "\n\n"},
}

// markdownToPlainText is markdownToPlainText (WeChat renders no Markdown).
func markdownToPlainText(md string) string {
	s := md
	for _, st := range mdSteps {
		s = st.re.ReplaceAllString(s, st.rep)
	}
	return jsonx.TrimJS(s)
}
