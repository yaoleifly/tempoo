package turns

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The local rules' answers for a command (quickLocalAnalysis).
const (
	bashRuleModel = iota // null: only the tool model can tell
	bashRuleRun
	bashRuleAsk
)

// bashQuotedGT is QUOTED_GT: a ">" inside quotes, which redirects nothing.
const bashQuotedGT = 0x01

var (
	bashHeredocRe = lazyre.New(`^<<(-?)[ \t]*(?:'([A-Za-z0-9_.-]+)'|"([A-Za-z0-9_.-]+)"|([A-Za-z0-9_.-]+))`)
	bashBareRe    = jsRe(`^[\s({!]+`)
	bashAssignRe  = jsRe(`^(?:\w+=\S*\s+)+`)
	bashCdRe      = jsRe(`^cd(\s|$)`)
	// UNCLEAR_TARGET: a redirection's target put together from quoted
	// pieces, or a quoted one with a space and "..": bashWriteTargets reads
	// only its first word. Or one the shell still changes: a wildcard, a
	// brace, an escaped "/" or ".".
	bashUnclearRe = jsRe(`>&?\s*(?:[^\s"'|&;<>]+["']|"[^"]*"[^\s|&;<>)]|'[^']*'[^\s|&;<>)]|"[^"]*\s[^"]*\.\.|'[^']*\s[^']*\.\.|[^\s"'|&;<>]*(?:[*?\[{]|\\[/.]))`)
	bashWordRe    = jsRe(`>&?\s*((?:"[^"]*"|'[^']*'|[^\s"'|&;<>])+)`)
	// ORDERS_FILE: files in the workspace that a safe command reads as
	// orders: git status runs what .git/config names, pnpm list what
	// .pnpmfile.cjs says.
	bashOrdersRe = jsRe(`(?i)(^|[\\/])(\.git([\\/]|$)|\.pnpmfile\.)`)
)

var bashUnquote = strings.NewReplacer(`"`, "", `'`, "")

// bashWritesOrders is writesOrders.
func bashWritesOrders(command string) bool {
	for _, m := range bashWordRe.FindAllStringSubmatch(command, -1) {
		target := bashUnquote.Replace(m[1])
		if bashOrdersRe.MatchString(target) || bashOrdersRe.MatchString(strings.ReplaceAll(target, `\`, "")) {
			return true
		}
	}
	return false
}

// bashDangerous is dangerous: one of the dangerous commands, also when it is
// written with quotes.
func bashDangerous(part string) bool {
	bare := bashAssignRe.ReplaceAllString(bashBareRe.ReplaceAllString(part, ""), "")
	return bashAnyMatch(bashDangerRes, bare) ||
		bashAnyMatch(bashDangerRes, strings.ReplaceAll(bashUnquote.Replace(bare), `\`, ""))
}

func bashSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
}

// bashSplit is splitShellCommand: the simple commands a command line runs,
// split at ; & | and new lines outside quotes, here-document bodies left out.
// ok is false when that can't be told here (a substitution, a comment, an
// escaped quote, an open quote).
func bashSplit(command string) (parts []string, ok bool) {
	type heredoc struct {
		word          string
		tabs, literal bool
	}
	var (
		bodies []heredoc
		cur    []byte
		quote  byte
	)
	at := func(i int) byte {
		if i < 0 || i >= len(command) {
			return 0
		}
		return command[i]
	}
	push := func() {
		if p := jsTrim(string(cur)); p != "" {
			parts = append(parts, p)
		}
		cur = cur[:0]
	}
	for i := 0; i < len(command); i++ {
		c, next, prev := command[i], at(i+1), at(i-1)
		if c == '\\' && (next == '"' || next == '\'') {
			return nil, false
		}
		if quote != '\'' && (c == '`' || c == '$' && next == '(') {
			return nil, false
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			if c == '>' {
				c = bashQuotedGT
			}
			cur = append(cur, c)
			continue
		}
		if (c == '<' || c == '>') && next == '(' {
			return nil, false
		}
		if c == '#' && (i == 0 || bashSpace(prev) || strings.IndexByte(";|&()<>", prev) >= 0) {
			return nil, false
		}
		switch {
		case c == '"' || c == '\'':
			quote = c
			cur = append(cur, c)
		case c == '<' && next == '<':
			if at(i+2) == '<' {
				cur = append(cur, "<<<"...)
				i += 2
				continue
			}
			m := bashHeredocRe.FindStringSubmatch(command[i:])
			if m == nil {
				return nil, false
			}
			if after := at(i + len(m[0])); after != 0 && !bashSpace(after) && strings.IndexByte(";|&)<>", after) < 0 {
				return nil, false
			}
			bodies = append(bodies, heredoc{word: m[2] + m[3] + m[4], tabs: m[1] == "-", literal: m[4] == ""})
			i += len(m[0]) - 1
			cur = append(cur, ' ')
		case c == '\n':
			push()
			for _, b := range bodies {
				for {
					if i >= len(command) {
						return nil, false // no end: the shell would take it all
					}
					line := command[i+1:]
					if end := strings.IndexByte(line, '\n'); end >= 0 {
						line = line[:end]
					}
					i += 1 + len(line)
					end := line
					if b.tabs {
						end = strings.TrimLeft(line, "\t")
					}
					if end == b.word {
						break
					}
					if !b.literal && (strings.Contains(line, "`") || strings.Contains(line, "$(")) {
						return nil, false
					}
				}
			}
			bodies = nil
		case c == ';' || c == '|':
			push()
		case c == '&' && next != '>' && prev != '>' && prev != '<':
			push()
		default:
			cur = append(cur, c)
		}
	}
	if quote != 0 || len(bodies) > 0 {
		return nil, false
	}
	push()
	return parts, true
}

func bashAnyMatch(res []*lazyre.Regexp, s string) bool {
	for _, re := range res {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// bashLocalRule is quickLocalAnalysis. The rules look at the start of a
// command, so every command of the line is looked at: "ls && rm -rf x" once
// passed as an ls.
func bashLocalRule(command, root string, extra []string) int {
	ruled := jsTrim(bashWithoutHarmlessRedirects(jsTrim(command)))
	parts, ok := bashSplit(ruled)
	run, each := ruled, []string{ruled}
	if ok {
		run, each = strings.Join(parts, "\n"), parts
	}
	for _, p := range each {
		if bashDangerous(p) {
			return bashRuleAsk
		}
	}
	writes := strings.Contains(run, ">")
	if writes && (root == "" || bashWritesOrders(run) || !bashWritesInWorkspace(run, root, extra)) {
		return bashRuleAsk
	}
	if !ok || len(parts) == 0 || writes && bashUnclearRe.MatchString(run) {
		return bashRuleModel
	}
	for _, p := range parts {
		// After a cd, a relative target is no longer the workspace's.
		if !bashAnyMatch(bashSafeRes, p) || bashAnyMatch(bashUnsureRes, p) || writes && bashCdRe.MatchString(p) {
			return bashRuleModel
		}
	}
	return bashRuleRun
}
