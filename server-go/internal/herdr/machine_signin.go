package herdr

// Herdr Core dials with BatchMode: a computer nobody has been to yet, or
// that knows only a password, it can't add. Alma says which of these it is,
// and with the person's word (its key is right, its password is this) sets
// ssh up for it first (X: @0x0000001b).

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/sshlogin"
)

// needsLogin: Herdr Core's own word for a computer that wants a password.
const needsLogin = "needs_login"

var (
	sshLook   = sshlogin.Look
	sshTrust  = sshlogin.Trust
	sshPutKey = sshlogin.PutKey
	// signInTimeout is for all ssh runs of one press; each has its own too.
	signInTimeout = 80 * time.Second
)

// addMachine adds target. With password this computer's key is put there
// first; hostKey is the fingerprint the person saw, of a computer that is
// new to this one.
func (s *Service) addMachine(ctx context.Context, target, name string, install bool, password, hostKey string) (any, error) {
	if s.Runtime == nil || s.Runtime.CoreSource == nil {
		return nil, unavailable("Herdr Core is not running")
	}
	if password != "" || hostKey != "" {
		if err := signIn(ctx, target, password, hostKey); err != nil {
			return nil, err
		}
	}
	var res any
	var err error
	if install {
		res, err = s.installMachine(ctx, target, name)
	} else {
		p := obj("target", target)
		if name != "" {
			p.Set("name", name)
		}
		res, err = s.machineCall("machine.add", p, machineAddTimeout)
	}
	if err == nil || !wantsSignIn(err) {
		return res, err
	}
	if password != "" { // the key signs in from here, but not from Herdr Core
		return nil, &sshlogin.Error{Code: sshlogin.KeyRefused, Message: err.Error()}
	}
	return nil, whatItWants(ctx, target, err)
}

func signIn(ctx context.Context, target, password, hostKey string) error {
	ctx, cancel := context.WithTimeout(ctx, signInTimeout)
	defer cancel()
	var err error
	if password == "" {
		err = sshTrust(ctx, target, hostKey)
	} else {
		err = sshPutKey(ctx, target, password, hostKey)
	}
	var e *sshlogin.Error
	if err != nil && !errors.As(err, &e) { // no ssh here, say
		return &sshlogin.Error{Code: sshlogin.KeyFailed, Message: err.Error()}
	}
	return err
}

// wantsSignIn is whether Herdr Core failed for want of a person: a password,
// or somebody to say that a computer seen for the first time is the right one.
func wantsSignIn(err error) bool {
	var e *RPCError
	return errors.As(err, &e) && (e.Code == needsLogin || strings.Contains(e.Message, "Host key verification failed"))
}

// whatItWants is failed, Herdr Core's word on target, told apart.
func whatItWants(ctx context.Context, target string, failed error) error {
	ctx, cancel := context.WithTimeout(ctx, signInTimeout)
	defer cancel()
	switch s := sshLook(ctx, target); {
	case s.Changed:
		return &sshlogin.Error{Code: sshlogin.HostChanged, Message: "its key isn't the one this computer knows"}
	case s.Password:
		return &sshlogin.Error{Code: needsLogin, Message: failed.Error(), Key: s.New}
	case s.New != nil && (s.In || s.Why != ""):
		// Why: another computer on the way is the new one.
		return &sshlogin.Error{Code: sshlogin.HostUnknown, Message: failed.Error(), Key: s.New}
	case !s.In && s.Why == "":
		return &sshlogin.Error{Code: sshlogin.PasswordOff, Message: "it signs in with keys only"}
	}
	return failed
}
