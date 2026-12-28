// Package sshlogin signs in over ssh with a password, once, to put this
// computer's own ssh key on the other one: from then on the key signs in, as
// everything here that uses ssh needs. The password is kept nowhere.
package sshlogin

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/remotehosts"
)

// Error is why a sign-in didn't work.
type Error struct {
	Code, Message string
	// Key is the other computer's key, when this one doesn't know it.
	Key *HostKey
}

func (e *Error) Error() string { return e.Message }

const (
	WrongPassword = "wrong_password"
	PasswordOff   = "password_off" // it takes keys only
	NeedsCode     = "needs_code"   // it asks for more than a password
	HostUnknown   = "host_unknown" // nobody has said that its key is right
	HostChanged   = "host_changed" // its key isn't the one known here
	KeyLocked     = "key_locked"   // this computer's key has a passphrase
	KeyFailed     = "key_failed"   // the key couldn't be put there
	KeyRefused    = "key_refused"  // it is there, and still isn't let in
	Unreachable   = "unreachable"
)

// HostKey is a computer's key as ssh shows it to a person.
type HostKey struct{ Host, Fingerprint string }

// Seen is what target answers somebody who only has this computer's keys.
type Seen struct {
	// New is its key, when this computer doesn't know it yet.
	New *HostKey
	// Changed: its key isn't the one this computer knows.
	Changed bool
	// In: this computer's keys sign in. Else Password: a password may.
	In, Password bool
	// Why is ssh's last word when it didn't get as far as signing in.
	Why string
}

const runTimeout = 30 * time.Second

// configArgs is a test's own ssh config: ssh reads ~ from the user database,
// not from HOME.
var configArgs []string

// quiet are the options every ssh here runs with: a connection of its own
// that does nothing but the line it is given.
var quiet = []string{
	"ConnectTimeout=10", "ControlMaster=no", "ControlPath=none", "ClearAllForwardings=yes", "ForwardAgent=no",
	"RemoteCommand=none", "PermitLocalCommand=no", "FingerprintHash=sha256", "LogLevel=ERROR",
}

type ran struct {
	out, errs string
	err       error
}

func (r ran) denied() bool { return strings.Contains(r.errs, "Permission denied (") }

// may is whether the computer that denied us takes one of methods.
func (r ran) may(methods ...string) bool {
	_, l, _ := strings.Cut(r.errs, "Permission denied (")
	l, _, _ = strings.Cut(l, ")")
	return slices.ContainsFunc(strings.Split(l, ","), func(m string) bool { return slices.Contains(methods, m) })
}

func (r ran) changed() bool { return strings.Contains(r.errs, "IDENTIFICATION HAS CHANGED") }

// why is the last line it said.
func (r ran) why() string {
	for _, s := range []string{r.errs, r.out} {
		lines := strings.Split(strings.TrimSpace(s), "\n")
		if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
			return l
		}
	}
	if r.err != nil {
		return r.err.Error()
	}
	return "the connection closed"
}

// sshTarget is target as ssh takes it: Herdr Core reads can@box:2222 as
// people write a port, ssh would look for a host of that name.
func sshTarget(target string) string {
	host := target[strings.LastIndex(target, "@")+1:]
	name, port, ok := strings.Cut(host, ":")
	if _, err := strconv.ParseUint(port, 10, 16); !ok || err != nil || name == "" || strings.HasPrefix(target, "ssh://") {
		return target
	}
	return "ssh://" + target
}

// runSSH runs line on target. What ssh asks goes to answer; false ends it
// there: an empty answer would count as a wrong one.
func runSSH(ctx context.Context, target, line, stdin string, answer func(string) (string, bool), options ...string) ran {
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	args := append(slices.Clone(configArgs), "-T", "-x")
	for _, o := range append(options, quiet...) {
		args = append(args, "-o", o)
	}
	cmd := exec.CommandContext(ctx, remotehosts.SSHBin(), append(args, "--", sshTarget(target), line)...)
	env, stop, err := serveAskpass(ctx, func(prompt string) (string, bool) {
		if answer != nil {
			if a, ok := answer(prompt); ok {
				return a, true
			}
		}
		cancel()
		return "", false
	})
	if err != nil {
		return ran{err: err}
	}
	defer stop()
	cmd.Env = append(os.Environ(), env...)
	return finish(cmd, stdin)
}

func finish(cmd *exec.Cmd, stdin string) ran {
	own(cmd)
	cmd.WaitDelay = time.Second
	cmd.Stdin = strings.NewReader(stdin)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run()
	return ran{strings.ReplaceAll(out.String(), "\r", ""), strings.ReplaceAll(errs.String(), "\r", ""), err}
}

var (
	hostRe        = regexp.MustCompile(`authenticity of host '([^']+)'`)
	fingerprintRe = regexp.MustCompile(`fingerprint is:?\s+(SHA256:[A-Za-z0-9+/=]+)`)
	hostAnswerRe  = regexp.MustCompile(`(?i)type 'yes'`)
	passwordRe    = regexp.MustCompile(`(?i)password|passwort|passe|contraseña|пароль|密码|密碼|パスワード|암호`)
	codeRe        = regexp.MustCompile(`(?i)code|otp|token|one-time|verification|authenticator|duo|验证码|驗證碼|動態|动态`)
)

func hostKeyIn(prompt string) *HostKey {
	f := fingerprintRe.FindStringSubmatch(prompt)
	if f == nil {
		return nil
	}
	k := &HostKey{Fingerprint: f[1]}
	if h := hostRe.FindStringSubmatch(prompt); h != nil {
		k.Host = h[1]
	}
	return k
}

