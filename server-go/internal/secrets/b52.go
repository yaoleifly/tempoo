package secrets

// B52: DELETE /api/secrets/:name and the metadata-only POST /api/secrets
// (no value, or an empty one: secretsService.updateMeta) in Go. Neither
// touches a value, so no safeStorage call is needed; after the write Node's
// decrypted-value cache is dropped through go-bridge(secrets-written), as
// secretsService's own `this.cache = null` does, so agent shells and the
// output redaction read the table again.
//
// Node keeps: a POST with a value when the key is not Go's to read (G332,
// g332_values.go, writes it in Go otherwise); a body
// express.json would refuse or that is not a JSON object, or that holds a
// lone surrogate; a name in the URL that is not valid UTF-8; a row List
// cannot read as Drizzle does.

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/store"
)

var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// RegisterWrites adds the B52 routes; written drops Node's cache.
func RegisterWrites(r *router.Registry, db func() *sql.DB, written func(ctx context.Context) error) {
	RegisterKeyedWrites(r, db, written, nil)
}

// RegisterKeyedWrites is RegisterWrites with a POST's value written in Go
// too (G332): key is Node's ALMA_SAFE_STORAGE_KEY ("" when it has none).
func RegisterKeyedWrites(r *router.Registry, db func() *sql.DB, written func(ctx context.Context) error, key func() string) {
	w := &writes{db: db, written: written, key: key}
	r.Handle(http.MethodPost, "/api/secrets", Group, true, w.post)
	r.Handle(http.MethodDelete, "/api/secrets/:name", Group, false, w.del)
}

type writes struct {
	db      func() *sql.DB
	written func(ctx context.Context) error
	key     func() string // G332; nil leaves a value to Node
}

func (s *writes) open() (*sql.DB, error) {
	if s.written == nil {
		return nil, httpx.ErrDefer
	}
	d := s.db()
	if d == nil {
		return nil, httpx.ErrDefer
	}
	if ok, err := store.TableExists(d, "secrets"); err != nil || !ok {
		return nil, httpx.ErrDefer
	}
	return d, nil
}

func (s *writes) dropCache(ctx context.Context) {
	if err := s.written(context.WithoutCancel(ctx)); err != nil {
		log.Printf("[secrets-b52] bridge secrets-written: %v", err)
	}
}

