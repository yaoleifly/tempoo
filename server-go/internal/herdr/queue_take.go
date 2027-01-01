package herdr

// Taking back what waits in an agent's queue. Alma shows the messages sent
// while the agent works, but they stand in the agent: one with a slip in it
// could only go out as it was. Claude Code and agy give them back on ↑, all
// at once, into their input box; this presses it, reads the words and empties
// the box, so that they are changed in Alma's composer and sent again.
//
// Claude Code's words come from the session file, not the screen, which shows
// a long message as "[Pasted text #1 +15 lines]". And only the file says that
// ↑ did it: with nothing in the queue any more, the same key brings up the
// last message sent, which the agent has already. agy keeps no such file
// (agy_queue_take.go).

import (
	"errors"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// claudeImageMark stands for an image in a message to Claude Code, which
// keeps the image itself: its words alone would come back without it. A
// message that is only the path of an image becomes one.
var claudeImageMark = lazyre.New(`\[Image #\d+\]`)

// imagePathToken is the path of an image as the apps put it in a message,
// quoted when it has a space in it.
var imagePathToken = lazyre.New(`(?i)"[^"\n]+\.(?:png|jpe?g|gif|webp|heic)"|\S+\.(?:png|jpe?g|gif|webp|heic)`)

// imagesNamed is the words of the messages in Claude Code's queue with the
// images' paths in them again, by asked, what Alma sent to the pane; ok is
// false when one holds an image that Alma didn't send.
func imagesNamed(q, asked []string) (whole []string, ok bool) {
	const image = "\x00"
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	whole = slices.Clone(q)
	next := len(asked) - 1 // the newest waits last
	for i := len(q) - 1; i >= 0; i-- {
		if !claudeImageMark.MatchString(q[i]) {
			continue
		}
		want := flat(claudeImageMark.ReplaceAllString(q[i], image))
		for next >= 0 && flat(imagePathToken.ReplaceAllString(asked[next], image)) != want {
			next--
		}
		if next < 0 {
			return nil, false
		}
		whole[i] = asked[next]
		next--
	}
	return whole, true
}

// markEditable says of the messages in Claude Code's queue that they can be
// taken back. They come back together, so one that can't keeps them all.
func markEditable(q []herdrtranscript.QueuedMessage, asked []string) {
	texts := make([]string, len(q))
	for i, m := range q {
		texts[i] = m.Text
	}
	if _, ok := imagesNamed(texts, asked); !ok {
		return
	}
	for i := range q {
		q[i].Editable = true
	}
}

// promptGate keeps a message on its way into a pane and the taking back of
// its queue apart: both go through the agent's input box, and a message that
// came in between would be mixed with the words on their way back.
type promptGate struct {
	mu    sync.Mutex
	panes map[string]*promptPane
}

type promptPane struct {
	sending int
	taking  chan struct{} // closed once the queue is taken back; nil: it isn't
}

// send waits while the pane's queue is being taken back, and holds the next
// one off until done.
func (g *promptGate) send(pane string) (done func()) {
	for {
		g.mu.Lock()
		p := g.pane(pane)
		if p.taking == nil {
			p.sending++
			g.mu.Unlock()
			return func() {
				g.mu.Lock()
				defer g.mu.Unlock()
				p.sending--
				g.drop(pane, p)
			}
		}
		wait := p.taking
		g.mu.Unlock()
		<-wait
	}
}

// take claims the pane's input box; ok is false while a message goes in or
// the queue is being taken back already.
func (g *promptGate) take(pane string) (done func(), ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	p := g.pane(pane)
	if p.sending > 0 || p.taking != nil {
		return nil, false
	}
	p.taking = make(chan struct{})
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		close(p.taking)
		p.taking = nil
		g.drop(pane, p)
	}, true
}

func (g *promptGate) pane(id string) *promptPane {
	if g.panes == nil {
		g.panes = map[string]*promptPane{}
	}
	p := g.panes[id]
	if p == nil {
		p = &promptPane{}
		g.panes[id] = p
	}
	return p
}

func (g *promptGate) drop(id string, p *promptPane) {
	if p.sending == 0 && p.taking == nil && g.panes[id] == p {
		delete(g.panes, id)
	}
}

