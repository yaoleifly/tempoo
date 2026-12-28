package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/bots"
	"github.com/yetone/alma/server-go/internal/cron"
	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/threads"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

// A room renamed in the chat list kept its old name in Settings and in
// `alma room list` (Discord: jujuxia).
func TestRoomTakesTheNameItsChatIsGiven(t *testing.T) {
	db, dir := openBotsServerTestDB(t)
	t.Setenv("ALMA_USER_DATA_DIR", dir)
	s := &Server{cfg: Config{DataDir: dir}, db: db, Registry: router.New(""), Cron: &cron.Service{}}
	s.Threads = threads.New(func() string { return "" }, "", nil, nil, nil)
	s.Threads.EnableControls(&threads.Controls{Gen: &genreg.Registry{}, DB: s.DB})
	s.Threads.LocalHub = func() bool { return true }
	ths := &threadshttp.Service{DB: s.DB, ThreadSync: func(ctx context.Context, typ string, data any) error {
		return s.Threads.Broadcast(ctx, typ, data, nil)
	}}
	s.initBots(ths, nil)
	threadshttp.Register(s.Registry, ths)
	var told atomic.Int32
	s.Threads.OnBroadcast = func(frame []byte) {
		if strings.Contains(string(frame), `"room_state_changed"`) {
			told.Add(1)
		}
		s.Bots.ObserveThreadEvent(frame)
	}

	ctx := context.Background()
	if _, err := s.Bots.Registry.EnsureDefaultBot(ctx, "th_main"); err != nil {
		t.Fatal(err)
	}
	room, err := s.Bots.CreateRoom(ctx, bots.CreateRoomInput{Title: "Docs", MemberBotIDs: []string{bots.DefaultBotID}})
	if err != nil {
		t.Fatal(err)
	}
	put := func(path string, body map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest("PUT", path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		if err := s.Registry.Lookup(req).Handler(rec, req, raw, false); err != nil || rec.Code != 200 {
			t.Fatalf("PUT %s: %d %v %s", path, rec.Code, err, rec.Body.String())
		}
	}
	names := func() (inRoom, inChat string) {
		t.Helper()
		if err := db.QueryRow(`SELECT r.title, t.title FROM bot_rooms r JOIN chat_threads t ON t.id = r.thread_id WHERE r.thread_id = ?`, room.ThreadID).Scan(&inRoom, &inChat); err != nil {
			t.Fatal(err)
		}
		return
	}
	want := func(name string) {
		t.Helper()
		var r, c string
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if r, c = names(); r == name && c == name {
				return
			}
		}
		t.Fatalf("room %q, chat %q, want %q", r, c, name)
	}

	before := told.Load()
	put("/api/threads/"+room.ThreadID, map[string]any{"title": "Release notes"})
	want("Release notes")
	for end := time.Now().Add(5 * time.Second); told.Load() == before; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("clients weren't told that the room changed")
		}
	}

	// Renamed in Settings afterwards: that name stays, though a person once
	// typed the chat's.
	put("/api/rooms/"+room.ThreadID, map[string]any{"title": "Changelog"})
	put("/api/threads/"+room.ThreadID, map[string]any{"metadata": map[string]any{"pinned": true}})
	time.Sleep(50 * time.Millisecond)
	want("Changelog")

	// A name nobody typed isn't the room's.
	if _, err := db.Exec(`UPDATE chat_threads SET title = 'Hello there', metadata = json_remove(metadata, '$.titleByUser') WHERE id = ?`, room.ThreadID); err != nil {
		t.Fatal(err)
	}
	put("/api/threads/"+room.ThreadID, map[string]any{"metadata": map[string]any{"pinned": false}})
	time.Sleep(50 * time.Millisecond)
	if r, _ := names(); r != "Changelog" {
		t.Fatalf("the room took a generated name: %q", r)
	}

	// Renamed before this was there: put right at the next start.
	if _, err := db.Exec(`UPDATE chat_threads SET title = 'Weekly', metadata = json_set(metadata, '$.titleByUser', json('true')) WHERE id = ?`, room.ThreadID); err != nil {
		t.Fatal(err)
	}
	rooms, err := bots.NewOrchestrator(bots.NewRegistry(s.DB, dir)).ListRooms(ctx)
	if err != nil || len(rooms) != 1 || rooms[0].Title != "Weekly" {
		t.Fatalf("after a restart: %+v %v", rooms, err)
	}
}
