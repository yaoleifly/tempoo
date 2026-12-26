package herdr

// The icons people chose for their workspaces (HerdrCustomIcons in
// electron/herdr/custom-icons.ts): small PNG data: URLs by workspace id in
// <DataDir>/herdr/workspace-custom-icons.json, the file Node keeps too.
// GET /api/herdr/workspace-icons serves them over the logos found;
// PUT {workspace, image: data: URL | null} sets or forgets one.

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/projecticon"
)

type customIconState struct {
	mu     sync.Mutex
	loaded bool
	icons  *jsonx.Object // workspace id → data: URL, in the file's order
}

func (s *Service) customIconsFile() string {
	return filepath.Join(s.dir(), "workspace-custom-icons.json")
}

// customIconsLocked is the icons, read from the file once. Callers hold
// s.custom.mu.
func (s *Service) customIconsLocked() *jsonx.Object {
	c := &s.custom
	if c.loaded {
		return c.icons
	}
	c.icons, c.loaded = jsonx.NewObject(), true
	b, err := os.ReadFile(s.customIconsFile())
	if err != nil {
		return c.icons
	}
	v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(b)))
	if o, ok := jsonx.AsObject(v); err == nil && ok {
		for _, k := range o.Keys() {
			if u, ok := o.Val(k).(string); ok && strings.HasPrefix(u, "data:image/") {
				c.icons.Set(k, u)
			}
		}
	}
	return c.icons
}

// customIconsAll is HerdrCustomIcons.all().
func (s *Service) customIconsAll() *jsonx.Object {
	s.custom.mu.Lock()
	defer s.custom.mu.Unlock()
	return s.customIconsLocked().Clone()
}

var dataURL = lazyre.New(`(?s)^data:[^,]*?(;base64)?,(.*)$`)

// customIconPicture is the picture a data: URL holds; false when it is none.
func customIconPicture(image string) ([]byte, bool) {
	m := dataURL.FindStringSubmatch(image)
	if m == nil {
		return nil, false
	}
	if m[1] != "" {
		b, err := base64.StdEncoding.DecodeString(strings.TrimRight(m[2], "\r\n"))
		if err != nil {
			if b, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(m[2], "=\r\n")); err != nil {
				return nil, false
			}
		}
		return b, true
	}
	t, err := url.PathUnescape(m[2])
	if err != nil {
		return nil, false
	}
	return []byte(t), true
}

func (s *Service) saveCustomIconsLocked() {
	f := s.customIconsFile()
	if os.MkdirAll(filepath.Dir(f), 0o755) == nil {
		_ = os.WriteFile(f, []byte(jsonx.MarshalString(s.custom.icons)), 0o644)
	}
}

// customIconPut is PUT /api/herdr/workspace-icons {workspace, image}.
func (s *Service) customIconPut(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	workspace, _ := b.Val("workspace").(string)
	if workspace == "" {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "workspace is required")
		return nil
	}
	image, isStr := b.Val("image").(string)
	if v := b.Val("image"); v != nil && !isStr {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "image must be a data: URL or null")
		return nil
	}
	var icon any // null: forgotten
	if image != "" {
		pic, ok := customIconPicture(image)
		if !ok {
			rpcError(w, r, http.StatusBadRequest, "bad_request", "image must be a data: URL")
			return nil
		}
		png, ok := projecticon.Square(pic)
		if !ok {
			rpcError(w, r, http.StatusBadRequest, "bad_request", "image could not be read")
			return nil
		}
		icon = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	}
	s.custom.mu.Lock()
	icons := s.customIconsLocked()
	if icon == nil {
		icons.Delete(workspace)
	} else {
		icons.Set(workspace, icon)
	}
	s.saveCustomIconsLocked()
	s.custom.mu.Unlock()
	httpx.JSON(w, r, http.StatusOK, obj("icon", icon))
	return nil
}
