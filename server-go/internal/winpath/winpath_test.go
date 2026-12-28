package winpath

import (
	"reflect"
	"testing"
)

func TestWiden(t *testing.T) {
	const old, codex = `C:\Windows`, `C:\Users\me\AppData\Local\Programs\OpenAI\Codex\bin`
	for _, c := range []struct{ name, cur, now, want string }{
		{"nothing read", old, "", old},
		{"the same", old, `c:\windows\`, old},
		{"one more, once, behind", old, codex + ";" + old + ";" + codex + `\;`, old + ";" + codex},
		{"no PATH of its own", "", old + ";" + codex, old + ";" + codex},
	} {
		if got := Widen(c.cur, c.now); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	env := []string{"A=1", "Path=" + old, "B=2"}
	if got := WidenEnv(env, codex); !reflect.DeepEqual(got, []string{"A=1", "Path=" + old + ";" + codex, "B=2"}) || env[1] != "Path="+old {
		t.Error(got, env)
	}
	if got := WidenEnv([]string{"A=1"}, codex); !reflect.DeepEqual(got, []string{"A=1"}) {
		t.Error(got)
	}
}
