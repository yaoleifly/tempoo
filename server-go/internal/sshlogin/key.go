package sshlogin

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/remotehosts"
)

// config is what ssh makes of a target (`ssh -G`), ~/.ssh/config included.
type config struct {
	user, host string
	jumps      bool // it is reached through another computer
	keys       []string
	agent      string // IdentityAgent
}

func tool(ctx context.Context, stdin string, env []string, name string, args ...string) ran {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), env...)
	return finish(cmd, stdin)
}

func configOf(ctx context.Context, target string) (config, error) {
	r := tool(ctx, "", nil, remotehosts.SSHBin(), append(slices.Clone(configArgs), "-G", "--", sshTarget(target))...)
	if r.err != nil {
		return config{}, &Error{Code: Unreachable, Message: r.why()}
	}
	return parseConfig(r.out), nil
}

func parseConfig(out string) (c config) {
	alias := ""
	for l := range strings.Lines(out) {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		switch strings.ToLower(k) {
		case "user":
			c.user = v
		case "hostname":
			c.host = v
		case "hostkeyalias":
			alias = v
		case "proxyjump", "proxycommand":
			c.jumps = c.jumps || v != "" && v != "none"
		case "identityfile":
			if p := homePath(v); v != "none" && !slices.Contains(c.keys, p) {
				c.keys = append(c.keys, p)
			}
		case "identityagent":
			c.agent = v
		}
	}
	if alias != "" {
		c.host = alias
	}
	return c
}

func homePath(p string) string {
	p = strings.Trim(p, `"`)
	home, _ := os.UserHomeDir()
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return strings.ReplaceAll(p, "%d", home)
}

// names is whether prompt is the target's own question. ssh puts who asks in
// front of what a computer says; one on the way there must not be told the
// password of the one behind it.
func (c config) names(prompt string) bool {
	if !c.jumps {
		return true
	}
	who := strings.ToLower(c.user[:min(len(c.user), 30)] + "@" + c.host[:min(len(c.host), 128)])
	p := strings.ToLower(strings.TrimSpace(prompt))
	return strings.HasPrefix(p, "("+who+") ") || strings.HasPrefix(p, who+"'s password")
}

// ownKey is the public half of a key ssh signs in to c with, without a
// question; one is made when this computer has none.
func (c config) ownKey(ctx context.Context) (string, error) {
	keys := slices.Clone(c.keys)
	slices.SortStableFunc(keys, func(a, b string) int { return keyRank(a) - keyRank(b) })
	locked, broken := false, ""
	for _, k := range keys {
		if _, err := os.Stat(k); err != nil {
			continue
		}
		if strings.HasSuffix(k, "_sk") { // wants a finger on it each time
			locked = true
			continue
		}
		r := tool(ctx, "", nil, "ssh-keygen", "-y", "-P", "", "-f", k)
		if pub := keyLine(r.out); r.err == nil && pub != "" {
			return pub, nil
		}
		if strings.Contains(r.errs, "passphrase") {
			locked = true
		} else {
			broken = r.why()
		}
	}
	var env []string
	if c.agent != "" && c.agent != "SSH_AUTH_SOCK" {
		env = []string{"SSH_AUTH_SOCK=" + homePath(c.agent)}
	}
	if c.agent != "none" {
		if pub := keyLine(tool(ctx, "", env, "ssh-add", "-L").out); pub != "" {
			return pub, nil
		}
	}
	switch {
	case locked:
		return "", &Error{Code: KeyLocked, Message: "this computer's SSH key has a passphrase"}
	case broken != "":
		return "", &Error{Code: KeyFailed, Message: broken}
	case len(keys) == 0:
		return "", &Error{Code: KeyFailed, Message: "~/.ssh/config names no key"}
	}
	return newKey(ctx, keys[0])
}

// keyRank puts the kind of key ssh makes today first.
func keyRank(path string) int {
	if filepath.Base(path) == "id_ed25519" {
		return 0
	}
	return 1
}

func keyLine(out string) string {
	for l := range strings.Lines(out) {
		l = strings.TrimSpace(l)
		if kind, _, _ := strings.Cut(l, " "); (strings.HasPrefix(kind, "ssh-") || strings.HasPrefix(kind, "ecdsa-")) && !strings.Contains(kind, "-cert-") {
			return l
		}
	}
	return ""
}

func newKey(ctx context.Context, path string) (string, error) {
	fail := func(why string) (string, error) { return "", &Error{Code: KeyFailed, Message: why} }
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fail(err.Error())
	}
	if r := tool(ctx, "", nil, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", path); r.err != nil {
		return fail(r.why())
	}
	b, err := os.ReadFile(path + ".pub")
	if err != nil {
		return fail(err.Error())
	}
	return strings.TrimSpace(string(b)), nil
}
