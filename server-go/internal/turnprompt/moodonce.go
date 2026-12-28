package turnprompt

import "strings"

// emotionRulesHead is where mood's text stops saying how Alma feels and
// starts saying what to do with it.
const emotionRulesHead = "\n\nHOW TO USE (CRITICAL"

// splitMood is mood-once.ts's splitMood: how Alma feels right now, which
// every message says, and the rules about it, which the conversation says
// once (turnContext.ts `once` blocks). The rules are ~3,000 characters that
// stay the same for the whole conversation, and every message of the user
// carried them again (#745).
func splitMood(emotion, fatigue, selfie string) (state string, once []string) {
	add := func(tag, rules string) {
		if rules = strings.TrimSpace(rules); rules != "" {
			once = append(once, "<"+tag+">\n"+rules+"\n</"+tag+">")
		}
	}
	// The last one: a mood's own words come before it and may say anything.
	if i := strings.LastIndex(emotion, emotionRulesHead); i >= 0 {
		add("emotion_rules", emotion[i:])
		emotion = emotion[:i]
	}
	if i := strings.Index(fatigue, "/100)"); i >= 0 {
		i += len("/100)")
		if strings.HasPrefix(fatigue[i:], ".") {
			i++
		}
		add("fatigue_rules", fatigue[i:])
		fatigue = fatigue[:i]
	}
	add("selfie_album", selfie)
	return emotion + fatigue, once
}
