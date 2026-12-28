package herdr

// The replies a finished turn suggests (electron/herdr/replies.ts): the
// chips over a herdr chat's composer, each sent with one tap. The tool
// model reads the agent's last message (and what the user last asked) and
// writes what the user is likely to send next, in the user's own words.
// They used to be cut out of the reply by its "我可以…" / "Want me to…"
// phrases, which took any sentence that merely held those words ("这一步
// 不需要我们手动处理" gave "们手动处理"); clients still fall back to that
// when there is no tool model (reason no_model).
//
// omp writes its own next message; an omp chat takes that first
// (replies_omp.go).
//
// POST /api/herdr/replies {reply, ask?, pane_id?, agent?} →
// {replies: [...], made, reason?}: made is true when the tool model
// answered, even with none (nothing follows naturally), so a client shows
// none then and does not fall back. reason: off (Settings → Chat → Auto
// suggestions is off), no_model, failed, short.

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	// RepliesMax is how many replies a turn gets at most: a row, not a list.
	RepliesMax       = 3
	repliesReplyTail = 4000 // characters of the agent's message read, from its end
	repliesAskTail   = 1500
	repliesMinReply  = 2
	repliesMaxLen    = 120
	repliesCacheSize = 256
	repliesTimeout   = 25 * time.Second
)

// RepliesSystem is REPLIES_SYSTEM, the tool model's instructions.
const RepliesSystem = `You suggest what the user of a coding agent is most likely to send next. Your suggestions appear as tap-to-send replies above the message box after the agent finishes its turn.

Write 0 to 3 replies. Each is a complete message the user could send as is, in the user's voice, addressed to the agent — for example "Run the tests", "Push it and open a PR", "Why did the first approach fail?", "好，提交吧", "改成用环境变量配置".

- Ground every reply in the agent's last message: answer the question it asked, accept what it offered to do, pick one of the options it listed, or ask for the obvious next step.
- When the agent asked a question or listed options, the replies answer it: one reply per option, the most likely first.
- Never copy a sentence or clause of the agent's message as a reply. A reply is what the user says back, not what the agent said.
- Short: at most about 12 words (about 20 characters in Chinese or Japanese). Plain text, no markdown, no quotes, no trailing period.
- No filler: no thanks, praise, "OK", or bare "continue" — unless the agent stopped mid-task and is waiting for the go-ahead.
- If nothing naturally follows (the agent answered and asked or offered nothing), return no replies.
- Write in the language the user writes in (their last message); if it is missing, the language of the agent's message.

Answer with JSON only: {"replies": ["...", "..."]}`

// RepliesPrompt is repliesPrompt: what the user asked and the end of what
// the agent answered.
func RepliesPrompt(ask, reply string) string {
	var b strings.Builder
	if ask = strings.TrimSpace(ask); ask != "" {
		b.WriteString("The user's last message:\n\"\"\"\n")
		b.WriteString(runeTail(ask, repliesAskTail))
		b.WriteString("\n\"\"\"\n\n")
	}
	b.WriteString("The agent's last message:\n\"\"\"\n")
	b.WriteString(runeTail(strings.TrimSpace(reply), repliesReplyTail))
	b.WriteString("\n\"\"\"\n\nThe user's likely next replies, as JSON:")
	return b.String()
}

func runeTail(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return "…" + string(r[len(r)-n:])
}

var (
	repliesFence  = lazyre.New("(?s)^```[a-zA-Z]*\\s*(.*?)\\s*```$")
	repliesMdLink = lazyre.New(`\[([^\]\n]*)\]\([^)\n]*\)`)
	repliesMdMark = lazyre.New("\\*\\*(.+?)\\*\\*|__(.+?)__|~~(.+?)~~|`([^`\n]*)`")
	repliesLead   = lazyre.New(`^(?:[-*•>]\s*|\d+[.)、]\s*)`)
	repliesQuotes = "\"'“”‘’「」『』"
)

// ParseReplies is parseReplies: the model's answer as at most RepliesMax
// plain, distinct replies. A missing or broken answer is none.
func ParseReplies(raw string) []string {
	s := strings.TrimSpace(raw)
	if m := repliesFence.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	if i := strings.IndexByte(s, '{'); i >= 0 {
		if j := strings.LastIndexByte(s, '}'); j > i {
			s = s[i : j+1]
		}
	}
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		return nil
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil
	}
	list, _ := o.Val("replies").([]any)
	var out []string
	seen := map[string]bool{}
	for _, e := range list {
		t, ok := e.(string)
		if !ok {
			continue
		}
		t = CleanReply(t)
		n := utf8.RuneCountInString(t)
		if n < repliesMinReply || n > repliesMaxLen {
			continue
		}
		k := strings.ToLower(t)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, t)
		if len(out) == RepliesMax {
			break
		}
	}
	return out
}

// CleanReply is cleanReply: one line of plain text, without the quotes,
// list mark, markdown or trailing period a model may add.
func CleanReply(t string) string {
	t = strings.Join(strings.Fields(t), " ")
	t = repliesLead.ReplaceAllString(t, "")
	t = repliesMdLink.ReplaceAllString(t, "$1")
	t = repliesMdMark.ReplaceAllString(t, "$1$2$3$4")
	t = strings.Trim(t, repliesQuotes+" ")
	t = strings.TrimRight(t, ".。")
	return strings.TrimSpace(t)
}

