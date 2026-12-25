package attachments

// G161: a file too big for one request (a remote chat's attachment over
// 50 MB) comes in chunks (attachmentPersistence.ts): each POST
// /api/attachments/chunk appends its bytes at the offset the upload has
// reached, and /api/attachments/chunk/finish moves the whole file to its
// content-addressed name. The parts wait in gallery_cache/.uploads; one
// left behind is removed after a day.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	chunkedUploadMax = 8 * 1024 * 1024 * 1024 // the most one chunked upload may carry
	chunkLimit       = 16 * 1024 * 1024       // express.raw's limit on one chunk
	stalePart        = 24 * time.Hour
)

var uploadID = lazyre.New(`^[A-Za-z0-9_-]{8,64}$`)

// chunkMu keeps two requests of one upload from interleaving.
var chunkMu sync.Mutex

// chunkError is ChunkedUploadError: the HTTP answer, and for a 409 the
// size the server holds (where to go on from).
type chunkError struct {
	msg    string
	status int
	size   *int64
}

func (e *chunkError) Error() string { return e.msg }

func (s *Service) partPath(id string) (string, error) {
	if !uploadID.MatchString(id) {
		return "", &chunkError{msg: "Bad upload id", status: 400}
	}
	return filepath.Join(s.cacheDir(), ".uploads", id+".part"), nil
}

func partSize(p string) int64 {
	st, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return st.Size()
}

func (s *Service) uploadChunk(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if s.DataDir == "" || len(body) > chunkLimit {
		return httpx.ErrDefer
	}
	buf, ok := rawBody(r, body, over, func(string) bool { return true })
	if !ok {
		return httpx.ErrDefer
	}
	if len(buf) == 0 {
		httpx.Error(w, r, 400, "No file bytes in request body")
		return nil
	}
	id, ok := oneHeader(r, "X-Alma-Upload")
	if !ok {
		return httpx.ErrDefer
	}
	offStr, present := "", false
	if v := r.Header.Values("X-Alma-Offset"); len(v) > 1 {
		return httpx.ErrDefer
	} else if len(v) == 1 {
		offStr, present = v[0], true
	}
	size, err := s.appendChunk(id, offStr, present, buf)
	if err != nil {
		chunkFail(w, r, err)
		return nil
	}
	o := jsonx.NewObject()
	o.Set("size", size)
	httpx.JSON(w, r, 200, o)
	return nil
}

// oneHeader is String(req.headers[k] || ”); ok=false for a repeated
// header (Node joins those with ", ").
func oneHeader(r *http.Request, k string) (string, bool) {
	v := r.Header.Values(k)
	if len(v) > 1 {
		return "", false
	}
	if len(v) == 1 {
		return v[0], true
	}
	return "", true
}

// appendChunk is appendAttachmentChunk: offset 0 starts the upload over.
func (s *Service) appendChunk(id, offStr string, present bool, buf []byte) (int64, error) {
	p, err := s.partPath(id)
	if err != nil {
		return 0, err
	}
	off, ok := jsSafeInt(offStr, present)
	if !ok || off < 0 {
		return 0, &chunkError{msg: "Bad offset", status: 400}
	}
	chunkMu.Lock()
	defer chunkMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
		return 0, err
	}
	size := partSize(p)
	if off == 0 && size > 0 {
		if err := os.Truncate(p, 0); err != nil {
			return 0, err
		}
		size = 0
	}
	if off != size {
		return 0, &chunkError{msg: "Upload is at " + strconv.FormatInt(size, 10) + ", not " + strconv.FormatInt(off, 10), status: 409, size: &size}
	}
	if size+int64(len(buf)) > chunkedUploadMax {
		return 0, &chunkError{msg: "File is too large", status: 413}
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o666)
	if err != nil {
		return 0, err
	}
	if _, err := f.Write(buf); err != nil {
		f.Close()
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	return size + int64(len(buf)), nil
}

