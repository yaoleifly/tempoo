package bots

import (
	"bytes"
	"context"
	"database/sql"
	"image"
	"image/png"
	"testing"
)

// A bot keeps the whole reference to its picture. Every avatar used to be cut
// at 32 characters, which is shorter than a picture's (Discord: aike888).
func TestABotKeepsItsPicture(t *testing.T) {
	db, dir := migratedDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	ctx := context.Background()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 40, 40))); err != nil {
		t.Fatal(err)
	}
	id, err := reg.SavePicture(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	token := "f:shield:calm:" + id
	bot, err := reg.CreateBot(ctx, CreateBotInput{Name: "Pic", Avatar: &token})
	if err != nil {
		t.Fatal(err)
	}
	if bot.Avatar == nil || *bot.Avatar != token {
		t.Fatalf("made with %q", *bot.Avatar)
	}
	face := "f:squircle:focus"
	if bot, err = reg.UpdateBot(ctx, bot.ID, UpdateBotInput{Avatar: &face}); err != nil || *bot.Avatar != face {
		t.Fatalf("face: %v %v", bot, err)
	}
	if bot, err = reg.UpdateBot(ctx, bot.ID, UpdateBotInput{Avatar: &token}); err != nil || *bot.Avatar != token {
		t.Fatalf("changed to %q, %v", *bot.Avatar, err)
	}

	// One that was saved cut short has its picture again.
	cut := token[:32]
	if _, err := db.Exec(`UPDATE bots SET avatar = ? WHERE id = ?`, cut, bot.ID); err != nil {
		t.Fatal(err)
	}
	if bot, err = reg.GetBot(ctx, bot.ID); err != nil || *bot.Avatar != token {
		t.Errorf("read back as %q, %v", *bot.Avatar, err)
	}
	// Nothing is made up for a picture that isn't there.
	if got := reg.wholePicture("f:shield:calm:000000000000000000"); got != "f:shield:calm:000000000000000000" {
		t.Errorf("made up %q", got)
	}
	// Anything else is still kept short.
	if got := avatarToken("  f:shield:calm:" + id + "ff"); len(got) != 32 {
		t.Errorf("kept %q", got)
	}
}
