package server

// G156: GET /api/lead/links while the Node child is idle, for a chat no
// lead touches (or a lead from a pane here, with no children). The desktop polls it every second for the conversation on
// screen (the lead bar), and once Node was awake that poll was most of its
// requests; asleep, the first poll would wake it. For a ref that is no
// lead, led by no lead and in no handoff, links(q) is the same small body
// with its etag: Go answers that from leads.json. Anything else (a lead's
// titles and threads' live states, a handoff's computers) is Node's.

import (
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

func (s *Server) registerLeadLinksIdle(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/lead/links", g22IdleGroup, false, s.leadLinksIdle)
}

func (s *Server) leadLinksIdle(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if !s.idleFor("LEADS") {
		return httpx.ErrDefer
	}
	q, ok := simpleQueryG152(r.URL.RawQuery)
	if !ok {
		return httpx.ErrDefer
	}
	st, ok := leadStoreIdle(s.leadsFile())
	if !ok || st.oddText {
		return httpx.ErrDefer
	}
	o, ok := leadLinksUnledIdle(st, q["ref"], q["etag"])
	if !ok {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// leadLinksUnledIdle is links(q) for a ref no lead touches, or for a
// lead of a pane on this computer with no children; ok false for any
// other, or a ref this.ref() refuses (its 400 is Node's).
func leadLinksUnledIdle(st *leadStoreG155, refQ, etagQ []string) (*jsonx.Object, bool) {
	if len(refQ) != 1 || parseLeadRefIdle(refQ[0]) == "" {
		return nil, false
	}
	ref := jsonx.TrimJS(refQ[0])
	var lead any // null, or info(l)
	for i, k := range st.keys {
		children, _ := st.leads[i].Val("children").([]any)
		if k == ref {
			info, ok := leadInfoIdle(st, i)
			if !ok || len(children) > 0 {
				return nil, false // children have live states: Node's
			}
			lead = info
		}
		for _, c := range children {
			co := c.(*jsonx.Object)
			if co.Val("ref") == ref && !jsonx.Truthy(co.Val("archived")) {
				return nil, false // led
			}
		}
	}
	for _, h := range st.handoffs {
		if h.Val("to") == ref || h.Val("from") == ref {
			return nil, false
		}
	}
	body := jsonx.NewRecord(6)
	body.Set("ref", ref)
	body.Set("lead", lead)
	body.Set("children", []any{})
	body.Set("ledBy", nil)
	body.Set("handoffFrom", nil)
	body.Set("handoffTo", []any{})
	sum := sha1.Sum([]byte(jsonx.MarshalString(body)))
	etag := hex.EncodeToString(sum[:])[:16]
	if len(etagQ) == 1 && etagQ[0] == etag {
		o := jsonx.NewRecord(1)
		o.Set("unchanged", true)
		return o, true
	}
	o := jsonx.NewRecord(7)
	o.Set("etag", etag)
	for _, k := range body.Keys() {
		o.Set(k, body.Val(k))
	}
	return o, true
}

// leadInfoIdle is info(l) for the store's i-th lead when it leads from a
// herdr pane on this computer: its title is its own (an Alma chat's
// follows the chat) and its open needs no computer label.
func leadInfoIdle(st *leadStoreG155, i int) (*jsonx.Object, bool) {
	l := st.leads[i]
	ref, _ := l.Val("ref").(string)
	if ref != st.keys[i] {
		return nil, false
	}
	kind, pane, computer := parseLeadRefParts(ref)
	if kind != "herdr" || computer != "" {
		return nil, false
	}
	o := jsonx.NewRecord(6)
	o.Set("ref", ref)
	setDefined(o, "title", l)
	setDefined(o, "goal", l)
	if st.v1 {
		o.Set("active", false) // load() turned it off
	} else {
		setDefined(o, "active", l)
	}
	setDefined(o, "createdAt", l)
	open := jsonx.NewRecord(1)
	open.Set("pane", pane)
	o.Set("open", open)
	return o, true
}

// leadHostIDRE is core.ts HOST_ID.
var leadHostIDRE = lazyre.New(`^[a-f0-9]{16}$`)

// parseLeadRefIdle is core.ts parseRef: the kind ("alma", "herdr") of a
// ref it takes, "" for one it refuses.
func parseLeadRefIdle(v string) string {
	kind, _, _ := parseLeadRefParts(v)
	return kind
}

// parseLeadRefParts is core.ts parseRef: the kind, a herdr ref's pane
// and computer id ("" for this computer).
func parseLeadRefParts(v string) (kind, pane, computer string) {
	r := jsonx.TrimJS(v)
	hasSpace := func(s string) bool {
		for _, c := range s {
			if jsonx.IsJSSpace(c) {
				return true
			}
		}
		return false
	}
	switch {
	case len(r) > 5 && r[:5] == "alma:":
		id := r[5:]
		if len(id) >= 9 && id[:9] == "//thread/" {
			id = id[9:]
		}
		if id != "" && !hasSpace(id) {
			return "alma", "", ""
		}
	case len(r) > 6 && r[:6] == "herdr:":
		rest := r[6:]
		// herdr:<computerId>/<pane> for a host id, else herdr:<pane>.
		if slash := strings.IndexByte(rest, '/'); slash > 0 && leadHostIDRE.MatchString(rest[:slash]) {
			computer, rest = rest[:slash], rest[slash+1:]
		}
		if rest != "" && !hasSpace(rest) {
			return "herdr", rest, computer
		}
	}
	return "", "", ""
}
