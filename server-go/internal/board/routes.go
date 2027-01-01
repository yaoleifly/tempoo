package board

// routes.go is routes.ts: the boards' REST routes (docs/board.md). Node
// registers none of them while Go has the boards, so every answer is Go's.

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// UploadPath is BOARD_UPLOAD_PATH: the route that reads its own raw bytes.
const UploadPath = "/api/boards/attachments"

var thumbSizes = []int{256, 512, 1024}

// Register adds the board routes under group, in Node's order: card
// routes first, as /api/boards/cards/… is not a board called "cards".
func (s *Service) Register(r *router.Registry, group string) {
	route := func(method, path string, run func(req *http.Request, b *jsonx.Object) (any, error)) {
		wantBody := method != http.MethodGet
		r.Handle(method, path, group, wantBody, func(w http.ResponseWriter, req *http.Request, body []byte, over bool) error {
			b := jsonx.NewObject()
			if wantBody {
				var err error
				if b, err = bodyOf(req, body, over); err != nil {
					send(w, req, nil, err)
					return nil
				}
			}
			v, err := run(req, b)
			send(w, req, v, err)
			return nil
		})
	}
	wrap := func(k string, v any, err error) (any, error) {
		if err != nil {
			return nil, err
		}
		o := jsonx.NewRecord(1)
		o.Set(k, v)
		return o, nil
	}
	ok := func(err error) (any, error) {
		if err != nil {
			return nil, err
		}
		o := jsonx.NewRecord(1)
		o.Set("ok", true)
		return o, nil
	}

	r.Handle(http.MethodPost, UploadPath, group, true, s.upload)
	r.Handle(http.MethodGet, "/api/boards/cards/:cardId/attachments/:attachmentId", group, false, s.serveAttachment)

	// Cross-project overview & verify auto-detection (must precede /api/boards/:boardId).
	route(http.MethodGet, "/api/boards/overview", func(*http.Request, *jsonx.Object) (any, error) {
		return s.Overview(), nil
	})
	route(http.MethodGet, "/api/boards/detect-verify", func(req *http.Request, _ *jsonx.Object) (any, error) {
		q := req.URL.Query()
		return s.DetectVerify(q.Get("dir"), q.Get("boardId"))
	})
	route(http.MethodPost, "/api/boards/detect-verify", func(req *http.Request, b *jsonx.Object) (any, error) {
		return s.ResolveVerifyAPI(req.Context(), b)
	})

	// Autopilot Run routes on cards.
	route(http.MethodGet, "/api/boards/cards/:cardId/run", func(req *http.Request, _ *jsonx.Object) (any, error) {
		q := req.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		return s.CardRun(router.Param(req, "cardId"), q.Get("etag"), limit)
	})
	route(http.MethodPost, "/api/boards/cards/:cardId/run/start", func(req *http.Request, b *jsonx.Object) (any, error) {
		return s.StartCardRun(router.Param(req, "cardId"), b)
	})
	route(http.MethodPost, "/api/boards/cards/:cardId/run/pause", func(req *http.Request, b *jsonx.Object) (any, error) {
		return s.PauseCardRun(router.Param(req, "cardId"), b)
	})
	route(http.MethodPost, "/api/boards/cards/:cardId/run/stop", func(req *http.Request, b *jsonx.Object) (any, error) {
		return s.StopCardRun(router.Param(req, "cardId"), b)
	})
	route(http.MethodPost, "/api/boards/cards/:cardId/run/check", func(req *http.Request, b *jsonx.Object) (any, error) {
		return s.CheckCardRun(router.Param(req, "cardId"), b)
	})
	route(http.MethodPost, "/api/boards/cards/:cardId/run/queue", func(req *http.Request, b *jsonx.Object) (any, error) {
		return s.QueueCardRun(router.Param(req, "cardId"), b)
	})
	route(http.MethodGet, "/api/boards/cards/:cardId/run/attempts/:attemptId", func(req *http.Request, _ *jsonx.Object) (any, error) {
		return s.AttemptDetail(router.Param(req, "cardId"), router.Param(req, "attemptId"))
	})
	route(http.MethodPost, "/api/boards/cards/:cardId/run/land", func(req *http.Request, b *jsonx.Object) (any, error) {
		return s.LandCardRun(router.Param(req, "cardId"), b)
	})

	route(http.MethodPatch, "/api/boards/cards/:cardId", func(req *http.Request, b *jsonx.Object) (any, error) {
		return s.UpdateCard(router.Param(req, "cardId"), b, fromOf(b))
	})
	route(http.MethodDelete, "/api/boards/cards/:cardId", func(req *http.Request, _ *jsonx.Object) (any, error) {
		return ok(s.DeleteCard(router.Param(req, "cardId")))
	})
	route(http.MethodPost, "/api/boards/cards/:cardId/run", func(req *http.Request, b *jsonx.Object) (any, error) {
		return s.RunCard(router.Param(req, "cardId"), b, fromOf(b))
	})
	route(http.MethodPost, "/api/boards/cards/:cardId/send", func(req *http.Request, b *jsonx.Object) (any, error) {
		return s.SendCard(router.Param(req, "cardId"), b, fromOf(b))
	})
	route(http.MethodPost, "/api/boards/cards/:cardId/issue", func(req *http.Request, _ *jsonx.Object) (any, error) {
		return s.CreateIssue(router.Param(req, "cardId"))
	})
	route(http.MethodPost, "/api/boards/cards/:cardId/item", func(req *http.Request, _ *jsonx.Object) (any, error) {
		return s.AddToProject(router.Param(req, "cardId"))
	})
	route(http.MethodGet, "/api/boards/cards/:cardId", func(req *http.Request, _ *jsonx.Object) (any, error) {
		return s.CardWithBoard(router.Param(req, "cardId"))
	})
	// The card a herdr chat works on: { card: null, board: null } for a chat no card started.
	route(http.MethodGet, "/api/boards/by-pane/:paneId", func(req *http.Request, _ *jsonx.Object) (any, error) {
		return s.ByPane(router.Param(req, "paneId")), nil
	})

	route(http.MethodGet, "/api/boards", func(*http.Request, *jsonx.Object) (any, error) {
		return wrap("boards", s.List(), nil)
	})
	route(http.MethodPost, "/api/boards", func(_ *http.Request, b *jsonx.Object) (any, error) {
		v, err := s.CreateBoard(b)
		return wrap("board", v, err)
	})
	route(http.MethodGet, "/api/boards/:boardId", func(req *http.Request, _ *jsonx.Object) (any, error) {
		return s.Get(router.Param(req, "boardId"))
	})
	route(http.MethodPatch, "/api/boards/:boardId", func(req *http.Request, b *jsonx.Object) (any, error) {
		v, err := s.UpdateBoard(router.Param(req, "boardId"), b)
		return wrap("board", v, err)
	})
	route(http.MethodDelete, "/api/boards/:boardId", func(req *http.Request, _ *jsonx.Object) (any, error) {
		return ok(s.DeleteBoard(router.Param(req, "boardId")))
	})
	route(http.MethodPost, "/api/boards/:boardId/cards", func(req *http.Request, b *jsonx.Object) (any, error) {
		return s.AddCard(req.Context(), router.Param(req, "boardId"), b, fromOf(b))
	})
	// Every agent chat no card holds becomes a card here; a chat is sent to word them (docs/board.md).
	route(http.MethodPost, "/api/boards/:boardId/gather", func(req *http.Request, b *jsonx.Object) (any, error) {
		return s.Gather(router.Param(req, "boardId"), fromOf(b))
	})
	route(http.MethodPost, "/api/boards/:boardId/issues/sync", func(req *http.Request, _ *jsonx.Object) (any, error) {
		v, err := s.SyncIssues(router.Param(req, "boardId"))
		return wrap("board", v, err)
	})
	route(http.MethodGet, "/api/boards/:boardId/projects", func(req *http.Request, _ *jsonx.Object) (any, error) {
		// Express's req.query.owner: a string only when it is given once.
		var owner any
		if list := req.URL.Query()["owner"]; len(list) == 1 {
			owner = list[0]
		}
		return s.ListProjects(router.Param(req, "boardId"), owner)
	})
	route(http.MethodPost, "/api/boards/:boardId/project/sync", func(req *http.Request, _ *jsonx.Object) (any, error) {
		v, err := s.SyncWithProject(router.Param(req, "boardId"))
		return wrap("board", v, err)
	})
	route(http.MethodGet, "/api/boards/:boardId/runs", func(req *http.Request, _ *jsonx.Object) (any, error) {
		return s.BoardRuns(router.Param(req, "boardId"))
	})
	route(http.MethodPost, "/api/boards/:boardId/import-program", func(req *http.Request, b *jsonx.Object) (any, error) {
		return s.ImportProgram(router.Param(req, "boardId"), b, fromOf(b))
	})
}

