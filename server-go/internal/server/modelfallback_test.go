package server

import (
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestFallbackModels(t *testing.T) {
	read := func(s string) string {
		v, err := jsonx.Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(v)
		return strings.Join(fallbackModels(o), ",")
	}
	for in, want := range map[string]string{
		`{}`:                             "",
		`{"chat":null}`:                  "",
		`{"chat":{"fallbackModels":""}}`: "",
		`{"chat":{"fallbackModels":["a:1"," b:2 ","",3,"a:1"]}}`: "a:1,b:2",
	} {
		if got := read(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
	if fallbackModels(nil) != nil {
		t.Error("nil settings")
	}
}

func TestPickFallback(t *testing.T) {
	list := []string{"a:1", "plugin:x:m", "off:2", "b:2", "c:3"}
	enabled := []string{"a:1", "b:2", "c:3", "plugin:x:m"}
	for _, c := range []struct {
		tried, allowed []string
		want           string
	}{
		{nil, nil, "a:1"},
		{[]string{"a:1"}, nil, "b:2"},
		{[]string{"z:9", "a:1", "b:2"}, nil, "c:3"},
		{[]string{"a:1", "b:2", "c:3"}, nil, ""},
		{[]string{"a:1"}, []string{"a:1", "c:3"}, "c:3"},
		{[]string{"a:1"}, []string{"a:1"}, ""},
	} {
		if got := pickFallback(list, c.tried, enabled, c.allowed); got != c.want {
			t.Errorf("tried %v allowed %v: %q, want %q", c.tried, c.allowed, got, c.want)
		}
	}
}
