package bots

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"image"
	_ "image/gif" // a picture may be one
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/upright"
)

// A bot's own picture (Discord: kazu, aike888). Its avatar stays a face
// token with the picture after it, "f:cloud:happy:<id>": an app from before
// pictures shows the face, and so does one that hasn't got the picture yet.
// A picture is a square kept in the config directory under its content's
// hash, so an id never changes what it shows.

const (
	botPictureSize   = 320
	botPictureMaxPix = 80_000_000
)

var botPictureID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// botPictureToken is an avatar with a picture: "f:<shape>:<expr>:<id>". The
// id may be cut short, see wholePicture.
var botPictureToken = regexp.MustCompile(`^(f:[a-z]+:[a-z]+:)([0-9a-f]{6,32})$`)

// avatarToken is raw as a bot keeps it: at most 32 characters, which is
// plenty for emoji and faces, but a picture's id is 32 by itself.
func avatarToken(raw string) string {
	raw = strings.TrimSpace(raw)
	if m := botPictureToken.FindStringSubmatch(raw); m != nil && len(m[2]) == 32 {
		return raw
	}
	return truncateUTF8(raw, 32)
}

// wholePicture gives an avatar saved by 0.4.3072 to 0.4.3083 its picture
// back: those cut the whole token at 32 characters, the picture's id with it
// (postmortem 577). The picture itself was kept.
func (r *Registry) wholePicture(avatar string) string {
	if len(avatar) != 32 {
		return avatar
	}
	m := botPictureToken.FindStringSubmatch(avatar)
	if m == nil {
		return avatar
	}
	found, _ := filepath.Glob(filepath.Join(r.pictureDir(), m[2]+"*"))
	if len(found) != 1 || !botPictureID.MatchString(filepath.Base(found[0])) {
		return avatar
	}
	return m[1] + filepath.Base(found[0])
}

func (r *Registry) pictureDir() string { return filepath.Join(r.configDir, "bot-pictures") }

// SavePicture keeps raw as an avatar and returns its id.
func (r *Registry) SavePicture(raw []byte) (string, error) {
	bad := berr(400, "This picture can't be read. Use a PNG, JPEG, WebP or GIF.")
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > botPictureMaxPix {
		return "", bad
	}
	img, _, err := upright.Decode(raw)
	if err != nil {
		return "", bad
	}
	out, err := squarePicture(img)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(out)
	id := hex.EncodeToString(sum[:16])
	if err := os.MkdirAll(r.pictureDir(), 0o755); err != nil {
		return "", err
	}
	file := filepath.Join(r.pictureDir(), id)
	if _, err := os.Stat(file); err == nil {
		return id, nil
	}
	if err := os.WriteFile(file+".tmp", out, 0o644); err != nil {
		return "", err
	}
	return id, os.Rename(file+".tmp", file)
}

// squarePicture is img's middle square at most botPictureSize wide: a PNG
// where it is see-through, else a JPEG.
func squarePicture(img image.Image) ([]byte, error) {
	b := img.Bounds()
	n := min(b.Dx(), b.Dy())
	x, y := b.Min.X+(b.Dx()-n)/2, b.Min.Y+(b.Dy()-n)/2
	size := min(n, botPictureSize)
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, image.Rect(x, y, x+n, y+n), xdraw.Src, nil)
	var buf bytes.Buffer
	if dst.Opaque() {
		err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 90})
		return buf.Bytes(), err
	}
	err := png.Encode(&buf, dst)
	return buf.Bytes(), err
}

func (r *Registry) registerPictures(reg *router.Registry, deps RoutesDeps) {
	reg.Handle("POST", "/api/bots/pictures", Group, true, func(w http.ResponseWriter, req *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		if err := deps.requireUserAction(req, m); err != nil {
			return writeErr(w, req, err)
		}
		data, _ := m["data"].(string)
		if _, b64, ok := strings.Cut(data, ";base64,"); ok {
			data = b64
		}
		raw, err := base64.StdEncoding.DecodeString(data)
		if err != nil || len(raw) == 0 {
			return writeErr(w, req, berr(400, "data is required"))
		}
		id, err := r.SavePicture(raw)
		if err != nil {
			return writeErr(w, req, err)
		}
		httpx.JSON(w, req, http.StatusOK, map[string]any{"id": id})
		return nil
	})
	reg.Handle("GET", "/api/bots/pictures/:id", Group, false, func(w http.ResponseWriter, req *http.Request, _ []byte, _ bool) error {
		id := router.Param(req, "id")
		if !botPictureID.MatchString(id) {
			return writeErr(w, req, berr(404, "No such picture"))
		}
		raw, err := os.ReadFile(filepath.Join(r.pictureDir(), id))
		if err != nil {
			return writeErr(w, req, berr(404, "No such picture"))
		}
		w.Header().Set("Content-Type", http.DetectContentType(raw))
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		return nil
	})
}
