package cron

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// A routine runs in a thread of its own, and its result is posted to the
// conversation it belongs to. Whoever opened the run's thread and asked
// more got their answers there only: the conversation heard the first
// result and nothing after it (X: bxgz233). Posting every follow-up by
// itself would fill the conversation and its context with the back and
// forth, so one reply is posted when it is asked for.

// postBackError is a refusal the caller can act on: 409 is worth trying
// again in a moment, the rest is not.
type postBackError struct {
	status int
	msg    string
}

func (e *postBackError) Error() string { return e.msg }

func refuse(status int, msg string) error { return &postBackError{status, msg} }

// postedBack is where a reply of a run's thread stands in the conversation.
type postedBack struct {
	threadID, messageID string
	already             bool // it was there before
}

// routePostBack is POST /api/cron/post-back {messageId}.
func (s *Service) routePostBack(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, err := ReqBody(r, body, over)
	if err != nil {
		return err
	}
	id, _ := get(b, "messageId").(string)
	if id == "" {
		httpx.Error(w, r, http.StatusBadRequest, "messageId is required")
		return nil
	}
	started := false
	s.run(func(*task) { started = s.started })
	if !started {
		notStarted(w, r)
		return nil
	}
	got, err := s.postBack(id)
	if err != nil {
		var no *postBackError
		if errors.As(err, &no) {
			httpx.Error(w, r, no.status, no.msg)
			return nil
		}
		log.Printf("[CronService] post back %s: %v", id, err)
		httpx.Error(w, r, http.StatusInternalServerError, err.Error())
		return nil
	}
	o := jsonx.NewObject()
	o.Set("threadId", got.threadID)
	o.Set("messageId", got.messageID)
	o.Set("already", got.already)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// postBack posts the reply messageID of a routine's own thread to the
// conversation the routine belongs to, as the routine's result is: the
// final text, the cards it drew, and the way back to the thread.
func (s *Service) postBack(messageID string) (postedBack, error) {
	db := s.sqlite()
	if db == nil {
		return postedBack{}, refuse(http.StatusServiceUnavailable, "The database isn't open yet")
	}
	// One at a time: a second click waits, and finds the first one's post.
	s.postBackMu.Lock()
	defer s.postBackMu.Unlock()

	reply, err := s.node(false, "response", "messageId", messageID)
	if err != nil {
		return postedBack{}, err
	}
	runThread, _ := get(reply, "threadId").(string)
	if !truthy(get(reply, "found")) || runThread == "" {
		return postedBack{}, refuse(http.StatusNotFound, "Message not found")
	}
	if get(reply, "role") != "assistant" {
		return postedBack{}, refuse(http.StatusBadRequest, "Only a reply can be sent to the conversation")
	}
	src, err := readRunThread(db, runThread)
	if err != nil {
		return postedBack{}, err
	}
	if src.target == "" || src.target == runThread {
		return postedBack{}, refuse(http.StatusBadRequest, "This isn't the thread of a routine that reports to a conversation")
	}
	if !s.threadExists(src.target) {
		return postedBack{}, refuse(http.StatusNotFound, "The conversation was deleted")
	}
	if src.generating {
		var last string
		if err := db.QueryRow("SELECT id FROM chat_messages WHERE thread_id = ? ORDER BY rowid DESC LIMIT 1", runThread).Scan(&last); err != nil {
			return postedBack{}, err
		}
		if last == messageID {
			return postedBack{}, refuse(http.StatusConflict, "The reply is still being written")
		}
	}
	text, _ := get(reply, "finalText").(string)
	if strings.TrimSpace(text) == "" {
		text, _ = get(reply, "responseText").(string)
	}
	cards, _ := get(reply, "cards").([]any)
	if strings.TrimSpace(text) == "" && len(cards) == 0 {
		return postedBack{}, refuse(http.StatusUnprocessableEntity, "The reply has nothing to send")
	}
	if at, err := postedAlready(db, src.target, runThread, messageID, text); err != nil {
		return postedBack{}, err
	} else if at != "" {
		return postedBack{threadID: src.target, messageID: at, already: true}, nil
	}

	meta := jsonx.NewObject()
	meta.Set("type", "routine")
	title := src.title
	s.run(func(*task) {
		for _, r := range s.runs {
			if get(r, "threadId") != runThread {
				continue
			}
			set(meta, "jobId", get(r, "jobId"))
			set(meta, "runId", get(r, "id"))
			if job := s.getJob(get(r, "jobId")); job != nil {
				if n, _ := get(job, "name").(string); n != "" {
					title = n
				}
				if bid := strings.TrimSpace(toStr(get(get(job, "payload"), "botId"))); bid != "" && bid != "alma" && bid != "undefined" && bid != "null" {
					meta.Set("botId", bid)
				}
			}
			break
		}
	})
	meta.Set("title", title)
	meta.Set("threadId", runThread)
	meta.Set("sourceMessageId", messageID)
	// silent: whoever pressed the button needs no notification of it.
	args := []any{"threadId", src.target, "text", text, "meta", meta, "silent", true}
	if len(cards) > 0 {
		args = append(args, "cards", cards)
	}
	o, err := s.node(false, "post", args...)
	if err != nil {
		return postedBack{}, err
	}
	at, _ := get(o, "id").(string)
	if at == "" {
		// The post op answers no id while the conversation is busy.
		return postedBack{}, refuse(http.StatusConflict, "The conversation is busy, try again in a moment")
	}
	return postedBack{threadID: src.target, messageID: at}, nil
}

// runThreadFacts is what a routine's own thread says about itself.
type runThreadFacts struct {
	target     string // the conversation it belongs to (metadata.cronFor)
	title      string // the routine's name, from the thread's title
	generating bool
}

var runThreadTitle = lazyre.New(`^⏰\s*Cron:\s*|\s*\(Retry \d+\)$`)

func readRunThread(db *sql.DB, id string) (runThreadFacts, error) {
	var meta, title sql.NullString
	var gen sql.NullInt64
	err := db.QueryRow("SELECT title, metadata, is_generating FROM chat_threads WHERE id = ?", id).Scan(&title, &meta, &gen)
	if errors.Is(err, sql.ErrNoRows) {
		return runThreadFacts{}, refuse(http.StatusNotFound, "Message not found")
	}
	if err != nil {
		return runThreadFacts{}, err
	}
	f := runThreadFacts{title: runThreadTitle.ReplaceAllString(title.String, ""), generating: gen.Int64 != 0}
	if v, perr := jsonx.Parse([]byte(meta.String)); perr == nil && truthy(get(v, "isCron")) {
		f.target, _ = get(v, "cronFor").(string)
	}
	return f, nil
}

// postedAlready is the message of the conversation that already is this
// reply: sent here before, or the run's own result, which was posted when
// the run ended.
func postedAlready(db *sql.DB, target, runThread, messageID, text string) (string, error) {
	rows, err := db.Query(`SELECT id, message, metadata FROM chat_messages WHERE thread_id = ? AND instr(metadata, ?) > 0`, target, runThread)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var msg, raw sql.NullString
		if err := rows.Scan(&id, &msg, &raw); err != nil {
			return "", err
		}
		v, perr := jsonx.Parse([]byte(raw.String))
		if perr != nil {
			continue
		}
		p := get(v, "personal")
		if get(p, "threadId") != runThread {
			continue
		}
		if from, _ := get(p, "sourceMessageId").(string); from != "" {
			if from == messageID {
				return id, rows.Err()
			}
			continue
		}
		if text != "" && postedText(msg.String) == strings.TrimSpace(text) {
			return id, rows.Err()
		}
	}
	return "", rows.Err()
}

// postedText is the text of a stored message.
func postedText(raw string) string {
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return ""
	}
	parts, _ := get(v, "parts").([]any)
	var out []string
	for _, p := range parts {
		if get(p, "type") == "text" {
			if t, _ := get(p, "text").(string); t != "" {
				out = append(out, t)
			}
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
