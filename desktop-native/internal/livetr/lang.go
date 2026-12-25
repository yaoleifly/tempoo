package livetr

// What language a block is in, and whether it is worth asking for: a port
// of electron/live-translate.ts (proseOf, detectLiveLang, shouldTranslate),
// held to its test table by lang_test.go. The server makes the same
// decision on every block it is sent and stays the authority; the client
// makes it first so a block already in the target language is never asked
// for, and so never shows as being translated while the others are.

import (
	"strings"
	"unicode"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// Lang is a block's language: "zh" is Chinese with nothing that tells
// Simplified from Traditional, "none" a block with nothing to translate
// (code, a command, a URL, an identifier, an error line).
type Lang string

const LangNone Lang = "none"

// jsSpace and jsNonSpace are JavaScript's \s and \S (Unicode spaces), which
// Go's \s and \S are not.
const (
	jsSpace    = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`
	jsNonSpace = `[^\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`
)

// jsRe compiles a JavaScript pattern: \s and \S as JavaScript has them (the
// patterns here use them outside brackets only).
func jsRe(p string) *lazyre.Regexp {
	p = strings.ReplaceAll(p, `\s`, jsSpace)
	p = strings.ReplaceAll(p, `\S`, jsNonSpace)
	return lazyre.New(p)
}

// zhPairs: Simplified / Traditional pairs of common characters that differ.
const zhPairs = "这這个個们們说說时時为為会會来來对對发發后後过過还還问問题題应應该該实實现現点點开開关關经經样樣么麼进進种種动動让讓没沒从從两兩话話认認东東长長车車门門马馬书書见見专專业業务務网網络絡页頁设設计計机機电電脑腦请請输輸选選择擇项項错錯误誤显顯执執码碼线線将將层層数數据據库庫测測试試档檔处處运運环環变變载載写寫读讀删刪复複制製盘盤储儲连連断斷缓緩图圖标標签簽帮幫难難简簡体體万萬与與产產级級节節结結构構组組里裡闪閃烁爍广廣爱愛无無听聽观觀华華国國学學气氣汉漢语語记記备備统統调調报報战戰钟鐘旧舊买買卖賣钱錢银銀闭閉间間闻聞际際视視览覽历歷压壓达達远遠适適递遞边邊链鏈键鍵锁鎖频頻颜顏风風飞飛验驗区區单單头頭导導尽盡属屬币幣师師带帶废廢张張归歸当當录錄态態总總扩擴扫掃护護换換损損权權杂雜条條极極检檢欢歡毕畢汇匯浏瀏灵靈热熱状狀独獨画畫监監础礎确確离離积積称稱稳穩类類紧緊红紅纪紀约約纯純纸紙练練细細终終绑綁给給绝絕继繼续續维維编編缩縮职職联聯胜勝艺藝获獲营營虑慮虽雖补補装裝规規觉覺订訂训訓议議讲講许許论論访訪证證评評识識词詞译譯详詳课課谁誰谈談谢謝负負质質购購费費资資转轉轮輪软軟轻輕较較辑輯违違释釋钮鈕销銷阅閱队隊阶階险險随隨隐隱静靜顶頂顺順须須预預领領馈饋驱驅"

var zhHans, zhHant = func() (map[rune]bool, map[rune]bool) {
	s, t := map[rune]bool{}, map[rune]bool{}
	r := []rune(zhPairs)
	for i := 0; i+1 < len(r); i += 2 {
		s[r[i]] = true
		t[r[i+1]] = true
	}
	return s, t
}()

var latinLangs = []Lang{"en", "es", "fr", "de"}

var stopwords = map[Lang]map[string]bool{
	"en": wordSet("the a an and or of to in is are was were be it this that for with on as at by from not but if you we i can will so do does have has"),
	"es": wordSet("el la los las y o de del que en es son un una por para con no se lo su al como más pero"),
	"fr": wordSet("le la les et ou de des du que en est sont un une pour avec ne pas se ce qui dans au aux sur mais"),
	"de": wordSet("der die das und oder zu ist sind ein eine nicht mit von den dem des auf für auch sich es im aber wenn"),
}

func wordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Split(s, " ") {
		m[w] = true
	}
	return m
}

var (
	commandRe       = jsRe(`^\$?\s*(?:sudo\s+)?(?:pnpm|npm|npx|yarn|bun|bunx|git|go|cargo|rustc|make|cd|ls|cat|rm|mv|cp|mkdir|curl|wget|python3?|pip3?|node|deno|brew|docker|kubectl|ssh|scp|xcodebuild|xcrun|swift|gradle|\./gradlew|\./\S+)\s`)
	sentenceEndRe   = jsRe(`[.!?](?:\s|$)|[。！？]`)
	errorLineRe     = jsRe(`^(?:[A-Z]\w*(?:Error|Exception)|Error|panic|fatal|FATAL|ERROR|WARN(?:ING)?|Traceback|E\d{3,}|npm ERR!)(?::|\s\(|\s*$)`)
	itemMarkRe      = jsRe(`^\s*(?:[-*+]|\d+[.)])\s+`)
	latinWordsRe    = lazyre.New(`\p{Latin}{2,}|\bi\b|\ba\b`)
	germanLettersRe = lazyre.New(`(?i)[äöüß]`)
	proseStrips     = []*lazyre.Regexp{
		jsRe("(?s)```.*?(?:```|$)"),
		jsRe("`[^`\n]*`?"),
		jsRe(`<[^>\n]+>`),
		jsRe(`\]\([^)\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]*\)`), // [^)\s]
		jsRe(`(?i)\b[a-z][a-z0-9+.-]*://\S+`),
		jsRe(`(?i)\bwww\.\S+`),
		jsRe(`\S+@\S+\.\w+`),
		jsRe(`(?:~|\.{1,2})?/?(?:[\w.@-]+/)+[\w.@-]*`),
		jsRe(`(?i)\b[\w-]+\.(?:ts|tsx|js|mjs|jsx|go|swift|kt|kts|py|rs|json|ya?ml|toml|md|sh|css|html|sql|txt|log|lock|plist|xml|gradle)\b`),
		jsRe(`\b[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)+(?:\(\))?`),
		jsRe(`\b[A-Za-z_$][\w$]*\(\)`),
		jsRe(`\b\w*_\w+\b`),
		jsRe(`\b[a-z]+[A-Z][A-Za-z0-9]*\b`),
		jsRe(`\b[A-Z][a-z0-9]+(?:[A-Z]+[a-z0-9]*)+\b`),
		jsRe(`(?:^|\s)--?[\w-]+`),
		jsRe(`\bv?\d+(?:\.\d+)+\b`),
		jsRe(`(?m)^\s*(?:#{1,6}|>+|[-*+]|\d+[.)])\s+`),
		jsRe(`[*_~|]`),
	}
)

// ProseOf is block with what is never translated taken out: code, URLs,
// paths, identifiers, markdown marks.
func ProseOf(block string) string {
	for _, re := range proseStrips {
		block = re.ReplaceAllLiteralString(block, " ")
	}
	return block
}

// DetectLang tells a block's language by counting characters per script: no
// model call. Latin text is English unless Spanish, French or German
// function words outnumber English ones.
func DetectLang(block string) Lang {
	text := strings.TrimFunc(block, isJSSpace)
	if text == "" || strings.HasPrefix(text, "```") {
		return LangNone
	}
	first := itemMarkRe.ReplaceAllLiteralString(strings.SplitN(text, "\n", 2)[0], "")
	if !strings.Contains(text, "\n") && (commandRe.MatchString(first) && !sentenceEndRe.MatchString(first) || errorLineRe.MatchString(first)) {
		return LangNone
	}

	prose := ProseOf(text)
	var han, kana, hangul, latin, hans, hant int
	for _, ch := range prose {
		switch {
		case unicode.Is(unicode.Han, ch):
			han++
			if zhHans[ch] {
				hans++
			} else if zhHant[ch] {
				hant++
			}
		case (unicode.Is(unicode.Hiragana, ch) || unicode.Is(unicode.Katakana, ch)) && ch != 'ー' && ch != '・':
			kana++
		case unicode.Is(unicode.Hangul, ch):
			hangul++
		case unicode.Is(unicode.Latin, ch):
			latin++
		}
	}
	cjk := han + kana + hangul
	words := latinWordsRe.FindAllString(strings.ToLower(prose), -1)
	if cjk == 0 && len(words) == 0 {
		return LangNone
	}

	// About three Latin letters weigh as one CJK character (an English word
	// is ~5 letters, a Chinese one 1–2 characters).
	if cjk > 0 && float64(cjk)/(float64(cjk)+float64(latin)/3) >= .5 {
		switch {
		case float64(hangul) >= float64(cjk)/2:
			return "ko"
		case kana >= 2 && float64(kana) >= float64(han+kana)*.1:
			return "ja"
		case hans > hant:
			return "zh-Hans"
		case hant > hans:
			return "zh-Hant"
		case kana > 0:
			return "ja"
		}
		return "zh"
	}
	score := map[Lang]int{}
	for _, w := range words {
		for _, k := range latinLangs {
			if stopwords[k][w] {
				score[k]++
			}
		}
	}
	best := Lang("en")
	for _, k := range latinLangs[1:] {
		if score[k] > score[best] {
			best = k
		}
	}
	if germanLettersRe.MatchString(prose) && best != "de" && score["de"] >= score[best]-1 {
		best = "de"
	}
	return best
}

func isJSSpace(r rune) bool { return unicode.IsSpace(r) || r == '\uFEFF' }

// LangIs: lang is (in) the language code; plain "zh" is both Chinese scripts.
func LangIs(lang Lang, code string) bool {
	return string(lang) == code || lang == "zh" && strings.HasPrefix(code, "zh")
}

// sameFamily: two codes of one language for "already in the target"; both
// Chinese scripts count as one.
func sameFamily(a, b string) bool {
	return a == b || strings.HasPrefix(a, "zh") && strings.HasPrefix(b, "zh")
}

// ShouldTranslate reports whether a block is asked for: never with nothing
// to translate or source = target; with source "auto", a block not already
// in the target; with a source, only a block in it.
func ShouldTranslate(block, source, target string) bool {
	if source != "auto" && source == target {
		return false
	}
	lang := DetectLang(block)
	if lang == LangNone {
		return false
	}
	if source == "auto" {
		l := string(lang)
		if lang == "zh" {
			l = "zh-Hans"
		}
		return !sameFamily(l, target)
	}
	return LangIs(lang, source) && string(lang) != target
}
