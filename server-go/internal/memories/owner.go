package memories

import (
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// userProfile is ~/.config/alma/USER.md, whose front matter holds the
// owner's ids on each platform; tests swap it.
var userProfile = func() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "alma", "USER.md")
}

var feishuIDRe = lazyre.New(`feishu_id:\s*"?([^"\s]+)"?`)

// ownerIDs are the owner's user ids ("platform:id"), as the channel bridges
// know them: USER.md's, and Settings → Telegram's owner where it has none.
func ownerIDs(db *sql.DB) []string {
	var ids []string
	raw, _ := os.ReadFile(userProfile())
	if fm := frontmatterRe.FindStringSubmatch(string(raw)); fm != nil {
		if m := telegramIDRe.FindStringSubmatch(fm[1]); m != nil {
			ids = append(ids, "telegram:"+m[1])
		}
		if m := discordIDRe.FindStringSubmatch(fm[1]); m != nil {
			ids = append(ids, "discord:"+m[1])
		}
		if m := feishuIDRe.FindStringSubmatch(fm[1]); m != nil {
			ids = append(ids, "feishu:"+m[1])
		}
	}
	if !slices.ContainsFunc(ids, onPlatform("telegram")) {
		v, _ := toolmodel.Setting(db, "telegram", "ownerId")
		if n, ok := v.(float64); ok {
			v = jsonx.FormatNumber(n)
		}
		if id, _ := v.(string); id != "" {
			ids = append(ids, "telegram:"+id)
		}
	}
	return ids
}

func onPlatform(platform string) func(string) bool {
	return func(id string) bool { return strings.HasPrefix(id, platform+":") }
}

// guest reports whether the people of a channel turn (users, "platform:id")
// may not change the owner's memories. The memories of no user are the
// owner's, and everybody's chats find them: "forget what you know about the
// house", said by anyone in a group, used to delete the owner's own.
//
// Where the owner is known on the platform, everyone else is a guest. Where
// not, a group's members all are; a private chat keeps its say, since it is
// most likely the owner who set the bot up and never told it who they are.
func guest(users, owners []string, group bool) bool {
	for _, u := range users {
		mine := false
		for _, id := range linkedUserIDs(u) {
			mine = mine || slices.Contains(owners, id)
		}
		if mine {
			continue
		}
		platform, _, _ := strings.Cut(u, ":")
		if group || slices.ContainsFunc(owners, onPlatform(platform)) {
			return true
		}
	}
	return false
}
