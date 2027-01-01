package herdr

// GET /api/herdr/sent?pane=&path= — a file an agent in a herdr pane sent
// the user with `alma send file|photo|widget …` (electron/herdr/send-skill.ts),
// for the phone to open from its card or draw as a widget. Only a path that
// `alma send` in the pane's own transcript says it sent is served, or one a
// finished, successful call's command line names, so the route hands out
// nothing an agent did not send. The desktop reads the same calls in
// desktop-native/internal/app/hdc_filecards.go.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/chatpic"
	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/httpx"
)

// sentState keeps, per session file, how far it was read and the files
// its calls sent, so a card's request reads only what was added since.
type sentState struct {
	mu    sync.Mutex
	files map[string]*sentScan
}

type sentScan struct {
	// mu is held while the session is read: the first read of a long one
	// takes a while, and no other session's cards wait for it.
	mu    sync.Mutex
	next  int64
	tools map[string]*herdrtranscript.Item
	sent  map[string]bool
}

// sentLimit is the most a sent file may be; a card for a bigger one says
// it cannot be opened here.
const sentLimit = 512 << 20

// sentChunk is how much of a session sentIn parses at a time.
const sentChunk = 8 << 20

// VerifySentFile checks that rawPath was sent by pane's agent via `alma send`
// and returns the cleaned absolute path to the regular file on disk.
func (s *Service) VerifySentFile(ctx context.Context, pane, rawPath string) (string, error) {
	if s == nil || s.Transcript == nil {
		return "", errors.New("herdr transcript unavailable")
	}
	p := expandHome(strings.TrimSpace(rawPath))
	if p == "" || !filepath.IsAbs(p) || strings.ContainsRune(p, 0) {
		return "", errors.New("absolute path required")
	}
	p = filepath.Clean(p)
	tpath, format, _, code, found, err := s.Transcript(ctx, strings.TrimSpace(pane))
	if err != nil || !found || code != "" || !chatFormat(format) {
		return "", errors.New("pane transcript not found")
	}
	s.chatInit()
	sent, err := s.sentIn(&herdrtranscript.Transcript{Path: tpath, Format: format, Images: s.chat.images})
	if err != nil {
		return "", err
	}
	if !sent[p] {
		return "", errors.New("not a file this pane's agent sent")
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return "", errors.New("file not found")
	}
	return p, nil
}

func (s *Service) sentFile(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.Transcript == nil || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return httpx.ErrDefer
	}
	q, ok := paneQuery(r)
	if !ok {
		return httpx.ErrDefer
	}
	rawPath := q["path"]
	p := expandHome(rawPath)
	isPosixAbs := strings.HasPrefix(rawPath, "/")
	if p == "" || (!filepath.IsAbs(p) && !isPosixAbs) || strings.ContainsRune(p, 0) {
		text(w, r, http.StatusBadRequest, "absolute path required")
		return nil
	}
	if isPosixAbs && !filepath.IsAbs(p) {
		p = path.Clean(rawPath)
	} else {
		p = filepath.Clean(p)
	}
	tpath, format, _, code, found, err := s.Transcript(r.Context(), q["pane"])
	if err != nil || !found {
		return httpx.ErrDefer
	}
	// Every format the chat draws: the phone shows a send's picture for
	// any of them, and an agy pane's (Antigravity's) were refused here, so
	// they stayed grey placeholders.
	if code != "" || !chatFormat(format) {
		end(w, http.StatusNotFound)
		return nil
	}
	s.chatInit()
	sent, err := s.sentIn(&herdrtranscript.Transcript{Path: tpath, Format: format, Images: s.chat.images})
	if err != nil {
		return httpx.ErrDefer
	}
	if !sent[p] {
		text(w, r, http.StatusNotFound, "not a file this pane's agent sent")
		return nil
	}
	if s.Runtime != nil && s.Runtime.Sources != nil {
		if addr := s.Runtime.Sources.RemoteAddress(q["pane"]); addr != "" {
			if machine := MachineOf(addr); machine != "" {
				exec := s.Runtime.Router.machineExec()
				if exec == nil {
					end(w, http.StatusServiceUnavailable)
					return nil
				}
				s.serveMachineFile(w, r, exec, machine, p)
				return nil
			}
		}
	}
	f, err := os.Open(p)
	if err != nil {
		end(w, http.StatusNotFound)
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		end(w, http.StatusNotFound)
		return nil
	}
	if st.Size() > sentLimit {
		text(w, r, http.StatusRequestEntityTooLarge, "too large to open here")
		return nil
	}
	if chatpic.Serve(w, r, p, "private, no-cache") {
		return nil
	}
	h := w.Header()
	httpx.Common(h)
	typ := mime.TypeByExtension(strings.ToLower(filepath.Ext(p)))
	if typ == "" {
		typ = "application/octet-stream"
	}
	h.Set("Content-Type", typ)
	h.Set("Content-Disposition", "inline; filename*=UTF-8''"+url.PathEscape(filepath.Base(p)))
	h.Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, filepath.Base(p), st.ModTime(), f)
	return nil
}

