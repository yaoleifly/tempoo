package telegram

import (
	"context"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/authbase"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
)

// Register adds the settings routes Go answers for Telegram.
func (rt *Runtime) Register(r *router.Registry) {
	r.Handle(http.MethodPost, "/api/settings/test-telegram", Group, true, rt.testTelegram)
	r.Handle(http.MethodPost, "/api/settings/detect-telegram-users", Group, false, detectTelegramUsers)
}

// testTimeout is the AbortSignal.timeout(10_000) on each of testTelegram's
// requests; its reason's message is what Node reports.
const testTimeout = 10 * time.Second

const timeoutAbortMessage = "The operation was aborted due to timeout"

var errDeferRoute = httpx.ErrDefer

// testFetch is one networkFetch of testTelegram with its own 10 s signal.
func (rt *Runtime) testFetch(method, u string, headers []providers.Header, body []byte) (*providers.FetchResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	res, err := rt.cfg.Fetch(ctx, "net", method, authbase.URL(u), headers, body)
	if err != nil && errors.Is(err, context.DeadlineExceeded) {
		return nil, errors.New(timeoutAbortMessage)
	}
	return res, err
}

func field(o *jsonx.Object, k string) any {
	if v, ok := o.Get(k); ok {
		return v
	}
	return authbase.Undefined
}

// testTelegram is server.ts testTelegram: getMe, the optional getUpdates
// discovery of a private chat, then a test sendMessage.
func (rt *Runtime) testTelegram(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	in, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return errDeferRoute
	}
	answer := func(fields ...any) error {
		o := jsonx.NewObject()
		for i := 0; i+1 < len(fields); i += 2 {
			authbase.Set(o, fields[i].(string), fields[i+1])
		}
		httpx.JSON(w, r, http.StatusOK, o)
		return nil
	}
	fail := func(err error) error { return answer("ok", false, "error", err.Error()) }

	botToken := field(in, "botToken")
	if !authbase.Truthy(botToken) {
		return answer("ok", false, "error", "Bot token is required")
	}
	token, isStr := botToken.(string)
	if !isStr {
		return errDeferRoute
	}
	base := APIBase + "bot" + token

	// Step 1: verify the token (a read: anything this port cannot answer
	// as Node does goes to Node).
	res, err := rt.testFetch(http.MethodGet, base+"/getMe", nil, nil)
	if errors.Is(err, providers.ErrUnportedFetch) {
		return errDeferRoute
	}
	if err != nil {
		return fail(err)
	}
	meData, parsed := res.JSON()
	if !parsed {
		return errDeferRoute
	}
	meOK, err := authbase.Get(meData, "ok")
	if err != nil {
		return fail(err)
	}
	if !authbase.Truthy(meOK) {
		desc, _ := authbase.Get(meData, "description")
		return answer("ok", false, "error", authbase.Or(desc, "Invalid bot token"))
	}
	bot, _ := authbase.Get(meData, "result")

	// Step 2: the target chat.
	target := field(in, "chatId")
	if !authbase.Truthy(target) && authbase.Truthy(field(in, "autoDiscover")) {
		res, err := rt.testFetch(http.MethodGet, base+"/getUpdates?limit=10&timeout=0", nil, nil)
		if errors.Is(err, providers.ErrUnportedFetch) {
			return errDeferRoute
		}
		if err == nil {
			if v, parsed := res.JSON(); parsed {
				if id, found := discoverPrivateChat(v); found {
					target = id
				}
			}
		}
	}

	// Step 3: the test message.
	if !authbase.Truthy(target) {
		return answer("ok", true, "bot", bot, "sendError", "No chat found. Send /start to the bot first, then try again.")
	}
	username, err := authbase.Get(bot, "username")
	if err != nil {
		return fail(err)
	}
	msg := jsonx.NewObject()
	msg.Set("chat_id", target)
	msg.Set("text", "✅ Alma test — @"+authbase.String(username)+" is working!")
	res, err = rt.testFetch(http.MethodPost, base+"/sendMessage", []providers.Header{{Name: "Content-Type", Value: "application/json"}}, jsonx.Marshal(msg))
	if errors.Is(err, providers.ErrUnportedFetch) {
		return errDeferRoute // nothing was sent yet
	}
	if err != nil {
		return fail(err)
	}
	sendData, parsed := res.JSON()
	if !parsed {
		// Deviation: V8's SyntaxError text is approximated.
		return fail(errors.New(jsonSyntaxMessage(res.Text())))
	}
	sendOK, err := authbase.Get(sendData, "ok")
	if err != nil {
		return fail(err)
	}
	if !authbase.Truthy(sendOK) {
		desc, _ := authbase.Get(sendData, "description")
		return answer("ok", true, "bot", bot, "sendError", authbase.Or(desc, "Failed to send test message"))
	}
	return answer("ok", true, "bot", bot, "messageSent", true)
}

