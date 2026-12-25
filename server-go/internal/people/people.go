// Package people is the Go port of the people routes of electron/server.ts
// (/api/people…): markdown profiles <name>.md with a quoted frontmatter in
// ~/.config/alma/people, plus avatar files <name>.avatar[.platform].jpg.
// Node keeps no copy of them (its bots and the `alma people` CLI read and
// write the files directly, as before).
//
// POST /api/people/from-team (fromteam.go) reads the team state from Node
// with one TeamRead; only a member that relays to its host defers.
//
// The :name parameter becomes a file name, so every route first checks it
// is one path segment (Node's personNameParam / isSafePathSegment) and
// answers 400 {"error":"Invalid person name"} otherwise: Express decodes
// %2F, and an unchecked "..%2F..%2FSOUL" would leave the people folder.
package people

import (
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "people"

// Service serves the group.
type Service struct {
	// Dir is the people folder (Node: os.homedir()/.config/alma/people).
	Dir func() (string, error)
	// Team is the team-state read (nil: from-team goes to Node).
	Team TeamReadFunc
	// Fetch is a bare fetch(url) GET: the body of a 2xx answer, ok=false
	// for anything else (nil: no avatar is fetched).
	Fetch func(ctx context.Context, url string) ([]byte, bool)
}

// DefaultDir is Node's getPeopleDir().
func DefaultDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "alma", "people"), nil
}

// Register adds the group's routes, in Node's order.
func Register(r *router.Registry, team TeamReadFunc, fetch func(ctx context.Context, url string) ([]byte, bool)) {
	(&Service{Dir: DefaultDir, Team: team, Fetch: fetch}).Register(r)
}

// Register adds the group's routes served from s.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/people", Group, false, s.list)
	r.Handle(http.MethodPost, "/api/people/from-team", Group, true, s.fromTeam)
	r.Handle(http.MethodGet, "/api/people/:name", Group, false, s.get)
	r.Handle(http.MethodPut, "/api/people/:name", Group, true, s.put)
	r.Handle(http.MethodDelete, "/api/people/:name/avatar", Group, false, s.deleteAvatar)
	r.Handle(http.MethodDelete, "/api/people/:name", Group, false, s.delete)
	r.Handle(http.MethodGet, "/api/people/:name/avatar", Group, false, s.getAvatar)
	r.Handle(http.MethodPost, "/api/people/:name/avatar", Group, true, s.uploadAvatar)
}

var avatarSuffixes = []string{"avatar.jpg", "avatar.discord.jpg", "avatar.telegram.jpg", "avatar.feishu.jpg", "avatar.team.jpg"}

// SafeName is isSafePathSegment (electron/pathContainment.ts): a single,
// ordinary path component — non-empty, not "." or "..", and free of
// separators of either flavour and NUL.
func SafeName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}

// param is personNameParam: the :name parameter, or ok=false after
// answering 400.
func param(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := router.Param(r, "name")
	if !SafeName(name) {
		httpx.Error(w, r, 400, "Invalid person name")
		return "", false
	}
	return name, true
}

// exists is fs.existsSync: anything stat (following links) finds.
func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// regular reports whether p is absent (false, true) or a readable kind of
// entry; a directory or other odd entry gives ok=false (Node's EISDIR 500,
// which this port leaves to Node).
func regular(p string) (present, ok bool) {
	st, err := os.Stat(p)
	if err != nil {
		return false, true
	}
	return true, st.Mode().IsRegular()
}

// avatarPath is findPersonAvatarPath: manual upload first, then the
// platform caches.
func avatarPath(dir, name string) string {
	for _, suffix := range avatarSuffixes {
		if p := filepath.Join(dir, name+"."+suffix); exists(p) {
			return p
		}
	}
	return ""
}

// ParseFrontmatter is parseFrontmatter of server.ts.
func ParseFrontmatter(raw string) (*jsonx.Object, string) {
	fm := jsonx.NewObject()
	if !strings.HasPrefix(raw, "---") {
		return fm, raw
	}
	end := strings.Index(raw[3:], "---")
	if end == -1 {
		return fm, raw
	}
	end += 3
	block := jsonx.TrimJS(raw[3:end])
	for _, line := range strings.Split(block, "\n") {
		idx := strings.Index(line, ":")
		if idx == -1 {
			continue
		}
		key := jsonx.TrimJS(line[:idx])
		val := jsonx.TrimJS(line[idx+1:])
		if (strings.HasPrefix(val, `"`) && strings.HasSuffix(val, `"`)) || (strings.HasPrefix(val, "'") && strings.HasSuffix(val, "'")) {
			if len(val) >= 2 {
				val = val[1 : len(val)-1]
			} else {
				val = ""
			}
		}
		if key == "__proto__" {
			continue // fm['__proto__'] = string sets no property
		}
		fm.Set(key, val)
	}
	return fm, strings.TrimLeft(raw[end+3:], "\n")
}

