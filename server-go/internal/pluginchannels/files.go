package pluginchannels

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

// The kinds of file a chat carries (#512). A voice message is Voice; a piece
// of music is a Plain file.
const (
	Image = "image"
	Plain = "file"
	Voice = "voice"
	Video = "video"
)

var kinds = []string{Image, Plain, Voice, Video}

const (
	maxFiles     = 10               // of one message
	maxTurnBytes = 30 << 20         // of the files one turn is given
	defaultBytes = 25 << 20         // largest file a plugin is asked to send
	hearTimeout  = 5 * time.Minute  // of one voice message
	pushTimeout  = 10 * time.Minute // of one push, all its parts
	dirPrefix    = "alma-channel-"  // of the folder Node puts received files in
)

// File is one file of a message, received or to send.
type File struct {
	Kind, Name, Mime, Path string
	Size                   int64
	// Err says why a received file is not here ("" when it is).
	Err string
	// said is what was heard in a voice message.
	said string
}

func (f File) title() string {
	t := strings.ToUpper(f.Kind[:1]) + f.Kind[1:]
	if f.Kind == Voice {
		t = "Voice message"
	}
	// A name is a stranger's words: no bracket that could end the note.
	if n := strings.NewReplacer("[", "(", "]", ")").Replace(line(f.Name)); n != "" {
		t += " " + strconv.Quote(n)
	}
	return t
}

func sizeText(n int64) string {
	if n >= 1<<20 {
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MB"
	}
	return strconv.FormatInt(max(1, (n+512)/1024), 10) + " KB"
}

// Readable: the model gets the file's content without any tool.
func (f File) Readable() bool {
	switch {
	case f.Kind == Image || strings.HasPrefix(f.Mime, "image/"):
		return true
	case f.Mime == "application/pdf", f.Mime == "application/vnd.openxmlformats-officedocument.wordprocessingml.document":
		return true
	}
	return turnprep.IsTextLikeAttachment(f.Mime, f.Name)
}

func parseFiles(m *Message, o *jsonx.Object) error {
	list, _ := o.Val("attachments").([]any)
	if len(list) > maxFiles {
		return fmt.Errorf("a message holds at most %d attachments", maxFiles)
	}
	m.ready = o.Val("ready") == true
	if m.dir = str(o, "dir"); m.dir != "" && !strings.HasPrefix(filepath.Base(m.dir), dirPrefix) {
		return errors.New("message.dir is not a folder of received files")
	}
	for _, v := range list {
		a, ok := jsonx.AsObject(v)
		f := File{Kind: str(a, "kind"), Name: line(str(a, "name")), Mime: strings.ToLower(cut(str(a, "mime"), 100)), Path: str(a, "path"), Err: cut(str(a, "error"), 200)}
		if n, isNum := val(a, "size").(float64); isNum {
			f.Size = int64(n)
		}
		if !ok || !slices.Contains(kinds, f.Kind) {
			return errors.New(`an attachment's kind is "image", "file", "voice" or "video"`)
		}
		if m.ready && f.Err == "" && (f.Path == "" || filepath.Dir(f.Path) != filepath.Clean(m.dir)) {
			return errors.New("an attachment is not in message.dir")
		}
		m.Files = append(m.Files, f)
	}
	return nil
}

// drop removes the files that came with messages.
func drop(batch []Message) {
	for _, m := range batch {
		if m.dir != "" {
			_ = os.RemoveAll(m.dir)
		}
	}
}

// open looks at the files that came: what a picture or a PDF is goes by its
// bytes, for a model refuses a whole conversation over one that is not what it
// says. Voice messages become text.
func (s *Service) open(ctx context.Context, batch []Message) {
	for i := range batch {
		for j := range batch[i].Files {
			f := &batch[i].Files[j]
			if f.Err == "" {
				f.check()
			}
			if f.Kind != Voice || f.Err != "" || s.cfg.Transcribe == nil {
				continue
			}
			hctx, cancel := context.WithTimeout(ctx, hearTimeout)
			said, err := s.cfg.Transcribe(hctx, f.Path)
			cancel()
			if err != nil {
				s.cfg.Logf("[PluginChannel] a voice message was not transcribed: %v", err)
			}
			f.said = cut(jsonx.TrimJS(said), maxText)
		}
	}
}

func (f *File) check() {
	head := make([]byte, 512)
	in, err := os.Open(f.Path)
	if err != nil {
		f.Err = "the file is gone"
		return
	}
	defer in.Close()
	if st, err := in.Stat(); err == nil {
		f.Size = st.Size()
	}
	n, _ := io.ReadFull(in, head)
	head = head[:n]
	is := http.DetectContentType(head)
	switch {
	case n == 0:
		f.Err = "it is empty"
	case f.Kind == Voice || f.Kind == Video:
	case is == "image/png", is == "image/jpeg", is == "image/gif", is == "image/webp", is == "application/pdf":
		f.Mime = is
	case f.Kind == Image:
		f.Err = "it is not a picture that can be read"
	case f.Mime == "application/pdf", strings.HasPrefix(f.Mime, "image/"), f.Mime == "":
		f.Mime = "application/octet-stream"
	}
}