// discoverPrivateChat is the getUpdates scan: the most recent update whose
// message is in a private chat. A TypeError on the way ends the scan (Node
// swallows discovery errors).
func discoverPrivateChat(upd any) (string, bool) {
	okv, err := authbase.Get(upd, "ok")
	if err != nil || !authbase.Truthy(okv) {
		return "", false
	}
	result, _ := authbase.Get(upd, "result")
	n := authbase.Number(authbase.Opt(result, "length"))
	if !(n > 0) {
		return "", false
	}
	for i := n - 1; i >= 0; i-- {
		el := element(result, i)
		m, err := authbase.Get(el, "message")
		if err != nil {
			return "", false
		}
		if t, _ := authbase.Opt(authbase.Opt(m, "chat"), "type").(string); t == "private" {
			chat, _ := authbase.Get(m, "chat")
			id, err := authbase.Get(chat, "id")
			if err != nil {
				return "", false
			}
			return authbase.String(id), true
		}
	}
	return "", false
}

// element is v[i] for the scan's index.
func element(v any, i float64) any {
	switch x := v.(type) {
	case []any:
		if i == math.Trunc(i) && i < float64(len(x)) {
			return x[int(i)]
		}
	case string:
		units := utf16Units(x)
		if i == math.Trunc(i) && i < float64(len(units)) {
			return string(rune(units[int(i)]))
		}
	case *jsonx.Object:
		val, _ := authbase.Get(x, jsonx.FormatNumber(i))
		return val
	}
	return authbase.Undefined
}

func utf16Units(s string) []uint16 {
	var out []uint16
	for _, r := range s {
		if r >= 0x10000 {
			r -= 0x10000
			out = append(out, uint16(0xD800+(r>>10)), uint16(0xDC00+(r&0x3FF)))
		} else {
			out = append(out, uint16(r))
		}
	}
	return out
}

