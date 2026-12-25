package feishubridge

import (
	"errors"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/feishu"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// G20b: the bot's text sends and reactions, run here through lark-cli the
// way FeishuBot does (feishu-bot.ts api / sendMessageWithOutcome /
// addReaction / removeReaction), with the send's bookkeeping in the group
// ledger. They are Go's while the ledger is, Go knows the bot's lark-cli
// profile and ALMA_NODE_FS_SEND is not set; otherwise each is the old
// 'bot' call. The photo and file sends stay Node's.
const EnvNodeSend = "ALMA_NODE_FS_SEND"

func (b *Bot) sendsInGo() bool {
	return b.ledger != nil && b.profileKnown && b.s.cfg.CLI != nil && inGo(EnvNodeSend)
}

// api is FeishuBot.api: `lark-cli <profile> api METHOD PATH --as bot`.
func (b *Bot) api(method, path string, params, data *jsonx.Object) (any, error) {
	args := append([]string{}, b.profile...)
	args = append(args, "api", method, path, "--as", "bot")
	if params != nil {
		args = append(args, "--params", jsonx.MarshalString(params))
	}
	if data != nil {
		args = append(args, "--data", jsonx.MarshalString(data))
	}
	res, err := b.s.cfg.CLI.Run(b.ctx, args, 60*time.Second, "", nil)
	if err != nil {
		return nil, err
	}
	return feishu.APIResult(res, "api "+method+" "+path)
}

func textContent(text string) string { return jsonx.MarshalString(obj("text", text)) }

// postMaxBytes is under the 30 KB a post's request may be (a text message
// may be 150 KB).
const postMaxBytes = 28 << 10

var mdHeading = lazyre.New(`^#{1,6}[ \t]+(.+?)[ \t#]*$`)

// mdContent is a reply as a post of one md element, which Feishu / Lark
// render (code blocks, bold, lists, links, quotes): sent as text, a
// reply's Markdown showed as its raw marks (Discord: closedai777). The md
// element has no headings: outside code fences a heading is a bold line.
// ok=false when it is too big for a post.
func mdContent(text string) (string, bool) {
	lines := strings.Split(text, "\n")
	fence := ""
	for i, l := range lines {
		t := strings.TrimLeft(l, " ")
		if fence == "" && (strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~")) {
			fence = t[:3]
			continue
		}
		if fence != "" {
			if strings.HasPrefix(t, fence) {
				fence = ""
			}
			continue
		}
		if m := mdHeading.FindStringSubmatch(l); m != nil {
			lines[i] = "**" + m[1] + "**"
		}
	}
	body := strings.Join(lines, "\n")
	el := obj("tag", "md", "text", body)
	c := jsonx.MarshalString(obj("zh_cn", obj("content", []any{[]any{el}})))
	return c, len(c) <= postMaxBytes
}

// sendChunk sends one chunk as a post, or as text when it is too big for
// one or the post is refused (a Markdown the md element will not take).
// inThread: a reply goes in replyTo's thread, opening one on a plain message.
func (b *Bot) sendChunk(chatID, replyTo, c string, inThread bool) (any, error) {
	send := func(msgType, content string) (any, error) {
		if replyTo != "" {
			body := obj("msg_type", msgType, "content", content)
			if inThread {
				body = obj("msg_type", msgType, "content", content, "reply_in_thread", true)
			}
			return b.api("POST", "/open-apis/im/v1/messages/"+replyTo+"/reply", nil, body)
		}
		return b.api("POST", "/open-apis/im/v1/messages", obj("receive_id_type", "chat_id"),
			obj("receive_id", chatID, "msg_type", msgType, "content", content))
	}
	if md, ok := mdContent(c); ok {
		d, err := send("post", md)
		var rej *feishu.RejectedError
		if err == nil || !errors.As(err, &rej) {
			return d, err
		}
		b.logf("sendMessage: post refused, sent as text: %v", err)
	}
	return send("text", textContent(c))
}

// goSend is sendMessageWithOutcome: ok=false when Node is to send it;
// topic is the thread the reply landed in, when it was sent in one.
func (b *Bot) goSend(chatID, text, replyTo string, inTopic bool) (messageID, delivery, topic string, ok bool) {
	if !b.sendsInGo() {
		return "", "", "", false
	}
	var chunks []string
	var line string
	if b.owned {
		// G21a: no Node to hand it to — a cut through a pair leaves U+FFFD.
		chunks, line = feishu.SplitTextLossy(text), chanops.Cut16Lossy(text, 200)
	} else {
		chunks, ok = feishu.SplitText(text)
		if !ok {
			return "", "", "", false
		}
		// The bookkeeping line is text.substring(0, 200); a cut through a pair
		// (a lone half Go cannot carry) leaves the send to Node.
		if line, ok = chanops.Cut16(text, 200); !ok {
			return "", "", "", false
		}
	}
	var sent any
	sentChunks := 0
	for i, c := range chunks {
		var d any
		var err error
		// Only the first chunk is a reply; the rest follow as plain
		// messages, except in a topic, where they all stay in it.
		if replyTo != "" && (i == 0 || inTopic) {
			d, err = b.sendChunk(chatID, replyTo, c, inTopic)
		} else {
			d, err = b.sendChunk(chatID, "", c, false)
		}
		if err != nil {
			b.logf("sendMessage error: %v", err)
			var rej *feishu.RejectedError
			if sentChunks == 0 && errors.As(err, &rej) {
				return str(sent), "failed", topic, true
			}
			return str(sent), "unknown", topic, true
		}
		sentChunks++
		if id := get(d, "message_id"); jsonx.Truthy(id) {
			sent = id
		}
		if t := str(get(d, "thread_id")); t != "" {
			topic = t
		}
	}
	b.ledger.reply(chatID, line, sent)
	return str(sent), "sent", topic, true
}

// addReaction is FeishuBot.addReaction: the reaction's id ("" for none).
func (b *Bot) addReaction(messageID, emojiType string) string {
	if !b.sendsInGo() {
		v, err := b.botCall("addReaction", messageID, emojiType)
		if err != nil {
			return ""
		}
		return str(v)
	}
	d, err := b.api("POST", "/open-apis/im/v1/messages/"+messageID+"/reactions", nil, obj("reaction_type", obj("emoji_type", emojiType)))
	if err != nil {
		b.logf("addReaction error: %v", err)
		return ""
	}
	return str(get(d, "reaction_id"))
}

// removeReaction is FeishuBot.removeReaction (errors are logged only).
func (b *Bot) removeReaction(messageID, reactionID string) {
	if !b.sendsInGo() {
		_, _ = b.botCall("removeReaction", messageID, reactionID)
		return
	}
	if _, err := b.api("DELETE", "/open-apis/im/v1/messages/"+messageID+"/reactions/"+reactionID, nil, nil); err != nil {
		b.logf("removeReaction error: %v", err)
	}
}