// words is one message's text with a note for each of its files that the
// model does not simply see, and the files it does. named: say which
// message a file belongs to. room is what the turn's files may still weigh.
func (m Message) words(tools, named bool, room *int64) (string, []File) {
	var lines []string
	if m.Text != "" {
		lines = append(lines, m.Text)
	}
	note := func(f File, why string) { lines = append(lines, "["+f.title()+": "+why+"]") }
	var files []File
	for _, f := range m.Files {
		switch {
		case f.Err != "":
			note(f, "not received, "+strings.NewReplacer("[", "(", "]", ")").Replace(line(f.Err)))
		case f.Kind == Voice && f.said != "":
			lines = append(lines, "[Voice message] "+f.said)
		case f.Kind == Voice:
			note(f, "it could not be turned into text")
		case !tools && !f.Readable():
			note(f, strings.TrimPrefix(f.Mime+", ", ", ")+sizeText(f.Size)+", cannot be opened in this chat")
		case f.Size > *room:
			note(f, sizeText(f.Size)+", left out: too much for one message")
		default:
			*room -= f.Size
			files = append(files, f)
			if named {
				lines = append(lines, "["+f.title()+"]")
			}
		}
	}
	return strings.Join(lines, "\n"), files
}

// ability is what a channel's plugin said it can send.
type ability struct {
	name     string
	size     int      // UTF-16 units of one text
	accepts  []string // kinds of file; none: only text
	maxBytes int64
}

// fit is the file as this channel takes it: a kind it does not know goes as a
// plain file.
func (a ability) fit(f File) (File, error) {
	if !slices.Contains(a.accepts, f.Kind) {
		if !slices.Contains(a.accepts, Plain) {
			takes := "only text"
			if len(a.accepts) > 0 {
				takes = "only these: text, " + strings.Join(a.accepts, ", ")
			}
			return f, fmt.Errorf("%s cannot send %s here (kind %q): its plugin takes %s", a.name, strconv.Quote(f.Name), f.Kind, takes)
		}
		f.Kind = Plain
	}
	if f.Size > a.maxBytes {
		return f, fmt.Errorf("%s is %s, and %s takes at most %s", strconv.Quote(f.Name), sizeText(f.Size), a.name, sizeText(a.maxBytes))
	}
	return f, nil
}

// ability is read again when the answer is there: the plugin may have come back
// with others.
func (s *Service) ability(c *channel) ability {
	s.mu.Lock()
	defer s.mu.Unlock()
	return c.can
}

// deliver sends an answer: its text in parts, then its files. A file that
// cannot go is named in the chat, so nobody waits for it.
func (s *Service) deliver(can ability, a Answer, replyTo string, send func(text string, files []File, replyTo string) error) error {
	var errs []error
	var files []File
	text := a.Text
	missing := func(f File) string { return "[" + f.title() + " could not be sent here.]" }
	for _, f := range a.Files {
		g, err := can.fit(f)
		if err != nil {
			errs = append(errs, err)
			text = strings.TrimSpace(text + "\n\n" + missing(f))
			continue
		}
		files = append(files, g)
	}
	for _, part := range Split(text, can.size) {
		if err := send(part, nil, replyTo); err != nil {
			return errors.Join(append(errs, err)...)
		}
		replyTo = ""
	}
	for _, f := range files {
		if err := send("", []File{f}, replyTo); err != nil {
			errs = append(errs, err)
			if err = send(missing(f), nil, ""); err != nil {
				return errors.Join(append(errs, err)...)
			}
		}
		replyTo = ""
	}
	return errors.Join(errs...)
}

const galleryPath = "/api/gallery/cache/"

var localServer = lazyre.New(`^http://(?:localhost|127\.0\.0\.1)(?::\d+)?$`)