// BuildFrontmatter is buildFrontmatter of server.ts; ok=false for a value
// whose JS string conversion this port does not reproduce.
func BuildFrontmatter(fm *jsonx.Object) (string, bool) {
	lines := []string{"---"}
	for _, k := range fm.Keys() {
		v := fm.Val(k)
		if !jsonx.Truthy(v) {
			continue
		}
		var s string
		switch x := v.(type) {
		case string:
			s = x
		case float64:
			s = jsonx.FormatNumber(x)
		case bool:
			s = "true"
		default:
			return "", false
		}
		lines = append(lines, k+`: "`+s+`"`)
	}
	if len(lines) == 1 {
		return "", true
	}
	return strings.Join(append(lines, "---"), "\n") + "\n", true
}

// readPerson is readPersonFile: (nil, nil) when there is no <name>.md.
func readPerson(dir, name string) (*jsonx.Object, error) {
	p := filepath.Join(dir, name+".md")
	present, ok := regular(p)
	if !ok {
		return nil, httpx.ErrDefer
	}
	if !present {
		return nil, nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(b) {
		return nil, httpx.ErrDefer // Node's replacement-character decoding
	}
	fm, content := ParseFrontmatter(string(b))
	o := jsonx.NewObject()
	o.Set("name", name)
	o.Set("content", content)
	o.Set("frontmatter", fm)
	o.Set("hasAvatar", avatarPath(dir, name) != "")
	return o, nil
}

// fail leaves a failed read to Node, whose 500 carries its own errno text
// (nothing was written yet).
func fail(error) error { return httpx.ErrDefer }

// readDirNames is fs.readdirSync's order: libuv sorts by strcmp on Unix and
// keeps the directory's own order on Windows.
func readDirNames(dir string) ([]string, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" {
		sort.Strings(names)
	}
	return names, nil
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	dir, err := s.Dir()
	if err != nil {
		return httpx.ErrDefer
	}
	st, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		httpx.JSON(w, r, 200, []any{})
		return nil
	}
	if err != nil || !st.IsDir() {
		return httpx.ErrDefer
	}
	names, err := readDirNames(dir)
	if err != nil {
		return httpx.ErrDefer
	}
	out := []any{}
	for _, f := range names {
		if !utf8.ValidString(f) {
			return httpx.ErrDefer
		}
		if !strings.HasSuffix(f, ".md") {
			continue
		}
		p, err := readPerson(dir, strings.TrimSuffix(f, ".md"))
		if err != nil {
			return fail(err)
		}
		if p != nil {
			out = append(out, p)
		}
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *Service) get(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	name, ok := param(w, r)
	if !ok {
		return nil
	}
	dir, err := s.Dir()
	if err != nil {
		return httpx.ErrDefer
	}
	p, err := readPerson(dir, name)
	if err != nil {
		return fail(err)
	}
	if p == nil {
		httpx.Error(w, r, 404, "Person not found")
		return nil
	}
	httpx.JSON(w, r, 200, p)
	return nil
}

