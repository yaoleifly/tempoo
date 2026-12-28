package cronops

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/providers"
)

// ── deliver: goCronOp 'deliver' ──
//
// Telegram is sent here (cronSendToTelegram + cronDelivery.ts
// deliverTelegramCronResult, with the bare fetch the B19 wire makes for
// Node). Discord is sent through discord.Runtime (G13a), WeChat through the
// Go WeixinBot (G13b), unless their transports are Node's.

// TelegramFetch sends one Bot API request as Node's telegramBareFetch does
// through the B19 wire (providers.BareFetch, the test endpoint override
// applied); providers.ErrUnportedFetch defers.
type TelegramFetch func(ctx context.Context, method, url string, headers []providers.Header, body []byte) (*providers.FetchResult, error)

// telegramChunk is deliverTelegramCronResult's chunk size (UTF-16 units).
const telegramChunk = 4000

func (o *Ops) deliver(b *jsonx.Object) (*jsonx.Object, error) {
	switch b.Val("platform") {
	case "discord":
		return o.deliverDiscord(b)
	case "weixin":
		return o.deliverWeixin(b)
	case "dingtalk":
		return o.deliverDingtalk(b)
	case "feishu", "lark":
		// Never the Telegram send below: a Feishu/Lark chat id is not a
		// Telegram chat.
		return o.deliverFeishu(b)
	}
	if p, _ := b.Val("platform").(string); strings.HasPrefix(p, "plugin:") {
		return o.deliverPlugin(b, p)
	}
	if o.Telegram == nil {
		return nil, errDefer // the telegram group is Node's
	}
	text, ok := b.Val("text").(string)
	if !ok {
		return nil, errDefer
	}
	target := b.Val("target")
	switch t := target.(type) {
	case string:
	case float64:
		if math.IsInf(t, 0) || math.IsNaN(t) {
			return nil, errDefer
		}
	default:
		return nil, errDefer // JSON.stringify of anything else
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	token, err := o.telegramToken(ctx)
	if err != nil {
		return nil, err
	}
	url := "https://api.telegram.org/bot" + token + "/sendMessage"
	chunks := DeliveryChunks(text, telegramChunk)
	for i, chunk := range chunks {
		err := o.sendTelegram(url, target, chunk)
		if errors.Is(err, errDefer) {
			// Node (whose fetch the wire would have handed back) sends the
			// rest: the chunks of a suffix that starts on a chunk boundary
			// are the same chunks.
			rest := ""
			for _, c := range chunks[i:] {
				rest += c
			}
			b.Set("text", rest)
			return nil, errDefer
		}
		if err != nil {
			return nil, err
		}
	}
	return jsonx.NewObject(), nil
}

// deliverDiscord is cronSendToDiscord(b.target, b.text) (G13a).
func (o *Ops) deliverDiscord(b *jsonx.Object) (*jsonx.Object, error) {
	if o.Discord == nil {
		return nil, errDefer // the discord group (or its transport) is Node's
	}
	target, ok := b.Val("target").(string)
	text, ok2 := b.Val("text").(string)
	if !ok || !ok2 {
		return nil, errDefer
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	err := o.Discord(ctx, target, text)
	if err != nil && o.DiscordDefer != nil && errors.Is(err, o.DiscordDefer) {
		return nil, errDefer
	}
	if err != nil {
		return nil, err
	}
	return jsonx.NewObject(), nil
}

// deliverWeixin is cronSendToWeixin (weixinbridge.Service.CronSend, G13b):
// the target is the user id.
func (o *Ops) deliverWeixin(b *jsonx.Object) (*jsonx.Object, error) {
	if o.Weixin == nil {
		return nil, errDefer // the WeixinBot is Node's
	}
	target, ok := b.Val("target").(string)
	text, ok2 := b.Val("text").(string)
	if !ok || !ok2 {
		return nil, errDefer
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := o.Weixin(ctx, target, text); err != nil {
		return nil, err
	}
	return jsonx.NewObject(), nil
}

// deliverFeishu is cronSendToFeishu(brand, target, text).
func (o *Ops) deliverFeishu(b *jsonx.Object) (*jsonx.Object, error) {
	if o.Feishu == nil {
		return nil, errDefer // the Feishu/Lark bot is Node's
	}
	platform, _ := b.Val("platform").(string)
	target, ok := b.Val("target").(string)
	text, ok2 := b.Val("text").(string)
	if !ok || !ok2 {
		return nil, errDefer
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	handled, err := o.Feishu(ctx, platform, target, text)
	if !handled {
		return nil, errDefer
	}
	if err != nil {
		return nil, err
	}
	return jsonx.NewObject(), nil
}

// deliverPlugin sends a job's result to a chat of a plugin's channel.
func (o *Ops) deliverPlugin(b *jsonx.Object, channel string) (*jsonx.Object, error) {
	target, _ := b.Val("target").(string)
	text, ok := b.Val("text").(string)
	if target == "" || !ok {
		return nil, errors.New("Delivery to " + channel + " needs a chat")
	}
	if o.Plugin == nil {
		return nil, errors.New("Channels of plugins are not available here")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := o.Plugin(ctx, channel, target, text); err != nil {
		return nil, err
	}
	return jsonx.NewObject(), nil
}

// deliverDingtalk sends a job's result to a DingTalk chat.
func (o *Ops) deliverDingtalk(b *jsonx.Object) (*jsonx.Object, error) {
	target, ok := b.Val("target").(string)
	text, ok2 := b.Val("text").(string)
	if !ok || !ok2 || target == "" {
		return nil, errors.New("DingTalk delivery needs a chat id")
	}
	if o.Dingtalk == nil {
		return nil, errors.New("DingTalk bot not active")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := o.Dingtalk(ctx, target, text); err != nil {
		return nil, err
	}
	return jsonx.NewObject(), nil
}

// telegramToken is settings.telegram?.botToken, Node's error when unset.
func (o *Ops) telegramToken(ctx context.Context) (string, error) {
	if o.Settings == nil {
		return "", errDefer
	}
	st, err := o.Settings(ctx)
	if err != nil {
		return "", errDefer
	}
	var tok any
	if st != nil {
		if tg, ok := jsonx.AsObject(st.Val("telegram")); ok {
			tok = tg.Val("botToken")
		}
	}
	if !jsonx.Truthy(tok) {
		return "", errors.New("Telegram bot token not configured (Settings → Telegram)")
	}
	s, ok := tok.(string)
	if !ok {
		return "", errDefer
	}
	return s, nil
}

// sendTelegram is one sendMessage of deliverTelegramCronResult: the run
// succeeds only on Telegram's receipt.
func (o *Ops) sendTelegram(url string, chatID any, text string) error {
	body := jsonx.NewObject()
	body.Set("chat_id", chatID)
	body.Set("text", text)
	// AbortSignal.timeout(10_000)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := o.Telegram(ctx, "POST", url, []providers.Header{{Name: "Content-Type", Value: "application/json"}}, jsonx.Marshal(body))
	if errors.Is(err, providers.ErrUnportedFetch) {
		return errDefer
	}
	if err != nil {
		if ctx.Err() != nil {
			return errors.New("The operation was aborted due to timeout")
		}
		return err
	}
	if !res.OK() {
		return fmt.Errorf("Telegram delivery HTTP %d", res.Status)
	}
	v, ok := res.JSON()
	if !ok {
		// response.json()'s SyntaxError in Node; the message is V8's.
		return errors.New("Telegram delivery: the receipt is not JSON")
	}
	receipt, ok := jsonx.AsObject(v)
	if !ok || receipt.Val("ok") != true || !receipt.Has("result") {
		return errors.New("Telegram did not acknowledge message delivery")
	}
	var id float64
	result, ok := jsonx.AsObject(receipt.Val("result"))
	if ok {
		id, ok = result.Val("message_id").(float64)
	}
	if !ok || !safePositiveInt(id) {
		return errors.New("Telegram delivery has no valid message receipt")
	}
	return nil
}

func safePositiveInt(f float64) bool {
	return f > 0 && f == math.Trunc(f) && f <= 9007199254740991
}

// DeliveryChunks is cronDelivery.ts deliveryChunks: limit-sized UTF-16
// slices, never splitting a surrogate pair.
func DeliveryChunks(text string, limit int) []string {
	u := utf16.Encode([]rune(text))
	var out []string
	for off := 0; off < len(u); {
		end := min(off+limit, len(u))
		if last := u[end-1]; end < len(u) && last >= 0xd800 && last <= 0xdbff {
			end--
		}
		out = append(out, string(utf16.Decode(u[off:end])))
		off = end
	}
	return out
}
