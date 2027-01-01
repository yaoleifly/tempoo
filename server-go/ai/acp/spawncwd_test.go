package acp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai/jsjson"
)

// An SSH project's agent is ssh, started in a folder here, while the session
// keeps the host's path (Discord: tovelo).
func TestSpawnCwdStartsTheProcessElsewhere(t *testing.T) {
	stop := errors.New("stop")
	for _, tc := range []struct{ spawnCwd, want string }{{"/Users/me", "/Users/me"}, {"", "/home/me/proj"}} {
		var got string
		m := NewProvider(Settings{
			Command: "ssh", Session: jsjson.Obj("cwd", "/home/me/proj"), SpawnCwd: tc.spawnCwd,
			Spawn: func(_ string, _ []string, cwd string, _ []string, _ io.Writer) (*AgentProcess, error) {
				got = cwd
				return nil, stop
			},
		}).Call()
		if err := m.ConnectClient(context.Background()); !errors.Is(err, stop) {
			t.Fatalf("err = %v", err)
		}
		if got != tc.want {
			t.Errorf("SpawnCwd %q: spawned in %q, want %q", tc.spawnCwd, got, tc.want)
		}
		if cwd := m.sessionCwd(false); cwd != "/home/me/proj" {
			t.Errorf("session cwd = %q", cwd)
		}
	}
}

// What comes first reaches the process ahead of the protocol, once for every
// process started; the protocol's own writes are counted as they are.
func TestStdinFirstGoesAheadOfTheProtocol(t *testing.T) {
	for _, first := range []string{"", "export A='1'\n"} {
		var in bytes.Buffer
		m := NewProvider(Settings{
			Command: "ssh", Session: jsjson.Obj("cwd", "/home/me/proj"), StdinFirst: first,
			Spawn: func(string, []string, string, []string, io.Writer) (*AgentProcess, error) {
				in.Reset()
				return &AgentProcess{Stdout: io.NopCloser(strings.NewReader("")), Stdin: nopWriteCloser{&in}}, nil
			},
		}).Call()
		for range 2 {
			_ = m.ConnectClient(context.Background()) // ends: the agent says nothing
			if got := in.String(); !strings.HasPrefix(got, first+`{"jsonrpc":"2.0"`) || strings.Count(got, "export") != strings.Count(first, "export") {
				t.Errorf("first %q: the process read %q", first, got)
			}
			m.ForceCleanup()
		}
	}
	var out bytes.Buffer
	w := &firstWriter{w: &out, first: "first\n"}
	for _, p := range []string{"one\n", "two\n"} {
		if n, err := w.Write([]byte(p)); n != len(p) || err != nil {
			t.Errorf("wrote %d, %v", n, err)
		}
	}
	if out.String() != "first\none\ntwo\n" {
		t.Errorf("got %q", out.String())
	}
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