const (
	queueTakeStep = 100   // ms between looks at the session file
	queueTakeWait = 3_000 // ms the agent has to give the messages back
	queueTakeCall = 10 * time.Second
)

var (
	errQueueTaken   = &RPCError{Code: "queue_empty", Message: "the agent has taken the message in already"}
	errQueueKept    = &RPCError{Code: "queue_kept", Message: "the agent didn't give the message back"}
	errQueueBlocked = &RPCError{Code: "agent_blocked", Message: "The agent is waiting on a choice: answer the question on screen first."}
)

// takeQueued has the agent in pane give back what waits in its queue, and
// returns the user's messages, oldest first.
func (r *Runtime) takeQueued(pane string, t *herdrtranscript.Transcript) ([]string, error) {
	var done func()
	for waited := 0; ; waited += queueTakeStep {
		var ok bool
		if done, ok = r.gate.take(pane); ok {
			break
		}
		if waited >= queueTakeWait {
			return nil, &RPCError{Code: "agent_busy", Message: "a message is still on its way to the agent"}
		}
		r.Calls.pause(queueTakeStep)
	}
	var words, notes []string
	var err error
	if t.Format == herdrtranscript.Agy {
		words, err = r.takeAgyQueue(pane)
	} else {
		words, notes, err = r.takeClaudeQueue(pane, t)
	}
	done()
	// Another agent's note came back along with them: it still goes.
	for _, n := range notes {
		if _, err := r.Calls.Call("agent.prompt", obj("target", pane, "text", n), 15*time.Second); err != nil {
			log.Printf("[herdr] sending a note back to %s failed: %v", pane, err)
		}
	}
	if err != nil {
		return nil, err
	}
	if len(words) == 0 {
		return nil, errQueueKept
	}
	return words, nil
}

// splitUploads takes the files sent with a message off its words: the apps
// put their paths in front, after the passages the message quotes, a path
// with a space in quotation marks, and they are in dir, the folder of the
// uploads.
func splitUploads(message, dir string) (files []string, text string) {
	// Several lines go to the agent as a paste.
	message = strings.TrimSpace(pastedContentTag.ReplaceAllString(message, ""))
	text = strings.TrimLeft(message, string(herdrtranscript.PlainMark))
	quoted := 0
	for line := range strings.Lines(text) {
		if !strings.HasPrefix(line, ">") && strings.TrimSpace(line) != "" {
			break
		}
		quoted += len(line)
	}
	files, rest := leadingPaths(text[quoted:], dir)
	return files, strings.TrimSpace(text[:quoted] + rest)
}

// leadingPaths takes the paths in dir off the front of text.
func leadingPaths(text, dir string) (files []string, _ string) {
	in := dir + string(filepath.Separator)
	for {
		path, rest := text, ""
		if quoted, is := strings.CutPrefix(text, `"`); is {
			var closed bool
			if path, rest, closed = strings.Cut(quoted, `"`); !closed {
				return files, text
			}
		} else if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
			path, rest = text[:i], text[i:]
		}
		if !strings.HasPrefix(path, in) {
			return files, text
		}
		files, text = append(files, path), strings.TrimLeft(rest, " ")
	}
}

// paneScreen is what stands on the pane's screen now.
func (r *Runtime) paneScreen(pane string) (string, error) {
	res, err := r.Calls.Call("pane.read", obj("pane_id", pane, "source", "visible", "format", "text"), queueTakeCall)
	if err != nil {
		return "", err
	}
	text, _ := paneReadText(res)
	return text, nil
}

