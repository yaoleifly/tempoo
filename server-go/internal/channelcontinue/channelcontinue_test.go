package channelcontinue

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/schema"
	"github.com/yetone/alma/server-go/internal/store"
)

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), store.DBFile)
	if _, err := schema.Migrate(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func exec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func thread(t *testing.T, db *sql.DB, id, title, updated, meta string) {
	t.Helper()
	exec(t, db, `INSERT INTO chat_threads (id, title, metadata, created_at, updated_at) VALUES (?, ?, ?, 'c', ?)`, id, title, meta, updated)
}

func message(t *testing.T, db *sql.DB, threadID, id, created, raw string) {
	t.Helper()
	exec(t, db, `INSERT INTO chat_messages (id, thread_id, depth, message, timestamp, created_at, updated_at) VALUES (?, ?, 0, ?, ?, ?, ?)`,
		id, threadID, raw, created, created, created)
}

func mapping(t *testing.T, db *sql.DB, platform, chat, user, threadID string, active int) {
	t.Helper()
	exec(t, db, `INSERT INTO channel_mappings (id, platform, external_chat_id, external_user_id, thread_id, is_active, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, 'c', 'u')`,
		platform+chat+user+threadID, platform, chat, user, threadID, active)
}

// seed: two desktop threads (d1 newer), a Telegram chat's own thread, a cron
// run, an archived thread, an empty one and an incognito one.
func seed(t *testing.T) *sql.DB {
	db := testDB(t)
	thread(t, db, "d1", "Trip plan", "2026-12-19T10:00:00.000Z", "{}")
	message(t, db, "d1", "d1-u", "2026-12-19T09:00:00.000Z", `{"role":"user","parts":[{"type":"text","text":"Plan a trip to Kyoto"}]}`)
	message(t, db, "d1", "d1-a", "2026-12-19T09:01:00.000Z", `{"role":"assistant","parts":[{"type":"text","text":"## Day one\n**Fushimi Inari** at dawn"}]}`)
	thread(t, db, "d2", "", "2026-12-18T10:00:00.000Z", "{}")
	message(t, db, "d2", "d2-u", "2026-12-18T09:00:00.000Z", `{"role":"user","parts":[{"type":"text","text":"hello there"}]}`)
	thread(t, db, "tg", "Telegram: me", "2026-12-19T12:00:00.000Z", "{}")
	message(t, db, "tg", "tg-u", "2026-12-19T12:00:00.000Z", `{"role":"user","parts":[{"type":"text","text":"hi"}]}`)
	mapping(t, db, "telegram", "42", "42", "tg", 1)
	thread(t, db, "cron", "⏰ Cron: daily", "2026-12-19T13:00:00.000Z", "{}")
	message(t, db, "cron", "cron-u", "2026-12-19T13:00:00.000Z", `{"role":"user","parts":[{"type":"text","text":"x"}]}`)
	thread(t, db, "arch", "Old", "2026-12-19T14:00:00.000Z", `{"gtdStatus":"archived"}`)
	message(t, db, "arch", "arch-u", "2026-12-19T14:00:00.000Z", `{"role":"user","parts":[{"type":"text","text":"x"}]}`)
	thread(t, db, "lane", "Room lane", "2026-12-19T14:30:00.000Z", `{"botLane":{"botId":"alma","roomThreadId":"d1"}}`)
	message(t, db, "lane", "lane-u", "2026-12-19T14:30:00.000Z", `{"role":"user","parts":[{"type":"text","text":"x"}]}`)
	thread(t, db, "empty", "Empty", "2026-12-19T15:00:00.000Z", "{}")
	thread(t, db, "incog", "Secret", "2026-12-19T16:00:00.000Z", "{}")
	exec(t, db, `UPDATE chat_threads SET is_incognito = 1 WHERE id = 'incog'`)
	message(t, db, "incog", "incog-u", "2026-12-19T16:00:00.000Z", `{"role":"user","parts":[{"type":"text","text":"x"}]}`)
	return db
}

func activeThread(t *testing.T, db *sql.DB, platform, chat, user string) (string, bool) {
	t.Helper()
	var id string
	var attached bool
	if err := db.QueryRow(`SELECT thread_id, attached FROM channel_mappings WHERE platform = ? AND external_chat_id = ? AND external_user_id = ? AND is_active = 1`,
		platform, chat, user).Scan(&id, &attached); err != nil {
		t.Fatal(err)
	}
	return id, attached
}

func TestContinueAttachesLatestDesktopThread(t *testing.T) {
	db := seed(t)
	ctx := context.Background()
	got, err := Run(ctx, db, ZH, "telegram", "42", "42", "", false, Who{})
	if err != nil {
		t.Fatal(err)
	}
	want := "✅ 已接上桌面对话: \"Trip plan\"\n上次：Day one\n换一个：/continue list"
	if got != want {
		t.Fatalf("reply = %q, want %q", got, want)
	}
	if id, attached := activeThread(t, db, "telegram", "42", "42"); id != "d1" || !attached {
		t.Fatalf("active = %s attached=%v", id, attached)
	}
	// The chat's own thread keeps its (now inactive) mapping; only one row is active.
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM channel_mappings WHERE platform = 'telegram' AND is_active = 1`).Scan(&n)
	if n != 1 {
		t.Fatalf("active rows = %d", n)
	}
	// The attached thread is still a desktop thread: it stays in the list.
	list, err := Recent(ctx, db, "telegram", "42", "42", Choices)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "d1" || !list[0].Current || list[1].ID != "d2" {
		t.Fatalf("list = %+v", list)
	}
	if !IsAttached(db, "d1") || IsAttached(db, "tg") {
		t.Fatal("IsAttached")
	}
}

func TestContinuePickAndList(t *testing.T) {
	db := seed(t)
	ctx := context.Background()
	got, err := Run(ctx, db, EN, "discord", "dm", "u1", "2", false, Who{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "✅ Continuing \"Untitled\" from the Alma app.\nLast: hello there"; got != want {
		t.Fatalf("reply = %q, want %q", got, want)
	}
	if id, _ := activeThread(t, db, "discord", "dm", "u1"); id != "d2" {
		t.Fatalf("active = %s", id)
	}
	for _, arg := range []string{"list", "9", "0", "1.5", "-1"} {
		got, err = Run(ctx, db, EN, "discord", "dm", "u1", arg, false, Who{})
		if err != nil {
			t.Fatal(err)
		}
		if want := "Recent conversations in the Alma app:\n\n1. Trip plan\n2. Untitled ✅\n\nSend /continue <number> to pick one."; got != want {
			t.Fatalf("%s: reply = %q, want %q", arg, got, want)
		}
	}
	// Re-attaching a thread the key had reuses its row.
	if _, err := Run(ctx, db, EN, "discord", "dm", "u1", "1", false, Who{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(ctx, db, EN, "discord", "dm", "u1", "2", false, Who{}); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM channel_mappings WHERE platform = 'discord'`).Scan(&n)
	if n != 2 {
		t.Fatalf("rows = %d", n)
	}
}