// fromOf is the conversation a CLI call came from (ALMA_THREAD_ID).
func fromOf(b *jsonx.Object) From {
	t, _ := b.Val("thread_id").(string)
	return From{ThreadID: trim(t)}
}

// bodyOf is express.json() and body(req): the request's JSON object, {}
// for none or a non-object.
func bodyOf(r *http.Request, body []byte, over bool) (*jsonx.Object, error) {
	if over {
		return nil, &Error{413, "too_large", "request entity too large"}
	}
	if b, ok := httpx.JSONBody(r, body, over); ok {
		return b, nil
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if len(body) > 0 && strings.HasPrefix(strings.TrimSpace(ct), "application/json") {
		if _, err := jsonx.Parse(body); err != nil {
			return nil, &Error{400, "bad_json", err.Error()}
		}
	}
	return jsonx.NewObject(), nil
}

// send is routes.ts' send: the answer, or the error as
// {error:{code,message}}. herdr's own refusals answer 200 (502 when it is
// not there), as Node's do.
func send(w http.ResponseWriter, r *http.Request, v any, err error) {
	if err == nil {
		httpx.JSON(w, r, http.StatusOK, v)
		return
	}
	status, code := http.StatusInternalServerError, "internal"
	var se *Error
	var re *RPCError
	switch {
	case errors.As(err, &se):
		status, code = se.Status, se.Code
	case errors.As(err, &re):
		status, code = http.StatusOK, re.Code
		if re.Code == "herdr_unavailable" {
			status = http.StatusBadGateway
		}
	default:
		log.Printf("[board] %v", err)
	}
	sendError(w, r, status, code, err.Error())
}

func sendError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	e := jsonx.NewRecord(2)
	e.Set("code", code)
	e.Set("message", msg)
	out := jsonx.NewRecord(1)
	out.Set("error", e)
	httpx.JSON(w, r, status, out)
}

