package sshlogin

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

// ssh takes no password from its caller: it asks the program SSH_ASKPASS
// names. That program is this one again, and it asks the server that started
// ssh, over loopback: the password is in no argument, environment or file.

const (
	envAt    = "ALMA_SSH_ASKPASS_AT"
	envToken = "ALMA_SSH_ASKPASS_TOKEN"
)

type question struct{ Token, Prompt string }

type reply struct {
	OK     bool
	Answer string
}

// Askpass answers for ssh when ssh is what started this program, and says
// that it was. main calls it before anything else.
func Askpass() bool {
	at, token := os.Getenv(envAt), os.Getenv(envToken)
	if at == "" || token == "" {
		return false
	}
	if os.Getenv("SSH_ASKPASS_PROMPT") == "none" { // a notice, not a question
		return true
	}
	prompt := ""
	if len(os.Args) > 1 {
		prompt = os.Args[1]
	}
	r, err := askServer(at, question{token, prompt})
	if err != nil || !r.OK {
		os.Exit(1)
	}
	fmt.Println(r.Answer)
	return true
}

func askServer(at string, q question) (r reply, err error) {
	c, err := net.DialTimeout("tcp", at, 5*time.Second)
	if err != nil {
		return r, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	if err = json.NewEncoder(c).Encode(q); err != nil {
		return r, err
	}
	return r, json.NewDecoder(c).Decode(&r)
}

// serveAskpass answers what ssh asks until stop: env is what ssh is run with
// for it. answer runs for one question at a time.
func serveAskpass(ctx context.Context, answer func(prompt string) (string, bool)) (env []string, stop func(), err error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, nil, err
	}
	token := hex.EncodeToString(secret[:])
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	var mu sync.Mutex
	var open sync.WaitGroup
	open.Go(func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			open.Go(func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				var q question
				if json.NewDecoder(io.LimitReader(c, 64<<10)).Decode(&q) != nil ||
					subtle.ConstantTimeCompare([]byte(q.Token), []byte(token)) != 1 {
					return
				}
				mu.Lock()
				defer mu.Unlock()
				a, ok := answer(q.Prompt)
				_ = json.NewEncoder(c).Encode(reply{ok, a})
			})
		}
	})
	env = []string{envAt + "=" + l.Addr().String(), envToken + "=" + token, "SSH_ASKPASS=" + exe, "SSH_ASKPASS_REQUIRE=force"}
	if os.Getenv("DISPLAY") == "" { // an ssh before 8.4 asks only where there is one
		env = append(env, "DISPLAY=:0")
	}
	return env, func() { _ = l.Close(); open.Wait() }, nil
}
