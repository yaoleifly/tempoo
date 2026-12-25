package refs

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// linkRow is a reference_links row as the graph and related reads use it.
type linkRow struct {
	from, to, toKind, source, createdAt string
	threadID, messageID, label          sql.NullString
}

func readLinkRows(ctx context.Context, db *sql.DB, q string, args ...any) ([]linkRow, error) {
	rows, err := db.QueryContext(ctx, `SELECT from_uri, to_uri, to_kind, source, created_at, thread_id, message_id, label FROM reference_links `+q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []linkRow
	for rows.Next() {
		var l linkRow
		if err := rows.Scan(&l.from, &l.to, &l.toKind, &l.source, &l.createdAt, &l.threadID, &l.messageID, &l.label); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// resolveCards is resolveReferences(uris): each distinct string once, in
// order, the unparseable ones dropped. Any card Go cannot make defers.
func (s *Service) resolveCards(ctx context.Context, uris []string) ([]*jsonx.Object, error) {
	if s.Resolve == nil {
		return nil, errDefer
	}
	seen := map[string]bool{}
	var out []*jsonx.Object
	for _, u := range uris {
		if seen[u] {
			continue
		}
		seen[u] = true
		c, found, err := s.Resolve(ctx, u, false)
		if err != nil {
			return nil, errDefer
		}
		if found {
			out = append(out, c)
		}
	}
	return out, nil
}

var plainDepth = lazyre.New(`^[0-9]{1,6}$`)

// GET /api/refs/graph: getReferenceGraph(uri, depth) — the backlinks
// (newest 100) and outlinks of the uri and, depth permitting, of what they
// reach, every node resolved to {uri, kind, title, exists}.
func (s *Service) graph(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	v, ok := query(r)
	if !ok {
		return errDefer
	}
	uri, _ := qstr(v, "uri")
	if uri == "" {
		httpx.Error(w, r, 400, "uri is required")
		return nil
	}
	if !s.linksIdle() {
		return errDefer
	}
	// Number(str(depth)) || 1; anything but plain digits is Node's.
	depth := 1
	if d, has := qstr(v, "depth"); has {
		if !plainDepth.MatchString(d) {
			return errDefer
		}
		if n, _ := strconv.Atoi(d); n > 0 {
			depth = n
		}
	}
	depth = max(1, min(depth, 3))
	root, _, ok := ParseURI(uri)
	if !ok {
		httpx.JSON(w, r, 200, obj("nodes", []any{}, "edges", []any{}))
		return nil
	}
	db := s.db("reference_links")
	if db == nil {
		return errDefer
	}
	var edges []linkRow
	uris := []string{root}
	have := map[string]bool{root: true}
	frontier := []string{root}
	for d := 0; d < depth; d++ {
		var next []string
		for _, u := range frontier {
			back, err := readLinkRows(r.Context(), db, `WHERE to_uri = ? ORDER BY created_at DESC LIMIT ?`, u, 100)
			if err != nil {
				return errDefer
			}
			for _, l := range back {
				edges = append(edges, l)
				if !have[l.from] {
					have[l.from] = true
					uris = append(uris, l.from)
					next = append(next, l.from)
				}
			}
			out, err := readLinkRows(r.Context(), db, `WHERE from_uri = ? ORDER BY id ASC`, u)
			if err != nil {
				return errDefer
			}
			for _, l := range out {
				edges = append(edges, l)
				if !have[l.to] {
					have[l.to] = true
					uris = append(uris, l.to)
					next = append(next, l.to)
				}
			}
			if len(uris) > 300 {
				break
			}
		}
		frontier = next
		if len(frontier) == 0 {
			break
		}
	}
	cards, err := s.resolveCards(r.Context(), uris)
	if err != nil {
		return err
	}
	nodes := make([]any, len(cards))
	for i, c := range cards {
		nodes[i] = obj("uri", c.Val("uri"), "kind", c.Val("kind"), "title", c.Val("title"), "exists", c.Val("exists"))
	}
	seen := map[string]bool{}
	list := []any{}
	for _, l := range edges {
		k := l.from + "→" + l.to
		if seen[k] {
			continue
		}
		seen[k] = true
		list = append(list, obj("from", l.from, "to", l.to, "threadId", l.threadID.String, "messageId", l.messageID.String, "createdAt", l.createdAt))
	}
	httpx.JSON(w, r, 200, obj("nodes", nodes, "edges", list))
	return nil
}

// GET /api/refs/related: getRelated(uri) — the manual and body edges in
// either direction, newest first, each other end once per source.
func (s *Service) related(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	v, ok := query(r)
	if !ok {
		return errDefer
	}
	uri, _ := qstr(v, "uri")
	if uri == "" {
		httpx.Error(w, r, 400, "uri is required")
		return nil
	}
	if !s.linksIdle() {
		return errDefer
	}
	db := s.db("reference_links")
	if db == nil {
		return errDefer
	}
	c := canonical(uri)
	rows, err := readLinkRows(r.Context(), db, `WHERE (from_uri = ? OR to_uri = ?) AND source IN ('manual', 'body') ORDER BY created_at DESC`, c, c)
	if err != nil {
		return errDefer
	}
	other := func(l linkRow) string {
		if l.from == c {
			return l.to
		}
		return l.from
	}
	var others []string
	for _, l := range rows {
		others = append(others, other(l))
	}
	cards, err := s.resolveCards(r.Context(), others)
	if err != nil {
		return err
	}
	byURI := map[string]*jsonx.Object{}
	for _, card := range cards {
		if u, ok := card.Val("uri").(string); ok {
			byURI[u] = card
		}
	}
	seen := map[string]bool{}
	out := []any{}
	for _, l := range rows {
		o := other(l)
		key := o + "|" + l.source
		if seen[key] {
			continue
		}
		seen[key] = true
		kind, title, exists := any("file"), any(o), any(false)
		if l.from == c {
			kind = l.toKind
		}
		if card := byURI[o]; card != nil {
			kind, title, exists = card.Val("kind"), card.Val("title"), card.Val("exists")
		}
		source, dir := "body", "in"
		if l.source == "manual" {
			source = "manual"
		}
		if l.from == c {
			dir = "out"
		}
		var label any
		if l.label.Valid {
			label = l.label.String
		}
		out = append(out, obj("uri", o, "kind", kind, "title", title, "exists", exists, "source", source, "direction", dir, "label", label))
	}
	httpx.JSON(w, r, 200, obj("uri", uri, "related", out))
	return nil
}
