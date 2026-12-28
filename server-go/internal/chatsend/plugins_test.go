package chatsend

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/pluginchannels"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// yetone/alma#512: `alma send` reaches a plugin's chat by its one address.
func TestPluginChats(t *testing.T) {
	db := routetest.DB(t, schema)
	type sent struct {
		channel, chat, text string
		files               []pluginchannels.File
	}
	var got []sent
	var fail error
	reg := router.New("")
	(&Service{DB: func() *sql.DB { return db }, Plugin: func(_ context.Context, channel, chat, text string, files []pluginchannels.File) error {
		got = append(got, sent{channel, chat, text, files})
		return fail
	}}).Register(reg)
	pic := filepath.Join(t.TempDir(), "day.png")
	if err := os.WriteFile(pic, []byte("\x89PNG\r\n\x1a\n0000"), 0o600); err != nil {
		t.Fatal(err)
	}
	const chat = "/api/chat/plugin:onebot:qq%2F10001%2F42/"

	routetest.Obj(t, reg, http.MethodPost, chat+"send-text", `{"text":"**hi**"}`, 200)
	routetest.Obj(t, reg, http.MethodPost, "/api/chat/10001%2F42/send-text", `{"text":"two","platform":"plugin:onebot:qq"}`, 200)
	routetest.Obj(t, reg, http.MethodPost, chat+"send-photo", `{"filePath":"`+pic+`","caption":"today"}`, 200)
	if len(got) != 3 {
		t.Fatalf("%d sends", len(got))
	}
	for i, text := range []string{"**hi**", "two", "today"} {
		if g := got[i]; g.channel != "plugin:onebot:qq" || g.chat != "10001/42" || g.text != text {
			t.Errorf("send %d: %+v", i, g)
		}
	}
	if f := got[2].files; len(f) != 1 || f[0].Kind != pluginchannels.Image || f[0].Name != "day.png" || f[0].Path != pic {
		t.Errorf("the picture: %+v", f)
	}

	got = nil
	for _, c := range []struct{ path, body string }{
		{chat + "send-text", `{"text":" "}`},
		{chat + "send-photo", `{}`},
		{chat + "send-photo", `{"filePath":"day.png"}`},
		{chat + "send-document", `{"filePath":"` + pic + `.gone"}`},
		{"/api/chat/plugin:onebot:qq/send-text", `{"text":"hi"}`},
	} {
		if o := routetest.Obj(t, reg, http.MethodPost, c.path, c.body, 400); o.Val("error") == nil || o.Val("error") == "" {
			t.Errorf("%s %s: no reason given", c.path, c.body)
		}
	}
	if len(got) != 0 {
		t.Errorf("a bad request was sent: %+v", got)
	}

	fail = errors.New("the group is gone")
	if o := routetest.Obj(t, reg, http.MethodPost, chat+"send-text", `{"text":"hi"}`, 500); o.Val("error") != "the group is gone" {
		t.Errorf("a failed send: %v", o.Val("error"))
	}
}