// Look asks target, without a password, how it lets somebody in.
func Look(ctx context.Context, target string) Seen {
	type first struct {
		key *HostKey
		ran
	}
	known := make(chan first, 1)
	go func() {
		var f first
		f.ran = runSSH(ctx, target, "exit", "", func(prompt string) (string, bool) {
			if k := hostKeyIn(prompt); k != nil {
				f.key = k
			}
			return "", false
		}, "StrictHostKeyChecking=ask", "PubkeyAuthentication=no", "PreferredAuthentications=none")
		known <- f
	}()
	// What it says past its key, known or not: nothing is remembered.
	var in ran
	if dir, err := os.MkdirTemp("", "alma-ssh-"); err != nil {
		in.err = err
	} else {
		in = runSSH(ctx, target, "exit", "", nil, "BatchMode=yes", "StrictHostKeyChecking=accept-new",
			"UserKnownHostsFile="+quoteOption(filepath.Join(dir, "known")), "GlobalKnownHostsFile="+quoteOption(filepath.Join(dir, "none")))
		_ = os.RemoveAll(dir)
	}
	f := <-known
	s := Seen{New: f.key, Changed: f.changed(), In: in.err == nil}
	switch {
	case s.In:
	case in.denied():
		s.Password = in.may("password", "keyboard-interactive")
	default:
		s.Why = in.why()
	}
	return s
}

// quoteOption is a path as ssh's options take one: they are lists of words.
func quoteOption(p string) string { return `"` + filepath.ToSlash(p) + `"` }

// asked is one sign-in's answers.
type asked struct {
	c                     config
	password, fingerprint string
	key                   *HostKey // a key nobody has trusted
	gave, again, more     bool
}

func (a *asked) answer(prompt string) (string, bool) {
	if k := hostKeyIn(prompt); k != nil {
		if a.fingerprint != "" && k.Fingerprint == a.fingerprint {
			return "yes", true
		}
		a.key = k
		return "", false
	}
	if hostAnswerRe.MatchString(prompt) || a.password == "" {
		return "", false
	}
	if !a.c.names(prompt) { // a computer on the way there asks
		a.more = true
		return "", false
	}
	switch code := codeRe.MatchString(prompt) && !passwordRe.MatchString(prompt); {
	case code || a.gave && !passwordRe.MatchString(prompt):
		a.more = true
		return "", false
	case a.gave:
		a.again = true
		return "", false
	}
	a.gave = true
	return a.password, true
}

func (a *asked) why(r ran) *Error {
	switch {
	case a.key != nil:
		return &Error{HostUnknown, "nobody has said that " + a.key.Host + "'s key is right", a.key}
	case r.changed():
		return &Error{Code: HostChanged, Message: "its key isn't the one this computer knows"}
	case a.more:
		return &Error{Code: NeedsCode, Message: "it asks for more than a password"}
	case a.gave && (a.again || r.denied()):
		return &Error{Code: WrongPassword, Message: "the password is wrong"}
	case r.denied():
		return &Error{Code: PasswordOff, Message: "it signs in with keys only"}
	}
	return &Error{Code: Unreachable, Message: r.why()}
}

// Trust remembers target's key, which a person saw as fingerprint.
func Trust(ctx context.Context, target, fingerprint string) error {
	a := &asked{fingerprint: fingerprint}
	r := runSSH(ctx, target, "exit", "", a.answer, "StrictHostKeyChecking=ask", "PubkeyAuthentication=no", "PreferredAuthentications=none")
	if r.err != nil && !r.denied() || a.key != nil {
		return a.why(r)
	}
	return nil
}

const keyThere = "alma-key-there"

// putKey appends the key on its stdin to authorized_keys, unless it is there.
const putKey = `sh -c 'umask 077; cd && mkdir -p .ssh && read -r k && touch .ssh/authorized_keys && ` +
	`{ grep -qxF "$k" .ssh/authorized_keys || { { [ -z "$(tail -c 1 .ssh/authorized_keys)" ] || echo >> .ssh/authorized_keys; } && printf "%s\n" "$k" >> .ssh/authorized_keys; }; } && ` +
	`{ ! command -v restorecon >/dev/null 2>&1 || restorecon -F .ssh .ssh/authorized_keys >/dev/null 2>&1 || :; } && echo ` + keyThere + `'`

// PutKey signs in on target with password and puts this computer's key
// there. fingerprint is the target's key as a person saw it, when it is new.
func PutKey(ctx context.Context, target, password, fingerprint string) error {
	c, err := configOf(ctx, target)
	if err != nil {
		return err
	}
	key, err := c.ownKey(ctx)
	if err != nil {
		return err
	}
	a := &asked{c: c, password: password, fingerprint: fingerprint}
	r := runSSH(ctx, target, putKey, key+"\n", a.answer, "StrictHostKeyChecking=ask", "PubkeyAuthentication=no",
		"PreferredAuthentications=password,keyboard-interactive", "NumberOfPasswordPrompts=1")
	if strings.Contains(r.out, keyThere) {
		if r = runSSH(ctx, target, "exit", "", nil, "BatchMode=yes"); r.denied() {
			return &Error{Code: KeyRefused, Message: "it doesn't let the key in: " + r.why()}
		}
		return nil
	}
	if a.gave && !a.again && !a.more && !r.denied() && ctx.Err() == nil {
		return &Error{Code: KeyFailed, Message: r.why()}
	}
	return a.why(r)
}