// of is what was read of a session file.
func (s *sentState) of(file string) *sentScan {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.files == nil {
		s.files = map[string]*sentScan{}
	}
	sc := s.files[file]
	if sc == nil {
		sc = &sentScan{}
		s.files[file] = sc
	}
	return sc
}

// sentIn is every file the transcript's finished, successful shell calls
// sent, reading only what was written since the last request.
func (s *Service) sentIn(t *herdrtranscript.Transcript) (map[string]bool, error) {
	sc := s.sent.of(t.Path)
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if st, err := os.Stat(t.Path); err != nil {
		return nil, err
	} else if sc.sent == nil || st.Size() < sc.next {
		sc.next, sc.tools, sc.sent = 0, map[string]*herdrtranscript.Item{}, map[string]bool{}
	}
	var head []*herdrtranscript.Item
	if sc.next == 0 {
		// What the chat shows before the file's first line (agy's
		// history, kept in its db).
		var err error
		if head, err = t.Head(); err != nil {
			return nil, err
		}
	}
	add := func(it *herdrtranscript.Item) {
		if it == nil || it.Tool == nil || !it.Tool.Done() {
			return
		}
		sc.output(it.Tool.Result())
		if it.Tool.IsError() || it.Tool.Name() != "Bash" {
			return
		}
		for _, f := range SentFiles(it.Tool.Command()) {
			sc.sent[f] = true
		}
	}
	// A call's result can land in a later read than the call; the calls
	// answered are let go.
	settle := func() {
		for id, it := range sc.tools {
			if it.Tool != nil && it.Tool.Done() {
				add(it)
				delete(sc.tools, id)
			}
		}
	}
	for _, it := range head {
		add(it)
	}
	if t.Format == herdrtranscript.Claude {
		if err := sc.readClaude(t, add); err != nil {
			return nil, err
		}
		return maps.Clone(sc.sent), nil
	}
	// A stretch at a time: the first read of a long session (gigabytes of
	// Claude Code lines) held the whole file, its items and every call in
	// it at once.
	next, err := t.ReadFromEach(sc.next, sc.tools, sentChunk, func(items []*herdrtranscript.Item) {
		for _, it := range items {
			add(it)
		}
		settle()
	})
	if err != nil {
		return nil, err
	}
	sc.next = next
	settle()
	return maps.Clone(sc.sent), nil
}

// output adds the files a call's output says were sent: `alma send` prints
// each on a line of its own (bin/alma). The command line alone does not tell
// when it runs "$A" send file …, names the file by "$F" or $(pwd), or calls a
// script, and a later step that failed takes no send back.
func (sc *sentScan) output(out string) {
	if !strings.Contains(out, sentWord) {
		return
	}
	for _, line := range strings.Split(out, "\n") {
		if p := herdrtranscript.SentLine(line); filepath.IsAbs(p) {
			sc.sent[filepath.Clean(p)] = true
		}
	}
}

// claudeOutput is output for a Claude Code line that carries a result, read
// as it is written: whichever call it answers, and past where the chat clips.
func (sc *sentScan) claudeOutput(line []byte) {
	var e struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		ToolUseResult json.RawMessage `json:"toolUseResult"`
	}
	if json.Unmarshal(line, &e) != nil {
		return
	}
	var blocks []struct {
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(e.Message.Content, &blocks) != nil {
		return // the person's own words
	}
	results := false
	for _, b := range blocks {
		if b.Type != "tool_result" {
			continue
		}
		results = true
		var text string
		if json.Unmarshal(b.Content, &text) == nil {
			sc.output(text)
			continue
		}
		var parts []struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(b.Content, &parts) == nil {
			for _, p := range parts {
				sc.output(p.Text)
			}
		}
	}
	// A command run from a script has its output only here.
	var ran struct {
		Stdout string `json:"stdout"`
	}
	if results && json.Unmarshal(e.ToolUseResult, &ran) == nil {
		sc.output(ran.Stdout)
	}
}

// sentWord is in every line `alma send` prints for a file it sent.
const sentWord = "their Alma chat"

var (
	sentWordB   = []byte(sentWord)
	sendWord    = []byte("send")
	toolUseWord = []byte(`"tool_use"`)
	resultWord  = []byte(`"tool_result"`)
)

