// Package dbrow reads and writes rows the way Node's Drizzle tables do, for
// the CRUD groups that share a table with Node: a row becomes a JSON object
// keyed by the Drizzle property names in table-column order, and a request
// body becomes the SET list of db.update(table).set({...body}).
//
// Only the inputs whose Drizzle/better-sqlite3 behavior is reproduced here
// are accepted; anything else (a boolean or object for a text column, a
// non-integer for an integer column, a BLOB in a row, ...) returns
// httpx.ErrDefer so Node answers it.
package dbrow

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Kind is a Drizzle column mode.
type Kind int

const (
	Text Kind = iota // text()
	Int              // integer() (number mode)
	JSON             // text({mode: 'json'})
	Bool             // integer({mode: 'boolean'}): Number(v) === 1 / v ? 1 : 0
)

// Col is one Drizzle column.
type Col struct {
	Key     string // the Drizzle property name (JSON key)
	Name    string // the SQL column name
	Kind    Kind
	NotNull bool
}

// Table is a Drizzle table, columns in declaration order.
type Table struct {
	Name string
	Cols []Col
}

// Columns is the select list Drizzle sends: "a", "b", ...
func (t *Table) Columns() string {
	var b strings.Builder
	b.Grow(len(t.Cols) * 14)
	for i, c := range t.Cols {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(`"` + c.Name + `"`)
	}
	return b.String()
}

// Has reports whether key is one of the table's properties.
func (t *Table) Has(key string) bool {
	for _, c := range t.Cols {
		if c.Key == key {
			return true
		}
	}
	return false
}

type scanner interface{ Scan(dest ...any) error }

// Scan reads one row selected with Columns() into a JSON object.
func (t *Table) Scan(s scanner) (*jsonx.Object, error) { return t.scan(s, false) }

// ScanRaw is Scan with each canonical JSON column left as a jsonx.Raw: for
// a row that is written out, not looked into (jsonx.RawField reads a key).
func (t *Table) ScanRaw(s scanner) (*jsonx.Object, error) { return t.scan(s, true) }