func (r *Runtime) takeClaudeQueue(pane string, t *herdrtranscript.Transcript) (words, notes []string, err error) {
	// clearBox empties the agent's input box, and says whether it held any.
	clearBox := func() (held bool, err error) {
		for range 4 {
			sc, err := r.paneScreen(pane)
			if err != nil {
				return held, err
			}
			draft := ComposerDraft("claude", sc)
			if draft == "" {
				return held, nil
			}
			held = true
			if _, err := r.Calls.Call("pane.send_text", obj("pane_id", pane, "text", ClearDraftBytes(draft, false)), queueTakeCall); err != nil {
				return held, err
			}
			r.Calls.pause(80)
		}
		return held, nil
	}

	before, old, err := t.Queue()
	if err != nil {
		return nil, nil, err
	}
	if len(before) == 0 {
		return nil, nil, errQueueTaken
	}
	asked := r.agyQueue.askedOf(pane)
	texts := make([]string, len(before))
	for i, m := range before {
		texts[i] = m.Text
	}
	if _, ok := imagesNamed(texts, asked); !ok {
		return nil, nil, &RPCError{Code: "queue_image", Message: "a waiting message has an image, which would be lost"}
	}
	sc, err := r.paneScreen(pane)
	if err != nil {
		return nil, nil, err
	}
	if _, box := ClaudeComposer(sc); !box || WaitsOnPerson(sc) || PickerOpen(sc) {
		return nil, nil, errQueueBlocked
	}
	// ↑ in a draft of lines only moves the caret. The draft goes, as it does
	// for a message sent from here.
	if _, err := clearBox(); err != nil {
		return nil, nil, err
	}
	if _, err := r.Calls.Call("pane.send_keys", obj("pane_id", pane, "keys", []any{"up"}), queueTakeCall); err != nil {
		return nil, nil, err
	}

	seen := map[string]bool{}
	for _, m := range old {
		seen[m.ID] = true
	}
	var back []herdrtranscript.WithdrawnMessage
	var waiting []herdrtranscript.QueuedMessage
	for waited := 0; waited < queueTakeWait; waited += queueTakeStep {
		r.Calls.pause(queueTakeStep)
		now, withdrawn, err := t.Queue()
		if err != nil {
			continue // read again
		}
		waiting = now
		back = slices.DeleteFunc(withdrawn, func(m herdrtranscript.WithdrawnMessage) bool { return seen[m.ID] })
		if len(back) > 0 || len(waiting) == 0 {
			break
		}
	}
	if len(back) == 0 && len(waiting) == 0 {
		r.Calls.pause(150) // the last message sent may be on its way into the box
	}
	held, err := clearBox()
	if err != nil {
		log.Printf("[herdr] emptying %s's input box failed: %v", pane, err)
	}
	switch {
	case len(back) > 0:
		for _, m := range back {
			if m.Human {
				words = append(words, m.Text)
			} else {
				notes = append(notes, m.Raw)
			}
		}
	case len(waiting) == 0:
		return nil, nil, errQueueTaken
	case held:
		// The box had them and the file doesn't say so yet (another
		// machine's comes late): they are out of the queue all the same.
		for _, m := range waiting {
			words = append(words, m.Text)
		}
	}
	if whole, ok := imagesNamed(words, asked); ok {
		words = whole
	}
	return words, notes, nil
}

// queueTakeRoute is POST /api/herdr/queue/take {pane_id}: {ok, text,
// attachments}, the messages taken back out of the agent's queue as one, and
// the paths of the files sent with them.
func (s *Service) queueTakeRoute(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok || s.Transcript == nil || s.Runtime == nil {
		return httpx.ErrDefer
	}
	pane, _ := b.Val("pane_id").(string)
	if pane == "" {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "expected {pane_id}")
		return nil
	}
	path, format, _, code, found, err := s.Transcript(r.Context(), pane)
	if err != nil || !found {
		return httpx.ErrDefer
	}
	if code == "" && format != herdrtranscript.Claude && format != herdrtranscript.Agy {
		code = "not_supported"
	}
	if code != "" {
		rpcError(w, r, http.StatusOK, code, "this agent doesn't give its queue back")
		return nil
	}
	messages, err := s.Runtime.takeQueued(pane, &herdrtranscript.Transcript{Path: path, Format: format})
	if err != nil {
		re := &RPCError{}
		if !errors.As(err, &re) {
			re = &RPCError{Code: "queue_failed", Message: err.Error()}
		}
		rpcError(w, r, http.StatusOK, re.Code, re.Message)
		return nil
	}
	files, words := []any{}, []string{}
	for _, m := range messages {
		paths, text := splitUploads(m, filepath.Join(s.dir(), "uploads"))
		for _, p := range paths {
			files = append(files, p)
		}
		if text != "" {
			words = append(words, text)
		}
	}
	httpx.JSON(w, r, http.StatusOK, obj("ok", true, "text", strings.Join(words, "\n"), "attachments", files))
	return nil
}