func (s *writes) del(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	name := router.Param(r, "name")
	if !utf8.ValidString(name) {
		return httpx.ErrDefer
	}
	d, err := s.open()
	if err != nil {
		return err
	}
	res, err := d.ExecContext(r.Context(), `DELETE FROM "secrets" WHERE "secrets"."name" = ?`, name)
	if err != nil {
		return httpx.ErrDefer
	}
	n, _ := res.RowsAffected()
	s.dropCache(r.Context())
	if n == 0 {
		httpx.Error(w, r, 404, "No secret named "+name)
		return nil
	}
	log.Printf("[secrets-b52] removed a secret in Go")
	out := jsonx.NewObject()
	out.Set("removed", true)
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *writes) post(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if loneSurrogate.Match(body) {
		return httpx.ErrDefer
	}
	in, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	name, _ := in.Val("name").(string)
	if name == "" {
		httpx.Error(w, r, 400, "name is required")
		return nil
	}
	value, hasValue := in.Get("value")
	if hasValue {
		v, isStr := value.(string)
		if !isStr {
			httpx.Error(w, r, 400, "value must be a string")
			return nil
		}
		if v != "" {
			if s.key == nil || !ValuesInGo() {
				return httpx.ErrDefer // secretsService.set: safeStorage encrypts it
			}
			return s.set(w, r, in, name, v)
		}
	}
	d, err := s.open()
	if err != nil {
		return err
	}
	ctx := r.Context()

	// updateMeta(name, { note, env })
	var note, env any
	if err := d.QueryRowContext(ctx, `SELECT "note", "env" FROM "secrets" WHERE "secrets"."name" = ?`, name).Scan(&note, &env); err == sql.ErrNoRows {
		httpx.Error(w, r, 400, "No secret named "+name)
		return nil
	} else if err != nil {
		return httpx.ErrDefer
	}
	if !textOrNull(note) {
		return httpx.ErrDefer
	}
	envOn, ok := truthyInt(env)
	if !ok {
		return httpx.ErrDefer
	}
	switch v := in.Val("note").(type) {
	case string:
		note = v
	case nil:
		if in.Has("note") {
			note = nil
		}
	}
	if v, ok := in.Val("env").(bool); ok {
		envOn = v
	}
	envInt := 0
	if envOn {
		envInt = 1
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	if _, err := d.ExecContext(ctx, `UPDATE "secrets" SET "note" = ?, "env" = ?, "updated_at" = ? WHERE "secrets"."name" = ?`,
		note, envInt, now, name); err != nil {
		return httpx.ErrDefer
	}
	s.dropCache(ctx)
	list, err := List(d)
	if err != nil {
		return httpx.ErrDefer
	}
	for _, m := range list {
		if o := m.(*jsonx.Object); o.Val("name") == name {
			log.Printf("[secrets-b52] updated a secret's metadata in Go")
			out := jsonx.NewObject()
			out.Set("secret", o)
			httpx.JSON(w, r, 200, out)
			return nil
		}
	}
	return httpx.ErrDefer
}

// set is POST /api/secrets with a value: secretsService.set (G332).
func (s *writes) set(w http.ResponseWriter, r *http.Request, in *jsonx.Object, name, value string) error {
	if msg := nameError(name); msg != "" {
		httpx.Error(w, r, 400, msg)
		return nil
	}
	d, err := s.open()
	if err != nil {
		return err
	}
	ctx := r.Context()
	stored, err := sealValue(Key(s.key()), value)
	if err != nil {
		return httpx.ErrDefer
	}
	var note, env any
	exists := true
	if err := d.QueryRowContext(ctx, `SELECT "note", "env" FROM "secrets" WHERE "secrets"."name" = ?`, name).Scan(&note, &env); err == sql.ErrNoRows {
		exists = false
	} else if err != nil {
		return httpx.ErrDefer
	}
	envOn := true
	if exists {
		if !textOrNull(note) {
			return httpx.ErrDefer
		}
		on, ok := truthyInt(env)
		if !ok {
			return httpx.ErrDefer
		}
		envOn = on
	}
	switch v := in.Val("note").(type) {
	case string:
		note = v
	case nil:
		if in.Has("note") {
			note = nil
		}
	}
	if v, ok := in.Val("env").(bool); ok {
		envOn = v
	}
	envInt := 0
	if envOn {
		envInt = 1
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	if exists {
		_, err = d.ExecContext(ctx, `UPDATE "secrets" SET "encrypted_value" = ?, "note" = ?, "env" = ?, "updated_at" = ? WHERE "secrets"."name" = ?`,
			stored, note, envInt, now, name)
	} else {
		_, err = d.ExecContext(ctx, `INSERT INTO "secrets" ("name", "encrypted_value", "note", "env", "created_at", "updated_at") VALUES (?, ?, ?, ?, ?, ?)`,
			name, stored, note, envInt, now, now)
	}
	if err != nil {
		return httpx.ErrDefer
	}
	s.dropCache(ctx)
	list, err := List(d)
	if err != nil {
		httpx.Error(w, r, 400, "Failed to persist secret")
		return nil
	}
	for _, m := range list {
		if o := m.(*jsonx.Object); o.Val("name") == name {
			log.Printf("[secrets-g332] saved a secret in Go")
			out := jsonx.NewObject()
			out.Set("secret", o)
			httpx.JSON(w, r, 200, out)
			return nil
		}
	}
	httpx.Error(w, r, 400, "Failed to persist secret")
	return nil
}
