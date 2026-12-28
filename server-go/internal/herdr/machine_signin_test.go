package herdr

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/sshlogin"
)

// A computer that Herdr Core can't get into: the answer says what is
// missing, and with it the computer is signed in to first, then added.
func TestMachineSignIn(t *testing.T) {
	h, _, reg := machineService(t, farHome(t))
	look, trust, put := sshLook, sshTrust, sshPutKey
	defer func() { sshLook, sshTrust, sshPutKey = look, trust, put }()
	var did []string
	var saw sshlogin.Seen
	var fail error
	sshLook = func(_ context.Context, target string) sshlogin.Seen {
		did = append(did, "look "+target)
		return saw
	}
	sshTrust = func(_ context.Context, target, fingerprint string) error {
		did = append(did, "trust "+target+" "+fingerprint)
		return fail
	}
	sshPutKey = func(_ context.Context, target, password, fingerprint string) error {
		did = append(did, "put "+target+" "+password+" "+fingerprint)
		return fail
	}
	add := func(body string, status int, want string) {
		t.Helper()
		did, h.asked = nil, nil
		wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/machines", body, status), want)
	}
	ran := func(want ...string) {
		t.Helper()
		if got := strings.Join(append(did, h.asked...), "; "); got != strings.Join(want, "; ") {
			t.Fatalf("did %s", got)
		}
	}
	key := &sshlogin.HostKey{Host: "box ([10.0.0.2]:22)", Fingerprint: "SHA256:abc"}
	const added = `{"machine":{"name":"box","target":"box","host":"box.local","version":"0.1.23"}}`
	const coreAdd = `machine.add {"target":"box"}`
	const newKey = `"host":"box ([10.0.0.2]:22)","fingerprint":"SHA256:abc"`

	unknown := &RPCError{Code: "unreachable", Message: "cannot reach box: Host key verification failed."}
	h.refuse["machine.add"] = unknown
	saw = sshlogin.Seen{New: key, Password: true}
	add(`{"target":"box"}`, 422, `{"error":{"code":"needs_login","message":"cannot reach box: Host key verification failed.",`+newKey+`}}`)
	ran("look box", coreAdd)
	saw = sshlogin.Seen{New: key, In: true}
	add(`{"target":"box"}`, 422, `{"error":{"code":"host_unknown","message":"cannot reach box: Host key verification failed.",`+newKey+`}}`)
	saw = sshlogin.Seen{Changed: true}
	add(`{"target":"box"}`, 422, `{"error":{"code":"host_changed","message":"its key isn't the one this computer knows"}}`)

	h.refuse["machine.add"] = &RPCError{Code: "needs_login", Message: "box wants a password", Hint: "ssh-copy-id box"}
	saw = sshlogin.Seen{Password: true}
	add(`{"target":"box"}`, 422, `{"error":{"code":"needs_login","message":"box wants a password"}}`)
	saw = sshlogin.Seen{}
	add(`{"target":"box"}`, 422, `{"error":{"code":"password_off","message":"it signs in with keys only"}}`)
	// Nothing better to say than Herdr Core.
	saw = sshlogin.Seen{Why: "Connection reset"}
	add(`{"target":"box"}`, 422, `{"error":{"code":"needs_login","message":"box wants a password","hint":"ssh-copy-id box"}}`)
	h.refuse["machine.add"] = &RPCError{Code: "unreachable", Message: "cannot reach box: no route to host"}
	add(`{"target":"box"}`, 422, `{"error":{"code":"unreachable","message":"cannot reach box: no route to host"}}`)
	ran(coreAdd)

	// Its password was right, but Herdr Core still doesn't get in: it isn't
	// asked for again.
	h.refuse["machine.add"] = &RPCError{Code: "needs_login", Message: "box wants a password"}
	add(`{"target":"box","password":"s3 cret","hostKey":"SHA256:abc"}`, 422, `{"error":{"code":"key_refused","message":"box wants a password"}}`)
	ran("put box s3 cret SHA256:abc", coreAdd)

	delete(h.refuse, "machine.add")
	add(`{"target":"box","password":"s3 cret"}`, 200, added)
	ran("put box s3 cret ", coreAdd)
	add(`{"target":"box","hostKey":"SHA256:abc"}`, 200, added)
	ran("trust box SHA256:abc", coreAdd)

	fail = &sshlogin.Error{Code: sshlogin.WrongPassword, Message: "Permission denied (password)."}
	add(`{"target":"box","password":"no"}`, 422, `{"error":{"code":"wrong_password","message":"Permission denied (password)."}}`)
	ran("put box no ")
	fail = errors.New("exec: \"ssh\": not found")
	add(`{"target":"box","password":"no"}`, 422, `{"error":{"code":"key_failed","message":"exec: \"ssh\": not found"}}`)
}
