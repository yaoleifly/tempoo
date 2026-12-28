package server

// G155: GET /api/lead/all while the Node child is idle, for a store in
// which nothing leads. The desktop asks it at launch for the sidebar's
// lead marks, and each ask woke Node, whose LeadService.all() then
// answered no leads: a lead shows only while it is active or has a thread
// not archived. Go answers that from leads.json as load() reads it, with
// the chats leads at rest had as threads (childThreads);
// a lead that would show is Node's (its threads' live states and the
// sweep that keeps them are Node's).

import (
	"net/http"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lead"
	"github.com/yetone/alma/server-go/internal/router"
)

func (s *Server) registerLeadAllIdle(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/lead/all", g22IdleGroup, false, s.leadAllIdle)
}

func (s *Server) leadAllIdle(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if !s.idleFor("LEADS") {
		return httpx.ErrDefer
	}
	kids, ok := noLeadShownIdle(s.leadsFile())
	if !ok {
		return httpx.ErrDefer
	}
	o := jsonx.NewRecord(2)
	o.Set("leads", []any{})
	o.Set("childThreads", kids)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// noLeadShownIdle: all() lists no lead from this store; kids is its
// childThreads. ok false where a lead would show or where Node reads the
// store otherwise (or throws).
func noLeadShownIdle(file string) (kids []any, ok bool) {
	st, ok := leadStoreIdle(file)
	if !ok {
		return nil, false
	}
	kids = []any{}
	seen := map[string]bool{}
	for i, l := range st.leads {
		if st.active[i] {
			return nil, false
		}
		children, _ := l.Val("children").([]any)
		for _, c := range children {
			co, _ := jsonx.AsObject(c)
			if !jsonx.Truthy(co.Val("archived")) {
				return nil, false
			}
			ref := co.Val("ref")
			p := lead.ParseRef(ref) // nil for one that is no string
			if p == nil || p.Kind != "alma" || p.ThreadID == "" || ref == l.Val("ref") || seen[p.ThreadID] {
				continue
			}
			seen[p.ThreadID] = true
			kids = append(kids, p.ThreadID)
		}
	}
	return kids, true
}

// leadStoreG155 is LeadService's store as load() leaves it.
type leadStoreG155 struct {
	keys     []string
	leads    []*jsonx.Object
	active   []bool // l.active, after load() turns version-1 herdr leads off
	handoffs []*jsonx.Object
	v1       bool // a version-1 store: load() turned its herdr leads off
	oddText  bool // invalid UTF-8 or a surrogate escape
}

// leadStoreIdle reads leads.json as load() does; ok false for a store
// Node reads otherwise or throws on (a lead or thread or handoff that is no
// object, children that are no array, an array of leads).
func leadStoreIdle(file string) (*leadStoreG155, bool) {
	st := &leadStoreG155{}
	raw, err := os.ReadFile(file)
	if err != nil {
		return st, os.IsNotExist(err) // no store: no leads
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		return st, true // load() warns and keeps none
	}
	// Strings Go may read otherwise than Node (lead/links compares and
	// copies them).
	st.oddText = !utf8.Valid(raw) || swarmSurrogateRE.Match(raw)
	root, _ := jsonx.AsObject(v)
	if root == nil {
		return st, true // no object, or an array (no .leads): none
	}
	leads, _ := jsonx.AsObject(root.Val("leads"))
	if leads == nil {
		if l, isArr := root.Val("leads").([]any); isArr && len(l) > 0 {
			return nil, false // Object.values of an array: Node's
		} else if !isArr {
			return st, true // no leads object: load() keeps none
		}
	}
	if hs, isArr := root.Val("handoffs").([]any); isArr {
		for _, h := range hs {
			ho, _ := jsonx.AsObject(h)
			if ho == nil {
				return nil, false
			}
			st.handoffs = append(st.handoffs, ho)
		}
	}
	if leads == nil {
		return st, true // [] : no leads
	}
	v1 := root.Val("version") != float64(2)
	st.v1 = v1
	for _, k := range leads.Keys() {
		l, _ := jsonx.AsObject(leads.Val(k))
		if l == nil {
			return nil, false // l.active threw (or an array: Node's)
		}
		ref, isStr := l.Val("ref").(string)
		if v1 && !isStr {
			return nil, false // l.ref.startsWith threw
		}
		children, isArr := l.Val("children").([]any)
		if !isArr {
			return nil, false
		}
		for _, c := range children {
			if co, _ := jsonx.AsObject(c); co == nil {
				return nil, false
			}
		}
		st.keys = append(st.keys, k)
		st.leads = append(st.leads, l)
		st.active = append(st.active, jsonx.Truthy(l.Val("active")) && !(v1 && strings.HasPrefix(ref, "herdr:")))
	}
	return st, true
}