// jsonSyntaxMessage approximates V8's JSON.parse SyntaxError message.
func jsonSyntaxMessage(text string) string {
	if strings.TrimFunc(text, jsonx.IsJSSpace) == "" {
		return "Unexpected end of JSON input"
	}
	return "Unexpected token in JSON: " + strconv.Quote(truncate(text, 32)) + " is not valid JSON"
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// --- detect-telegram-users ---

// jsSpace is JS's \s.
const jsSpace = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

var (
	reTelegramID  = lazyre.New(`telegram_id:` + jsSpace + `*"?([0-9]+)"?`)
	reDisplayName = lazyre.New(`display_name:` + jsSpace + `*"?([^"\n]+)"?`)
	reName        = lazyre.New(`name:` + jsSpace + `*"?([^"\n]+)"?`)
	reUsername    = lazyre.New(`username:` + jsSpace + `*"?([^"\n]+)"?`)
	reChatLog     = lazyre.New(`^([0-9]+)_`)
)

// usersMap is the route's Map: SameValueZero keys, insertion order.
type usersMap struct {
	keys  map[string]bool
	users []any
	n     int
}

func mapKey(v any, uniq *int) string {
	switch x := v.(type) {
	case string:
		return "s" + x
	case float64:
		if x == 0 {
			return "n0" // -0 and 0 are one key
		}
		return "n" + jsonx.FormatNumber(x)
	case bool:
		return "b" + strconv.FormatBool(x)
	}
	*uniq++
	return "o" + strconv.Itoa(*uniq) // an object is only itself
}

func (m *usersMap) has(k any) bool {
	switch k.(type) {
	case string, float64, bool:
		var u int
		return m.keys[mapKey(k, &u)]
	}
	return false
}

func (m *usersMap) set(k any, user *jsonx.Object) {
	m.keys[mapKey(k, &m.n)] = true
	m.users = append(m.users, user)
}

// errNodeReports is an error Node's catch would turn into {ok:false}: the
// route defers instead of reproducing its message.
var errNodeReports = errors.New("telegram: Node reports this error")

func detectTelegramUsers(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return httpx.ErrDefer
	}
	users, err := detectUsers(filepath.Join(home, ".config", "alma"))
	if err != nil {
		return httpx.ErrDefer
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	o.Set("users", users)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// readNames is fs.readdirSync's names (libuv sorts them with strcmp).
// On Windows libuv keeps the file system's order, and so does Readdirnames.
func readNames(dir string) ([]string, error) {
	if runtime.GOOS == "windows" {
		f, err := os.Open(dir)
		if err != nil {
			return nil, errNodeReports
		}
		defer f.Close()
		names, err := f.Readdirnames(-1)
		if err != nil {
			return nil, errNodeReports
		}
		return names, nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, errNodeReports
	}
	names := make([]string, len(ents))
	for i, e := range ents {
		names[i] = e.Name()
	}
	return names, nil
}

func detectUsers(alma string) ([]any, error) {
	m := &usersMap{keys: map[string]bool{}}

	// Source 1: people profiles with telegram_id.
	people := filepath.Join(alma, "people")
	if exists(people) {
		names, err := readNames(people)
		if err != nil {
			return nil, err
		}
		for _, file := range names {
			if !strings.HasSuffix(file, ".md") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(people, file))
			if err != nil {
				return nil, errNodeReports
			}
			content := jsonx.DecodeUTF8(data)
			tid := reTelegramID.FindStringSubmatch(content)
			if tid == nil || m.has(tid[1]) {
				continue
			}
			nameMatch := reDisplayName.FindStringSubmatch(content)
			if nameMatch == nil {
				nameMatch = reName.FindStringSubmatch(content)
			}
			firstName := ""
			if nameMatch != nil {
				firstName = jsonx.TrimJS(nameMatch[1])
			}
			if firstName == "" {
				firstName = strings.Replace(file, ".md", "", 1)
			}
			u := jsonx.NewObject()
			u.Set("id", tid[1])
			u.Set("firstName", firstName)
			if um := reUsername.FindStringSubmatch(content); um != nil {
				u.Set("username", jsonx.TrimJS(um[1]))
			}
			m.set(tid[1], u)
		}
	}

	// Source 2: the bot's state file (group histories carry userId).
	// Node swallows every error here, after what it added so far.
	stateFile := filepath.Join(alma, "groups", "telegram-state.json")
	if exists(stateFile) {
		if data, err := os.ReadFile(stateFile); err == nil {
			if state, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(data))); err == nil {
				addGroupHistory(m, state)
			}
		}
	}

	// Source 3: private chat logs.
	chats := filepath.Join(alma, "chats")
	if exists(chats) {
		names, err := readNames(chats)
		if err != nil {
			return nil, err
		}
		for _, file := range names {
			if !strings.HasSuffix(file, ".log") {
				continue
			}
			c := reChatLog.FindStringSubmatch(file)
			if c == nil || m.has(c[1]) {
				continue
			}
			u := jsonx.NewObject()
			u.Set("id", c[1])
			u.Set("firstName", "Chat "+c[1])
			m.set(c[1], u)
		}
	}
	if m.users == nil {
		return []any{}, nil
	}
	return m.users, nil
}

// addGroupHistory is source 2's loops; a TypeError ends them.
func addGroupHistory(m *usersMap, state any) {
	gh, err := authbase.Get(state, "groupHistory")
	if err != nil || !authbase.Truthy(gh) {
		return
	}
	var lists []any // Object.values(groupHistory)
	switch x := gh.(type) {
	case *jsonx.Object:
		for _, k := range x.Keys() {
			lists = append(lists, x.Val(k))
		}
	case []any:
		lists = x
	case string:
		for _, c := range x {
			lists = append(lists, string(c))
		}
	}
	for _, msgs := range lists {
		var items []any
		switch x := msgs.(type) {
		case []any:
			items = x
		case string:
			continue // its characters have no userId
		default:
			return // not iterable: TypeError
		}
		for _, msg := range items {
			userID, err := authbase.Get(msg, "userId")
			if err != nil {
				return
			}
			isBot, _ := authbase.Get(msg, "isBot")
			if !authbase.Truthy(userID) || authbase.Truthy(isBot) || m.has(userID) {
				continue
			}
			from, _ := authbase.Get(msg, "from")
			username, _ := authbase.Get(msg, "username")
			u := jsonx.NewObject()
			u.Set("id", userID)
			u.Set("firstName", authbase.Or(from, userID))
			authbase.Set(u, "username", username)
			m.set(userID, u)
		}
	}
}
