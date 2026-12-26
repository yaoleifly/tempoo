// Package memplatform names the platform of a memory namespace.
package memplatform

import "github.com/yetone/alma/server-go/internal/lazyre"

var snowflake = lazyre.New(`^[0-9]{17,}$`)

// ForID is the platform of a memory namespace
// ("platform:userId") when the chat has no channel mapping to name it, from
// the shape of the [id:N] tag alone. The Bots & Rooms Discord bots tag their
// messages but map no chat, and every such id was filed under Telegram
// (Discord: 慕慕珍珍). A Discord id is a snowflake of 17 digits or more; a
// Telegram user id is far shorter. Mirrors electron/channels/memory-platform.ts.
func ForID(mapped, id string) string {
	if mapped != "" {
		return mapped
	}
	if snowflake.MatchString(id) {
		return "discord"
	}
	return "telegram"
}
