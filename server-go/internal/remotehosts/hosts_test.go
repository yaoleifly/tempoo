package remotehosts

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const schema = `
CREATE TABLE remote_hosts (id TEXT PRIMARY KEY, name TEXT NOT NULL, ssh_target TEXT NOT NULL, port INTEGER,
  identity_file TEXT, source TEXT NOT NULL DEFAULT 'manual', created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE workspaces (id TEXT PRIMARY KEY, remote_host_id TEXT);`

type fake struct {
	db       *sql.DB
	disposed []string
	events   []string
	fail     bool
}

func setup(t *testing.T) (*router.Registry, *fake) {
	f := &fake{db: routetest.DB(t, schema)}
	s := &Service{
		DB: func() *sql.DB { return f.db },
		Status: func(_ context.Context, ids []string) ([]any, error) {
			if f.fail {
				return nil, errors.New("down")
			}
			out := make([]any, len(ids))
			for i, id := range ids {
				o := jsonx.NewObject()
				o.Set("state", "unknown")
				o.Set("checkedAt", nil)
				o.Set("for", id)
				out[i] = o
			}
			return out, nil
		},
		Dispose: func(_ context.Context, id string) error {
			if f.fail {
				return errors.New("down")
			}
			f.disposed = append(f.disposed, id)
			return nil
		},
		ThreadSync: func(_ context.Context, typ string, data any) error {
			f.events = append(f.events, typ+" "+jsonx.MarshalString(data))
			return nil
		},
	}
	r := router.New("")
	Register(r, s)
	return r, f
}

func TestCreateListDelete(t *testing.T) {
	r, f := setup(t)
	h := routetest.Obj(t, r, http.MethodPost, "/api/remote-hosts", `{"sshTarget":"  box ","port":2222,"identityFile":"  ","source":"ssh_config","name":" "}`, 201)
	if got := strings.Join(h.Keys(), ","); got != "id,name,sshTarget,port,identityFile,source,createdAt,updatedAt" {
		t.Fatal(got)
	}
	if h.Val("name") != "box" || h.Val("sshTarget") != "box" || h.Val("port") != 2222.0 || h.Val("identityFile") != nil || h.Val("source") != "ssh_config" {
		t.Fatal(jsonx.MarshalString(h))
	}
	id := h.Val("id").(string)
	if len(f.events) != 1 || !strings.HasPrefix(f.events[0], "remote_host_created {") {
		t.Fatal(f.events)
	}

	dup := routetest.Obj(t, r, http.MethodPost, "/api/remote-hosts", `{"sshTarget":"box","name":5}`, 409)
	if dup.Val("error") != "Remote host with this target already exists" || jsonx.MarshalString(dup.Val("host")) != jsonx.MarshalString(h) {
		t.Fatal(jsonx.MarshalString(dup))
	}

	h2 := routetest.Obj(t, r, http.MethodPost, "/api/remote-hosts", `{"sshTarget":"u@h","port":"22","identityFile":" ~/.ssh/k ","name":" Mine ","source":"x"}`, 201)
	if h2.Val("name") != "Mine" || h2.Val("port") != nil || h2.Val("identityFile") != "~/.ssh/k" || h2.Val("source") != "manual" {
		t.Fatal(jsonx.MarshalString(h2))
	}
	f.db.Exec(`UPDATE remote_hosts SET created_at = '2000-01-01T00:00:00.000Z' WHERE id = ?`, id)
	f.db.Exec(`INSERT INTO workspaces VALUES ('w1', ?), ('w2', ?)`, id, id)

	list := routetest.Want(t, r, http.MethodGet, "/api/remote-hosts", "", 200).([]any)
	if len(list) != 2 {
		t.Fatal(list)
	}
	first, second := list[0].(*jsonx.Object), list[1].(*jsonx.Object)
	if first.Val("id") != h2.Val("id") || second.Val("id") != id {
		t.Fatal("order")
	}
	if second.Val("workspaceCount") != 2.0 || first.Val("workspaceCount") != 0.0 {
		t.Fatal(jsonx.MarshalString(list))
	}
	if got := strings.Join(second.Keys(), ","); got != "id,name,sshTarget,port,identityFile,source,createdAt,updatedAt,status,workspaceCount" {
		t.Fatal(got)
	}
	if st := second.Val("status").(*jsonx.Object); st.Val("for") != id {
		t.Fatal(jsonx.MarshalString(st))
	}

	o := routetest.Obj(t, r, http.MethodDelete, "/api/remote-hosts/"+id, "", 400)
	if jsonx.MarshalString(o) != `{"error":"Cannot delete a remote host that still has projects","workspaceCount":2}` {
		t.Fatal(jsonx.MarshalString(o))
	}
	if len(f.disposed) != 0 {
		t.Fatal("disposed a host with projects")
	}
	f.db.Exec(`DELETE FROM workspaces`)
	if v := routetest.Want(t, r, http.MethodDelete, "/api/remote-hosts/"+id, "", 204); v != nil {
		t.Fatal(v)
	}
	if len(f.disposed) != 1 || f.disposed[0] != id || f.events[len(f.events)-1] != `remote_host_deleted {"id":"`+id+`"}` {
		t.Fatal(f.disposed, f.events)
	}
	o = routetest.Obj(t, r, http.MethodDelete, "/api/remote-hosts/"+id, "", 404)
	if o.Val("error") != "Remote host not found" || len(f.disposed) != 2 {
		t.Fatal(jsonx.MarshalString(o), f.disposed)
	}
}

