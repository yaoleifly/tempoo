package telegrambridge

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// With settings.telegram.allowedUserIds set, Go's own bot serves a group
// only once the owner or a listed user let it in there: they invited it,
// or they addressed it (an @mention, a reply to it). Anybody can add a bot
// to a group, so being in one says nothing about who asked for it. In a
// group that is open, everyone in it can talk to the bot. With no list,
// every group is open.

// groupGate is the open groups, kept in groups/allowed.json:
// {"seeded": true, "groups": [-100…]}.
type groupGate struct {
	path string

	mu     sync.Mutex
	seeded bool
	ids    []int64
	quiet  map[int64]bool // closed groups already logged
}

func groupGatePath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "alma", "groups", "allowed.json")
}

func newGroupGate(path string) *groupGate {
	g := &groupGate{path: path, quiet: map[int64]bool{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return g
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return g
	}
	g.seeded = get(v, "seeded") == true
	l, _ := get(v, "groups").([]any)
	for _, x := range l {
		if id := num(x); id != 0 && !slices.Contains(g.ids, id) {
			g.ids = append(g.ids, id)
		}
	}
	return g
}

func (g *groupGate) has(id int64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Contains(g.ids, id)
}

// set opens or closes a group; it reports whether that changed anything.
func (g *groupGate) set(id int64, open bool) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	i := slices.Index(g.ids, id)
	if (i >= 0) == open {
		return false, nil
	}
	if open {
		g.ids = append(g.ids, id)
		delete(g.quiet, id)
	} else {
		g.ids = slices.Delete(g.ids, i, i+1)
	}
	return true, g.saveLocked()
}

func (g *groupGate) saveLocked() error {
	if g.path == "" {
		return nil
	}
	ids := make([]any, len(g.ids))
	for i, id := range g.ids {
		ids[i] = float64(id)
	}
	if err := os.MkdirAll(filepath.Dir(g.path), 0o755); err != nil {
		return err
	}
	tmp := g.path + ".tmp"
	if err := os.WriteFile(tmp, jsonx.Marshal(obj("seeded", g.seeded, "groups", ids)), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, g.path)
}

// firstRefusal is true once per closed group (for the log).
func (g *groupGate) firstRefusal(id int64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	first := !g.quiet[id]
	g.quiet[id] = true
	return first
}

// gated reports whether the list of users is on.
func (b *Bot) gated() bool { return len(b.own.allowed) > 0 }

// trusted is the owner or a listed user.
func (b *Bot) trusted(userID int64) bool {
	id := strconv.FormatInt(userID, 10)
	return userID != 0 && (b.own.allowed[id] || id == b.ownerTelegramID())
}

func (b *Bot) openGroup(chatID int64, open bool, why string) {
	changed, err := b.own.gate.set(chatID, open)
	if err != nil {
		b.logf("group list not saved: %v", err)
	}
	if changed {
		b.logf("Group %d open=%v (%s)", chatID, open, why)
	}
}

// admitsGroup reports whether a group message is the bot's to read at all.
func (b *Bot) admitsGroup(msg any) bool {
	if !b.gated() {
		return true
	}
	chatID := num(get(msg, "chat", "id"))
	from := num(get(msg, "from", "id"))
	b.mu.Lock()
	botID := num(b.det.botID)
	botUsername := b.det.botUsername
	b.mu.Unlock()

	if members, ok := get(msg, "new_chat_members").([]any); ok && botID != 0 {
		for _, m := range members {
			if num(get(m, "id")) == botID {
				// An invite decides it anew: a group left and joined again is
				// the last inviter's.
				b.openGroup(chatID, b.trusted(from), "invited")
			}
		}
	}
	// A group that becomes a supergroup gets another id.
	if to := num(get(msg, "migrate_to_chat_id")); to != 0 && b.own.gate.has(chatID) {
		b.openGroup(to, true, "migrated")
	}
	if old := num(get(msg, "migrate_from_chat_id")); old != 0 && b.own.gate.has(old) {
		b.openGroup(chatID, true, "migrated")
	}
	if b.own.gate.has(chatID) {
		return true
	}
	text := or2(str(get(msg, "text")), str(get(msg, "caption")))
	addressed := botID != 0 && num(get(msg, "reply_to_message", "from", "id")) == botID ||
		botUsername != "" && strings.Contains(jsLower(text), "@"+jsLower(botUsername))
	if addressed && b.trusted(from) {
		b.openGroup(chatID, true, "addressed")
		return true
	}
	if b.own.gate.firstRefusal(chatID) {
		b.logf("Group %d is not served: neither the owner nor an allowed user invited or mentioned the bot there", chatID)
	}
	return false
}

// admitsCallback is the same for a pressed button: Telegram lets a client
// send any data for any message of the bot's.
func (b *Bot) admitsCallback(cq any) bool {
	if !b.gated() {
		return true
	}
	if chatID := num(get(cq, "message", "chat", "id")); chatID < 0 {
		return b.own.gate.has(chatID)
	}
	return b.own.allowed[strconv.FormatInt(num(get(cq, "from", "id")), 10)]
}

// admitsReaction is the same for a reaction (groups only: a private one
// goes nowhere).
func (b *Bot) admitsReaction(r any) bool {
	return !b.gated() || b.own.gate.has(num(get(r, "chat", "id")))
}

// seedGroups opens the groups the bot already talked in before there was a
// list of open groups, where the owner or a listed user is a member. Once:
// an answer that did not come leaves it for the next start.
func (b *Bot) seedGroups() {
	g := b.own.gate
	g.mu.Lock()
	seeded := g.seeded
	g.mu.Unlock()
	if seeded || !b.gated() || b.s.cfg.API == nil {
		return
	}
	users := make([]string, 0, len(b.own.allowed)+1)
	for id := range b.own.allowed {
		users = append(users, id)
	}
	if id := b.ownerTelegramID(); id != "" && !b.own.allowed[id] {
		users = append(users, id)
	}
	slices.Sort(users)
	complete := true
	for _, chatID := range loggedGroups() {
		for _, id := range users {
			if b.ctx.Err() != nil {
				return
			}
			uid, err := strconv.ParseInt(id, 10, 64)
			if err != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(b.ctx, 15*time.Second)
			v, err := b.s.cfg.API(ctx, b.own.token, "getChatMember", jsonx.Marshal(obj("chat_id", chatID, "user_id", uid)))
			cancel()
			if err != nil || num(get(v, "error_code")) == 429 {
				complete = false
				continue
			}
			if jsTruthy(get(v, "ok")) && isMember(get(v, "result")) {
				b.openGroup(chatID, true, "already used")
				break
			}
		}
	}
	if !complete {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.seeded = true
	if err := g.saveLocked(); err != nil {
		b.logf("group list not saved: %v", err)
	}
}

func isMember(m any) bool {
	switch str(get(m, "status")) {
	case "creator", "administrator", "member":
		return true
	case "restricted":
		return get(m, "is_member") == true
	}
	return false
}

// loggedGroups is the groups with logs under groups/.
func loggedGroups() []int64 {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(home, ".config", "alma", "groups"))
	if err != nil {
		return nil
	}
	var out []int64
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		id, err := strconv.ParseInt(strings.SplitN(e.Name(), "_", 2)[0], 10, 64)
		if err == nil && id < 0 && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}
