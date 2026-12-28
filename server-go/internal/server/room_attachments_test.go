package server

import (
	"context"
	"testing"

	"github.com/yetone/alma/server-go/internal/bots"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestRoomLogAttachments(t *testing.T) {
	db, dir := openBotsServerTestDB(t)
	h := &serverBotHost{s: &Server{cfg: Config{DataDir: dir}, db: db}}
	if _, err := db.Exec(`INSERT INTO chat_threads (id, title, metadata, created_at, updated_at) VALUES ('room', 'Room', '{}', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	const image = `{"type":"file","mediaType":"image/png","filename":"shot.png","url":"http://localhost:23001/api/gallery/cache/shot.png"}`
	const file = `{"type":"file","mediaType":"text/plain","filename":"log.txt","url":"data:text/plain;base64,QQ=="}`
	for id, msg := range []string{
		`{"role":"user","parts":[{"type":"text","text":"look"},` + image + `]}`,
		`{"role":"user","parts":[` + image + `]}`,
		`{"role":"assistant","parts":[{"type":"reasoning","text":"private"},` + file + `]}`,
		`{"role":"assistant","parts":[{"type":"text","text":"(no output)"}]}`,
	} {
		if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES (?, 'room', ?, 0, ?, 1, '{}', 1, 1)`, id, id, msg); err != nil {
			t.Fatal(err)
		}
	}
	lines := h.RoomLog(context.Background(), "room", 10)
	if len(lines) != 3 || lines[0].Text != "look" || lines[1].Text == "" || lines[2].Kind != "bot" {
		t.Fatalf("want captioned image, image-only message and bot file, got %+v", lines)
	}
	for i, attachment := range []string{image, image, file} {
		msg := botLaneUserMessage(bots.StartBotTurnOpts{UserText: lines[i].Text, FileParts: lines[i].FileParts})
		want := `{"role":"user","parts":[{"type":"text","text":"` + lines[i].Text + `"},` + attachment + `]}`
		if got := jsonx.MarshalString(msg); got != want {
			t.Errorf("lane message %d = %s, want %s", i, got, want)
		}
	}
}
