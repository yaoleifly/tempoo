package sshlogin

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

// farHost is a computer to sign in to: a real ssh server whose home is a
// folder of the test's.
type farHost struct {
	t        *testing.T
	home     string
	password string
	methods  []string // of password, keyboard, code
	addr     net.Addr
	key      ssh.Signer
	mu       sync.Mutex
	tried    []string // passwords
	ran      []string
}

func newSigner(t *testing.T) ssh.Signer {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (h *farHost) try(password string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tried = append(h.tried, password)
	if password != h.password {
		return errors.New("no")
	}
	return nil
}

func (h *farHost) authorizedKeys() string {
	b, _ := os.ReadFile(filepath.Join(h.home, ".ssh", "authorized_keys"))
	return string(b)
}

func (h *farHost) config() *ssh.ServerConfig {
	c := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if strings.Contains(h.authorizedKeys(), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))) {
			return nil, nil
		}
		return nil, errors.New("unknown key")
	}}
	h.mu.Lock()
	c.AddHostKey(h.key)
	h.mu.Unlock()
	if slices.Contains(h.methods, "password") {
		c.PasswordCallback = func(_ ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) { return nil, h.try(string(p)) }
	}
	code := slices.Contains(h.methods, "code")
	if code || slices.Contains(h.methods, "keyboard") {
		c.KeyboardInteractiveCallback = func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			a, err := ask("", "", []string{"Password: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			if err := h.try(a[0]); err != nil || !code {
				return nil, err
			}
			_, _ = ask("", "", []string{"Verification code: "}, []bool{false})
			return nil, errors.New("no code")
		}
	}
	return c
}

func (h *farHost) serve(c net.Conn) {
	defer c.Close()
	conn, chans, reqs, err := ssh.NewServerConn(c, h.config())
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, reqs, err := nc.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range reqs {
				_ = r.Reply(r.Type == "exec" || r.Type == "env", nil)
				if r.Type != "exec" {
					continue
				}
				line := string(r.Payload[4:])
				h.mu.Lock()
				h.ran = append(h.ran, line)
				h.mu.Unlock()
				code := h.run(line, ch)
				_, _ = ch.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, code))
				_ = ch.Close()
			}
		}()
	}
}

func (h *farHost) run(line string, ch ssh.Channel) uint32 {
	if runtime.GOOS == "windows" { // no sh here: what the line does, done for it
		if line == putKey {
			k, _ := io.ReadAll(ch)
			_ = os.MkdirAll(filepath.Join(h.home, ".ssh"), 0o700)
			_ = os.WriteFile(filepath.Join(h.home, ".ssh", "authorized_keys"), k, 0o600)
			_, _ = io.WriteString(ch, keyThere+"\n")
		}
		return 0
	}
	cmd := exec.Command("sh", "-c", line)
	cmd.Dir, cmd.Env = h.home, []string{"HOME=" + h.home, "PATH=" + os.Getenv("PATH")}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = ch, ch, ch.Stderr()
	if err := cmd.Run(); err != nil {
		return 1
	}
	return 0
}

func (h *farHost) fingerprint() string { return ssh.FingerprintSHA256(h.key.PublicKey()) }

func (h *farHost) attempts() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.tried)
}

// farRig is that computer, and an ssh setup of the test's own to reach it
// with, as far.
func farRig(t *testing.T, methods ...string) (h *farHost, near string) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh here")
	}
	h = &farHost{t: t, home: t.TempDir(), password: "p$ '\"\\ß 密", methods: methods, key: newSigner(t)}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h.addr = l.Addr()
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go h.serve(c)
		}
	}()
	near = t.TempDir()
	_, port, _ := net.SplitHostPort(h.addr.String())
	conf := "Host far\nHostName 127.0.0.1\nPort " + port + "\nUser can\nIdentityFile " + quoteOption(filepath.Join(near, "id")) +
		"\nIdentityAgent none\nUserKnownHostsFile " + quoteOption(filepath.Join(near, "known")) + "\nGlobalKnownHostsFile " + quoteOption(filepath.Join(near, "none")) + "\n"
	if err := os.WriteFile(filepath.Join(near, "config"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	was := configArgs
	configArgs = []string{"-F", filepath.Join(near, "config")}
	t.Cleanup(func() { configArgs = was })
	return h, near
}

func codeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	if err != nil {
		return "other: " + err.Error()
	}
	return ""
}