func TestContinueRefusesGroupsAndEmpty(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	got, _ := Run(ctx, db, ZH, "feishu", "oc_1", "group", "", true, Who{})
	if !strings.Contains(got, "私聊") {
		t.Fatalf("group reply = %q", got)
	}
	got, _ = Run(ctx, db, EN, "discord", "c", "group", "", true, Who{})
	if !strings.Contains(got, "direct message") {
		t.Fatalf("group reply = %q", got)
	}
	got, err := Run(ctx, db, ZH, "weixin", "o1", "o1", "", false, Who{})
	if err != nil || got != "Alma 桌面上还没有可以接着聊的对话。" {
		t.Fatalf("empty reply = %q %v", got, err)
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM channel_mappings`).Scan(&n)
	if n != 0 {
		t.Fatalf("rows = %d", n)
	}
}

func TestGistClampsAndFallsBackToUser(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	thread(t, db, "t", "T", "u", "{}")
	message(t, db, "t", "u1", "1", `{"role":"user","parts":[{"type":"text","text":"> quoted question"}]}`)
	if g, _ := Gist(ctx, db, "t"); g != "quoted question" {
		t.Fatalf("gist = %q", g)
	}
	long := strings.Repeat("长", 150)
	message(t, db, "t", "a1", "2", `{"role":"assistant","parts":[{"type":"tool-x"},{"type":"text","text":"`+long+`"}]}`)
	if g, _ := Gist(ctx, db, "t"); g != strings.Repeat("长", 100)+"…" {
		t.Fatalf("gist = %q", g)
	}
}

func TestSourceIsPlatform(t *testing.T) {
	for _, c := range []struct {
		source, platform string
		want             bool
	}{
		{"telegram", "telegram", true}, {"telegram-group", "telegram", true}, {"lark", "feishu", true},
		{"feishu", "lark", true}, {"discord", "discord", true}, {"weixin", "weixin", true},
		{"", "weixin", false}, {"", "", false}, {"desktop", "telegram", false}, {"telegram", "discord", false},
	} {
		if got := SourceIsPlatform(c.source, c.platform); got != c.want {
			t.Errorf("SourceIsPlatform(%q, %q) = %v", c.source, c.platform, got)
		}
	}
}

// A direct message opens the desktop's conversations only for the owner.
func TestContinueIsTheOwners(t *testing.T) {
	ctx := context.Background()
	ask := func(db *sql.DB, user string, w Who) (string, bool) {
		t.Helper()
		got, err := Run(ctx, db, ZH, "telegram", user, user, "list", false, w)
		if err != nil {
			t.Fatal(err)
		}
		opened := strings.Contains(got, "Trip plan")
		var n int
		_ = db.QueryRow(`SELECT COUNT(*) FROM channel_mappings WHERE external_user_id = ? AND attached = 1`, user).Scan(&n)
		if !opened && n != 0 {
			t.Fatalf("%s was refused and attached", user)
		}
		return got, opened
	}

	db := seed(t) // 42 wrote to the bot first
	for _, c := range []struct {
		name, user string
		w          Who
		want       bool
	}{
		{"the owner", "7", Who{Owner: "7", Key: "telegram_id"}, true},
		{"somebody else", "42", Who{Owner: "7", Key: "telegram_id"}, false},
		{"listed, but not the owner", "42", Who{Owner: "7", Listed: true}, false},
		{"owner unknown, listed", "9", Who{Listed: true}, true},
		{"owner unknown, wrote first", "42", Who{}, true},
		{"owner unknown, wrote later", "9", Who{Key: "telegram_id"}, false},
	} {
		if _, got := ask(db, c.user, c.w); got != c.want {
			t.Errorf("%s: opened = %v, want %v", c.name, got, c.want)
		}
	}
	got, _ := ask(db, "9", Who{Key: "telegram_id"})
	if !strings.Contains(got, `telegram_id: "9"`) {
		t.Errorf("the refusal does not say how to be known: %q", got)
	}

	// A group's row is nobody's: the first person is still the first.
	fresh := seed(t)
	exec(t, fresh, `UPDATE channel_mappings SET external_user_id = 'group'`)
	if _, ok := ask(fresh, "9", Who{}); !ok {
		t.Error("the first person to write directly was refused")
	}
}
