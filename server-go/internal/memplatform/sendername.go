package memplatform

import "strings"

var tagBreakers = strings.NewReplacer("[", "(", "]", ")", "\r", " ", "\n", " ")

// SenderName is a display name safe to write into a message's
// "[From: name (@user) [id:N] [msg:M]]" tag. Anyone may pick their own name,
// and "Ann [id:42]" read as user 42: their words were filed as 42's, and the
// owner is told apart by that id alone. Mirrors senderTagName in
// electron/channels/memory-platform.ts.
func SenderName(name string) string { return tagBreakers.Replace(name) }