func (t *Table) scan(s scanner, raw bool) (*jsonx.Object, error) {
	vals := make([]any, len(t.Cols))
	ptrs := make([]any, len(t.Cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	return t.scanInto(s, raw, vals, ptrs)
}

// RowScanner is ScanRaw (or Scan) for row after row, with one set of
// scan buffers, as All's loop keeps.
type RowScanner struct {
	t          *Table
	raw        bool
	vals, ptrs []any
}

// Scanner is a RowScanner of t's rows; raw is ScanRaw's.
func (t *Table) Scanner(raw bool) *RowScanner {
	r := &RowScanner{t: t, raw: raw, vals: make([]any, len(t.Cols)), ptrs: make([]any, len(t.Cols))}
	for i := range r.vals {
		r.ptrs[i] = &r.vals[i]
	}
	return r
}

// Scan reads one row.
func (r *RowScanner) Scan(s scanner) (*jsonx.Object, error) {
	clear(r.vals)
	return r.t.scanInto(s, r.raw, r.vals, r.ptrs)
}

func (t *Table) scanInto(s scanner, raw bool, vals, ptrs []any) (*jsonx.Object, error) {
	if err := s.Scan(ptrs...); err != nil {
		return nil, err
	}
	o := jsonx.NewRecord(len(t.Cols))
	for i, c := range t.Cols {
		v, err := fromDriver(c, vals[i], raw)
		if err != nil {
			return nil, err
		}
		o.Append(c.Key, v)
	}
	return o, nil
}

func fromDriver(c Col, v any, raw bool) (any, error) {
	if c.Kind == Bool && v != nil {
		switch x := v.(type) {
		case int64:
			return x == 1, nil
		case float64:
			return x == 1, nil
		case string:
			return jsonx.StringToNumber(x) == 1, nil
		}
		return nil, httpx.ErrDefer
	}
	switch x := v.(type) {
	case nil:
		return nil, nil
	case int64:
		if c.Kind == JSON {
			return nil, httpx.ErrDefer
		}
		return float64(x), nil
	case float64:
		if c.Kind == JSON {
			return nil, httpx.ErrDefer
		}
		return x, nil
	case string:
		if c.Kind == JSON {
			if raw && jsonx.Canonical(x) {
				return jsonx.Raw(x), nil
			}
			p, err := jsonx.ParseString(x)
			if err != nil {
				return nil, httpx.ErrDefer // JSON.parse throws: Node's 500
			}
			return p, nil
		}
		return x, nil
	default: // []byte (a Buffer in Node), time.Time
		return nil, httpx.ErrDefer
	}
}

// One runs a query selecting Columns() and returns its first row (nil, no
// row).
func (t *Table) One(q interface {
	QueryRow(string, ...any) *sql.Row
}, where string, args ...any) (*jsonx.Object, error) {
	o, err := t.Scan(q.QueryRow(`SELECT `+t.Columns()+` FROM "`+t.Name+`" `+where, args...))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return o, err
}

// All runs a query selecting Columns() and returns every row.
func (t *Table) All(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, rest string, args ...any) ([]any, error) {
	return t.all(q, false, rest, args...)
}

// AllRaw is All with ScanRaw's rows.
func (t *Table) AllRaw(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, rest string, args ...any) ([]any, error) {
	return t.all(q, true, rest, args...)
}

func (t *Table) all(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, raw bool, rest string, args ...any) ([]any, error) {
	rows, err := q.Query(`SELECT `+t.Columns()+` FROM "`+t.Name+`" `+rest, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []any{}
	n := len(t.Cols)
	vals := make([]any, n)
	ptrs := make([]any, n)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		clear(vals)
		o, err := t.scanInto(rows, raw, vals, ptrs)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ToDriver is the value better-sqlite3 binds for v in column c, or
// ErrDefer when Drizzle/better-sqlite3 would do something this port does
// not reproduce (throw on a boolean, coerce a number into a text column,
// fail a NOT NULL constraint, ...).
func ToDriver(c Col, v any) (any, error) {
	if v == nil {
		if c.NotNull {
			return nil, httpx.ErrDefer
		}
		return nil, nil
	}
	switch c.Kind {
	case Text:
		if s, ok := v.(string); ok {
			return s, nil
		}
	case Int:
		if f, ok := v.(float64); ok && f == math.Trunc(f) && math.Abs(f) <= 1<<53 {
			return int64(f), nil
		}
	case JSON:
		switch v.(type) {
		case *jsonx.Object, []any:
			return string(jsonx.Marshal(v)), nil
		}
	case Bool:
		if jsonx.Truthy(v) {
			return int64(1), nil
		}
		return int64(0), nil
	}
	return nil, httpx.ErrDefer
}

// UpdateSet is the SET list of db.update(t).set(updates): the updates'
// table properties in column order (others ignored), as `"col" = ?` and
// their bound values.
func (t *Table) UpdateSet(updates *jsonx.Object) (string, []any, error) {
	var sets []string
	var args []any
	for _, c := range t.Cols {
		v, ok := updates.Get(c.Key)
		if !ok {
			continue
		}
		dv, err := ToDriver(c, v)
		if err != nil {
			return "", nil, err
		}
		sets = append(sets, `"`+c.Name+`" = ?`)
		args = append(args, dv)
	}
	return strings.Join(sets, ", "), args, nil
}

// Now is new Date().toISOString().
func Now() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// NewID has the shape of databaseService.generateId():
// Date.now().toString(36) + Math.random().toString(36).substr(2).
func NewID() string {
	var b strings.Builder
	b.WriteString(strconv.FormatInt(time.Now().UnixMilli(), 36))
	for range 11 {
		n, _ := rand.Int(rand.Reader, big.NewInt(36))
		b.WriteString(strconv.FormatInt(n.Int64(), 36))
	}
	return b.String()
}

// EncodeReferenceSegment is encodeSegment of shared/lib/references/core.ts:
// encodeURIComponent, plus ( ) ! ' * escaped.
func EncodeReferenceSegment(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// NextSortOrder is (max(sort_order) ?? -1) + 1 as Drizzle reads it, bound
// back the way better-sqlite3 binds a JS number.
func NextSortOrder(tx *sql.Tx, tableName string) (any, error) {
	var v any
	err := tx.QueryRow(`SELECT "sort_order" FROM "` + tableName + `" ORDER BY "sort_order" DESC LIMIT 1`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return int64(0), nil
	}
	if err != nil {
		return nil, err
	}
	switch x := v.(type) {
	case int64:
		if x >= 1<<53 || x < -(1<<53) {
			return nil, httpx.ErrDefer
		}
		return x + 1, nil
	case float64:
		return x + 1, nil
	}
	return nil, httpx.ErrDefer // NULL or text: JS coercions not ported
}

// ReorderIDs reads reorder's orderedIds: (nil, false) answers Node's 400;
// ErrDefer is an element better-sqlite3 would bind differently (a number
// matches a text id by affinity, an object throws). null matches nothing.
func ReorderIDs(in *jsonx.Object) ([]any, bool, error) {
	arr, ok := in.Val("orderedIds").([]any)
	if !ok {
		return nil, false, nil
	}
	for _, v := range arr {
		if _, isStr := v.(string); v != nil && !isStr {
			return nil, true, httpx.ErrDefer
		}
	}
	return arr, true, nil
}

// Reorder sets sort_order to each id's index, in one transaction.
func Reorder(ctx context.Context, db *sql.DB, tableName string, ids []any) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := Now()
	for i, id := range ids {
		if _, err := tx.Exec(`UPDATE `+tableName+` SET sort_order = ?, updated_at = ? WHERE id = ?`, i, now, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
