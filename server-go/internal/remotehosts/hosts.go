package remotehosts

import (
	"context"
	"database/sql"
	"log"
	"math"
	"net/http"
	"time"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Service serves the remote_hosts CRUD (getRemoteHosts, createRemoteHost,
// deleteRemoteHost in electron/server.ts). The Go server is the only writer
// of remote_hosts; Node keeps each host's connection status and remote
// daemon in memory and answers them over the bridge. POST /:id/test and
// GET /:id/browse run ssh here and report the status back (ssh.go, B57).
type Service struct {
	DB func() *sql.DB // nil until the database is open
	// Status is remoteHostService.getHostStatus(id) for each id, in order.
	Status func(ctx context.Context, ids []string) ([]any, error)
	// Dispose is disposeRemoteDaemon(id).
	Dispose func(ctx context.Context, id string) error
	// ThreadSync is broadcastThreadSync(type, data) on /ws/threads.
	ThreadSync func(ctx context.Context, typ string, data any) error
	// Report replays a test/browse run's markStatus calls on Node's
	// remoteHostService, in order, caching info (nil: none) first (B57).
	Report func(ctx context.Context, id string, marks []any, info any) error
	// Daemons is Go's own remote daemons (daemon.go); a deleted host's is
	// dropped with Node's.
	Daemons *Daemons
}

var table = &dbrow.Table{Name: "remote_hosts", Cols: []dbrow.Col{
	{Key: "id", Name: "id", Kind: dbrow.Text, NotNull: true},
	{Key: "name", Name: "name", Kind: dbrow.Text, NotNull: true},
	{Key: "sshTarget", Name: "ssh_target", Kind: dbrow.Text, NotNull: true},
	{Key: "port", Name: "port", Kind: dbrow.Int},
	{Key: "identityFile", Name: "identity_file", Kind: dbrow.Text},
	{Key: "source", Name: "source", Kind: dbrow.Text, NotNull: true},
	{Key: "createdAt", Name: "created_at", Kind: dbrow.Text, NotNull: true},
	{Key: "updatedAt", Name: "updated_at", Kind: dbrow.Text, NotNull: true},
}}

// loneSurrogate matches a \uD800-\uDFFF escape: JSON.parse keeps a lone
// surrogate that Go's decoder would replace, so such bodies stay Node's.
var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

func (s *Service) register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/remote-hosts", Group, false, s.list)
	r.Handle(http.MethodPost, "/api/remote-hosts", Group, true, s.create)
	r.Handle(http.MethodDelete, "/api/remote-hosts/:id", Group, false, s.delete)
	r.Handle(http.MethodPost, "/api/remote-hosts/:id/test", Group, false, s.test)
	r.Handle(http.MethodGet, "/api/remote-hosts/:id/browse", Group, false, s.browse)
}

func (s *Service) db() *sql.DB {
	if s == nil || s.DB == nil {
		return nil
	}
	return s.DB()
}

func workspaceCount(q interface {
	QueryRow(string, ...any) *sql.Row
}, id string) (float64, error) {
	var n int64
	err := q.QueryRow(`SELECT count(*) FROM "workspaces" WHERE "remote_host_id" = ?`, id).Scan(&n)
	return float64(n), err
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db()
	if db == nil || s.Status == nil {
		return httpx.ErrDefer
	}
	rows, err := table.All(db, `ORDER BY "created_at" DESC`)
	if err != nil {
		return httpx.ErrDefer
	}
	ids := make([]string, len(rows))
	counts := make([]float64, len(rows))
	for i, row := range rows {
		id, ok := row.(*jsonx.Object).Val("id").(string)
		if !ok {
			return httpx.ErrDefer
		}
		ids[i] = id
		if counts[i], err = workspaceCount(db, id); err != nil {
			return httpx.ErrDefer
		}
	}
	statuses, err := s.Status(r.Context(), ids)
	if err != nil || len(statuses) != len(rows) {
		return httpx.ErrDefer
	}
	for i, row := range rows {
		o := row.(*jsonx.Object)
		o.Set("status", statuses[i])
		o.Set("workspaceCount", counts[i])
	}
	httpx.JSON(w, r, http.StatusOK, rows)
	return nil
}

// optString is `v?.trim() || null` for a body field: ok=false when v is
// neither nullish nor a string (Node's TypeError, a 500).
func optString(b *jsonx.Object, key string) (s string, set, ok bool) {
	v, _ := b.Get(key)
	switch x := v.(type) {
	case nil:
		return "", false, true
	case string:
		t := jsonx.TrimJS(x)
		return t, t != "", true
	}
	return "", false, false
}

func (s *Service) create(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db()
	if db == nil {
		return httpx.ErrDefer
	}
	var body *jsonx.Object
	if len(raw) == 0 && !over && r.Header.Get("Content-Encoding") == "" {
		body = jsonx.NewObject()
	} else {
		o, ok := httpx.JSONBody(r, raw, over)
		if !ok || loneSurrogate.Match(raw) {
			return httpx.ErrDefer
		}
		body = o
	}

	tv, _ := body.Get("sshTarget")
	if !jsonx.Truthy(tv) {
		httpx.Error(w, r, http.StatusBadRequest, "sshTarget is required (an ~/.ssh/config alias or user@host)")
		return nil
	}
	ts, isStr := tv.(string)
	if !isStr {
		return httpx.ErrDefer // sshTarget.trim is not a function
	}
	target := jsonx.TrimJS(ts)
	if target == "" {
		httpx.Error(w, r, http.StatusBadRequest, "sshTarget is required (an ~/.ssh/config alias or user@host)")
		return nil
	}
	if isSSHFlag(target) {
		httpx.Error(w, r, http.StatusBadRequest, badSSHTarget)
		return nil
	}

	tx, err := db.BeginTx(r.Context(), nil) // BEGIN IMMEDIATE (store.Open)
	if err != nil {
		return httpx.ErrDefer
	}
	defer tx.Rollback()
	existing, err := table.One(tx, `WHERE "ssh_target" = ?`, target)
	if err != nil {
		return httpx.ErrDefer
	}
	if existing != nil {
		o := jsonx.NewObject()
		o.Set("error", "Remote host with this target already exists")
		o.Set("host", existing)
		httpx.JSON(w, r, http.StatusConflict, o)
		return nil
	}

	// The insert's inputs are read after the 409 check, as in Node.
	var port any
	if pv, _ := body.Get("port"); pv != nil {
		if f, isNum := pv.(float64); isNum {
			if f != math.Trunc(f) || math.Abs(f) > 1<<53-1 {
				return httpx.ErrDefer // a REAL in an integer column
			}
			port = int64(f)
		}
	}
	identity, hasIdentity, ok := optString(body, "identityFile")
	if !ok {
		return httpx.ErrDefer
	}
	name, hasName, ok := optString(body, "name")
	if !ok {
		return httpx.ErrDefer
	}
	if !hasName {
		name = target
	}
	var identityArg any
	if hasIdentity {
		identityArg = identity
	}
	source := "manual"
	if sv, _ := body.Get("source"); sv == "ssh_config" {
		source = "ssh_config"
	}
	id, now := dbrow.NewID(), dbrow.Now()
	if _, err := tx.Exec(`INSERT INTO "remote_hosts" ("id", "name", "ssh_target", "port", "identity_file", "source", "created_at", "updated_at") VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, name, target, port, identityArg, source, now, now); err != nil {
		return httpx.ErrDefer
	}
	host, err := table.One(tx, `WHERE "id" = ?`, id)
	if err != nil || host == nil {
		return httpx.ErrDefer
	}
	if err := tx.Commit(); err != nil {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, http.StatusCreated, host)
	s.broadcast("remote_host_created", host)
	return nil
}

func (s *Service) delete(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db()
	if db == nil || s.Dispose == nil {
		return httpx.ErrDefer
	}
	id := router.Param(r, "id")
	refused := func(n float64) {
		o := jsonx.NewObject()
		o.Set("error", "Cannot delete a remote host that still has projects")
		o.Set("workspaceCount", n)
		httpx.JSON(w, r, http.StatusBadRequest, o)
	}
	n, err := workspaceCount(db, id)
	if err != nil {
		return httpx.ErrDefer
	}
	if n > 0 {
		refused(n)
		return nil
	}
	// The daemon lives in Node; dropping it twice is harmless, so a failed
	// call can still hand the whole request to Node.
	if err := s.Dispose(r.Context(), id); err != nil {
		return httpx.ErrDefer
	}
	if s.Daemons != nil {
		s.Daemons.Dispose(id)
	}
	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		return httpx.ErrDefer
	}
	defer tx.Rollback()
	if n, err = workspaceCount(tx, id); err != nil {
		return httpx.ErrDefer
	}
	if n > 0 { // a project was added meanwhile
		refused(n)
		return nil
	}
	res, err := tx.Exec(`DELETE FROM "remote_hosts" WHERE "id" = ?`, id)
	if err != nil {
		return httpx.ErrDefer
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return httpx.ErrDefer
	}
	if changed == 0 {
		httpx.Error(w, r, http.StatusNotFound, "Remote host not found")
		return nil
	}
	if err := tx.Commit(); err != nil {
		return httpx.ErrDefer
	}
	httpx.NoContent(w)
	o := jsonx.NewObject()
	o.Set("id", id)
	s.broadcast("remote_host_deleted", o)
	return nil
}

// broadcast runs after the response, like Node's broadcastThreadSync.
func (s *Service) broadcast(typ string, data any) {
	if s.ThreadSync == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.ThreadSync(ctx, typ, data); err != nil {
		log.Printf("[remote-hosts] %s broadcast: %v", typ, err)
	}
}
