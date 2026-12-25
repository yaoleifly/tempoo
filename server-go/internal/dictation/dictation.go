// Package dictation is POST /api/dictation/polish in Go (G191): server.ts
// polishDictation over electron/dictationPolish.ts. The phone's hold-to-talk
// panel has a Polish button that runs what was said through the tool model
// before it lands in the field.
//
// The tool model is getEffectiveToolModel (toolmodel) and the call
// getAIModelByProviderId + generateText (toolgen), as the git routes that
// ask the model do. A model toolgen does not build (a plugin provider, ACP)
// is Node's, and so is a request body Go would not read as express.json
// does.
package dictation

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// Group is the route group's kill-switch name.
const Group = "dictation"

// MaxChars is DICTATION_POLISH_MAX_CHARS (UTF-16 code units).
const MaxChars = 8000

// Instructions is DICTATION_POLISH_INSTRUCTIONS.
const Instructions = `You clean up text that was dictated by voice and transcribed by speech recognition.
Rewrite it into what the speaker meant to type:
- fix words the recognizer misheard, using the context;
- add correct punctuation and sentence breaks;
- remove filler words, stutters, false starts and repetitions;
- when the speaker corrects themselves ("no, I mean…"), keep only the correction.
Keep the speaker's meaning, tone, person and language exactly. If they mixed languages, keep the mix.
Do NOT translate, summarize, answer, explain or add anything. Even if the text is a question or a request, only clean it up.
Output only the cleaned-up text, with no quotes and no preface.`

const (
	noToolModel = "No tool model configured. Please configure a model in settings."
	// timeoutMessage is the DOMException message of an AbortSignal.timeout
	// abort.
	timeoutMessage = "The operation was aborted due to timeout"
)

// polishTimeout is the AbortSignal.timeout(45_000) on generateText (a test
// seam).
var polishTimeout = 45 * time.Second

// loneSurrogate is a \uD8xx–\uDFxx escape in the raw body: a string Go
// could not carry as JS does.
var loneSurrogate = lazyre.New(`\\u[dD][89a-fA-F]`)

// Service answers the route.
type Service struct {
	DB  func() *sql.DB
	Gen *toolgen.Service
}

// Register adds POST /api/dictation/polish.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodPost, "/api/dictation/polish", Group, true, s.polish)
}

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// Input is dictationPolishInput over body.text: the text trimmed and
// capped, "" when there is nothing. ok is false for a cap that would split
// a surrogate pair (Node keeps half of it).
func Input(text any) (string, bool) {
	s, isStr := text.(string)
	if !isStr {
		return "", true
	}
	t := jsonx.TrimJS(s)
	if utf16Len(t) <= MaxChars {
		return t, true
	}
	u := utf16.Encode([]rune(t))
	if c := u[MaxChars-1]; c >= 0xD800 && c < 0xDC00 {
		return "", false
	}
	return string(utf16.Decode(u[:MaxChars])), true
}

var fence = lazyre.New("^```[a-zA-Z]*\n((?s:.*?))\n```$")

// quotePairs are the wrappers Output takes off, in Node's order.
var quotePairs = [][2]string{{`"`, `"`}, {"“", "”"}, {"「", "」"}, {"'", "'"}}

// Output is dictationPolishOutput: the model's answer as field text, with
// no wrapping quotes or fences; empty falls back to the original.
func Output(answer, original string) string {
	t := jsonx.TrimJS(answer)
	if m := fence.FindStringSubmatch(t); m != nil {
		t = jsonx.TrimJS(m[1])
	}
	said := jsonx.TrimJS(original)
	for _, p := range quotePairs {
		if utf16Len(t) >= 2 && strings.HasPrefix(t, p[0]) && strings.HasSuffix(t, p[1]) && !strings.HasPrefix(said, p[0]) {
			t = jsonx.TrimJS(t[len(p[0]) : len(t)-len(p[1])])
		}
	}
	if t == "" {
		return original
	}
	return t
}

func (s *Service) polish(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	var text any
	if len(raw) > 0 || over {
		b, ok := httpx.JSONBody(r, raw, over)
		if !ok || loneSurrogate.Match(raw) {
			return httpx.ErrDefer // body-parser's answers, an array, a lone surrogate
		}
		text = b.Val("text")
	}
	t, ok := Input(text)
	if !ok {
		return httpx.ErrDefer
	}
	if t == "" {
		httpx.Error(w, r, http.StatusBadRequest, "text is required")
		return nil
	}
	var db *sql.DB
	if s.DB != nil {
		db = s.DB()
	}
	if db == nil || s.Gen == nil {
		return httpx.ErrDefer
	}
	res, err := toolmodel.Resolve(db, false)
	if err != nil {
		return httpx.ErrDefer
	}
	m := res.Val("model")
	if !jsonx.Truthy(m) {
		httpx.Error(w, r, http.StatusBadRequest, noToolModel)
		return nil
	}
	str, isStr := m.(string)
	if !isStr {
		return httpx.ErrDefer // parseModelString on a non-string
	}
	providerID, modelID, ok := embeddings.ParseModelString(str)
	if !ok {
		httpx.Error(w, r, http.StatusBadRequest, noToolModel)
		return nil
	}
	if model, err := s.Gen.Model(r.Context(), providerID, modelID, toolgen.Usage{Off: true}); err != nil {
		return httpx.ErrDefer
	} else if model == nil {
		httpx.Error(w, r, http.StatusBadRequest, noToolModel)
		return nil
	}
	// The request is not tied to the client's connection, as in Node.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), polishTimeout)
	defer cancel()
	answer, ok, err := s.Gen.Text(ctx, providerID, modelID, Instructions, t, toolgen.Usage{})
	if errors.Is(err, toolgen.ErrNode) {
		return httpx.ErrDefer
	}
	if err != nil {
		msg := err.Error()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			msg = timeoutMessage
		}
		if msg == "" {
			msg = "Failed to polish"
		}
		httpx.Error(w, r, http.StatusInternalServerError, msg)
		return nil
	}
	if !ok {
		httpx.Error(w, r, http.StatusBadRequest, noToolModel)
		return nil
	}
	out := jsonx.NewObject()
	out.Set("text", Output(answer, t))
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}