// upload is POST /api/boards/attachments: a file for a card, as raw bytes
// (?name= its file name), answered { attachment }.
func (s *Service) upload(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if over {
		sendError(w, r, http.StatusRequestEntityTooLarge, "too_large", "a file is at most "+SizeText(AttachMaxBytes))
		return nil
	}
	data, status, msg := decoded(r, body)
	if status != 0 {
		sendError(w, r, status, "bad_request", msg)
		return nil
	}
	name := ""
	q, _ := url.ParseQuery(r.URL.RawQuery)
	if vs := q["name"]; len(vs) == 1 {
		name = vs[0]
	} else if h := r.Header.Get("X-File-Name"); h != "" {
		d, err := url.PathUnescape(h)
		if err != nil {
			sendError(w, r, http.StatusInternalServerError, "internal", "URI malformed")
			return nil
		}
		name = d
	}
	v, err := s.StageAttachment(name, data, r.Header.Get("Content-Type"))
	if err != nil {
		send(w, r, nil, err)
		return nil
	}
	o := jsonx.NewRecord(1)
	o.Set("attachment", v)
	send(w, r, o, nil)
	return nil
}

// decoded is body-parser's inflate: gzip and deflate bodies unpacked
// (to at most the limit), others refused with 415.
func decoded(r *http.Request, body []byte) ([]byte, int, string) {
	enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
	var rd io.Reader
	switch enc {
	case "", "identity":
		return body, 0, ""
	case "gzip":
		z, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, http.StatusBadRequest, "invalid " + enc + " body"
		}
		rd = z
	case "deflate":
		rd = flate.NewReader(bytes.NewReader(body))
	default:
		return nil, http.StatusUnsupportedMediaType, `unsupported content encoding "` + enc + `"`
	}
	out, err := io.ReadAll(io.LimitReader(rd, AttachMaxBytes+1))
	if err != nil {
		return nil, http.StatusBadRequest, "invalid " + enc + " body"
	}
	if len(out) > AttachMaxBytes {
		return nil, http.StatusRequestEntityTooLarge, "a file is at most " + SizeText(AttachMaxBytes)
	}
	return out, 0, ""
}

// serveAttachment is a card's file (?thumb=256|512|1024: a JPEG of an
// image that size, else the file itself).
func (s *Service) serveAttachment(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	cardID := router.Param(r, "cardId")
	a, thumbs, err := s.Attachment(cardID, router.Param(r, "attachmentId"))
	if err != nil {
		var se *Error
		if errors.As(err, &se) {
			sendError(w, r, se.Status, se.Code, se.Message)
		} else {
			sendError(w, r, http.StatusInternalServerError, "internal", err.Error())
		}
		return nil
	}
	q, _ := url.ParseQuery(r.URL.RawQuery)
	want := 0.0
	if vs := q["thumb"]; len(vs) == 1 {
		want = jsonx.StringToNumber(vs[0])
	}
	h := w.Header()
	httpx.Common(h)
	if a.Kind == "image" && want != 0 && !math.IsNaN(want) && thumbs != "" {
		size := thumbSizes[len(thumbSizes)-1]
		for _, n := range thumbSizes {
			if float64(n) >= want {
				size = n
				break
			}
		}
		out := filepath.Join(thumbs, a.ID+"-"+strconv.Itoa(size)+".jpg")
		if t := Thumbnail(a.Path, out, size); t != "" {
			h.Set("Cache-Control", "private, max-age=86400")
			h.Set("Content-Type", "image/jpeg")
			serveFile(w, r, t)
			return nil
		}
	}
	h.Set("Content-Disposition", "inline; filename*=UTF-8''"+encodeURIComponent(a.Name))
	if a.Mime != "" {
		h.Set("Content-Type", a.Mime)
	}
	serveFile(w, r, a.Path)
	return nil
}

// serveFile is res.sendFile: 404 when the file went missing meanwhile.
func serveFile(w http.ResponseWriter, r *http.Request, p string) {
	f, err := os.Open(p)
	if err != nil {
		w.Header().Del("Content-Disposition")
		w.Header().Del("Cache-Control")
		sendError(w, r, http.StatusNotFound, "not_found", "file not found")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		sendError(w, r, http.StatusNotFound, "not_found", "file not found")
		return
	}
	h := w.Header()
	if h.Get("Cache-Control") == "" {
		h.Set("Cache-Control", "public, max-age=0")
	}
	http.ServeContent(w, r, filepath.Base(p), st.ModTime().Truncate(time.Second), f)
}

// encodeURIComponent is JavaScript's.
func encodeURIComponent(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}
