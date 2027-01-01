package cronops

import (
	"context"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// A reply somebody sent to the conversation by hand is posted without a
// notification; a routine's own result still brings one.
func TestPostSilent(t *testing.T) {
	var silent []bool
	o := &Ops{Post: func(ctx context.Context, threadID, text string, meta *jsonx.Object, replyTo any, cards []any) (any, error) {
		silent = append(silent, Silent(ctx))
		return "m1", nil
	}}
	for _, more := range [][]any{{"silent", true}, {"silent", false}, nil} {
		b := obj(append([]any{"threadId", "home", "text", "hi", "meta", jsonx.NewObject()}, more...)...)
		if out, err := o.post(context.Background(), b); err != nil || out.Val("id") != "m1" {
			t.Fatalf("post %v: %v %v", more, out, err)
		}
	}
	if len(silent) != 3 || !silent[0] || silent[1] || silent[2] {
		t.Fatalf("silent = %v, want [true false false]", silent)
	}
}
