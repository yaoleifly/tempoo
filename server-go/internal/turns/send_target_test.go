//go:build !windows

package turns

import (
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// `alma send photo` goes to ALMA_CHAT_ID first: a turn the user sent in the
// app gets none though its thread is a channel's too, a turn from the
// channel, a schedule or a resume keeps it (Discord: fan, a photo asked for
// in the app went out to WeChat).
func TestBashChatIDOfTurnsSentInTheApp(t *testing.T) {
	said := func(source string) *string { return &source }
	for _, c := range []struct {
		name string
		set  func(tr *turn)
		want string
	}{
		{"from the app", func(tr *turn) { tr.p.GoEntered = &nodebridge.TurnEnteredFacts{} }, ""},
		{"from the app, entered by Node", func(tr *turn) {
			tr.p.NativeTools.AskUser = &nodebridge.TurnNativeAskUser{}
		}, ""},
		{"from WeChat", func(tr *turn) {
			tr.p.GoEntered = &nodebridge.TurnEnteredFacts{Source: "weixin", HasSource: true}
		}, "wx-1"},
		{"from WeChat, entered by Node", func(tr *turn) {
			tr.p.NativeTools.AskUser = &nodebridge.TurnNativeAskUser{Source: said("weixin")}
		}, "wx-1"},
		{"resumed", func(tr *turn) {
			tr.p.GoEntered = &nodebridge.TurnEnteredFacts{Source: "background-resume", HasSource: true}
		}, "wx-1"},
		{"not told", func(*turn) {}, "wx-1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tr, _, _ := newBashTestTurn(t)
			tr.p.NativeTools.Bash.ChatID = "wx-1"
			c.set(tr)
			v, err := runNative(t, tr, "Bash", bashIn("command", `echo "chat=[$ALMA_CHAT_ID] thread=[$ALMA_THREAD_ID]"`))
			if err != nil {
				t.Fatal(err)
			}
			out := v.(*jsjson.Object).GetString("stdout")
			if want := "chat=[" + c.want + "] thread=[thread1]"; !strings.Contains(out, want) {
				t.Errorf("printed %q, want %q", out, want)
			}
		})
	}
}
