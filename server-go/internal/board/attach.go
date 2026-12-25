package board

// attach.go is the cards' files: an upload waits in <dir>/.staging/<id>/
// until a card's attach claims it, then lives in
// <dir>/<boardId>/attachments/<cardId>/; thumbnails go in
// <dir>/.thumbs/<boardId>/<cardId>/.

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	_ "image/gif"
	_ "image/png"

	"github.com/yetone/alma/server-go/internal/lazyre"
	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/upright"
)

type stagedFile struct {
	dir  string
	meta Attachment
}

func (s *Service) dirs() (string, error) {
	if s.filesDir == "" {
		return "", &Error{400, "unsupported", "this Alma keeps no files for cards"}
	}
	return s.filesDir, nil
}

func (s *Service) cardDir(c *Card) string {
	if s.filesDir == "" {
		return ""
	}
	return filepath.Join(s.filesDir, c.BoardID, "attachments", c.ID)
}

func (s *Service) thumbDir(c *Card) string {
	if s.filesDir == "" {
		return ""
	}
	return filepath.Join(s.filesDir, ".thumbs", c.BoardID, c.ID)
}

// StageAttachment is stageAttachment: an upload waiting for its card
// (attach: [id] on a card's POST or PATCH claims it).
func (s *Service) StageAttachment(rawName string, data []byte, mime string) (*jsonx.Object, error) {
	s.lock()
	defer s.unlock()
	root, err := s.dirs()
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, bad("the file is empty")
	}
	if len(data) > AttachMaxBytes {
		return nil, &Error{413, "too_large", "a file is at most " + SizeText(AttachMaxBytes)}
	}
	s.pruneStaging()
	sniffed := SniffImage(data[:min(16, len(data))])
	name := AttachmentName(rawName, sniffed)
	ext := extOf(name)
	kind := "file"
	if sniffed != "" || imageTypes[ext] != "" {
		kind = "image"
	}
	typ := ""
	switch {
	case sniffed != "" && imageTypes[sniffed] != "":
		typ = imageTypes[sniffed]
	case imageTypes[ext] != "":
		typ = imageTypes[ext]
	case fileTypes[ext] != "":
		typ = fileTypes[ext]
	case mime != "" && mimeLike(mime):
		typ = strings.SplitN(mime, ";", 2)[0]
	}
	id := newID("a")
	dir := filepath.Join(root, ".staging", id)
	if err := os.MkdirAll(filepath.Join(dir, "f"), 0o777); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "f", name), data, 0o666); err != nil {
		return nil, err
	}
	meta := Attachment{ID: id, Name: name, Kind: kind, Bytes: int64(len(data)), Mime: typ, AddedAt: s.nowIso()}.meta()
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), jsonx.Marshal(meta), 0o666); err != nil {
		return nil, err
	}
	return meta, nil
}

var stagedID = lazyre.New(`^a_[0-9a-z]+$`)

// staged is the uploads ids, every one found (or a 400) before anything
// moves; leaving is the files the same edit removes.
func (s *Service) staged(c *Card, ids []string, leaving int) ([]stagedFile, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	root, err := s.dirs()
	if err != nil {
		return nil, err
	}
	if len(c.Attachments)-leaving+len(ids) > AttachMax {
		return nil, &Error{400, "too_many", "a card holds at most 30 files"}
	}
	out := make([]stagedFile, 0, len(ids))
	for _, id := range ids {
		if !stagedID.MatchString(id) {
			return nil, bad("no uploaded file " + id)
		}
		dir := filepath.Join(root, ".staging", id)
		gone := bad("no uploaded file " + id + " (upload it again)")
		raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
		if err != nil {
			return nil, gone
		}
		v, err := jsonx.Parse(raw)
		o, ok := jsonx.AsObject(v)
		if err != nil || !ok {
			return nil, gone
		}
		name, ok := o.Val("name").(string)
		if !ok {
			return nil, gone
		}
		if _, err := os.Stat(filepath.Join(dir, "f", name)); err != nil {
			return nil, gone
		}
		out = append(out, stagedFile{dir, parseAttachment(o)})
	}
	return out, nil
}