// AnswerFiles are the pictures and files a turn made as its answer. A path the
// answer only mentions is never one: it would be a way for a stranger to ask
// for the owner's files. done removes what was unpacked for it.
func AnswerFiles(parts []any, gallery string) (files []File, done func()) {
	dir := ""
	for _, p := range parts {
		o, ok := jsonx.AsObject(p)
		if !ok || o.Val("type") != "file" || jsonx.Truthy(o.Val("parentToolCallId")) || len(files) == maxFiles {
			continue
		}
		mime, url, name := strings.ToLower(str(o, "mediaType")), str(o, "url"), filepath.Base(line(str(o, "filename")))
		path := ""
		if before, file, ok := strings.Cut(url, galleryPath); ok && (before == "" || localServer.MatchString(before)) {
			if file, _, _ = strings.Cut(file, "?"); file != filepath.Base(file) || strings.HasPrefix(file, ".") {
				continue
			}
			path = filepath.Join(gallery, file)
		} else if head, b64, ok := strings.Cut(url, ";base64,"); ok && strings.HasPrefix(head, "data:") {
			raw, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				continue
			}
			if dir == "" {
				if dir, err = os.MkdirTemp("", dirPrefix); err != nil {
					return files, nil
				}
			}
			path = filepath.Join(dir, strconv.Itoa(len(files))+extOf(cmp.Or(mime, strings.TrimPrefix(head, "data:"))))
			if os.WriteFile(path, raw, 0o600) != nil {
				continue
			}
		} else {
			continue
		}
		f, err := FileFor(Plain, path)
		if err != nil {
			continue
		}
		f.Mime = cmp.Or(mime, f.Mime)
		switch major, _, _ := strings.Cut(f.Mime, "/"); major {
		case "image":
			f.Kind = Image
		case "video":
			f.Kind = Video
		}
		if name != "." && name != "/" && name != `\` {
			f.Name = name
		} else {
			f.Name = f.Kind + filepath.Ext(path)
		}
		files = append(files, f)
	}
	if dir == "" {
		return files, nil
	}
	return files, func() { _ = os.RemoveAll(dir) }
}

// extOf is the ending a file of this type gets.
func extOf(mime string) string {
	for _, ext := range []string{".png", ".jpg", ".gif", ".webp", ".mp3", ".wav", ".ogg", ".mp4", ".webm", ".pdf", ".txt"} {
		if mimes[ext] == mime {
			return ext
		}
	}
	return ".bin"
}

// ErrPush is a push that cannot go out as asked: its words are for whoever
// asked.
type ErrPush struct{ why string }

func (e *ErrPush) Error() string { return e.why }

// Push sends something nobody asked for in the chat: `alma send`, a routine's
// report. Only to a chat the user allowed.
func (s *Service) Push(ctx context.Context, channel, chat, text string, files []File) error {
	s.mu.Lock()
	c := s.channels[channel]
	if c == nil || s.closed {
		s.mu.Unlock()
		return &ErrPush{"The plugin that carries " + channel + " is not running"}
	}
	can, done := c.can, c.done
	s.mu.Unlock()
	allowed, err := s.allowed(ctx, channel)
	if err != nil {
		return err
	}
	to, ok := allowed[chat]
	if !ok {
		return &ErrPush{"The chat " + chat + " is not allowed: allow it in Settings → Channels first"}
	}
	for i, f := range files {
		if files[i], err = can.fit(f); err != nil {
			return &ErrPush{err.Error()}
		}
	}
	if text = strings.TrimSpace(text); text == "" && len(files) == 0 {
		return &ErrPush{"There is nothing to send"}
	}
	ctx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()
	defer context.AfterFunc(done, cancel)()
	kind := Private
	if to.Kind == Group {
		kind = Group
	}
	account, id := SplitKey(chat)
	send := func(text string, files []File) error {
		sctx, cancel := context.WithTimeout(ctx, sendTimeout)
		defer cancel()
		return s.cfg.Send(sctx, Outgoing{Channel: channel, Account: account, ChatID: id, Kind: kind, Text: text, Files: files})
	}
	// A caption goes with its file.
	if len(files) == 1 && len(utf16.Encode([]rune(text))) <= can.size {
		return send(text, files)
	}
	for _, part := range Split(text, can.size) {
		if err := send(part, nil); err != nil {
			return err
		}
	}
	for _, f := range files {
		if err := send("", []File{f}); err != nil {
			return err
		}
	}
	return nil
}

// Address names one chat for the whole of Alma: `alma send --chat`, a
// routine's delivery, ALMA_CHAT_ID.
func Address(channel, chat string) string { return channel + "/" + chat }

// SplitAddress is Address read back.
func SplitAddress(s string) (channel, chat string, ok bool) {
	channel, chat, ok = strings.Cut(s, "/")
	return channel, chat, ok && chat != "" && validKey(channel)
}

// FileFor describes a file on this computer that is to be sent as kind.
func FileFor(kind, path string) (File, error) {
	st, err := os.Stat(path)
	if err != nil {
		return File{}, err
	}
	if !st.Mode().IsRegular() {
		return File{}, errors.New(path + " is not a file")
	}
	return File{Kind: kind, Name: filepath.Base(path), Mime: MimeOf(path), Path: path, Size: st.Size()}, nil
}

var mimes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".ogg": "audio/ogg", ".opus": "audio/ogg", ".m4a": "audio/mp4", ".aac": "audio/aac",
	".flac": "audio/flac", ".amr": "audio/amr", ".mp4": "video/mp4", ".mov": "video/quicktime", ".webm": "video/webm", ".mkv": "video/x-matroska",
	".pdf": "application/pdf", ".txt": "text/plain", ".md": "text/markdown", ".csv": "text/csv", ".json": "application/json", ".html": "text/html",
	".zip": "application/zip",
}

// MimeOf goes by the name only, the same on every system.
func MimeOf(name string) string {
	if m := mimes[strings.ToLower(filepath.Ext(name))]; m != "" {
		return m
	}
	return "application/octet-stream"
}
