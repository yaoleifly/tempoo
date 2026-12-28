package refs

import "strings"

// The @ picker's own words in the client's UI language (?lang=); mirrors
// electron/references/pickerLabels.ts. Without a language they stay as they
// always were (Chinese date names and crystal stages, raw type keys).
// An English UI showed 今天 / 本周 / 下周一 and 正式 / 休眠 (Discord: humorce).

func pickerLang(tag string) string {
	l := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(tag)), "_", "-")
	for _, k := range []string{"en", "zh", "ja", "ko"} {
		if l == k || strings.HasPrefix(l, k+"-") {
			return k
		}
	}
	return ""
}

var defaultDateQueries = []string{"今天", "本周", "下周一"}

var dateNames = map[string][]string{
	"en": {"Today", "This week", "Next Monday"},
	"zh": {"今天", "本周", "下周一"},
	"ja": {"今日", "今週", "来週の月曜日"},
	"ko": {"오늘", "이번 주", "다음 주 월요일"},
}

func defaultDateName(lang string, i int) string {
	if n, ok := dateNames[lang]; ok {
		return n[i]
	}
	return defaultDateQueries[i]
}

func exclusiveNote(lang string) string {
	switch lang {
	case "zh":
		return "（不含）"
	case "ja":
		return "（含まず）"
	case "ko":
		return " (미포함)"
	}
	return " (exclusive)"
}

type crystalWords struct {
	formal, seed, nucleus, dormant string
	types                          map[string]string
}

var crystalLabels = map[string]crystalWords{
	"": {formal: "正式", seed: "晶种", nucleus: "晶核", dormant: "休眠"},
	"en": {formal: "Formal", seed: "Seed", nucleus: "Nucleus", dormant: "Dormant",
		types: map[string]string{"entity": "Entity/Event", "concept": "Concept", "claim": "Claim", "process": "Process", "rule": "Rule", "project": "Project"}},
	"zh": {formal: "正式", seed: "晶种", nucleus: "晶核", dormant: "休眠",
		types: map[string]string{"entity": "实体／事件", "concept": "概念", "claim": "主张／论证", "process": "流程", "rule": "规则", "project": "项目／成果"}},
	"ja": {formal: "正式", seed: "晶種", nucleus: "晶核", dormant: "休眠",
		types: map[string]string{"entity": "実体／イベント", "concept": "概念", "claim": "主張", "process": "プロセス", "rule": "ルール", "project": "プロジェクト"}},
	"ko": {formal: "정식", seed: "시드", nucleus: "핵", dormant: "휴면",
		types: map[string]string{"entity": "대상/사건", "concept": "개념", "claim": "주장", "process": "절차", "rule": "규칙", "project": "프로젝트"}},
}