// RepliesWriter asks the tool model: hasModel is false when none is set
// (or it can't be built), and then text is "".
type RepliesWriter func(ctx context.Context, prompt string) (text string, hasModel bool, err error)

// RepliesOptions are HerdrReplies' options.
type RepliesOptions struct {
	Write RepliesWriter
	// On is Settings → Chat → Auto suggestions (nil: on).
	On func() bool
}

// RepliesResult is the route's answer.
type RepliesResult struct {
	Replies []string
	Made    bool
	Reason  string
}

// JS is the result as the route answers it.
func (r RepliesResult) JS() *jsonx.Object {
	list := make([]any, 0, len(r.Replies))
	for _, s := range r.Replies {
		list = append(list, s)
	}
	out := obj("replies", list, "made", r.Made)
	if r.Reason != "" {
		out.Set("reason", r.Reason)
	}
	return out
}

type repliesCall struct {
	done chan struct{}
	res  RepliesResult
}

// Replies writes a turn's replies, once per turn: the phone, the iPad and
// the desktop open the same chat, and the answer is kept by the turn's
// text so a second asker (or a reopened chat) costs nothing.
type Replies struct {
	o        RepliesOptions
	mu       sync.Mutex
	cache    map[string][]string
	order    []string
	inflight map[string]*repliesCall
}

// NewReplies is new HerdrReplies.
func NewReplies(o RepliesOptions) *Replies {
	return &Replies{o: o, cache: map[string][]string{}, inflight: map[string]*repliesCall{}}
}

func repliesKey(ask, reply string) string {
	sum := sha1.Sum([]byte(strings.TrimSpace(ask) + "\x00" + strings.TrimSpace(reply)))
	return hex.EncodeToString(sum[:])
}

// For is repliesFor: the replies to reply (the agent's last message) after
// ask (what the user last sent, may be "").
func (x *Replies) For(ctx context.Context, ask, reply string) RepliesResult {
	if x.o.On != nil && !x.o.On() {
		return RepliesResult{Reason: "off"}
	}
	if utf8.RuneCountInString(strings.TrimSpace(reply)) < 2 {
		return RepliesResult{Reason: "short"}
	}
	if x.o.Write == nil {
		return RepliesResult{Reason: "no_model"}
	}
	key := repliesKey(ask, reply)
	x.mu.Lock()
	if got, ok := x.cache[key]; ok {
		x.mu.Unlock()
		return RepliesResult{Replies: got, Made: true}
	}
	if c, ok := x.inflight[key]; ok {
		x.mu.Unlock()
		select {
		case <-c.done:
			return c.res
		case <-ctx.Done():
			return RepliesResult{Reason: "failed"}
		}
	}
	c := &repliesCall{done: make(chan struct{})}
	x.inflight[key] = c
	x.mu.Unlock()

	// The call outlives one asker: a second one waits on it, and the answer
	// is kept for the next.
	wctx, cancel := context.WithTimeout(context.Background(), repliesTimeout)
	raw, hasModel, err := x.o.Write(wctx, RepliesPrompt(ask, reply))
	cancel()
	switch {
	case !hasModel:
		c.res = RepliesResult{Reason: "no_model"}
	case err != nil:
		log.Printf("[herdr] writing replies failed: %v", err)
		c.res = RepliesResult{Reason: "failed"}
	default:
		c.res = RepliesResult{Replies: ParseReplies(raw), Made: true}
	}
	x.mu.Lock()
	delete(x.inflight, key)
	if c.res.Made {
		x.cache[key] = c.res.Replies
		x.order = append(x.order, key)
		for len(x.order) > repliesCacheSize {
			delete(x.cache, x.order[0])
			x.order = x.order[1:]
		}
	}
	x.mu.Unlock()
	close(c.done)
	return c.res
}

// RepliesOn is replies' setting: Settings → Chat → Auto suggestions
// (chat.autoSuggestions.enabled), on unless it is false — the same switch
// as an Alma chat's quick replies.
func RepliesOn(settings *jsonx.Object) bool {
	if settings == nil {
		return true
	}
	cv, _ := settings.Get("chat")
	c, ok := jsonx.AsObject(cv)
	if !ok {
		return true
	}
	av, _ := c.Get("autoSuggestions")
	a, ok := jsonx.AsObject(av)
	if !ok {
		return true
	}
	v, _ := a.Get("enabled")
	return v != false
}

// replies is POST /api/herdr/replies {reply, ask?, pane_id?, agent?}.
func (s *Service) replies(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	reply, _ := b.Val("reply").(string)
	ask, _ := b.Val("ask").(string)
	if strings.TrimSpace(reply) == "" {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "expected {reply}")
		return nil
	}
	if s.Runtime == nil || s.Runtime.Replies == nil {
		httpx.JSON(w, r, http.StatusOK, RepliesResult{Reason: "no_model"}.JS())
		return nil
	}
	x := s.Runtime.Replies
	if x.o.On == nil || x.o.On() {
		pane, _ := b.Val("pane_id").(string)
		agent, _ := b.Val("agent").(string)
		if own := s.Runtime.ompReplies(r.Context(), pane, agent); len(own) > 0 {
			httpx.JSON(w, r, http.StatusOK, RepliesResult{Replies: own, Made: true}.JS())
			return nil
		}
	}
	httpx.JSON(w, r, http.StatusOK, x.For(r.Context(), ask, reply).JS())
	return nil
}
