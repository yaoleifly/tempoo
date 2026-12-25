// Package remotehosts is the Go port of the remote_hosts routes in
// electron/server.ts: GET /api/remote-hosts/ssh-config (getSshConfigHosts,
// listSshConfigHosts in electron/remote/sshConfig.ts) and the hosts CRUD
// (hosts.go).
//
// POST /:id/test and GET /:id/browse run the system ssh here (ssh.go, B57);
// the connection status they mark stays in Node's remoteHostService.
package remotehosts

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "remote-hosts"

// Register adds the group's Go routes.
func Register(r *router.Registry, s *Service) {
	db := s.DB
	s.register(r)
	r.Handle(http.MethodGet, "/api/remote-hosts/ssh-config", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		if db == nil || db() == nil {
			return httpx.ErrDefer
		}
		registered, err := sshTargets(db())
		if err != nil {
			return httpx.ErrDefer
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return httpx.ErrDefer
		}
		hosts, ok := List(home)
		if !ok {
			return httpx.ErrDefer
		}
		out := []any{}
		for _, h := range hosts {
			if !registered[h.Val("alias").(string)] {
				out = append(out, h)
			}
		}
		httpx.JSON(w, r, 200, out)
		return nil
	})
}

// sshTargets is the set of getAllRemoteHosts()' sshTarget values.
func sshTargets(db *sql.DB) (map[string]bool, error) {
	rows, err := db.Query(`SELECT "ssh_target" FROM "remote_hosts"`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	set := map[string]bool{}
	for rows.Next() {
		var v any
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		switch x := v.(type) {
		case string:
			set[x] = true
		case []byte:
			return nil, errors.New("blob ssh_target")
		}
	}
	return set, rows.Err()
}

// lineRE is /^(\S+)\s*(?:=\s*|\s+)(.*)$/ for an ASCII line without CR
// (RE2's \S would take a \v; Perl-style leftmost-first keeps the greedy
// key Node's backtracking settles on, as in "Key=a=b").
var lineRE = lazyre.New(`^([^ \t\v\f]+)[ \t\v\f]*(?:=[ \t\v\f]*|[ \t\v\f]+)(.*)$`)

var wsRE = lazyre.New(`[ \t\v\f]+`)

// List is listSshConfigHosts() for the home directory home. ok=false for a
// config this port does not read exactly as Node (non-ASCII outside
// comments, a bare CR inside a line, an alias whose localeCompare order
// is not reproduced, a port past 15 digits).
func List(home string) ([]*jsonx.Object, bool) {
	p := &parser{home: home, visited: map[string]bool{}, byAlias: map[string]*jsonx.Object{}, ok: true}
	p.parse(filepath.Join(home, ".ssh", "config"))
	if !p.ok {
		return nil, false
	}
	for _, a := range p.order {
		if !collatable(a) {
			return nil, false
		}
	}
	sort.SliceStable(p.order, func(i, j int) bool { return localeLess(p.order[i], p.order[j]) })
	out := make([]*jsonx.Object, len(p.order))
	for i, a := range p.order {
		out[i] = p.byAlias[a]
	}
	return out, true
}

type parser struct {
	home    string
	visited map[string]bool
	byAlias map[string]*jsonx.Object
	order   []string
	ok      bool
}

func plainASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x7f || (c < 0x20 && c != '\t' && c != '\v' && c != '\f') {
			return false
		}
	}
	return true
}

func (p *parser) parse(file string) {
	if p.visited[file] || !p.ok {
		return
	}
	p.visited[file] = true
	data, err := os.ReadFile(file)
	if err != nil {
		return
	}
	var current []string
	for _, raw := range strings.Split(string(data), "\n") {
		line := jsonx.TrimJS(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !plainASCII(line) {
			p.ok = false
			return
		}
		m := lineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		key := strings.ToLower(m[1])
		value := jsonx.TrimJS(m[2])
		switch key {
		case "include":
			for _, tok := range splitWS(value) {
				if strings.ContainsAny(tok, "*?[]") {
					continue
				}
				if runtime.GOOS == "windows" && (strings.HasPrefix(tok, "/") || strings.HasPrefix(tok, `\`)) {
					p.ok = false // win32 path.isAbsolute differs from filepath.IsAbs
					return
				}
				expanded := tok
				if strings.HasPrefix(tok, "~") {
					expanded = filepath.Join(p.home, tok[1:])
				}
				resolved := expanded
				if !filepath.IsAbs(expanded) {
					resolved = filepath.Join(p.home, ".ssh", expanded)
				}
				p.parse(resolved)
				if !p.ok {
					return
				}
			}
			continue
		case "host":
			current = current[:0:0]
			for _, a := range splitWS(value) {
				if a != "" && !strings.ContainsAny(a, "*?!") {
					current = append(current, a)
				}
			}
			for _, a := range current {
				if p.byAlias[a] == nil {
					o := jsonx.NewObject()
					o.Set("alias", a)
					p.byAlias[a] = o
					p.order = append(p.order, a)
				}
			}
			continue
		case "match":
			current = nil
			continue
		}
		for _, a := range current {
			h := p.byAlias[a]
			switch key {
			case "hostname", "user":
				if !jsonx.Truthy(h.Val(key)) {
					h.Set(key, value)
				}
			case "port":
				if !jsonx.Truthy(h.Val("port")) {
					n, isNum, exact := parseInt(value)
					if !exact {
						p.ok = false
						return
					}
					if isNum {
						h.Set("port", n)
					}
				}
			}
		}
	}
}

// splitWS is value.split(/\s+/) for an ASCII string.
func splitWS(s string) []string {
	return wsRE.Split(s, -1)
}

// parseInt is parseInt(s, 10) for a trimmed ASCII string: isNum=false is
// NaN; exact=false when the digits run past what a float64 holds exactly.
func parseInt(s string) (n float64, isNum, exact bool) {
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, false, true
	}
	digits := strings.TrimLeft(s[:i], "0")
	if len(digits) > 15 {
		return 0, true, false
	}
	for _, c := range digits {
		n = n*10 + float64(c-'0')
	}
	if neg {
		n = -n
	}
	return n, true, true
}

// collatable: the characters whose ICU root collation localeLess
// reproduces.
func collatable(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

// primary is the character's ICU root primary weight: punctuation
// (_ < - < .), then digits, then letters (case-blind).
func primary(c byte) int {
	switch {
	case c == '_':
		return 1
	case c == '-':
		return 2
	case c == '.':
		return 3
	case c >= '0' && c <= '9':
		return 10 + int(c-'0')
	case c >= 'A' && c <= 'Z':
		return 30 + int(c-'A')
	}
	return 30 + int(c-'a')
}

// localeLess is a.localeCompare(b) < 0 for collatable strings: primary
// weights first, then case (lowercase first) left to right.
func localeLess(a, b string) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if pa, pb := primary(a[i]), primary(b[i]); pa != pb {
			return pa < pb
		}
	}
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	for i := 0; i < len(a); i++ {
		la, lb := a[i] >= 'a' && a[i] <= 'z', b[i] >= 'a' && b[i] <= 'z'
		if la != lb {
			return la
		}
	}
	return false
}
