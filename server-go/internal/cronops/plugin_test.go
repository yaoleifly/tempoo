package cronops

import (
	"context"
	"errors"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// yetone/alma#512: a scheduled task's result goes to a plugin's chat, and
// never to another platform when that fails.
func TestDeliverPlugin(t *testing.T) {
	body := func(target any) *jsonx.Object {
		b := jsonx.NewObject()
		b.Set("platform", "plugin:onebot:qq")
		b.Set("target", target)
		b.Set("text", "daily")
		return b
	}
	if _, err := (&Ops{}).deliver(body("10001/42")); err == nil || errors.Is(err, errDefer) {
		t.Error("delivered without plugin channels")
	}
	var got []string
	var fail error
	o := &Ops{Plugin: func(_ context.Context, channel, chat, text string) error {
		got = append(got, channel, chat, text)
		return fail
	}}
	if _, err := o.deliver(body("10001/42")); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != "plugin:onebot:qq" || got[1] != "10001/42" || got[2] != "daily" {
		t.Errorf("sent %q", got)
	}
	fail = errors.New("not allowed")
	if _, err := o.deliver(body("10001/42")); err == nil {
		t.Error("a failed push reads as delivered")
	}
}
