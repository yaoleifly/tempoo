package herdrtranscript

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// ImagePrefix is HERDR_IMAGE_PREFIX.
const ImagePrefix = "/api/herdr/image/"

var imageExt = map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp"}

const (
	maxBlobImageBytes = 50 * mb
	maxImageSeen      = 4096
)

// ImageStore is HerdrImageStore: transcript images on disk, named by
// content hash, so the phone loads them by URL instead of inside chat JSON.
// The names it has seen are this process's own.
type ImageStore struct {
	Dir  string
	mu   sync.Mutex
	seen map[string]bool
	// noted: nothing is written, a picture only gets a name (Words).
	noted bool
}

var notedImages = &ImageStore{noted: true}

// NewImageStore is `new HerdrImageStore(dir)`.
func NewImageStore(dir string) *ImageStore { return &ImageStore{Dir: dir, seen: map[string]bool{}} }

// image is put's answer as the chat's image, nil for none.
func (s *ImageStore) image(data, mediaType any) *Image {
	mt, ok := mediaType.(string)
	if !ok {
		unsure() // IMAGE_EXT[String(x)]
	}
	b64, ok := data.(string)
	if !ok {
		if _, has := imageExt[mt]; has {
			unsure() // hash.update of a non-string throws
		}
		return nil
	}
	name := s.Put(b64, mt)
	if name == "" {
		return nil
	}
	return &Image{URL: ImagePrefix + name, MediaType: mt}
}

func (s *ImageStore) imageRaw(raw []byte, mediaType string) *Image {
	name := s.PutRaw(raw, mediaType)
	if name == "" {
		return nil
	}
	return &Image{URL: ImagePrefix + name, MediaType: mediaType}
}

var canonicalB64 = lazyre.New(`^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=|[A-Za-z0-9+/]{2,3})?$`)

// Put stores an image and returns its name, "" for none (an unknown media
// type or a write that failed).
func (s *ImageStore) Put(b64, mediaType string) string {
	ext, ok := imageExt[mediaType]
	if !ok {
		return ""
	}
	if s.noted {
		return "noted." + ext
	}
	sum := sha256.Sum256([]byte(b64))
	name := hex.EncodeToString(sum[:])[:32] + "." + ext
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	if s.seen[name] {
		return name
	}
	file := filepath.Join(s.Dir, name)
	if _, err := os.Stat(file); err != nil {
		// Node's decoder skips what is not base64; past the plain alphabet
		// the bytes it writes are not worth guessing.
		if !canonicalB64.MatchString(b64) {
			unsure()
			return ""
		}
		raw, err := base64.RawStdEncoding.DecodeString(trimPad(b64))
		if err != nil {
			unsure()
			return ""
		}
		if err := os.MkdirAll(s.Dir, 0o700); err != nil {
			return ""
		}
		tf, err := os.CreateTemp(s.Dir, name+".*.tmp")
		if err != nil {
			return ""
		}
		tmp := tf.Name()
		if err := tf.Chmod(0o600); err != nil {
			tf.Close()
			os.Remove(tmp)
			return ""
		}
		if _, err := tf.Write(raw); err != nil {
			tf.Close()
			os.Remove(tmp)
			return ""
		}
		if err := tf.Close(); err != nil {
			os.Remove(tmp)
			return ""
		}
		if err := os.Rename(tmp, file); err != nil {
			os.Remove(tmp)
			return ""
		}
	}
	if len(s.seen) >= maxImageSeen {
		clear(s.seen)
	}
	s.seen[name] = true
	return name
}

// PutRaw stores raw image bytes and returns its content-addressed name, "" for none.
func (s *ImageStore) PutRaw(raw []byte, mediaType string) string {
	ext, ok := imageExt[mediaType]
	if !ok || len(raw) == 0 || len(raw) > maxBlobImageBytes {
		return ""
	}
	if s.noted {
		return "noted." + ext
	}
	sum := sha256.Sum256(raw)
	name := hex.EncodeToString(sum[:])[:32] + "." + ext
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	if s.seen[name] {
		return name
	}
	file := filepath.Join(s.Dir, name)
	if _, err := os.Stat(file); err != nil {
		if err := os.MkdirAll(s.Dir, 0o700); err != nil {
			return ""
		}
		tf, err := os.CreateTemp(s.Dir, name+".*.tmp")
		if err != nil {
			return ""
		}
		tmp := tf.Name()
		if err := tf.Chmod(0o600); err != nil {
			tf.Close()
			os.Remove(tmp)
			return ""
		}
		if _, err := tf.Write(raw); err != nil {
			tf.Close()
			os.Remove(tmp)
			return ""
		}
		if err := tf.Close(); err != nil {
			os.Remove(tmp)
			return ""
		}
		if err := os.Rename(tmp, file); err != nil {
			os.Remove(tmp)
			return ""
		}
	}
	if len(s.seen) >= maxImageSeen {
		clear(s.seen)
	}
	s.seen[name] = true
	return name
}

func trimPad(s string) string {
	for len(s) > 0 && s[len(s)-1] == '=' {
		s = s[:len(s)-1]
	}
	return s
}

var reImageName = lazyre.New(`^[0-9a-f]{32}\.(png|jpg|gif|webp)$`)

// File is the file for a name this store hands out, "" for anything else.
func (s *ImageStore) File(name string) string {
	if !reImageName.MatchString(name) {
		return ""
	}
	return filepath.Join(s.Dir, name)
}