// readClaude reads what was added to a Claude Code session, parsing only
// the lines that tell: a result that says a file was sent, a call whose
// command may send one (SentFiles wants "send" in it), and the results of the
// calls that do. All of a session of gigabytes was parsed for its first card.
func (sc *sentScan) readClaude(t *herdrtranscript.Transcript, add func(*herdrtranscript.Item)) error {
	tells := func(line []byte) bool {
		for id := range sc.tools {
			if bytes.Contains(line, []byte(id)) {
				return true
			}
		}
		return bytes.Contains(line, toolUseWord) && bytes.Contains(line, sendWord)
	}
	var failed error
	next, err := eachLine(t.Path, func(line []byte, _ int64) {
		if failed != nil {
			return
		}
		if bytes.Contains(line, sentWordB) && bytes.Contains(line, resultWord) {
			sc.claudeOutput(line)
		}
		if !tells(line) {
			return
		}
		items, err := t.Parse(line, sc.tools)
		if err != nil {
			failed = err
			return
		}
		for _, it := range items {
			add(it)
		}
		// Only a send whose result is still to come is waited for.
		for id, it := range sc.tools {
			if it.Tool == nil || it.Tool.Done() || len(SentFiles(it.Tool.Command())) == 0 {
				add(it)
				delete(sc.tools, id)
			}
		}
	}, sc.next)
	if err == nil {
		err = failed
	}
	if err != nil {
		return err
	}
	sc.next = next
	return nil
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if h := home(); h != "" {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

// SentFiles is the files a shell command sends the user with
// `alma send file|photo|widget …`: absolute paths, in order. It reads a command
// as hdcSentFiles does on the desktop and as the phones do.
func SentFiles(cmd string) []string {
	if !strings.Contains(cmd, "send") {
		return nil
	}
	words := shellWords(cmd)
	var out []string
	for i := 0; i+2 < len(words); i++ {
		w := words[i]
		if (w != "alma" && !strings.HasSuffix(w, "/alma")) || words[i+1] != "send" {
			continue
		}
		if i > 0 { // a command, not a word of another's
			switch words[i-1] {
			case "&&", "||", ";", "|", "&":
			default:
				continue
			}
		}
		switch words[i+2] {
		case "file", "document", "doc", "photo", "image", "audio", "music", "video", "widget":
		default:
			continue
		}
		for j := i + 3; j < len(words); j++ {
			a := words[j]
			if a == "&&" || a == "||" || a == ";" || a == "|" || a == "&" {
				break
			}
			if a == "--chat" || a == "--thread" || a == "--text" || a == "--caption" {
				j++
				continue
			}
			a = expandHome(a)
			if filepath.IsAbs(a) {
				out = append(out, filepath.Clean(a))
			}
			break
		}
	}
	return out
}

// shellWords splits a command line as a shell would its words: quotes
// and backslashes, with && || ; | & and newlines words of their own, and
// redirections left out.
func shellWords(s string) []string {
	var words []string
	var b strings.Builder
	// quoted: part of the word was quoted, so its digits are no descriptor.
	// target: the next word is where a redirection goes.
	in, quoted, target := false, false, false
	flush := func() {
		if in {
			if !target {
				words = append(words, b.String())
			}
			b.Reset()
			in, quoted, target = false, false, false
		}
	}
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '\'':
			in, quoted = true, true
			for i++; i < len(rs) && rs[i] != '\''; i++ {
				b.WriteRune(rs[i])
			}
		case r == '"':
			in, quoted = true, true
			for i++; i < len(rs) && rs[i] != '"'; i++ {
				if rs[i] == '\\' && i+1 < len(rs) && strings.ContainsRune("\"\\$`", rs[i+1]) {
					i++
				}
				b.WriteRune(rs[i])
			}
		case r == '\\' && i+1 < len(rs):
			i++
			if rs[i] != '\n' {
				in, quoted = true, true
				b.WriteRune(rs[i])
			}
		case r == ' ' || r == '\t':
			flush()
		case r == '\n' || r == ';':
			flush()
			target = false
			words = append(words, ";")
		case r == '<' || r == '>':
			// 2>&1, >/dev/null, &>log: the digits right before it are its own.
			if in && !quoted && strings.Trim(b.String(), "0123456789") == "" {
				b.Reset()
				in = false
			}
			flush()
			for i+1 < len(rs) && strings.ContainsRune("<>&|", rs[i+1]) {
				i++
			}
			target = true
		case r == '&' && i+1 < len(rs) && rs[i+1] == '>':
			flush()
		case r == '&' || r == '|':
			flush()
			target = false
			op := string(r)
			if i+1 < len(rs) && rs[i+1] == r {
				op += string(r)
				i++
			}
			words = append(words, op)
		default:
			in = true
			b.WriteRune(r)
		}
	}
	flush()
	return words
}
