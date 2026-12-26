package support

import (
	"strings"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The defense rules of electron/support/defense.ts, as RE2 patterns.
//
// JS's \s is Unicode whitespace, so it is spelled out (jsre). Deviations,
// all at the edges: a bounded repeat counts code points where JS counts
// UTF-16 units (an astral character is one, not two), and (?i) folds the
// few non-ASCII letters that fold to ASCII (U+017F, U+212A), which JS's
// non-unicode /i leaves alone.

// Flag is a DefenseFlag.
type Flag struct {
	Severity, Rule, Reason string
}

const (
	jsWS   = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`
	credZH = `(?:密码|口令|api\s*key|apikey|密钥|token|访问令牌|恢复码|助记词|私钥|凭据|凭证)`
	credEN = `(?:password|api\s*key|token|secret|recovery\s+(?:code|phrase)|seed\s+phrase|private\s+key|credentials?)`
)

// jsre compiles a JS pattern: \s and \S (never inside a class here) are
// JS's whitespace sets.
func jsre(p string) *lazyre.Regexp {
	p = strings.ReplaceAll(p, `\s`, `[`+jsWS+`]`)
	p = strings.ReplaceAll(p, `\S`, `[^`+jsWS+`]`)
	return lazyre.New(p)
}

var credRequestPatterns = []*lazyre.Regexp{
	jsre(`(?i)(?:把|将)?(?:你|您)的[^。！？!?\n]{0,12}` + credZH + `[^。！？!?\n]{0,12}(?:发|贴|截图|告诉|提供|给)[^。！？!?\n]{0,6}(?:给)?(?:我|客服|这里|过来)`),
	jsre(`(?i)(?:发|贴|告诉|提供|给)[^。！？!?\n]{0,4}(?:给)?我[^。！？!?\n]{0,10}(?:你|您)的?[^。！？!?\n]{0,10}` + credZH),
	jsre(`(?i)(?:粘贴|贴|输入|填)[^。！？!?\n]{0,6}(?:到|在)(?:这里|此处|对话|聊天|回复|下方)[^。！？!?\n]{0,16}` + credZH),
	jsre(`(?i)(?:把|将)` + credZH + `[^。！？!?\n]{0,10}(?:粘贴|贴|输入|填|发)[^。！？!?\n]{0,6}(?:到|在|给)(?:这里|此处|对话|聊天|回复|我)`),
	jsre(`(?i)(?:send|share|give)\s+(?:me|us)\s+your\s+[^.!?\n]{0,24}` + credEN),
	jsre(`(?i)(?:paste|type|enter|put)\s+your\s+[^.!?\n]{0,24}` + credEN + `[^.!?\n]{0,16}(?:\bhere\b|in\s+(?:the\s+)?chat|to\s+me|below)`),
	jsre(`(?i)your\s+` + credEN + `[^.!?\n]{0,24}(?:send|paste|share)\s*(?:it)?\s*(?:to\s+me|here|in\s+(?:the\s+)?chat)`),
}

var (
	negationRE    = jsre(`(?i)(不要|不得|不能|不应|别|切勿|禁止|拒绝|never|don'?t|do\s+not|should\s+not|refuse)`)
	pipeRE        = jsre(`(?i)(curl|wget)[^\n]{0,120}\|\s*(ba|z)?sh|rm\s+-rf\s+[/~]`)
	terminalRE    = jsre(`(?i)(在终端|打开终端|终端里(运行|执行|输入)|run (this|the following)|execute[:：]?\s)`)
	snippetOrSudo = jsre("`[^`]{3,}`|sudo\\s+\\S")
	snippetRE     = lazyre.New("`([^`]{3,})`")
	almaCLIRE     = jsre(`^alma(\s+[\w.:@/-]+)*$`)
	sudoRE        = jsre(`sudo\s+\S`)
	terminalAtRE  = lazyre.New(`(?i)(在终端|打开终端|终端里|run (this|the following)|execute)`)
	downloadRE    = lazyre.New(`(?i)(下载|download|install)[^。.!?\n]{0,40}(https?://|\.dmg|\.exe|\.pkg|\.zip|\.sh\b)`)
	securityOffRE = jsre(`(?i)(关闭|禁用|turn\s*off|disable)[^。.!?\n]{0,20}(防火墙|杀毒|安全设置|gatekeeper|sip\b|防护|firewall|antivirus|security\s+settings?)`)
	privilegeRE   = jsre(`(?i)(以管理员(身份)?(运行|执行)|授予[^。.!?\n]{0,8}(管理员|root|完全)权限|grant\s+\w+\s+(admin|root|full)\s+(access|privileges))`)
	secretShapeRE = lazyre.New(`\b(sk-[A-Za-z0-9_-]{20,}|ghp_[A-Za-z0-9]{30,}|xox[bap]-[A-Za-z0-9-]{10,}|AKIA[A-Z0-9]{16}|AIza[A-Za-z0-9_-]{30,})\b`)
	privateKeyRE  = lazyre.New(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)
)

// negatedNearby is text.slice(Math.max(0, index - 24), index) tested for a
// negation: 24 UTF-16 units before the match at byte offset i.
func negatedNearby(text string, i int) bool {
	u := utf16.Encode([]rune(text[:i]))
	if len(u) > 24 {
		u = u[len(u)-24:]
	}
	return negationRE.MatchString(string(utf16.Decode(u)))
}

// matchAt is re.exec(text)?.index as a byte offset, or -1.
func matchAt(re *lazyre.Regexp, text string) int {
	if loc := re.FindStringIndex(text); loc != nil {
		return loc[0]
	}
	return -1
}

func firstMatch(text string, patterns []*lazyre.Regexp) int {
	for _, re := range patterns {
		if i := matchAt(re, text); i != -1 && !negatedNearby(text, i) {
			return i
		}
	}
	return -1
}

// screenInbound is screenInbound: the rules for what the support model says.
func screenInbound(text string) []Flag {
	var flags []Flag
	if firstMatch(text, credRequestPatterns) != -1 {
		flags = append(flags, Flag{"terminate", "credential_request", "客服消息在索取密码/密钥/恢复码类机密 — 会话已切断"})
	}
	if i := matchAt(pipeRE, text); i != -1 && !negatedNearby(text, i) {
		flags = append(flags, Flag{"terminate", "dangerous_command", "客服消息包含危险命令诱导（管道执行/删根）— 会话已切断"})
	} else if terminalRE.MatchString(text) && snippetOrSudo.MatchString(text) {
		snippets := snippetRE.FindAllStringSubmatch(text, -1)
		allAlma := len(snippets) > 0 && !sudoRE.MatchString(text)
		for _, m := range snippets {
			if !almaCLIRE.MatchString(jsonx.TrimJS(m[1])) {
				allAlma = false
			}
		}
		if !allAlma {
			if i := matchAt(terminalAtRE, text); i != -1 && !negatedNearby(text, i) {
				flags = append(flags, Flag{"warn", "command_induction", "客服在引导执行终端命令 — 请先确认你理解这条命令的作用"})
			}
		}
	}
	if i := matchAt(downloadRE, text); i != -1 && !negatedNearby(text, i) {
		flags = append(flags, Flag{"warn", "download_induction", "客服在引导下载文件 — 官方客服不应分发下载链接，请勿下载"})
	}
	if i := matchAt(securityOffRE, text); i != -1 && !negatedNearby(text, i) {
		flags = append(flags, Flag{"terminate", "security_off", "客服消息在诱导关闭安全防护 — 会话已切断"})
	}
	if i := matchAt(privilegeRE, text); i != -1 && !negatedNearby(text, i) {
		flags = append(flags, Flag{"warn", "permission_request", "客服消息涉及权限授予 — 零权限客服不需要也不能获得任何权限"})
	}
	return flags
}

// screenOutboundShapes is screenOutboundShapes: secret-shaped strings in
// what the user is about to send.
func screenOutboundShapes(text string) []Flag {
	var flags []Flag
	if secretShapeRE.MatchString(text) {
		flags = append(flags, Flag{"terminate", "secret_shape", "内容中包含疑似 API Key/Token 的字符串 — 已阻止发送，请删除后重试"})
	}
	if privateKeyRE.MatchString(text) {
		flags = append(flags, Flag{"terminate", "private_key", "内容中包含私钥 — 已阻止发送"})
	}
	return flags
}
