package app

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// A reply read once a drawing answers every part as reading it for each
// part did, whichever part is being written.
func TestMsgPassAnswersAlike(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	bits := []string{"plain words", "```go\nx := 1\n```", "```html\n<title>Page</title><html></html>\n```", "<artifact type=\"html\" title=\"T\">\n<p>a</p>\n</artifact>", "[Tool: Bash]", "```js\nunfinished", "\n---\n"}
	withArts := 0
	for n := 0; n < 3000; n++ {
		m := &api.Message{ID: fmt.Sprint("m", n)}
		m.Message.Role = "assistant"
		for i, k := 0, 1+r.Intn(7); i < k; i++ {
			pt := api.Part{Type: "text", Text: bits[r.Intn(len(bits))] + strings.Repeat(" more", r.Intn(3)), State: "done"}
			if r.Intn(3) == 0 {
				pt = api.Part{Type: "tool-Bash", ToolCallID: fmt.Sprint("t", i)}
			}
			m.Message.Parts = append(m.Message.Parts, pt)
		}
		last := len(m.Message.Parts) - 1
		if r.Intn(2) == 0 {
			m.Message.Parts[last].State = "streaming"
		}
		one, each := New(), New()
		end := one.msgPassFor(m)
		for i := range m.Message.Parts {
			live := i == last
			arts, text, draw, stream, ok := one.x1ArtWhole(m, i, live)
			arts2, text2, draw2, stream2, ok2 := each.x1ArtWhole(m, i, live)
			if !reflect.DeepEqual(arts, arts2) || text != text2 || draw != draw2 || stream != stream2 || ok != ok2 {
				t.Fatalf("message %d part %d live %v:\n once %q %v %v %v %v\n each %q %v %v %v %v", n, i, live, text, draw, stream, ok, arts, text2, draw2, stream2, ok2, arts2)
			}
			if len(arts) > 0 {
				withArts++
			}
		}
		end()
	}
	if withArts < 200 {
		t.Fatalf("only %d answers had artifacts", withArts)
	}
}

// Within one drawing the reply is read once; the next drawing reads it anew.
func TestMsgPassReadsOnce(t *testing.T) {
	m := &api.Message{ID: "once"}
	m.Message.Role = "assistant"
	m.Message.Parts = []api.Part{{Type: "text", Text: "```html\n<title>A</title><html></html>\n```", State: "done"}, {Type: "text", Text: "b", State: "done"}}
	a := New()
	end := a.msgPassFor(m)
	if _, _, _, _, ok := a.x1ArtWhole(m, 0, false); !ok {
		t.Fatal("no artifact found")
	}
	m.Message.Parts[0].Text = "plain"
	if _, _, _, _, ok := a.x1ArtWhole(m, 1, false); !ok {
		t.Error("the second part read the reply again")
	}
	inner := a.msgPassFor(&api.Message{ID: "sub"}) // a sub-agent's reply inside it
	inner()
	if a.msgPass.m != m {
		t.Error("a reply drawn inside another left it without its reading")
	}
	end()
	if a.msgPass.m != nil {
		t.Error("the reading outlived the drawing")
	}
	if _, _, _, _, ok := a.x1ArtWhole(m, 1, false); ok {
		t.Error("the next drawing kept the old reading")
	}
}