func wantCode(t *testing.T, err error, code string) *Error {
	t.Helper()
	if codeOf(err) != code {
		t.Fatalf("got %q (%v), want %q", codeOf(err), err, code)
	}
	var e *Error
	errors.As(err, &e)
	return e
}

// A computer this one has never been to, that knows a password: what it
// wants is told, its key is asked about, and with both the key goes there.
func TestPutKey(t *testing.T) {
	for _, method := range []string{"password", "keyboard"} {
		t.Run(method, func(t *testing.T) {
			h, near := farRig(t, method)
			ctx := context.Background()
			s := Look(ctx, "far")
			if s.New == nil || s.New.Fingerprint != h.fingerprint() || !strings.Contains(s.New.Host, "127.0.0.1") || !s.Password || s.In || s.Changed {
				t.Fatalf("saw %+v", s)
			}
			if _, err := os.Stat(filepath.Join(near, "known")); err == nil {
				t.Fatal("looking remembered the key")
			}
			// Nobody has said that its key is right: it isn't told the password.
			for _, f := range []string{"", "SHA256:other"} {
				if e := wantCode(t, PutKey(ctx, "far", h.password, f), HostUnknown); e.Key == nil || e.Key.Fingerprint != h.fingerprint() {
					t.Fatalf("got %+v", e.Key)
				}
			}
			if a := h.attempts(); len(a) != 0 {
				t.Fatalf("was told %q", a)
			}
			// A wrong password is told once.
			wantCode(t, PutKey(ctx, "far", "wrong", h.fingerprint()), WrongPassword)
			if a := h.attempts(); !slices.Equal(a, []string{"wrong"}) {
				t.Fatalf("was told %q", a)
			}
			if err := PutKey(ctx, "far", h.password, ""); err != nil { // known by now
				t.Fatal(err)
			}
			pub, _ := os.ReadFile(filepath.Join(near, "id.pub"))
			if got := h.authorizedKeys(); got != strings.ReplaceAll(string(pub), "\r", "") || got == "" {
				t.Fatalf("authorized_keys %q, want %q", got, pub)
			}
			if s := Look(ctx, "far"); !s.In || s.New != nil {
				t.Fatalf("saw %+v", s)
			}
		})
	}
}

// What is in authorized_keys stays, and the key is there once.
func TestPutKeyKeepsTheOthers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no sh")
	}
	h, _ := farRig(t, "password")
	file := filepath.Join(h.home, ".ssh", "authorized_keys")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("ssh-ed25519 AAAA other"), 0o600); err != nil { // no newline
		t.Fatal(err)
	}
	for range 2 {
		if err := PutKey(context.Background(), "far", h.password, h.fingerprint()); err != nil {
			t.Fatal(err)
		}
	}
	lines := strings.Split(h.authorizedKeys(), "\n")
	if len(lines) != 3 || lines[0] != "ssh-ed25519 AAAA other" || !strings.HasPrefix(lines[1], "ssh-ed25519 ") || lines[2] != "" {
		t.Fatalf("authorized_keys %q", lines)
	}
}

func TestSignInRefused(t *testing.T) {
	ctx := context.Background()
	t.Run("a code too", func(t *testing.T) {
		h, _ := farRig(t, "code")
		wantCode(t, PutKey(ctx, "far", h.password, h.fingerprint()), NeedsCode)
		if h.authorizedKeys() != "" {
			t.Fatal("got in")
		}
	})
	t.Run("keys only", func(t *testing.T) {
		h, _ := farRig(t)
		if s := Look(ctx, "far"); s.New == nil || s.Password || s.In || s.Why != "" {
			t.Fatalf("saw %+v", s)
		}
		wantCode(t, PutKey(ctx, "far", h.password, h.fingerprint()), PasswordOff)
	})
	t.Run("another key than before", func(t *testing.T) {
		h, near := farRig(t, "password")
		if err := Trust(ctx, "far", h.fingerprint()); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(filepath.Join(near, "known")); len(b) == 0 {
			t.Fatal("not remembered")
		}
		k := newSigner(t)
		h.mu.Lock()
		h.key = k
		h.mu.Unlock()
		if s := Look(ctx, "far"); !s.Changed || s.New != nil {
			t.Fatalf("saw %+v", s)
		}
		wantCode(t, PutKey(ctx, "far", h.password, h.fingerprint()), HostChanged)
		if a := h.attempts(); len(a) != 0 {
			t.Fatalf("was told %q", a)
		}
	})
	t.Run("nobody there", func(t *testing.T) {
		farRig(t, "password")
		e := wantCode(t, PutKey(ctx, "ssh://can@127.0.0.1:1", "x", ""), Unreachable)
		if !strings.Contains(e.Message, "refused") && runtime.GOOS != "windows" {
			t.Fatal(e.Message)
		}
	})
}