// freeName is name in dir unless one is there already: then
// "name-2.ext", "name-3.ext", …
func freeName(dir, name string) string {
	if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
		return name
	}
	ext := extname(name)
	stem := name[:len(name)-len(ext)]
	for i := 2; ; i++ {
		n := stem + "-" + itoa(i) + ext
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			return n
		}
	}
}

func itoa(i int) string { return jsonx.ToString(float64(i)) }

func moveFile(from, to string) error {
	err := os.Rename(from, to)
	if err == nil || !errors.Is(err, syscall.EXDEV) {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Remove(from)
}

// claim moves staged uploads into the card's folder.
func (s *Service) claim(c *Card, staged []stagedFile) error {
	if len(staged) == 0 {
		return nil
	}
	target := s.cardDir(c)
	if err := os.MkdirAll(target, 0o777); err != nil {
		return err
	}
	var added []Attachment
	var names []string
	for _, f := range staged {
		name := freeName(target, f.meta.Name)
		to := filepath.Join(target, name)
		if err := moveFile(filepath.Join(f.dir, "f", f.meta.Name), to); err != nil {
			return err
		}
		removeDir(f.dir)
		st, err := os.Stat(to)
		if err != nil {
			return err
		}
		a := f.meta
		a.Name, a.Path, a.Bytes, a.AddedAt = name, to, st.Size(), s.nowIso()
		added = append(added, a)
		names = append(names, name)
	}
	c.Attachments = append(c.Attachments, added...)
	s.log(c, Event{Event: "attached", Note: strings.Join(names, ", ")})
	return nil
}

func (s *Service) detach(c *Card, ids []string) {
	if len(ids) == 0 || len(c.Attachments) == 0 {
		return
	}
	var keep []Attachment
	var gone []string
	dir := s.cardDir(c)
	for _, a := range c.Attachments {
		if !contains(ids, a.ID) {
			keep = append(keep, a)
			continue
		}
		// Only files in the card's own folder are ours to delete.
		if dir != "" && filepath.Dir(a.Path) == dir {
			os.Remove(a.Path)
		}
		gone = append(gone, a.Name)
	}
	if len(gone) == 0 {
		return
	}
	removeDir(s.thumbDir(c))
	c.Attachments = keep
	s.log(c, Event{Event: "detached", Note: strings.Join(gone, ", ")})
}

// Attachment is one of a card's files, still on disk.
func (s *Service) Attachment(cardID, attachmentID string) (Attachment, string, error) {
	s.lock()
	defer s.unlock()
	c, err := s.findCard(cardID)
	if err != nil {
		return Attachment{}, "", err
	}
	want := trim(attachmentID)
	for _, a := range c.Attachments {
		if a.ID != want {
			continue
		}
		if _, err := os.Stat(a.Path); err == nil {
			thumbs := s.thumbDir(c)
			return a, thumbs, nil
		}
		break
	}
	return Attachment{}, "", &Error{404, "not_found", "card " + c.ID + " has no file " + attachmentID}
}

func (s *Service) pruneStaging() {
	if s.filesDir == "" {
		return
	}
	root := filepath.Join(s.filesDir, ".staging")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	cutoff := s.now().Add(-stagingTTL)
	for _, e := range entries {
		if info, err := os.Stat(filepath.Join(root, e.Name())); err == nil && info.ModTime().Before(cutoff) {
			os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}

// Thumbnail is a JPEG of file at most size px on its long side, kept at
// out; "" when it can't be drawn (the client gets the file itself).
func Thumbnail(file, out string, size int) string {
	fst, err := os.Stat(file)
	if err != nil {
		return ""
	}
	if ost, err := os.Stat(out); err == nil && !ost.ModTime().Before(fst.ModTime()) {
		return out
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	img, _, err := upright.Decode(raw)
	if err != nil {
		return ""
	}
	b := img.Bounds()
	iw, ih := b.Dx(), b.Dy()
	if iw <= 0 || ih <= 0 {
		return ""
	}
	scale := min(1, float64(size)/float64(max(iw, ih)))
	w := max(1, int(float64(iw)*scale+0.5))
	h := max(1, int(float64(ih)*scale+0.5))
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 82}); err != nil {
		return ""
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o777); err != nil {
		return ""
	}
	if err := os.WriteFile(out, buf.Bytes(), 0o666); err != nil {
		return ""
	}
	return out
}