func TestCreateValidation(t *testing.T) {
	r, _ := setup(t)
	for _, body := range []string{"", `{}`, `{"sshTarget":""}`, `{"sshTarget":"   "}`, `{"sshTarget":0}`, `{"sshTarget":null}`, `{"sshTarget":false}`} {
		o := routetest.Obj(t, r, http.MethodPost, "/api/remote-hosts", body, 400)
		if o.Val("error") != "sshTarget is required (an ~/.ssh/config alias or user@host)" {
			t.Fatal(body, jsonx.MarshalString(o))
		}
	}
	for _, body := range []string{`[]`, `{"sshTarget":1}`, `{"sshTarget":"a","name":true}`, `{"sshTarget":"a","identityFile":3}`,
		`{"sshTarget":"a","port":1.5}`, `{"sshTarget":"a","port":1e300}`, `{"sshTarget":"\ud800"}`} {
		if _, err := routetest.Do(t, r, http.MethodPost, "/api/remote-hosts", body); err != httpx.ErrDefer {
			t.Fatalf("%s: %v", body, err)
		}
	}
}

func TestTargetIsNoFlag(t *testing.T) {
	r, _ := setup(t)
	for _, target := range []string{"-oProxyCommand=x", " -Fconf", "ssh://-oProxyCommand=x", "-oProxyCommand=x:22", "-J me@box"} {
		o := routetest.Obj(t, r, http.MethodPost, "/api/remote-hosts", `{"sshTarget":`+jsonx.MarshalString(target)+`}`, 400)
		if o.Val("error") != badSSHTarget {
			t.Fatal(target, jsonx.MarshalString(o))
		}
	}
	for _, target := range []string{"box", "me@my-box", "my-box:2222", "ssh://me@box/", "me@[::1]:22"} {
		if isSSHFlag(target) {
			t.Errorf("%s is a computer", target)
		}
	}
}

func TestBridgeDownDefers(t *testing.T) {
	r, f := setup(t)
	routetest.Obj(t, r, http.MethodPost, "/api/remote-hosts", `{"sshTarget":"a"}`, 201)
	f.fail = true
	if _, err := routetest.Do(t, r, http.MethodGet, "/api/remote-hosts", ""); err != httpx.ErrDefer {
		t.Fatal(err)
	}
	if _, err := routetest.Do(t, r, http.MethodDelete, "/api/remote-hosts/x", ""); err != httpx.ErrDefer {
		t.Fatal(err)
	}
	var n int
	f.db.QueryRow(`SELECT count(*) FROM remote_hosts`).Scan(&n)
	if n != 1 {
		t.Fatal(n)
	}
}