func TestTrust(t *testing.T) {
	h, _ := farRig(t, "password")
	ctx := context.Background()
	wantCode(t, Trust(ctx, "far", "SHA256:other"), HostUnknown)
	if err := Trust(ctx, "far", h.fingerprint()); err != nil {
		t.Fatal(err)
	}
	if s := Look(ctx, "far"); s.New != nil || !s.Password {
		t.Fatalf("saw %+v", s)
	}
}

// A key with a passphrase would ask for it at every connection.
func TestOwnKey(t *testing.T) {
	_, near := farRig(t, "password")
	ctx := context.Background()
	id := filepath.Join(near, "id")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "secret", "-f", id).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	wantCode(t, PutKey(ctx, "far", "x", ""), KeyLocked)
	other := filepath.Join(near, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", `HOME\me`, "-f", other).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	c, err := configOf(ctx, "far")
	if err != nil || c.user != "can" || c.host != "127.0.0.1" || !slices.Equal(c.keys, []string{filepath.ToSlash(id)}) && !slices.Equal(c.keys, []string{id}) {
		t.Fatalf("%+v %v", c, err)
	}
	c.keys = append(c.keys, other)
	key, err := c.ownKey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pub, _ := os.ReadFile(other + ".pub"); strings.Join(strings.Fields(key)[:2], " ") != strings.Join(strings.Fields(string(pub))[:2], " ") {
		t.Fatalf("took %q", key)
	}
}

// Only the target is told its password, not a computer on the way there.
func TestWhoAsks(t *testing.T) {
	direct := parseConfig("user can\nhostname box.lan\nport 22\nproxycommand none\nidentityfile ~/.ssh/id_rsa\nidentityfile ~/.ssh/id_rsa\n")
	if direct.jumps || !direct.names("Password:") || len(direct.keys) != 1 {
		t.Fatalf("%+v", direct)
	}
	c := parseConfig("user can\nhostname box.lan\nproxyjump me@gate\n")
	for prompt, want := range map[string]bool{
		"can@box.lan's password: ": true, "(can@box.lan) Password: ": true, "(Can@BOX.lan) Password for can: ": true,
		"me@gate's password: ": false, "(me@gate) can@box.lan's password: ": false, "Password: ": false, "": false,
		"Enter passphrase for key '/home/can/.ssh/id_rsa': ": false,
	} {
		if c.names(prompt) != want {
			t.Errorf("%q: %v", prompt, !want)
		}
	}
	a := &asked{c: c, password: "x"}
	if _, ok := a.answer("me@gate's password: "); ok || a.gave {
		t.Error("told the gate")
	}
	for in, want := range map[string]string{"box": "box", "can@box:2222": "ssh://can@box:2222", "box:22": "ssh://box:22", "can@fe80::1": "can@fe80::1", "ssh://box:22": "ssh://box:22", "can@box:": "can@box:"} {
		if got := sshTarget(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

// Another program on this computer that finds the port learns nothing.
func TestAskpassWantsItsToken(t *testing.T) {
	asked := 0
	env, stop, err := serveAskpass(context.Background(), func(string) (string, bool) { asked++; return "secret", true })
	if err != nil {
		t.Fatal(err)
	}
	at, token := strings.TrimPrefix(env[0], envAt+"="), strings.TrimPrefix(env[1], envToken+"=")
	if r, err := askServer(at, question{"guess", "Password:"}); err == nil || r.OK || r.Answer != "" || asked != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	if r, err := askServer(at, question{token, "Password:"}); err != nil || r.Answer != "secret" {
		t.Fatalf("%+v %v", r, err)
	}
	stop()
	if _, err := askServer(at, question{token, "Password:"}); err == nil {
		t.Fatal("still answers")
	}
	if slices.ContainsFunc(env, func(e string) bool { return strings.Contains(e, "secret") }) {
		t.Fatal(env)
	}
}