// jsSafeInt is Number(header) checked by Number.isSafeInteger: no header
// is NaN, an empty or blank one 0.
func jsSafeInt(v string, present bool) (int64, bool) {
	if !present {
		return 0, false
	}
	t := strings.TrimSpace(v)
	if t == "" {
		return 0, true
	}
	var f float64
	if len(t) > 2 && t[0] == '0' && strings.ContainsRune("xXoObB", rune(t[1])) {
		base := map[byte]int{'x': 16, 'X': 16, 'o': 8, 'O': 8, 'b': 2, 'B': 2}[t[1]]
		n, err := strconv.ParseUint(t[2:], base, 64)
		if err != nil {
			return 0, false
		}
		f = float64(n)
	} else {
		if strings.ContainsAny(t, "_xXpP") || strings.EqualFold(strings.TrimLeft(t, "+-"), "inf") || strings.EqualFold(strings.TrimLeft(t, "+-"), "infinity") || strings.EqualFold(t, "nan") {
			return 0, false
		}
		n, err := strconv.ParseFloat(t, 64)
		if err != nil {
			return 0, false
		}
		f = n
	}
	if math.IsInf(f, 0) || math.IsNaN(f) || f != math.Trunc(f) || math.Abs(f) > 1<<53-1 {
		return 0, false
	}
	return int64(f), true
}

func (s *Service) finishChunks(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if s.DataDir == "" || over || r.Header.Get("Content-Encoding") != "" {
		return httpx.ErrDefer
	}
	b, ok := httpx.JSONBody(r, body, over)
	if !ok {
		if len(body) > 0 && isJSONType(r.Header.Get("Content-Type")) {
			return httpx.ErrDefer // a parse error is express.json's answer
		}
		b = jsonx.NewObject()
	}
	upload, isStr := b.Val("upload").(string)
	size, isNum := b.Val("size").(float64)
	if !isStr || !isNum {
		httpx.Error(w, r, 400, "upload and size are required")
		return nil
	}
	enc, _ := b.Val("filename").(string)
	out, err := s.finishChunked(upload, size, enc)
	if errors.Is(err, httpx.ErrDefer) {
		return err
	}
	if err != nil {
		chunkFail(w, r, err)
		return nil
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

func isJSONType(ct string) bool {
	mt := strings.ToLower(strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]))
	return mt == "application/json" || strings.HasSuffix(mt, "+json")
}

// finishChunked is finishChunkedAttachment: the part, whole, hard-linked
// (or copied) to its content-addressed name.
func (s *Service) finishChunked(id string, size float64, enc string) (*jsonx.Object, error) {
	p, err := s.partPath(id)
	if err != nil {
		return nil, err
	}
	chunkMu.Lock()
	defer chunkMu.Unlock()
	have := partSize(p)
	if float64(have) != size {
		return nil, &chunkError{msg: "Upload has " + strconv.FormatInt(have, 10) + " of " + jsonx.ToString(size) + " bytes", status: 409, size: &have}
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	f.Close()
	if err != nil {
		return nil, err
	}
	filename, ok := attachmentName(hex.EncodeToString(h.Sum(nil))[:16], enc)
	if !ok {
		return nil, httpx.ErrDefer
	}
	filePath := filepath.Join(s.cacheDir(), filename)
	if err := os.Link(p, filePath); err != nil && !errors.Is(err, os.ErrExist) {
		// A disk without hard links: copy, keeping a file already there.
		if err := copyExcl(p, filePath); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	os.Remove(p)
	go pruneStaleParts(filepath.Dir(p))
	o := jsonx.NewObject()
	o.Set("filePath", filePath)
	o.Set("filename", filename)
	o.Set("size", have)
	return o, nil
}

func copyExcl(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}

func pruneStaleParts(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > stalePart {
			os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// chunkFail is sendChunkedUploadError.
func chunkFail(w http.ResponseWriter, r *http.Request, err error) {
	var ce *chunkError
	if errors.As(err, &ce) {
		o := jsonx.NewObject()
		o.Set("error", ce.msg)
		if ce.size != nil {
			o.Set("size", *ce.size)
		}
		httpx.JSON(w, r, ce.status, o)
		return
	}
	log.Printf("Error in chunked attachment upload: %v", err)
	httpx.Error(w, r, 500, "Failed to upload file: "+err.Error())
}