func (s *Service) put(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	name, ok := param(w, r)
	if !ok {
		return nil
	}
	in, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	dir, err := s.Dir()
	if err != nil {
		return httpx.ErrDefer
	}
	fm := jsonx.NewObject()
	if v := in.Val("frontmatter"); jsonx.Truthy(v) {
		o, ok := jsonx.AsObject(v)
		if !ok {
			return httpx.ErrDefer
		}
		fm = o
	}
	fmStr, ok := BuildFrontmatter(fm)
	if !ok {
		return httpx.ErrDefer
	}
	content := ""
	if v := in.Val("content"); jsonx.Truthy(v) {
		if content, ok = v.(string); !ok {
			return httpx.ErrDefer
		}
	}
	p := filepath.Join(dir, name+".md")
	if _, ok := regular(p); !ok {
		return httpx.ErrDefer
	}
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return httpx.ErrDefer
	}
	if err := os.WriteFile(p, []byte(fmStr+content), 0o666); err != nil {
		return httpx.ErrDefer // nothing written (a name the OS refuses): Node's 500
	}
	out, err := readPerson(dir, name)
	if err != nil {
		httpx.Error(w, r, 500, "Failed to save person: "+err.Error())
		return nil
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

// removeAll unlinks the files that exist, after checking none of them is a
// directory (Node's unlinkSync would fail on one midway: left to Node).
func removeAll(paths []string) error {
	for _, p := range paths {
		if _, ok := regular(p); !ok {
			return httpx.ErrDefer
		}
	}
	for _, p := range paths {
		if exists(p) {
			if err := os.Remove(p); err != nil {
				return err
			}
		}
	}
	return nil
}

func avatarPaths(dir, name string) []string {
	var out []string
	for _, suffix := range avatarSuffixes {
		out = append(out, filepath.Join(dir, name+"."+suffix))
	}
	return out
}

func success(w http.ResponseWriter, r *http.Request) {
	o := jsonx.NewObject()
	o.Set("success", true)
	httpx.JSON(w, r, 200, o)
}

func (s *Service) delete(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	name, ok := param(w, r)
	if !ok {
		return nil
	}
	dir, err := s.Dir()
	if err != nil {
		return httpx.ErrDefer
	}
	paths := append([]string{filepath.Join(dir, name+".md")}, avatarPaths(dir, name)...)
	if err := removeAll(paths); err != nil {
		if errors.Is(err, httpx.ErrDefer) {
			return err
		}
		httpx.Error(w, r, 500, "Failed to delete person: "+err.Error())
		return nil
	}
	success(w, r)
	return nil
}

func (s *Service) deleteAvatar(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	name, ok := param(w, r)
	if !ok {
		return nil
	}
	dir, err := s.Dir()
	if err != nil {
		return httpx.ErrDefer
	}
	if err := removeAll(avatarPaths(dir, name)); err != nil {
		if errors.Is(err, httpx.ErrDefer) {
			return err
		}
		httpx.Error(w, r, 500, "Failed to delete avatar: "+err.Error())
		return nil
	}
	success(w, r)
	return nil
}

func (s *Service) getAvatar(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	name, ok := param(w, r)
	if !ok {
		return nil
	}
	dir, err := s.Dir()
	if err != nil {
		return httpx.ErrDefer
	}
	p := avatarPath(dir, name)
	if p == "" {
		httpx.Error(w, r, 404, "Avatar not found")
		return nil
	}
	if _, ok := regular(p); !ok {
		return httpx.ErrDefer
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return httpx.ErrDefer
	}
	httpx.Send(w, r, 200, "image/jpeg", b)
	return nil
}

var dataURLPrefix = lazyre.New(`^data:image/[A-Za-z0-9_]+;base64,`)
var strictBase64 = lazyre.New(`^[A-Za-z0-9+/]*$`)

// DecodeBase64 is Buffer.from(s, 'base64') for the inputs where Node's
// lenient decoder and a strict one agree: standard alphabet, padded to a
// multiple of 4 or unpadded with a length that is not 1 mod 4.
func DecodeBase64(s string) ([]byte, bool) {
	body := strings.TrimRight(s, "=")
	pad := len(s) - len(body)
	if !strictBase64.MatchString(body) || pad > 2 {
		return nil, false
	}
	if pad > 0 {
		if len(s)%4 != 0 {
			return nil, false
		}
		b, err := base64.StdEncoding.DecodeString(s)
		return b, err == nil
	}
	if len(body)%4 == 1 {
		return nil, false
	}
	b, err := base64.RawStdEncoding.DecodeString(body)
	if err != nil {
		// Trailing bits that are not zero: Node ignores them, Go refuses.
		return nil, false
	}
	return b, true
}

func (s *Service) uploadAvatar(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	name, ok := param(w, r)
	if !ok {
		return nil
	}
	in, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	dir, err := s.Dir()
	if err != nil {
		return httpx.ErrDefer
	}
	data := in.Val("data")
	if !jsonx.Truthy(data) {
		httpx.Error(w, r, 400, "No image data provided")
		return nil
	}
	str, ok := data.(string)
	if !ok {
		return httpx.ErrDefer
	}
	img, ok := DecodeBase64(dataURLPrefix.ReplaceAllString(str, ""))
	if !ok {
		return httpx.ErrDefer
	}
	p := filepath.Join(dir, name+".avatar.jpg")
	if _, ok := regular(p); !ok {
		return httpx.ErrDefer
	}
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return httpx.ErrDefer
	}
	if err := os.WriteFile(p, img, 0o666); err != nil {
		return httpx.ErrDefer // nothing written (a name the OS refuses): Node's 500
	}
	success(w, r)
	return nil
}
