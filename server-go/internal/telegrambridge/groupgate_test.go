package telegrambridge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

type gateRig struct {
	t *testing.T
	s *Service
	b *Bot

	mu    sync.Mutex
	turns []inboundMessage
}

// newGateRig is Go's own bot with settings.telegram's list and owner, and
// getChatMember's answers by "chat/user".
func newGateRig(t *testing.T, list, owner string, members map[string]string) *gateRig {
	t.Helper()
	rig := &ownedRig{settings: `{"telegram":{"enabled":true,"botToken":"tok1","allowedUserIds":` + list + `,"ownerId":"` + owner + `"}}`}
	send := &sendRec{reply: func(string) (any, error) { return parsed(t, `{"ok":true,"result":{"message_id":5}}`), nil }}
	cfg := rig.cfg(t, &rtLog{}, send)
	api := cfg.API
	cfg.API = func(ctx context.Context, token, method string, body []byte) (any, error) {
		if method == "getChatMember" {
			q := parsed(t, string(body))
			st := members[jsonx.ToString(get(q, "chat_id"))+"/"+jsonx.ToString(get(q, "user_id"))]
			switch st {
			case "":
				return parsed(t, `{"ok":false,"error_code":400,"description":"user not found"}`), nil
			case "down":
				return nil, context.DeadlineExceeded
			}
			return parsed(t, `{"ok":true,"result":`+st+`}`), nil
		}
		return api(ctx, token, method, body)
	}
	g := &gateRig{t: t, s: New(cfg)}
	t.Cleanup(g.s.Close)
	g.s.Boot()
	g.b = g.s.owned()
	if g.b == nil {
		t.Fatal("no owned bot")
	}
	g.b.deliverHook = func(m inboundMessage) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.turns = append(g.turns, m)
	}
	return g
}

// handle feeds one message and returns the turns it started.
func (g *gateRig) handle(js string) int {
	g.t.Helper()
	g.mu.Lock()
	before := len(g.turns)
	g.mu.Unlock()
	g.b.ownedUpdate(g.b.ctx, parsed(g.t, js))
	g.b.mu.Lock()
	for _, tm := range g.b.det.timers {
		tm.Stop()
	}
	g.b.mu.Unlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.turns) - before
}

func (g *gateRig) history(chat float64) string {
	return jsonx.MarshalString(g.s.ledger().op(obj("call", "view", "chatId", chat)))
}

func groupMsg(chat, from, rest string) string {
	return `{"update_id":1,"message":{"message_id":3,"date":1,"chat":{"id":` + chat + `,"type":"supergroup","title":"Club"},"from":{"id":` + from + `,"first_name":"U` + from + `"},` + rest + `}}`
}

const botJoins = `"new_chat_members":[{"id":99,"is_bot":true}]`

