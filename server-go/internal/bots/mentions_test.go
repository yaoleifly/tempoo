package bots

import (
	"slices"
	"testing"
)

// mentionTeam is a room whose members carry Chinese names with an emoji, as
// people name them, beside names that begin with another's.
func mentionTeam() []BotProfile {
	return []BotProfile{
		{ID: "alma", Slug: "alma", Name: "Alma", Enabled: true},
		{ID: "chisel", Slug: "chisel", Name: "鏨子 ⚒️", Enabled: true},
		{ID: "architect", Slug: "architect", Name: "磐石 🪨", Enabled: true},
		{ID: "architect-2", Slug: "architect-2", Name: "磐石二号", Enabled: true},
		{ID: "pro", Slug: "pro", Name: "Alma Pro", Enabled: true},
		{ID: "stone", Slug: "stone", Name: "石", Enabled: true},
		{ID: "off", Slug: "off", Name: "鏨子助手", Enabled: false},
	}
}

func TestMentionByName(t *testing.T) {
	team := mentionTeam()
	for _, c := range []struct {
		text string
		want []string
	}{
		// As typed: the whole name, or the name without its emoji.
		{"@磐石 🪨 看下", []string{"architect"}},
		{"@磐石 看下", []string{"architect"}},
		{"@磐石🪨 看下", []string{"architect"}},
		{"@鏨子 ⚒️ 看下", []string{"chisel"}},
		// The same emoji without its variation selector.
		{"@鏨子 ⚒ 看下", []string{"chisel"}},
		// Chinese has no spaces around a name.
		{"@磐石你看下", []string{"architect"}},
		{"请@磐石看一下", []string{"architect"}},
		{"让@鏨子和@磐石一起看", []string{"chisel", "architect"}},
		{"@architect帮我看下", []string{"architect"}},
		{"麻烦@architect 看下", []string{"architect"}},
		{"＠磐石 看下", []string{"architect"}},
		// Punctuation of either width.
		{"@磐石；@鏨子…", []string{"architect", "chisel"}},
		{"**@磐石**", []string{"architect"}},
		// The longest name wins at one "@".
		{"@磐石二号 看下", []string{"architect-2"}},
		{"@architect-2 look", []string{"architect-2"}},
		{"@Alma Pro look", []string{"pro"}},
		{"@alma look", []string{"alma"}},
		// A bot that is off is not somebody else.
		{"@鏨子助手 看下", nil},
		// A name of one character needs its end marked.
		{"@石 看下", []string{"stone"}},
		{"@石头剪刀布", nil},
		// Not mentions.
		{"mail me@alma.dev", nil},
		{"npm i @alma/sdk", nil},
		{"https://x.com/@alma", nil},
		{"@almanac", nil},
		{"@alma_x @alma-x @alma@host", nil},
		{"磐石 看下", nil},
	} {
		if got := botIDs(ExtractMentionedBots(c.text, team, "", len(team), false)); !slices.Equal(got, c.want) {
			t.Errorf("%q names %v, want %v", c.text, got, c.want)
		}
	}
}

func TestMentionAll(t *testing.T) {
	team := append(mentionTeam(), BotProfile{ID: "star", Slug: "star", Name: "All Star", Enabled: true})
	for text, all := range map[string]bool{
		"@all 看下": true, "@all你们看下": true, "大家@all": true, "@All!": true,
		"@all-hands": false, "@allen": false, "@All Star 看下": false,
	} {
		if got := len(ExtractMentionedBots(text, team, "", len(team), false)) == len(team)-1; got != all {
			t.Errorf("%q names everyone = %v, want %v", text, got, all)
		}
	}
	if got := botIDs(ExtractMentionedBots("@All Star 看下", team, "", len(team), false)); !slices.Equal(got, []string{"star"}) {
		t.Errorf("@All Star names %v", got)
	}
}

// The speaker's own name still counts as a name: a bot that mentions itself
// does not call the one whose name its own begins with.
func TestMentionExcludesSpeaker(t *testing.T) {
	team := mentionTeam()
	if got := botIDs(ExtractMentionedBots("我是@磐石二号，@鏨子你来", team, "architect-2", 3, false)); !slices.Equal(got, []string{"chisel"}) {
		t.Errorf("named %v, want chisel", got)
	}
}

// In an outside group a bare name is enough, but not one that is only part
// of the name somebody mentioned.
func TestMentionBareName(t *testing.T) {
	team := []BotProfile{
		{ID: "a", Slug: "arch", Name: "磐石", Enabled: true},
		{ID: "b", Slug: "arch-two", Name: "磐石二号", Enabled: true},
	}
	for text, want := range map[string][]string{
		"磐石在吗":      {"a"},
		"@磐石二号 在吗":  {"b"},
		"@磐石二号 和磐石": {"b", "a"},
		"arch, ping": {"a"},
	} {
		if got := botIDs(ExtractMentionedBots(text, team, "", 2, true)); !slices.Equal(got, want) {
			t.Errorf("%q names %v, want %v", text, got, want)
		}
	}
}

// A room message that names one bot by its Chinese name wakes that bot, as
// "@developer" does.
func TestRoomRoutesChineseName(t *testing.T) {
	g := newGroupFixture(t)
	members := g.orch.memberProfiles(g.ctx, g.room)
	for i := range members {
		if members[i].ID == g.dev.ID {
			members[i].Name = "磐石 🪨"
		}
	}
	g.host.mu.Lock()
	g.host.smallFn = func(string, string) string { return `{"responseMode":"me"}` }
	g.host.mu.Unlock()
	for _, text := range []string{"@磐石 🪨 看下", "@磐石 看下", "@磐石你看下", "请@磐石看一下"} {
		if only := g.orch.routeRoomMessage(g.ctx, g.host, g.room, members, text, RoomLine{}); !slices.Equal(only, []string{g.dev.ID}) {
			t.Errorf("%q wakes %v, want %s alone", text, only, g.dev.ID)
		}
	}
	if only := g.orch.routeRoomMessage(g.ctx, g.host, g.room, members, "@all你们和@磐石看下", RoomLine{}); only != nil {
		t.Errorf("@all narrowed to %v", only)
	}
}
