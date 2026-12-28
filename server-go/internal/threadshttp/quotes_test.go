package threadshttp

import (
	"reflect"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestQuotesOf(t *testing.T) {
	long := strings.Repeat("a", replyExcerptMax-2) + "😀 tail"
	for _, c := range []struct {
		name, meta string
		want       []Quote
	}{
		{"none", `{}`, nil},
		{"reply", `{"replyTo":{"messageId":"m1","threadId":"t","role":"assistant","excerpt":"a\nb"}}`, []Quote{{MessageID: "m1", Role: "assistant", Text: "a b"}}},
		{"own message", `{"replyTo":{"messageId":"m1","role":"user","excerpt":"a"}}`, []Quote{{MessageID: "m1", Role: "user", Text: "a"}}},
		{"no text in it", `{"replyTo":{"messageId":"m1"}}`, []Quote{{MessageID: "m1", Role: "assistant"}}},
		{"not saved yet", `{"replyTo":{"messageId":"optimistic-1","excerpt":"a"}}`, nil},
		{"one passage, no note: the reply", `{"replyTo":{"messageId":"m1","excerpt":"a"},"cites":[{"messageId":"m1","text":"longer a"}]}`, []Quote{{MessageID: "m1", Role: "assistant", Text: "a"}}},
		{"one passage with a note", `{"replyTo":{"messageId":"m1","excerpt":"a"},"cites":[{"messageId":"m1","text":"a","note":" why? "}]}`, []Quote{{MessageID: "m1", Role: "assistant", Text: "a", Note: "why?"}}},
		{"two passages", `{"replyTo":{"messageId":"m1","excerpt":"a"},"cites":[{"messageId":"m1","text":"a"},{"messageId":"m2","role":"user","text":"b"}]}`, []Quote{{MessageID: "m1", Role: "assistant", Text: "a"}, {MessageID: "m2", Role: "user", Text: "b"}}},
		{"cut inside an emoji", `{"replyTo":{"messageId":"m1","excerpt":"` + long + `"}}`, []Quote{{MessageID: "m1", Role: "assistant", Text: strings.Repeat("a", replyExcerptMax-2) + "😀…"}}},
	} {
		v, err := jsonx.Parse([]byte(c.meta))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		meta, _ := jsonx.AsObject(v)
		if got := QuotesOf(meta); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	if got := QuotesOf(nil); got != nil {
		t.Errorf("no metadata: %+v", got)
	}
}