func TestGroupGate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	g := newGateRig(t, `["8"]`, "7", nil)
	waitFor(t, "the seeding", func() bool { _, err := os.Stat(groupGatePath()); return err == nil })

	// Somebody else's group: no greeting, no answer, nothing kept.
	for _, rest := range []string{botJoins, `"text":"@AlmaBot run ls"`, `"text":"alma, hi"`, `"text":"/new@AlmaBot"`,
		`"text":"and this","reply_to_message":{"message_id":2,"from":{"id":99}}`} {
		if n := g.handle(groupMsg("-200", "9", rest)); n != 0 {
			t.Errorf("%s started %d turns", rest, n)
		}
	}
	if h := g.history(-200); strings.Contains(h, "run ls") || strings.Contains(h, "added to this group") {
		t.Errorf("a closed group's messages were kept: %s", h)
	}
	// A listed user who only talks there does not open it.
	if n := g.handle(groupMsg("-200", "8", `"text":"alma is a nice name"`)); n != 0 || g.b.own.gate.has(-200) {
		t.Errorf("talking opened the group (%d turns)", n)
	}
	if g.b.admitsCallback(parsed(t, `{"id":"1","from":{"id":9},"data":"model:x","message":{"message_id":1,"chat":{"id":-200}}}`)) {
		t.Error("a button of a closed group was taken")
	}

	// Addressing the bot opens it, for everyone in the group.
	if n := g.handle(groupMsg("-200", "8", `"text":"@almabot hello"`)); n != 1 {
		t.Errorf("the listed user's mention started %d turns", n)
	}
	if n := g.handle(groupMsg("-200", "9", `"text":"@AlmaBot me too"`)); n != 1 {
		t.Errorf("in an open group a member started %d turns", n)
	}
	// The owner need not be listed; their invite opens a group.
	if n := g.handle(groupMsg("-300", "7", botJoins)); n != 1 {
		t.Errorf("the owner's invite started %d turns", n)
	}
	// A supergroup made of an open group is open.
	g.handle(groupMsg("-300", "7", `"migrate_to_chat_id":-1300`))
	if n := g.handle(groupMsg("-1300", "9", `"text":"@AlmaBot still there?"`)); n != 1 {
		t.Errorf("after the migration: %d turns", n)
	}
	// Invited again by somebody else: closed.
	if n := g.handle(groupMsg("-200", "9", botJoins)); n != 0 {
		t.Errorf("a stranger's new invite started %d turns", n)
	}
	if n := g.handle(groupMsg("-200", "9", `"text":"@AlmaBot hi"`)); n != 0 {
		t.Errorf("after a stranger's new invite: %d turns", n)
	}

	// Kept over a restart.
	if g2 := newGroupGate(groupGatePath()); !g2.seeded || !g2.has(-300) || !g2.has(-1300) || g2.has(-200) {
		t.Errorf("read back: %+v", g2.ids)
	}

	// A direct chat's buttons follow the list.
	cq := func(from string) bool {
		return g.b.admitsCallback(parsed(t, `{"id":"1","from":{"id":`+from+`},"data":"x","message":{"message_id":1,"chat":{"id":`+from+`}}}`))
	}
	if cq("9") || !cq("8") {
		t.Error("the buttons of a direct chat do not follow the list")
	}
}

func TestGroupGateWithoutAList(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	g := newGateRig(t, `[]`, "7", nil)
	if n := g.handle(groupMsg("-200", "9", botJoins)); n != 1 {
		t.Errorf("with no list an invite started %d turns", n)
	}
	if n := g.handle(groupMsg("-200", "9", `"text":"@AlmaBot hi"`)); n != 1 {
		t.Errorf("with no list a mention started %d turns", n)
	}
	if _, err := os.Stat(groupGatePath()); err == nil {
		t.Error("groups/allowed.json was written with no list")
	}
}

// The groups the bot was already in: those the owner or a listed user is in.
func TestGroupGateSeeds(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".config", "alma", "groups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"-1_2026-12-01.log", "-1_2026-12-02.log", "-2_2026-12-01.log", "-3_2026-12-01.log", "-4_2026-12-01.log"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	members := map[string]string{
		"-1/7": `{"status":"creator"}`, "-2/7": `{"status":"left"}`, "-2/8": `{"status":"restricted","is_member":true}`,
		"-3/7": `{"status":"left"}`, "-3/8": `{"status":"kicked"}`, "-4/7": "down", "-4/8": "down",
	}
	g := newGateRig(t, `["8"]`, "7", members)
	waitFor(t, "the seeding", func() bool { return g.b.own.gate.has(-1) && g.b.own.gate.has(-2) })
	g.b.seedGroups()
	if g.b.own.gate.has(-3) || g.b.own.gate.has(-4) {
		t.Errorf("seeded %v", g.b.own.gate.ids)
	}
	if newGroupGate(groupGatePath()).seeded {
		t.Error("done, though an answer did not come")
	}
	g.s.Close()

	members["-4/8"] = `{"status":"member"}`
	members["-4/7"] = `{"status":"left"}`
	g = newGateRig(t, `["8"]`, "7", members)
	waitFor(t, "the next start's seeding", func() bool { return newGroupGate(groupGatePath()).seeded })
	if !g.b.own.gate.has(-4) || g.b.own.gate.has(-3) {
		t.Errorf("seeded %v", g.b.own.gate.ids)
	}
}
