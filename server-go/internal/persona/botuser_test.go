package persona

import (
	"path/filepath"
	"strings"
	"testing"
)

// A bot with a USER.md of its own reads that one, never the owner's: a bot
// answering a partner's WeChat called them by the owner's name (Discord:
// Grex).
func TestBotOwnUser(t *testing.T) {
	cfg := setup(t)
	put(t, filepath.Join(cfg, "USER.md"), "---\nname: \"Robin\"\n---\n- likes tea")
	botDir := filepath.Join(cfg, "bots", "bot_partner")
	ws := t.TempDir()
	put(t, filepath.Join(ws, "USER.md"), "---\nname: \"Project person\"\n---")
	r := req
	r.SoulPath = filepath.Join(botDir, "SOUL.md")
	r.WorkspacePath = ws
	load := func(r Request) *Context {
		t.Helper()
		c, err := Load(r)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	// None of its own: as before.
	if c := load(r); c.OwnerName != "Project person" || !strings.Contains(c.UserContext, "your owner/primary user") {
		t.Fatalf("no file of its own: %q %q", c.OwnerName, c.UserContext)
	}
	put(t, filepath.Join(botDir, "USER.md"), "  \n")
	if c := load(r); c.OwnerName != "Project person" {
		t.Fatalf("a blank file counted as its own: %q", c.OwnerName)
	}
	// Plain words, no name in front matter: nobody's name, and no setup
	// text, which would have it write the shared file.
	put(t, filepath.Join(botDir, "USER.md"), "Sam, my partner. Call them Sam.")
	c := load(r)
	if c.OwnerName != "the owner" || c.UserMdMissing || !strings.HasSuffix(c.UserContext, "\nSam, my partner. Call them Sam.") || !strings.Contains(c.UserContext, "the person you talk with") {
		t.Fatalf("its own: %q missing=%v %q", c.OwnerName, c.UserMdMissing, c.UserContext)
	}
	put(t, filepath.Join(botDir, "USER.md"), "---\nname: \"Sam\"\n---\nmy partner")
	if c = load(r); c.OwnerName != "Sam" || strings.Contains(c.UserContext, "Robin") {
		t.Fatalf("its own with a name: %q %q", c.OwnerName, c.UserContext)
	}
	// The default agent's SOUL.md sits beside the shared USER.md.
	r = req
	r.SoulPath = filepath.Join(cfg, "SOUL.md")
	if c = load(r); c.OwnerName != "Robin" || !strings.Contains(c.UserContext, "your owner/primary user") {
		t.Fatalf("the default agent: %q %q", c.OwnerName, c.UserContext)
	}
}
