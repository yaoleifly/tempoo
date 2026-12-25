package activity

import (
	"database/sql"
	"encoding/json"
	"math"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// undef is a column the row does not have (row.x is undefined in Node):
// a key set to it is left out of the object, as JSON.stringify does.
type undefT struct{}

var undef any = undefT{}

// row is one better-sqlite3 row of SELECT *: column name to the value
// Node sees (nil, float64, string; a BLOB stays []byte).
type row map[string]any

// get is row.name; undef when the table has no such column.
func (r row) get(name string) any {
	v, ok := r[name]
	if !ok {
		return undef
	}
	return v
}

// queryRows runs q and maps each row the way better-sqlite3 does. An
// integer beyond 2^53, a non-finite REAL or an error defers.
func queryRows(db *sql.DB, q string, args ...any) ([]row, error) {
	rs, err := db.Query(q, args...)
	if err != nil {
		return nil, httpx.ErrDefer
	}
	defer rs.Close()
	cols, err := rs.Columns()
	if err != nil {
		return nil, httpx.ErrDefer
	}
	var out []row
	for rs.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rs.Scan(ptrs...); err != nil {
			return nil, httpx.ErrDefer
		}
		m := make(row, len(cols))
		for i, c := range cols {
			v, err := fromDriver(vals[i])
			if err != nil {
				return nil, err
			}
			if _, dup := m[c]; !dup { // better-sqlite3 keeps the first of a duplicate name
				m[c] = v
			}
		}
		out = append(out, m)
	}
	if rs.Err() != nil {
		return nil, httpx.ErrDefer
	}
	return out, nil
}

func fromDriver(v any) (any, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case int64:
		if x > 1<<53 || x < -(1<<53) {
			return nil, httpx.ErrDefer
		}
		return float64(x), nil
	case float64:
		if math.IsInf(x, 0) || math.IsNaN(x) {
			return nil, httpx.ErrDefer
		}
		return x, nil
	case string:
		return jsonx.DecodeUTF8([]byte(x)), nil
	case []byte:
		b := make([]byte, len(x))
		copy(b, x)
		return b, nil
	case bool:
		if x {
			return 1.0, nil
		}
		return 0.0, nil
	}
	return nil, httpx.ErrDefer
}

// plain is a column value passed straight to res.json: a BLOB (a Buffer)
// defers.
func plain(v any) (any, error) {
	if _, ok := v.([]byte); ok {
		return nil, httpx.ErrDefer
	}
	return v, nil
}

// orDefault is `v ?? d` for a column passed to res.json.
func orDefault(v any, d any) (any, error) {
	if v == nil || v == undef {
		return d, nil
	}
	return plain(v)
}

// truthy is `!!v` for a column value.
func truthy(v any) bool {
	switch x := v.(type) {
	case undefT:
		return false
	case []byte:
		return true
	default:
		return jsonx.Truthy(x)
	}
}

var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// safeJSONParse is the store's safeJsonParse(s, fallback).
func safeJSONParse(v any, fallback func() any) (any, error) {
	if !truthy(v) {
		return fallback(), nil
	}
	s, ok := v.(string)
	if !ok { // JSON.parse(String(v)) of a number or Buffer
		return nil, httpx.ErrDefer
	}
	if loneSurrogate.MatchString(s) {
		return nil, httpx.ErrDefer
	}
	parsed, err := jsonx.Parse([]byte(s))
	if err != nil {
		if json.Valid([]byte(s)) { // JSON.parse would take it (e.g. 1e400)
			return nil, httpx.ErrDefer
		}
		return fallback(), nil
	}
	return parsed, nil
}

func emptyArr() any { return []any{} }
func emptyObj() any { return jsonx.NewObject() }

// set is o[k] = v, leaving out undefined.
func set(o *jsonx.Object, k string, v any) {
	if v == undef {
		return
	}
	o.Set(k, v)
}

// mapper builds one object key by key, keeping the first error.
type mapper struct {
	o   *jsonx.Object
	err error
}

func newMapper() *mapper { return &mapper{o: jsonx.NewObject()} }

func (m *mapper) put(k string, v any, err error) {
	if m.err != nil {
		return
	}
	if err != nil {
		m.err = err
		return
	}
	set(m.o, k, v)
}

func (m *mapper) raw(k string, v any) { pv, err := plain(v); m.put(k, pv, err) }

func (m *mapper) def(k string, v, d any) { pv, err := orDefault(v, d); m.put(k, pv, err) }

func (m *mapper) bool(k string, v any) { m.put(k, truthy(v), nil) }

func (m *mapper) json(k string, v any, fb func() any) {
	pv, err := safeJSONParse(v, fb)
	m.put(k, pv, err)
}

func (m *mapper) done() (*jsonx.Object, error) { return m.o, m.err }

