package server

// G154: GET /api/herdr/swarm for a chat in a swarm, while the Node child is
// idle. G152 answered the chats in no swarm; a member's chat still polls
// every two seconds once its swarm has finished, and each poll woke Node to
// draw the same panel. That is snapshot(q) from the swarm's files
// (swarm.json, board.jsonl, plan.json) and herdr's snapshot, which Go
// holds. A swarm still at work is Node's (activeSwarm defers), so there is
// no live state to miss: states() falls back to joinedAt as G151's list
// does.

import (
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// swarmSnapshotPosts is swarm.ts SNAPSHOT_POSTS.
const swarmSnapshotPosts = 600

// swarmOfQueryIdle is snapshot()'s lookup: the swarm, nil for none, ok
// false where this port is unsure.
func swarmOfQueryIdle(swarms []*jsonx.Object, q url.Values) (*jsonx.Object, bool) {
	if vs := q["id"]; len(vs) == 1 && vs[0] != "" {
		var found *jsonx.Object
		for _, sw := range swarms {
			if sw.Val("id") == vs[0] {
				found = sw // swarmsIdleLoad keeps one per id
			}
		}
		return found, true
	}
	vs := q["pane"]
	if len(vs) != 1 || vs[0] == "" {
		return nil, true
	}
	// memberOf(pane): the swarm created last of those it works in.
	var best *jsonx.Object
	bestAt := ""
	for _, sw := range swarms {
		members, _ := jsonx.AsObject(sw.Val("members"))
		for _, k := range members.Keys() {
			m, _ := jsonx.AsObject(members.Val(k))
			if m == nil {
				return nil, false // m.paneId threw
			}
			if m.Val("paneId") != vs[0] || jsonx.Truthy(m.Val("killed")) {
				continue
			}
			at, isStr := sw.Val("createdAt").(string)
			if !isStr || !isoMillisG151.MatchString(at) {
				return nil, false // > of other values: Node's
			}
			if best == nil || at > bestAt {
				best, bestAt = sw, at
			}
		}
	}
	return best, true
}

// swarmMemberNameOK: a member kept under its own name, one states() keys
// by and s.members[k] finds again (no index-like or __proto__ name).
func swarmMemberNameOK(k string, m *jsonx.Object) bool {
	name, isStr := m.Val("name").(string)
	if !isStr || name != k || name == "" {
		return false
	}
	c := name[0]
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// swarmPost is one board.jsonl line as snapshot() reads it.
type swarmPost struct {
	o     *jsonx.Object
	seq   float64
	agent string
	text  string
	to    []string
}

type swarmPostsEntry struct {
	size  int64
	mtime time.Time
	posts []swarmPost
	ok    bool
}

// swarmPostsCache keeps each board.jsonl's posts until the file changes:
// a member's chat asks every two seconds.
var swarmPostsCache = struct {
	sync.Mutex
	m map[string]swarmPostsEntry
}{m: map[string]swarmPostsEntry{}}

// swarmPostsIdle is load()'s posts for a swarm dir; ok false for a post
// this port does not read as Node would.
func swarmPostsIdle(file string) ([]swarmPost, bool) {
	st, err := os.Stat(file)
	if err != nil {
		return nil, true // no posts yet
	}
	swarmPostsCache.Lock()
	e, hit := swarmPostsCache.m[file]
	swarmPostsCache.Unlock()
	if hit && e.size == st.Size() && e.mtime.Equal(st.ModTime()) {
		return e.posts, e.ok
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, true
	}
	posts, ok := parseSwarmPostsIdle(raw)
	swarmPostsCache.Lock()
	if len(swarmPostsCache.m) > 64 {
		swarmPostsCache.m = map[string]swarmPostsEntry{}
	}
	swarmPostsCache.m[file] = swarmPostsEntry{st.Size(), st.ModTime(), posts, ok}
	swarmPostsCache.Unlock()
	return posts, ok
}

func parseSwarmPostsIdle(raw []byte) ([]swarmPost, bool) {
	var posts []swarmPost
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if !utf8.Valid(line) || swarmSurrogateRE.Match(line) {
			return nil, false // a lone half JSON.parse keeps and Go can't
		}
		if jsonx.TrimJS(string(line)) == "" {
			continue
		}
		v, err := jsonx.Parse(line)
		if err != nil {
			continue // a torn last line
		}
		o, _ := jsonx.AsObject(v)
		if o == nil {
			return nil, false
		}
		p := swarmPost{o: o}
		var isNum, isStr1, isStr2 bool
		p.seq, isNum = o.Val("seq").(float64)
		p.agent, isStr1 = o.Val("agent").(string)
		p.text, isStr2 = o.Val("text").(string)
		to, isArr := o.Val("to").([]any)
		if !isNum || !isStr1 || !isStr2 || !isArr {
			return nil, false
		}
		for _, t := range to {
			s, isStr := t.(string)
			if !isStr {
				return nil, false
			}
			p.to = append(p.to, s)
		}
		posts = append(posts, p)
	}
	return posts, true
}

// swarmSurrogateRE finds an escaped UTF-16 surrogate in a JSON line.
var swarmSurrogateRE = lazyre.New(`\\u[dD][89a-fA-F]`)

// swarmRefsRE is core.ts parseRefs()'s pattern; RE2 reads it as JS does.
var swarmRefsRE = lazyre.New(`(^|[^A-Za-z0-9_&#])#(\d{1,6})\b`)

// swarmRefsIdle is parseRefs(text).
func swarmRefsIdle(text string) []any {
	out := []any{}
	seen := map[float64]bool{}
	for _, m := range swarmRefsRE.FindAllStringSubmatch(text, -1) {
		n, _ := strconv.ParseFloat(m[2], 64)
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// swarmBriefText is text.replace(/^@\S+\s*/, ""): the brief without
// the name it was sent to.
func swarmBriefText(text string) string {
	if !strings.HasPrefix(text, "@") {
		return text
	}
	i := 1
	for i < len(text) {
		r, n := utf8.DecodeRuneInString(text[i:])
		if jsonx.IsJSSpace(r) {
			break
		}
		i += n
	}
	if i == 1 {
		return text // \S+ needs one
	}
	for i < len(text) {
		r, n := utf8.DecodeRuneInString(text[i:])
		if !jsonx.IsJSSpace(r) {
			break
		}
		i += n
	}
	return text[i:]
}

// swarmActivityIdle is the pane's turn_title or terminal_title_stripped
// cut to 200 UTF-16 units, null when empty; ok false for what .slice can't take or a cut
// through a surrogate pair.
func swarmActivityIdle(pane *jsonx.Object) (any, bool) {
	if pane == nil {
		return nil, true
	}
	v := pane.Val("turn_title")
	if !jsonx.Truthy(v) {
		v = pane.Val("terminal_title_stripped")
	}
	if !jsonx.Truthy(v) {
		return nil, true
	}
	s, isStr := v.(string)
	if !isStr {
		return nil, false
	}
	u := utf16.Encode([]rune(s))
	if len(u) <= 200 {
		return s, true
	}
	if utf16.IsSurrogate(rune(u[199])) && u[199] < 0xdc00 {
		return nil, false
	}
	return string(utf16.Decode(u[:200])), true
}

// swarmSnapshotIdle is snapshot(q) for swarm sw, read from folder dir; ok
// false where Node is to answer.
func swarmSnapshotIdle(dir string, sw *jsonx.Object, q url.Values, panes map[string]*jsonx.Object, now float64) (*jsonx.Object, bool) {
	membersObj, _ := jsonx.AsObject(sw.Val("members"))
	if membersObj == nil {
		return nil, false
	}
	var members []*jsonx.Object
	for _, k := range membersObj.Keys() {
		m, _ := jsonx.AsObject(membersObj.Val(k))
		if m == nil || !swarmMemberNameOK(k, m) {
			return nil, false
		}
		members = append(members, m)
	}
	// s.channels ??= [{ name: MAIN }]; s.monitor ??= { alerts: 0 }.
	channels := sw.Val("channels")
	if channels == nil {
		main := jsonx.NewRecord(1)
		main.Set("name", "main")
		channels = []any{main}
	}
	chans, isArr := channels.([]any)
	if !isArr {
		return nil, false
	}
	open := map[string]bool{}
	for _, c := range chans {
		co, _ := jsonx.AsObject(c)
		if co == nil {
			return nil, false
		}
		if name, isStr := co.Val("name").(string); isStr && !jsonx.Truthy(co.Val("archived")) {
			open[name] = true
		}
	}
	var stalls any = float64(0)
	hasStalls := true
	if mon := sw.Val("monitor"); mon != nil {
		mo, _ := jsonx.AsObject(mon)
		if mo == nil {
			return nil, false
		}
		stalls, hasStalls = mo.Get("alerts")
	}
	posts, ok := swarmPostsIdle(filepath.Join(dir, "board.jsonl"))
	if !ok {
		return nil, false
	}
	states := make([]string, len(members))
	for i, m := range members {
		st, ok := swarmMemberStateIdle(m, panes, now)
		if !ok {
			return nil, false
		}
		states[i] = st
	}
	paneOf := func(m *jsonx.Object) *jsonx.Object {
		if pid, isStr := m.Val("paneId").(string); isStr && pid != "" && panes != nil {
			return panes[pid]
		}
		return nil
	}
	// The etag: updatedAt, the last post's seq, each member's state and
	// turn title.
	var etag strings.Builder
	updated, isStr := sw.Val("updatedAt").(string)
	if !isStr {
		return nil, false
	}
	etag.WriteString(updated + "|")
	if len(posts) > 0 {
		etag.WriteString(jsonx.MarshalString(posts[len(posts)-1].seq))
	} else {
		etag.WriteString("0")
	}
	etag.WriteString("|")
	for i, m := range members {
		if i > 0 {
			etag.WriteString(",")
		}
		// panes?.get(paneId)?.turn_title ?? '' (a Map of string keys).
		title := ""
		if pid, isStr := m.Val("paneId").(string); panes != nil && isStr {
			if p := panes[pid]; p != nil {
				switch t := p.Val("turn_title").(type) {
				case nil:
				case string:
					title = t
				default:
					return nil, false
				}
			}
		}
		etag.WriteString(m.Val("name").(string) + ":" + states[i] + ":" + title)
	}
	tag := etag.String()
	if vs := q["etag"]; len(vs) == 1 && vs[0] == tag {
		o := jsonx.NewRecord(2)
		o.Set("unchanged", true)
		o.Set("etag", tag)
		return o, true
	}
	var me any
	if vs := q["pane"]; len(vs) == 1 {
		for _, m := range members {
			if m.Val("paneId") == vs[0] {
				me = m.Val("name")
				break
			}
		}
	}
	memberViews := make([]any, 0, len(members))
	for i, m := range members {
		name := m.Val("name").(string)
		pane := paneOf(m)
		var mine []swarmPost
		for _, p := range posts {
			if p.agent == name {
				mine = append(mine, p)
			}
		}
		unread := 0
		switch last := m.Val("lastReadSeq").(type) {
		case nil:
			if _, has := m.Get("lastReadSeq"); has {
				return nil, false // > null: Node's
			}
		case float64:
			for _, p := range posts {
				if p.seq > last && p.agent != name && containsString(p.to, name) {
					unread++
				}
			}
		default:
			return nil, false
		}
		var brief any
		if b := m.Val("brief"); jsonx.Truthy(b) {
			for _, p := range posts {
				if any(p.seq) == b {
					brief = swarmBriefText(p.text)
					break
				}
			}
		}
		mchans, isArr := m.Val("channels").([]any)
		if !isArr {
			return nil, false
		}
		live := []any{}
		for _, c := range mchans {
			name, isStr := c.(string)
			if !isStr {
				return nil, false
			}
			if name == "main" || open[name] {
				live = append(live, name)
			}
		}
		activity, ok := swarmActivityIdle(pane)
		if !ok {
			return nil, false
		}
		v := jsonx.NewRecord(18)
		v.Set("name", name)
		setDefined(v, "role", m)
		setDefinedAs(v, "pane", m, "paneId")
		var tab any
		if pane != nil {
			tab = pane.Val("tab_id")
		}
		v.Set("tab", tab)
		setDefined(v, "agent", m)
		v.Set("model", m.Val("model"))
		v.Set("parent", m.Val("parent"))
		v.Set("group", m.Val("group"))
		v.Set("state", states[i])
		v.Set("done", jsonx.Truthy(m.Val("done")))
		v.Set("posts", float64(len(mine)))
		var lastAt any
		if len(mine) > 0 {
			lastAt = mine[len(mine)-1].o.Val("time")
		}
		v.Set("lastPostAt", lastAt)
		v.Set("activity", activity)
		v.Set("unread", float64(unread))
		v.Set("brief", brief)
		v.Set("channels", live)
		v.Set("workdir", m.Val("workdir"))
		setDefined(v, "joinedAt", m)
		memberViews = append(memberViews, v)
	}
	// The counts are G151's list's.
	view, ok := swarmIdleView(sw, panes, now)
	if !ok {
		return nil, false
	}
	so := jsonx.NewRecord(8)
	so.Set("id", sw.Val("id"))
	setDefined(so, "title", sw)
	setDefined(so, "createdAt", sw)
	so.Set("updatedAt", updated)
	setDefined(so, "workspaceId", sw)
	so.Set("done", sw.Val("done"))
	so.Set("counts", view.Val("counts"))
	if hasStalls {
		so.Set("stalls", stalls)
	}
	tail := posts
	if len(tail) > swarmSnapshotPosts {
		tail = tail[len(tail)-swarmSnapshotPosts:]
	}
	postViews := make([]any, 0, len(tail))
	for _, p := range tail {
		v := p.o.Clone()
		v.Set("refs", swarmRefsIdle(p.text))
		postViews = append(postViews, v)
	}
	// edges(posts): who wrote to whom, in first-seen order.
	type edge struct {
		from, to    string
		count, last float64
	}
	var order []string
	byKey := map[string]*edge{}
	for _, p := range posts {
		for _, to := range p.to {
			k := p.agent + "\x00" + to
			e := byKey[k]
			if e == nil {
				e = &edge{from: p.agent, to: to}
				byKey[k] = e
				order = append(order, k)
			}
			e.count++
			e.last = p.seq
		}
	}
	edgeViews := make([]any, 0, len(order))
	for _, k := range order {
		e := byKey[k]
		v := jsonx.NewRecord(4)
		v.Set("from", e.from)
		v.Set("to", e.to)
		v.Set("count", e.count)
		v.Set("last", e.last)
		edgeViews = append(edgeViews, v)
	}
	var plan any
	if raw, err := os.ReadFile(filepath.Join(dir, "plan.json")); err == nil {
		if v, err := jsonx.Parse(raw); err == nil {
			plan = v
		}
	}
	o := jsonx.NewRecord(9)
	o.Set("etag", tag)
	o.Set("me", me)
	o.Set("swarm", so)
	o.Set("members", memberViews)
	o.Set("posts", postViews)
	o.Set("total", float64(len(posts)))
	o.Set("edges", edgeViews)
	o.Set("channels", channels)
	o.Set("plan", plan)
	return o, true
}

// setDefined sets k from src's k unless it is undefined there, as
// JSON.stringify leaves an undefined value out.
func setDefined(dst *jsonx.Object, k string, src *jsonx.Object) {
	setDefinedAs(dst, k, src, k)
}

func setDefinedAs(dst *jsonx.Object, k string, src *jsonx.Object, from string) {
	if v, has := src.Get(from); has {
		dst.Set(k, v)
	}
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
