package teamhost

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"math"
	"net/http"
	"os"
	"strings"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/jsurl"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// POST /api/team/channels/:id/submit on the member listener. Go reads the
// body, authenticates the member and runs every check the route and
// TeamCore.submit make before they touch state, answering the refusals
// itself. What follows stays in Node behind the team-host-rt op `submit`:
// the Team Alma verdict and its audit rows (the rate limit counts them, and
// Node's other submit path, the organizer's, decides in the same
// synchronous step), the inline images written to the gallery cache, the
// row and its message_added broadcast (Node's broadcastThreadSync feeds
// TeamCore's fan-out and every /ws/threads client), and the steer or the
// Team Alma turn (thread-state rules 1–9 untouched).
const SubmitEnv = "ALMA_NODE_TEAM_HOST_SUBMIT"

func (rt *Runtime) submitInGo() bool { return os.Getenv(SubmitEnv) != "1" && rt.goReads() }

const (
	maxTeamFiles     = 6               // core.ts MAX_TEAM_FILES
	maxTeamFileBytes = 8 * 1024 * 1024 // MAX_TEAM_FILE_BYTES
	maxTeamQuote     = 2000            // MAX_TEAM_QUOTE_CHARS
	maxTeamText      = 20_000
	// The listener parses up to 68mb; the bridge to Node takes 50mb. A
	// bigger body goes to Node's listener app whole.
	submitForwardLimit = 40 * 1024 * 1024
)

var dataURLRe = lazyre.New(`^data:([^;,]+);base64,([A-Za-z0-9+/=]+)$`)

// surrogateEscapeRe finds a \uD800–\uDFFF escape: Go's JSON decoding turns
// a lone one into U+FFFD, so such a body is Node's to read.
var surrogateEscapeRe = lazyre.New(`\\u[dD][89abcdefABCDEF]`)

// truthy is JS truthiness for a JSON value.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0 && !math.IsNaN(x)
	case string:
		return x != ""
	}
	return true
}

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// submitChecks is what the route and core.submit check, in their order,
// before the verdict: nil when Node may write.
func (rt *Runtime) submitChecks(ctx context.Context, id string, b *jsonx.Object) error {
	files, _ := b.Get("files")
	// The route: over the wire only inline images.
	if arr, ok := files.([]any); ok {
		for _, f := range arr {
			if o, ok := jsonx.AsObject(f); ok {
				if u, ok := o.Val("url").(string); ok && !strings.HasPrefix(u, "data:") {
					return &viewErr{400, "Images must be sent inline"}
				}
			}
		}
	}
	// assertChannel, archived.
	var channel *jsonx.Object
	if err := rt.readTx(ctx, func(tx *sql.Tx) (err error) {
		channel, err = getChannel(ctx, tx, id)
		return err
	}); err != nil {
		return err
	}
	if channel == nil {
		return &viewErr{404, "Not a team channel"}
	}
	if truthy(channel.Val("archivedAt")) {
		return &viewErr{409, "This channel is archived"}
	}
	// (input.text ?? '').trim(); another type throws a TypeError (Node's).
	text := ""
	switch t := b.Val("text").(type) {
	case nil:
	case string:
		text = jsonx.TrimJS(t)
	default:
		return errDefer
	}
	// checkFiles.
	n := 0
	if files != nil {
		arr, ok := files.([]any)
		if !ok {
			return &viewErr{400, "files must be an array"}
		}
		if len(arr) > maxTeamFiles {
			return &viewErr{400, "At most 6 images per post"}
		}
		for _, f := range arr {
			o, ok := jsonx.AsObject(f)
			if !ok {
				return &viewErr{400, "Bad file part"}
			}
			u, ok1 := o.Val("url").(string)
			mt, ok2 := o.Val("mediaType").(string)
			if !ok1 || !ok2 {
				return &viewErr{400, "Bad file part"}
			}
			lower, ok := jsLower(mt)
			if !ok {
				return errDefer
			}
			if !strings.HasPrefix(lower, "image/") {
				return &viewErr{400, "Only images can be posted to a channel"}
			}
			// galleryFileName(url) is null: every url here is a data: URL.
			m := dataURLRe.FindStringSubmatch(u)
			if m == nil {
				return &viewErr{400, "Image must be a data: URL"}
			}
			if float64(len(m[2]))*3/4 > maxTeamFileBytes {
				return &viewErr{413, "Image too large"}
			}
		}
		n = len(arr)
	}
	if text == "" && n == 0 {
		return &viewErr{400, "Empty submission"}
	}
	if utf16Len(text) > maxTeamText {
		return &viewErr{413, "Submission too long"}
	}
	quote := ""
	if q, ok := b.Val("quote").(string); ok {
		quote = jsonx.TrimJS(q)
	}
	if quote != "" && !truthy(b.Val("replyToSlotId")) {
		return &viewErr{400, "A quote needs a reply target"}
	}
	if utf16Len(quote) > maxTeamQuote {
		return &viewErr{413, "Quote too long"}
	}
	return nil
}

// submit is POST /api/team/channels/:id/submit; false (nothing written)
// sends the request on to Node's listener app.
func (l *listener) submit(w http.ResponseWriter, r *http.Request, rawID string) bool {
	if !l.rt.submitInGo() {
		return false
	}
	b := jsonx.NewObject()
	if hasBody(r) {
		body, over, err := httpx.ReadBody(r, submitForwardLimit)
		if err != nil || surrogateEscapeRe.Match(body) {
			return false
		}
		var ok bool
		if b, ok = httpx.JSONBody(r, body, over); !ok {
			return false
		}
	}
	// Express decodes :id when it matches the route, before auth.
	id, ok := jsurl.DecodeURIComponent(rawID)
	if !ok {
		return false
	}
	ctx := r.Context()
	tok, _, ok := bearerToken(r.Header.Values("Authorization"))
	if !ok {
		return false
	}
	member, err := l.rt.authenticate(ctx, tok)
	if err != nil {
		return false
	}
	if member == nil {
		sendError(w, r, 401, "Unauthorized")
		return true
	}
	mid, _ := member.Val("id").(string)
	l.rt.touch(ctx, mid)
	if err := l.rt.submitChecks(ctx, id, b); err != nil {
		var ve *viewErr
		if !errors.As(err, &ve) {
			return false
		}
		sendError(w, r, ve.status, ve.msg)
		return true
	}
	author := jsonx.NewObject()
	author.Set("memberId", mid)
	author.Set("name", member.Val("name"))
	author.Set("avatar", member.Val("avatar"))
	if l.submitWrite(w, r, id, mid, author, b) {
		return true
	}
	in := jsonx.NewObject()
	in.Set("op", "submit")
	in.Set("threadId", id)
	in.Set("author", author)
	in.Set("body", b)
	// The write starts in Node: a lost answer is a 500, never a second try.
	out, err := l.rt.call(context.WithoutCancel(ctx), in)
	if errors.Is(err, errNoNode) {
		return false
	}
	if err != nil {
		log.Printf("[team-host] submit: %v", err)
		sendError(w, r, 500, "Internal Server Error")
		return true
	}
	if ev, has := out.Get("error"); has {
		sendOpError(w, r, ev)
		return true
	}
	v, has := out.Get("value")
	if !has {
		sendError(w, r, 500, "Internal Server Error")
		return true
	}
	sendJSON(w, r, 200, v)
	return true
}
