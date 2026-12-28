package herdr

import (
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/routetest"
)

func TestImagePreview(t *testing.T) {
	reg, s := setup(t)
	pic := routetest.Screenshot(t)
	name := strings.Repeat("0a", 16) + ".png"
	os.MkdirAll(filepath.Join(s.dir(), "images"), 0o755)
	if err := os.WriteFile(filepath.Join(s.dir(), "images", name), pic, 0o644); err != nil {
		t.Fatal(err)
	}
	const forGood = "private, max-age=31536000, immutable"
	w := want(t, reg, "GET", "/api/herdr/image/"+name+"?preview=600", "", "", 200)
	if w.Header().Get("X-Alma-Preview") != "small" || w.Header().Get("Cache-Control") != forGood || w.Body.Len() == 0 || w.Body.Len() > len(pic)/2 {
		t.Fatal(w.Header(), w.Body.Len(), len(pic))
	}
	w = want(t, reg, "GET", "/api/herdr/image/"+name, "", "", 200)
	if w.Header().Get("X-Alma-Preview") != "" || w.Header().Get("Cache-Control") != forGood || !bytes.Equal(w.Body.Bytes(), pic) {
		t.Fatal(w.Header(), w.Body.Len())
	}
	want(t, reg, "GET", "/api/herdr/image/"+strings.Repeat("0b", 16)+".png?preview=600", "", "", 404)
}

// The pictures an agent hands over with `alma send`, and those its reply
// names in one of its folders, are shown in the same chat (#707, #732).
func TestSentPicturePreview(t *testing.T) {
	reg, root, transcript := sentSetup(t)
	pic := routetest.Screenshot(t)
	shot, other := filepath.Join(root, "out", "shot.png"), filepath.Join(root, "out", "other.png")
	write(t, shot, string(pic))
	write(t, other, string(pic))
	write(t, transcript, bashCall(t, "t1", "alma send photo "+shot)+bashResult(t, "t1", false))
	w := want(t, reg, "GET", sentURL("p1", shot)+"&preview=600", "", "", 200)
	if w.Header().Get("X-Alma-Preview") != "small" || w.Header().Get("Cache-Control") != "private, no-cache" || w.Body.Len() == 0 || w.Body.Len() > len(pic)/2 {
		t.Fatal(w.Header(), w.Body.Len(), len(pic))
	}
	w = want(t, reg, "GET", sentURL("p1", shot), "", "", 200)
	if w.Header().Get("X-Alma-Preview") != "" || !bytes.Equal(w.Body.Bytes(), pic) {
		t.Fatal(w.Header(), w.Body.Len())
	}
	// Asking for the small copy opens nothing the agent didn't send.
	want(t, reg, "GET", sentURL("p1", other)+"&preview=600", "", "", 404)
	want(t, reg, "GET", sentURL("p2", shot)+"&preview=600", "", "", 404)
}

func TestFilePreview(t *testing.T) {
	reg, s := setup(t)
	pic := routetest.Screenshot(t)
	file := filepath.Join(s.dir(), "uploads", "shot.png")
	write(t, file, string(pic))
	at := "/api/herdr/file?path=" + url.QueryEscape(file)
	w := want(t, reg, "GET", at+"&preview=600", "", "", 200)
	if w.Header().Get("X-Alma-Preview") != "small" || w.Header().Get("Cache-Control") != "private, max-age=60" || w.Body.Len() == 0 || w.Body.Len() > len(pic)/2 {
		t.Fatal(w.Header(), w.Body.Len(), len(pic))
	}
	w = want(t, reg, "GET", at, "", "", 200)
	if w.Header().Get("X-Alma-Preview") != "" || w.Header().Get("Cache-Control") != "private, max-age=60" || !bytes.Equal(w.Body.Bytes(), pic) {
		t.Fatal(w.Header(), w.Body.Len())
	}
}