// toSession is rowToSession.
func toSession(r row) (*jsonx.Object, error) {
	m := newMapper()
	m.raw("id", r.get("id"))
	m.raw("startedAt", r.get("started_at"))
	m.def("endedAt", r.get("ended_at"), nil)
	m.def("durationMs", r.get("duration_ms"), nil)
	m.def("triggerKind", r.get("trigger_kind"), "idle")
	m.json("appNames", r.get("app_names"), emptyArr)
	m.def("eventCount", r.get("event_count"), 0.0)
	m.def("snapshotCount", r.get("snapshot_count"), 0.0)
	m.def("totalBytes", r.get("total_bytes"), 0.0)
	m.def("analysisStatus", r.get("analysis_status"), "pending")
	m.def("analysisTitle", r.get("analysis_title"), nil)
	m.def("analysisDescription", r.get("analysis_description"), nil)
	m.def("analysisModel", r.get("analysis_model"), nil)
	m.def("analysisError", r.get("analysis_error"), nil)
	m.def("analyzedAt", r.get("analyzed_at"), nil)
	m.bool("worthMemory", r.get("worth_memory"))
	m.bool("worthKnowledge", r.get("worth_knowledge"))
	m.bool("isMeeting", r.get("is_meeting"))
	m.def("storageTier", r.get("storage_tier"), "hot")
	m.json("entities", r.get("entities"), emptyObj)
	m.json("topics", r.get("topics"), emptyArr)
	m.def("project", r.get("project"), nil)
	m.json("highlights", r.get("highlights"), emptyArr)
	m.raw("createdAt", r.get("created_at"))
	m.raw("updatedAt", r.get("updated_at"))
	return m.done()
}

// toSnapshot is rowToSnapshot.
func toSnapshot(r row) (*jsonx.Object, error) {
	m := newMapper()
	m.raw("id", r.get("id"))
	m.raw("sessionId", r.get("session_id"))
	m.raw("timestamp", r.get("timestamp"))
	m.raw("filePath", r.get("file_path"))
	m.def("width", r.get("width"), 0.0)
	m.def("height", r.get("height"), 0.0)
	m.def("sizeBytes", r.get("size_bytes"), 0.0)
	m.def("trigger", r.get("trigger"), "heartbeat")
	m.def("appName", r.get("app_name"), nil)
	m.def("windowTitle", r.get("window_title"), nil)
	m.def("hashHex", r.get("hash_hex"), nil)
	if h := r.get("histogram"); truthy(h) {
		m.json("histogram", h, emptyArr)
	} else {
		m.put("histogram", nil, nil)
	}
	m.def("diffPct", r.get("diff_pct"), nil)
	m.def("storageTier", r.get("storage_tier"), "hot")
	m.raw("createdAt", r.get("created_at"))
	return m.done()
}

// toEvent is rowToEvent.
func toEvent(r row) (*jsonx.Object, error) {
	m := newMapper()
	m.raw("id", r.get("id"))
	m.raw("sessionId", r.get("session_id"))
	m.raw("timestamp", r.get("timestamp"))
	m.def("kind", r.get("kind"), "system")
	m.def("appName", r.get("app_name"), nil)
	m.json("data", r.get("data"), emptyObj)
	m.raw("createdAt", r.get("created_at"))
	return m.done()
}

// toSummary is rowToSummary.
func toSummary(r row) (*jsonx.Object, error) {
	m := newMapper()
	m.raw("id", r.get("id"))
	m.def("kind", r.get("kind"), "daily")
	m.raw("dateKey", r.get("date_key"))
	m.def("summary", r.get("summary"), nil)
	m.json("stats", r.get("stats"), emptyObj)
	m.def("model", r.get("model"), nil)
	m.bool("isPartial", r.get("is_partial"))
	m.raw("createdAt", r.get("created_at"))
	m.raw("updatedAt", r.get("updated_at"))
	return m.done()
}

// ocrFrame is what the routes read of rowToOcrFrame: the raw fields and
// whether embedding !== null.
type ocrFrame struct {
	r            row
	text         any
	hasEmbedding bool
}

// toOCR is rowToOcrFrame up to what the routes read. A truthy embedding
// goes through bufferToFloat32, which throws (or reads a non-Buffer
// oddly) for anything but a BLOB whose length is a multiple of 4: those
// defer.
func toOCR(r row) (ocrFrame, error) {
	f := ocrFrame{r: r}
	text, err := orDefault(r.get("text"), "")
	if err != nil {
		return f, err
	}
	f.text = text
	switch e := r.get("embedding").(type) {
	case nil, undefT:
	case []byte:
		if len(e)%4 != 0 {
			return f, httpx.ErrDefer
		}
		f.hasEmbedding = true
	default:
		if truthy(e) {
			return f, httpx.ErrDefer
		}
		// '' or 0: falsy, so embedding is null.
	}
	return f, nil
}
