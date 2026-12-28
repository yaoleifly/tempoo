package chatsend

import (
	"errors"
	"log"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/pluginchannels"
	"github.com/yetone/alma/server-go/internal/router"
)

// pluginKinds are the files a chat of a plugin's channel takes (#512), by
// the route that sends one. Music is a plain file there: a voice message is
// something somebody said.
var pluginKinds = map[string]string{
	"photo":    pluginchannels.Image,
	"document": pluginchannels.Plain,
	"video":    pluginchannels.Video,
	"voice":    pluginchannels.Voice,
	"audio":    pluginchannels.Plain,
}

// pluginChat is the chat of a plugin's channel a request names: the one
// address `plugin:<plugin>:<channel>/<chat>` (what ALMA_CHAT_ID carries), or
// the channel as the platform beside the chat.
func pluginChat(r *http.Request, in *jsonx.Object) (channel, chat string, ok bool) {
	id := router.Param(r, "chatId")
	if in != nil {
		if p, _ := in.Val("platform").(string); strings.HasPrefix(p, pluginPrefix) && !strings.HasPrefix(id, pluginPrefix) {
			id = pluginchannels.Address(p, id)
		}
	}
	if !strings.HasPrefix(id, pluginPrefix) {
		return "", "", false
	}
	channel, chat, _ = pluginchannels.SplitAddress(id)
	return channel, chat, true
}

const pluginPrefix = "plugin:"

// plugin sends to a chat of a plugin's channel. No bot is asked: the plugin
// is, through Go's own list of the chats the user allowed.
func (s *Service) plugin(w http.ResponseWriter, r *http.Request, in *jsonx.Object, channel, chat, kind string) error {
	bad := func(why string) error {
		httpx.Error(w, r, http.StatusBadRequest, why)
		return nil
	}
	if channel == "" || chat == "" {
		return bad("Invalid chatId: a plugin's chat is plugin:<plugin>:<channel>/<chat>, as Settings → Channels shows it")
	}
	if s.Plugin == nil {
		return bad("Channels of plugins are not available here")
	}
	var text string
	var files []pluginchannels.File
	if kind == "text" {
		if text, _ = in.Val("text").(string); strings.TrimSpace(text) == "" {
			return bad("text required")
		}
	} else {
		path, _ := in.Val("filePath").(string)
		if path == "" {
			return bad("filePath required")
		}
		if !filepath.IsAbs(path) {
			return bad("filePath must be absolute: " + path)
		}
		f, err := pluginchannels.FileFor(pluginKinds[kind], path)
		if err != nil {
			return bad("Cannot read the file: " + err.Error())
		}
		files = []pluginchannels.File{f}
		text, _ = in.Val("caption").(string)
	}
	if err := s.Plugin(r.Context(), channel, chat, text, files); err != nil {
		if r.Context().Err() != nil {
			return nil
		}
		var asked *pluginchannels.ErrPush
		if errors.As(err, &asked) {
			return bad(err.Error())
		}
		log.Printf("[chat-send] %s %s: %v", channel, kind, err)
		httpx.Error(w, r, http.StatusInternalServerError, err.Error())
		return nil
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}
