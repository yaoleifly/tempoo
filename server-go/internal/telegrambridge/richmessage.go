package telegrambridge

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Bot API 10.1 Rich Message limits (https://core.telegram.org/bots/api#rich-messages):
//   - Up to 32768 UTF-8 characters in the rich message text
//   - Up to 500 blocks (including nested blocks, list items, table rows, quotations, details)
//   - Up to 16 levels of nested formatting and blocks
//   - Up to 20 columns in a table
// Keep conservative safety margins below the hard caps.
// Node's twin: electron/channels/telegram-rich-message.ts.
const (
	maxRichMessageChars  = 32000
	maxRichMessageBlocks = 450
	maxRichTableCols     = 20
	maxRichBlockDepth    = 6
	maxRichInlineDepth   = 8
)

var (
	tableCellBRRe = lazyre.New(`(?i)<br\s*/?>`)
)

// shouldSendAsRichMessage reports whether text contains any Markdown formatting
// (table, heading, fenced code block, list, blockquote, divider, display math,
// or inline bold/italic/strikethrough/code/link/spoiler/marked) that benefits
// from Telegram Bot API 10.1 sendRichMessage.
// Plain text (even multi-line or multi-paragraph with no Markdown formatting)
// returns false so it continues using lightweight sendMessage.
func shouldSendAsRichMessage(text string) bool {
	blocks := parseMarkdownBlocks(text)
	return blocksHaveRichFormatting(blocks)
}

func blocksHaveRichFormatting(blocks []*jsonx.Object) bool {
	if len(blocks) == 0 {
		return false
	}
	for _, b := range blocks {
		if str(b.Val("type")) != "paragraph" {
			return true
		}
		if _, isPlain := b.Val("text").(string); !isPlain {
			return true
		}
	}
	return false
}

// markdownToRichMessage converts Markdown text into a single Bot API 10.1
// InputRichMessage object ({blocks: [...]}), or nil when text has no content.
// When the content exceeds Telegram's single-message limits, use
// markdownToRichMessages to obtain split InputRichMessage payloads.
func markdownToRichMessage(text string) *jsonx.Object {
	msgs := markdownToRichMessages(text)
	if len(msgs) == 0 {
		return nil
	}
	return msgs[0]
}

// markdownToRichMessages converts Markdown text into one or more Bot API 10.1
// InputRichMessage objects ({blocks: [...]}), splitting safely when content
// exceeds Telegram's 32768-character or 500-block limits.
func markdownToRichMessages(text string) []*jsonx.Object {
	blocks := parseMarkdownBlocks(text)
	if len(blocks) == 0 {
		return nil
	}
	return splitRichBlocks(blocks)
}

func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return s
}

func parseMarkdownBlocks(text string) []*jsonx.Object {
	norm := normalizeNewlines(text)
	if strings.TrimSpace(norm) == "" {
		return nil
	}
	return parseMarkdownLines(strings.Split(norm, "\n"), 0)
}

func parseMarkdownLines(lines []string, depth int) []*jsonx.Object {
	var blocks []*jsonx.Object
	n := len(lines)
	i := 0

	for i < n {
		if strings.TrimSpace(lines[i]) == "" {
			i++
			continue
		}

		// 1. Fenced code block (``` or ~~~), including ```math.
		if fenceChar, fenceLen, lang, ok := parseFenceOpen(lines[i]); ok {
			bodyStart := i + 1
			j := bodyStart
			for j < n && !isFenceClose(lines[j], fenceChar, fenceLen) {
				j++
			}
			body := strings.Join(lines[bodyStart:j], "\n")
			if j < n {
				i = j + 1
			} else {
				i = n
			}
			if strings.EqualFold(lang, "math") {
				if expr := strings.TrimSpace(body); expr != "" {
					blocks = append(blocks, obj("type", "mathematical_expression", "expression", expr))
				}
			} else if body != "" {
				b := obj("type", "pre", "text", body)
				if lang != "" {
					b.Set("language", lang)
				}
				blocks = append(blocks, b)
			}
			continue
		}

		// 2. Display math block ($$...$$ single-line or multi-line).
		if expr, nextIdx, ok := parseMathBlock(lines, i); ok {
			if expr != "" {
				blocks = append(blocks, obj("type", "mathematical_expression", "expression", expr))
			}
			i = nextIdx
			continue
		}

		// 3. Horizontal rule / divider (---, ***, ___).
		if isHorizontalRule(lines[i]) {
			blocks = append(blocks, obj("type", "divider"))
			i++
			continue
		}

		// 4. ATX heading (#..######).
		if level, headingText, ok := parseATXHeading(lines[i]); ok {
			if headingText != "" {
				blocks = append(blocks, obj("type", "heading", "text", parseInline(headingText, 0), "size", level))
			}
			i++
			continue
		}

		// 5. GFM Markdown table (header + alignment separator + body rows).
		if tbl, nextIdx, ok := parseTableBlock(lines, i); ok {
			if tbl != nil {
				blocks = append(blocks, tbl)
			}
			i = nextIdx
			continue
		}

		// 6. Blockquote (> ...).
		if isBlockquoteStart(lines[i]) {
			var inner []string
			for i < n {
				if content, ok := stripBlockquotePrefix(lines[i]); ok {
					inner = append(inner, content)
					i++
				} else {
					break
				}
			}
			var sub []*jsonx.Object
			if depth < maxRichBlockDepth {
				sub = parseMarkdownLines(inner, depth+1)
			} else if joined := strings.TrimSpace(strings.Join(inner, "\n")); joined != "" {
				sub = []*jsonx.Object{obj("type", "paragraph", "text", parseInline(joined, 0))}
			}
			if len(sub) > 0 {
				blocks = append(blocks, obj("type", "blockquote", "blocks", objectsToAny(sub)))
			}
			continue
		}

		// 7. List (unordered, ordered, task lists, with nested sub-lists).
		if _, ok := parseListMarker(lines[i]); ok {
			listBlock, nextIdx := parseListBlock(lines, i, depth)
			if listBlock != nil {
				blocks = append(blocks, listBlock)
			}
			i = nextIdx
			continue
		}

		// 8. Paragraph: collect consecutive lines until blank line or another block start.
		var paraLines []string
		paraLines = append(paraLines, lines[i])
		i++
		for i < n && strings.TrimSpace(lines[i]) != "" {
			if startsBlockAt(lines, i) {
				break
			}
			paraLines = append(paraLines, lines[i])
			i++
		}
		paraText := strings.Join(paraLines, "\n")
		if strings.TrimSpace(paraText) != "" {
			blocks = append(blocks, obj("type", "paragraph", "text", parseInline(paraText, 0)))
		}
	}

	return blocks
}

func objectsToAny(objs []*jsonx.Object) []any {
	out := make([]any, len(objs))
	for i, o := range objs {
		out[i] = o
	}
	return out
}

func startsBlockAt(lines []string, i int) bool {
	line := lines[i]
	if _, _, _, ok := parseFenceOpen(line); ok {
		return true
	}
	if _, _, ok := parseMathBlock(lines, i); ok {
		return true
	}
	if isHorizontalRule(line) {
		return true
	}
	if _, _, ok := parseATXHeading(line); ok {
		return true
	}
	if isTableStart(lines, i) {
		return true
	}
	if isBlockquoteStart(line) {
		return true
	}
	if _, ok := parseListMarker(line); ok {
		return true
	}
	return false
}

func leadingSpaces(line string) int {
	n := 0
	for n < len(line) && line[n] == ' ' {
		n++
	}
	return n
}

func parseFenceOpen(line string) (fenceChar byte, fenceLen int, lang string, ok bool) {
	indent := leadingSpaces(line)
	if indent > 3 || indent >= len(line) {
		return 0, 0, "", false
	}
	ch := line[indent]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	j := indent
	for j < len(line) && line[j] == ch {
		j++
	}
	count := j - indent
	if count < 3 {
		return 0, 0, "", false
	}
	info := strings.TrimSpace(line[j:])
	if ch == '`' && strings.ContainsRune(info, '`') {
		return 0, 0, "", false
	}
	if info != "" {
		fields := strings.Fields(info)
		if len(fields) > 0 {
			lang = fields[0]
		}
	}
	return ch, count, lang, true
}

func isFenceClose(line string, fenceChar byte, fenceLen int) bool {
	indent := leadingSpaces(line)
	if indent > 3 || indent >= len(line) || line[indent] != fenceChar {
		return false
	}
	j := indent
	for j < len(line) && line[j] == fenceChar {
		j++
	}
	if j-indent < fenceLen {
		return false
	}
	return strings.TrimSpace(line[j:]) == ""
}

func parseMathBlock(lines []string, i int) (expr string, nextIdx int, ok bool) {
	trimmed := strings.TrimSpace(lines[i])
	if !strings.HasPrefix(trimmed, "$$") {
		return "", i, false
	}
	// Single-line $$expr$$
	if len(trimmed) > 4 && strings.HasSuffix(trimmed, "$$") {
		inner := strings.TrimSpace(trimmed[2 : len(trimmed)-2])
		if inner != "" {
			return inner, i + 1, true
		}
		return "", i, false
	}
	// Multi-line $$\n...\n$$
	if trimmed == "$$" {
		for j := i + 1; j < len(lines); j++ {
			if strings.TrimSpace(lines[j]) == "$$" {
				inner := strings.TrimSpace(strings.Join(lines[i+1:j], "\n"))
				return inner, j + 1, true
			}
		}
	}
	return "", i, false
}

func isHorizontalRule(line string) bool {
	indent := leadingSpaces(line)
	if indent > 3 || indent >= len(line) {
		return false
	}
	ch := line[indent]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	count := 0
	for k := indent; k < len(line); k++ {
		c := line[k]
		if c == ch {
			count++
		} else if c != ' ' && c != '\t' {
			return false
		}
	}
	return count >= 3
}

func parseATXHeading(line string) (level int, text string, ok bool) {
	indent := leadingSpaces(line)
	if indent > 3 || indent >= len(line) || line[indent] != '#' {
		return 0, "", false
	}
	j := indent
	for j < len(line) && line[j] == '#' {
		j++
	}
	lvl := j - indent
	if lvl < 1 || lvl > 6 {
		return 0, "", false
	}
	if j < len(line) && line[j] != ' ' && line[j] != '\t' {
		return 0, "", false
	}
	rest := strings.TrimSpace(line[j:])
	// Strip optional closing #'s preceded by space (CommonMark ATX heading).
	if rest != "" {
		end := len(rest)
		for end > 0 && rest[end-1] == '#' {
			end--
		}
		if end == 0 {
			rest = ""
		} else if end < len(rest) && (rest[end-1] == ' ' || rest[end-1] == '\t') {
			rest = strings.TrimSpace(rest[:end])
		}
	}
	return lvl, rest, true
}

func isBlockquoteStart(line string) bool {
	indent := leadingSpaces(line)
	if indent > 3 || indent >= len(line) || line[indent] != '>' {
		return false
	}
	// Require space/tab after '>' so emoticons (>_<, >:)) and comparisons (>= 5) stay plain text.
	if indent+1 >= len(line) {
		return false
	}
	return line[indent+1] == ' ' || line[indent+1] == '\t'
}

func stripBlockquotePrefix(line string) (string, bool) {
	indent := leadingSpaces(line)
	if indent > 3 || indent >= len(line) || line[indent] != '>' {
		return "", false
	}
	if indent+1 == len(line) {
		return "", true
	}
	if line[indent+1] == ' ' {
		return line[indent+2:], true
	}
	if line[indent+1] == '\t' {
		return line[indent+2:], true
	}
	return "", false
}

// --- Markdown Tables ---

// splitTableRow splits a GFM table row into trimmed cells, respecting escaped
// pipes (\|) and pipes inside inline backtick code spans (`a | b`).
func splitTableRow(line string) []string {
	s := strings.TrimSpace(line)
	if strings.HasPrefix(s, "|") {
		s = s[1:]
	}
	// Strip trailing unescaped '|'.
	if strings.HasSuffix(s, "|") {
		bs := 0
		for k := len(s) - 2; k >= 0 && s[k] == '\\'; k-- {
			bs++
		}
		if bs%2 == 0 {
			s = s[:len(s)-1]
		}
	}

	var cells []string
	var cur strings.Builder
	inCode := 0
	for i := 0; i < len(s); {
		ch := s[i]
		if ch == '\\' && inCode == 0 && i+1 < len(s) && s[i+1] == '|' {
			cur.WriteByte('|')
			i += 2
			continue
		}
		if ch == '`' {
			j := i
			for j < len(s) && s[j] == '`' {
				j++
			}
			run := j - i
			if inCode == 0 {
				inCode = run
			} else if inCode == run {
				inCode = 0
			}
			cur.WriteString(s[i:j])
			i = j
			continue
		}
		if ch == '|' && inCode == 0 {
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
			i++
			continue
		}
		cur.WriteByte(ch)
		i++
	}
	cells = append(cells, strings.TrimSpace(cur.String()))
	return cells
}

func parseTableAlignments(line string) ([]string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || !strings.ContainsRune(trimmed, '-') {
		return nil, false
	}
	raw := splitTableRow(trimmed)
	if len(raw) == 0 {
		return nil, false
	}
	aligns := make([]string, len(raw))
	for i, cell := range raw {
		c := strings.TrimSpace(cell)
		if len(c) == 0 {
			return nil, false
		}
		left := c[0] == ':'
		right := c[len(c)-1] == ':'
		inner := c
		if left {
			inner = inner[1:]
		}
		if right && len(inner) > 0 {
			inner = inner[:len(inner)-1]
		}
		if len(inner) == 0 {
			return nil, false
		}
		for k := 0; k < len(inner); k++ {
			if inner[k] != '-' {
				return nil, false
			}
		}
		switch {
		case left && right:
			aligns[i] = "center"
		case right:
			aligns[i] = "right"
		default:
			aligns[i] = "left"
		}
	}
	return aligns, true
}

func isTableStart(lines []string, i int) bool {
	if i+1 >= len(lines) {
		return false
	}
	headerLine := lines[i]
	sepLine := lines[i+1]
	if !strings.ContainsRune(headerLine, '|') {
		return false
	}
	aligns, ok := parseTableAlignments(sepLine)
	if !ok {
		return false
	}
	headerCells := splitTableRow(headerLine)
	if len(headerCells) != len(aligns) {
		return false
	}
	// Require either >=2 columns or pipes on both lines (so single-column | H |\n|---| works,
	// while random "a|b\n---" with 1 column does not).
	if len(headerCells) == 1 && !strings.ContainsRune(sepLine, '|') {
		return false
	}
	return true
}

func parseTableBlock(lines []string, i int) (*jsonx.Object, int, bool) {
	if !isTableStart(lines, i) {
		return nil, i, false
	}
	headerCells := splitTableRow(lines[i])
	aligns, _ := parseTableAlignments(lines[i+1])
	colCount := len(headerCells)

	rawLines := []string{lines[i], lines[i+1]}
	var bodyRows [][]string
	j := i + 2
	for j < len(lines) {
		line := lines[j]
		if strings.TrimSpace(line) == "" || !strings.ContainsRune(line, '|') {
			break
		}
		if _, _, _, ok := parseFenceOpen(line); ok {
			break
		}
		if _, _, ok := parseATXHeading(line); ok {
			break
		}
		if isBlockquoteStart(line) {
			break
		}
		rawLines = append(rawLines, line)
		row := splitTableRow(line)
		bodyRows = append(bodyRows, row)
		j++
	}

	// Telegram Bot API 10.1 allows up to 20 columns per table.
	// Preserve wider tables losslessly as a preformatted block.
	if colCount > maxRichTableCols {
		return obj("type", "pre", "text", strings.Join(rawLines, "\n")), j, true
	}

	buildCell := func(rawText string, align string, isHeader bool) *jsonx.Object {
		clean := tableCellBRRe.ReplaceAllString(rawText, "\n")
		cell := obj("text", parseInline(clean, 0))
		if isHeader {
			cell.Set("is_header", true)
		}
		cell.Set("align", align)
		cell.Set("valign", "top")
		return cell
	}

	rows := make([]any, 0, 1+len(bodyRows))
	hRow := make([]any, colCount)
	for c := 0; c < colCount; c++ {
		hRow[c] = buildCell(headerCells[c], aligns[c], true)
	}
	rows = append(rows, hRow)

	for _, br := range bodyRows {
		r := make([]any, colCount)
		for c := 0; c < colCount; c++ {
			val := ""
			if c < len(br) {
				val = br[c]
			}
			r[c] = buildCell(val, aligns[c], false)
		}
		rows = append(rows, r)
	}

	tbl := obj("type", "table", "cells", rows, "is_bordered", true, "is_striped", true)
	return tbl, j, true
}

// --- Lists ---

type listMarker struct {
	indent        int
	contentIndent int
	ordered       bool
	value         int
	hasCheckbox   bool
	isChecked     bool
	rest          string
}

func parseListMarker(line string) (listMarker, bool) {
	indent := leadingSpaces(line)
	if indent >= len(line) {
		return listMarker{}, false
	}
	rest := line[indent:]
	var m listMarker
	m.indent = indent

	// Unordered: -, *, + followed by space/tab.
	if (rest[0] == '-' || rest[0] == '*' || rest[0] == '+') && len(rest) >= 2 && (rest[1] == ' ' || rest[1] == '\t') {
		if isHorizontalRule(line) {
			return listMarker{}, false
		}
		k := 1
		for k < len(rest) && (rest[k] == ' ' || rest[k] == '\t') {
			k++
		}
		m.ordered = false
		m.contentIndent = indent + k
		m.rest = rest[k:]
	} else if rest[0] >= '0' && rest[0] <= '9' {
		// Ordered: 1..9 digits followed by '.' or ')' and space/tab.
		d := 0
		for d < len(rest) && rest[d] >= '0' && rest[d] <= '9' {
			d++
		}
		if d == 0 || d > 9 || d+1 >= len(rest) || (rest[d] != '.' && rest[d] != ')') || (rest[d+1] != ' ' && rest[d+1] != '\t') {
			return listMarker{}, false
		}
		val, err := strconv.Atoi(rest[:d])
		if err != nil {
			return listMarker{}, false
		}
		k := d + 1
		for k < len(rest) && (rest[k] == ' ' || rest[k] == '\t') {
			k++
		}
		m.ordered = true
		m.value = val
		m.contentIndent = indent + k
		m.rest = rest[k:]
	} else {
		return listMarker{}, false
	}

	// Task list checkbox: [ ] / [x] / [X].
	if len(m.rest) >= 3 && m.rest[0] == '[' && m.rest[2] == ']' && (m.rest[1] == ' ' || m.rest[1] == 'x' || m.rest[1] == 'X') {
		if len(m.rest) == 3 || m.rest[3] == ' ' || m.rest[3] == '\t' {
			m.hasCheckbox = true
			m.isChecked = m.rest[1] == 'x' || m.rest[1] == 'X'
			if len(m.rest) > 3 {
				m.rest = strings.TrimSpace(m.rest[4:])
			} else {
				m.rest = ""
			}
		}
	}

	return m, true
}

func parseListBlock(lines []string, start int, depth int) (*jsonx.Object, int) {
	first, ok := parseListMarker(lines[start])
	if !ok {
		return nil, start
	}
	baseIndent := first.indent
	ordered := first.ordered
	n := len(lines)
	i := start
	var items []any

	for i < n {
		m, ok := parseListMarker(lines[i])
		if !ok || m.indent != baseIndent || m.ordered != ordered {
			break
		}
		i++

		// Collect indented sub-lines (nested lists, continuation lines, nested blocks).
		var subLines []string
		for i < n {
			if strings.TrimSpace(lines[i]) == "" {
				// Look ahead past blank lines to see if the list continues.
				k := i
				for k < n && strings.TrimSpace(lines[k]) == "" {
					k++
				}
				if k >= n {
					i = k
					break
				}
				if nextM, ok := parseListMarker(lines[k]); ok && nextM.indent == baseIndent && nextM.ordered == ordered {
					// Loose list: sibling item follows.
					i = k
					break
				}
				if leadingSpaces(lines[k]) > baseIndent {
					// Blank line inside item before indented sub-block.
					subLines = append(subLines, "")
					i++
					continue
				}
				break
			}
			sp := leadingSpaces(lines[i])
			if sp > baseIndent {
				subLines = append(subLines, lines[i])
				i++
				continue
			}
			break
		}

		// Build item blocks.
		var itemBlocks []*jsonx.Object
		if strings.TrimSpace(m.rest) != "" {
			itemBlocks = append(itemBlocks, obj("type", "paragraph", "text", parseInline(m.rest, 0)))
		}
		if len(subLines) > 0 {
			// Dedent subLines by the minimum leading spaces among non-blank subLines (capped at contentIndent).
			minIndent := -1
			for _, sl := range subLines {
				if strings.TrimSpace(sl) == "" {
					continue
				}
				sp := leadingSpaces(sl)
				if minIndent < 0 || sp < minIndent {
					minIndent = sp
				}
			}
			if minIndent > m.contentIndent {
				minIndent = m.contentIndent
			}
			if minIndent < 0 {
				minIndent = 0
			}
			dedented := make([]string, len(subLines))
			for idx, sl := range subLines {
				if len(sl) >= minIndent {
					dedented[idx] = sl[minIndent:]
				} else {
					dedented[idx] = strings.TrimLeft(sl, " ")
				}
			}
			if depth < maxRichBlockDepth {
				itemBlocks = append(itemBlocks, parseMarkdownLines(dedented, depth+1)...)
			} else if joined := strings.TrimSpace(strings.Join(dedented, "\n")); joined != "" {
				itemBlocks = append(itemBlocks, obj("type", "paragraph", "text", parseInline(joined, 0)))
			}
		}
		if len(itemBlocks) == 0 {
			continue
		}

		item := obj("blocks", objectsToAny(itemBlocks))
		if m.hasCheckbox {
			item.Set("has_checkbox", true)
			if m.isChecked {
				item.Set("is_checked", true)
			}
		}
		if m.ordered {
			item.Set("value", m.value)
			item.Set("type", "1")
		}
		items = append(items, item)
	}

	if len(items) == 0 {
		return nil, i
	}
	return obj("type", "list", "items", items), i
}

// --- Inline Markdown Parser ---

func isASCIIPunctEscapable(b byte) bool {
	switch b {
	case '\\', '`', '*', '_', '{', '}', '[', ']', '(', ')', '#', '+', '-', '.', '!', '~', '|', '=':
		return true
	}
	return false
}

func isSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func isWordRuneBefore(s string, pos int) bool {
	if pos <= 0 {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(s[:pos])
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func isWordRuneAt(s string, pos int) bool {
	if pos >= len(s) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s[pos:])
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// parseInline converts inline Markdown into a Telegram RichText value:
// a plain string, a single RichText object, or an array of RichText values.
func parseInline(s string, depth int) any {
	if s == "" || depth >= maxRichInlineDepth {
		return s
	}
	var out []any
	var plain strings.Builder
	flushPlain := func() {
		if plain.Len() > 0 {
			out = append(out, plain.String())
			plain.Reset()
		}
	}

	n := len(s)
	i := 0
	for i < n {
		ch := s[i]

		// 1. Backslash escape.
		if ch == '\\' && i+1 < n && isASCIIPunctEscapable(s[i+1]) {
			plain.WriteByte(s[i+1])
			i += 2
			continue
		}

		// 2. Inline code span (`...` or ``...``).
		if ch == '`' {
			j := i
			for j < n && s[j] == '`' {
				j++
			}
			tickLen := j - i
			closePos := findMatchingBackticks(s, j, tickLen)
			if closePos >= 0 {
				inner := s[j:closePos]
				if tickLen >= 2 && len(inner) >= 2 && inner[0] == ' ' && inner[len(inner)-1] == ' ' && strings.Trim(inner, " ") != "" {
					inner = inner[1 : len(inner)-1]
				}
				if inner != "" {
					flushPlain()
					out = append(out, obj("type", "code", "text", inner))
					i = closePos + tickLen
					continue
				}
			}
			plain.WriteString(s[i:j])
			i = j
			continue
		}

		// 3. Link: [label](url).
		if ch == '[' {
			if node, nextIdx, ok := parseInlineLink(s, i, depth); ok {
				flushPlain()
				out = append(out, node)
				i = nextIdx
				continue
			}
		}

		// 4. Asterisk emphasis: ***, **, *.
		if ch == '*' {
			runEnd := i
			for runEnd < n && s[runEnd] == '*' {
				runEnd++
			}
			runLen := runEnd - i
			if runLen == 3 {
				if closePos := findDelimClose(s, i+3, '*', 3, false); closePos > i+3 {
					flushPlain()
					inner := parseInline(s[i+3:closePos], depth+1)
					out = append(out, obj("type", "bold", "text", obj("type", "italic", "text", inner)))
					i = closePos + 3
					continue
				}
			}
			if runLen == 2 {
				if closePos := findStarClose(s, i+2, 2); closePos > i+2 {
					flushPlain()
					out = append(out, obj("type", "bold", "text", parseInline(s[i+2:closePos], depth+1)))
					i = closePos + 2
					continue
				}
			}
			if runLen == 1 {
				if closePos := findStarClose(s, i+1, 1); closePos > i+1 {
					flushPlain()
					out = append(out, obj("type", "italic", "text", parseInline(s[i+1:closePos], depth+1)))
					i = closePos + 1
					continue
				}
			}
			plain.WriteString(s[i:runEnd])
			i = runEnd
			continue
		}

		// 5. Underscore emphasis: __, _ (word-boundary guarded to protect snake_case).
		if ch == '_' {
			runEnd := i
			for runEnd < n && s[runEnd] == '_' {
				runEnd++
			}
			runLen := runEnd - i
			if !isWordRuneBefore(s, i) {
				if runLen == 2 {
					if closePos := findDelimClose(s, i+2, '_', 2, true); closePos > i+2 {
						flushPlain()
						out = append(out, obj("type", "bold", "text", parseInline(s[i+2:closePos], depth+1)))
						i = closePos + 2
						continue
					}
				}
				if runLen == 1 {
					if closePos := findDelimClose(s, i+1, '_', 1, true); closePos > i+1 {
						flushPlain()
						out = append(out, obj("type", "italic", "text", parseInline(s[i+1:closePos], depth+1)))
						i = closePos + 1
						continue
					}
				}
			}
			plain.WriteString(s[i:runEnd])
			i = runEnd
			continue
		}

		// 6. Strikethrough: ~~text~~.
		if ch == '~' && i+1 < n && s[i+1] == '~' && (i+2 >= n || s[i+2] != '~') {
			if closePos := findDelimClose(s, i+2, '~', 2, false); closePos > i+2 {
				flushPlain()
				out = append(out, obj("type", "strikethrough", "text", parseInline(s[i+2:closePos], depth+1)))
				i = closePos + 2
				continue
			}
		}

		// 7. Spoiler: ||text||.
		if ch == '|' && i+1 < n && s[i+1] == '|' && (i+2 >= n || s[i+2] != '|') {
			if closePos := findDelimClose(s, i+2, '|', 2, false); closePos > i+2 {
				flushPlain()
				out = append(out, obj("type", "spoiler", "text", parseInline(s[i+2:closePos], depth+1)))
				i = closePos + 2
				continue
			}
		}

		// 8. Marked/highlight: ==text==.
		if ch == '=' && i+1 < n && s[i+1] == '=' && (i+2 >= n || s[i+2] != '=') {
			if closePos := findDelimClose(s, i+2, '=', 2, false); closePos > i+2 {
				flushPlain()
				out = append(out, obj("type", "marked", "text", parseInline(s[i+2:closePos], depth+1)))
				i = closePos + 2
				continue
			}
		}

		plain.WriteByte(ch)
		i++
	}
	flushPlain()

	if len(out) == 0 {
		return ""
	}
	if len(out) == 1 {
		return out[0]
	}
	return out
}

func findMatchingBackticks(s string, from, tickLen int) int {
	n := len(s)
	for i := from; i < n; {
		if s[i] == '`' {
			j := i
			for j < n && s[j] == '`' {
				j++
			}
			if j-i == tickLen {
				return i
			}
			i = j
			continue
		}
		i++
	}
	return -1
}

// skipCodeSpanAt advances past an inline code span starting at pos if it has a
// matching closing run; otherwise advances past the opening backticks.
func skipCodeSpanAt(s string, pos int) int {
	n := len(s)
	j := pos
	for j < n && s[j] == '`' {
		j++
	}
	tickLen := j - pos
	if closePos := findMatchingBackticks(s, j, tickLen); closePos >= 0 {
		return closePos + tickLen
	}
	return j
}

// findStarClose finds the closing '*' (need==1) or '**' (need==2) starting from
// start, supporting nested *italic* inside **bold** (trailing ***) and **bold**
// inside *italic* (trailing ***), while skipping code spans and escaped chars.
func findStarClose(s string, start, need int) int {
	n := len(s)
	if start >= n || isSpaceByte(s[start]) {
		return -1
	}
	for i := start; i < n; {
		ch := s[i]
		if ch == '\\' && i+1 < n {
			i += 2
			continue
		}
		if ch == '`' {
			i = skipCodeSpanAt(s, i)
			continue
		}
		if ch == '*' {
			j := i
			for j < n && s[j] == '*' {
				j++
			}
			runLen := j - i
			if i > start && !isSpaceByte(s[i-1]) {
				if runLen == need {
					return i
				}
				if runLen == 3 {
					// Trailing *** closes nested emphasis: take the outer `need` stars.
					return j - need
				}
			}
			i = j
			continue
		}
		i++
	}
	return -1
}

// findDelimClose finds a matching closing run of exact length need for ch.
func findDelimClose(s string, start int, delim byte, need int, wordBoundary bool) int {
	n := len(s)
	if start >= n || isSpaceByte(s[start]) {
		return -1
	}
	for i := start; i < n; {
		ch := s[i]
		if ch == '\\' && i+1 < n {
			i += 2
			continue
		}
		if ch == '`' {
			i = skipCodeSpanAt(s, i)
			continue
		}
		if ch == delim {
			j := i
			for j < n && s[j] == delim {
				j++
			}
			runLen := j - i
			if runLen == need && i > start && !isSpaceByte(s[i-1]) {
				if !wordBoundary || !isWordRuneAt(s, j) {
					return i
				}
			}
			i = j
			continue
		}
		i++
	}
	return -1
}

func parseInlineLink(s string, start int, depth int) (*jsonx.Object, int, bool) {
	n := len(s)
	if start >= n || s[start] != '[' {
		return nil, start, false
	}
	// Find matching ']' supporting nested brackets and code spans.
	bracketDepth := 0
	labelEnd := -1
	for i := start; i < n; {
		ch := s[i]
		if ch == '\\' && i+1 < n {
			i += 2
			continue
		}
		if ch == '`' {
			i = skipCodeSpanAt(s, i)
			continue
		}
		if ch == '[' {
			bracketDepth++
		} else if ch == ']' {
			bracketDepth--
			if bracketDepth == 0 {
				labelEnd = i
				break
			}
		}
		i++
	}
	if labelEnd < 0 || labelEnd+1 >= n || s[labelEnd+1] != '(' {
		return nil, start, false
	}

	// Find matching ')' supporting balanced parentheses inside URLs (e.g. Wikipedia links).
	parenDepth := 0
	destEnd := -1
	for i := labelEnd + 1; i < n; {
		ch := s[i]
		if ch == '\\' && i+1 < n {
			i += 2
			continue
		}
		if ch == '\n' {
			break
		}
		if ch == '(' {
			parenDepth++
		} else if ch == ')' {
			parenDepth--
			if parenDepth == 0 {
				destEnd = i
				break
			}
		}
		i++
	}
	if destEnd < 0 {
		return nil, start, false
	}

	label := s[start+1 : labelEnd]
	rawDest := strings.TrimSpace(s[labelEnd+2 : destEnd])
	if rawDest == "" {
		return nil, start, false
	}
	// Strip optional <...> wrapper or trailing title ("...").
	dest := rawDest
	if strings.HasPrefix(dest, "<") {
		if endAngle := strings.IndexByte(dest, '>'); endAngle > 1 {
			dest = strings.TrimSpace(dest[1:endAngle])
		}
	} else if sp := strings.IndexAny(dest, " \t"); sp > 0 {
		dest = dest[:sp]
	}

	lower := strings.ToLower(dest)
	switch {
	case strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "tg://"):
		var textVal any = dest
		if strings.TrimSpace(label) != "" {
			textVal = parseInline(label, depth+1)
		}
		return obj("type", "url", "text", textVal, "url", dest), destEnd + 1, true
	case strings.HasPrefix(lower, "mailto:") && len(dest) > len("mailto:"):
		addr := dest[len("mailto:"):]
		var textVal any = addr
		if strings.TrimSpace(label) != "" {
			textVal = parseInline(label, depth+1)
		}
		return obj("type", "email_address", "text", textVal, "email_address", addr), destEnd + 1, true
	case strings.HasPrefix(lower, "tel:") && len(dest) > len("tel:"):
		phone := dest[len("tel:"):]
		var textVal any = phone
		if strings.TrimSpace(label) != "" {
			textVal = parseInline(label, depth+1)
		}
		return obj("type", "phone_number", "text", textVal, "phone_number", phone), destEnd + 1, true
	default:
		return nil, start, false
	}
}

// --- Limits & Splitting ---

func richTextRuneCount(v any) int {
	switch x := v.(type) {
	case string:
		return utf8.RuneCountInString(x)
	case []any:
		total := 0
		for _, item := range x {
			total += richTextRuneCount(item)
		}
		return total
	case *jsonx.Object:
		switch str(x.Val("type")) {
		case "custom_emoji":
			return utf8.RuneCountInString(str(x.Val("alternative_text")))
		case "mathematical_expression":
			return utf8.RuneCountInString(str(x.Val("expression")))
		default:
			return richTextRuneCount(x.Val("text"))
		}
	}
	return 0
}

func richBlockMetrics(b *jsonx.Object) (blockCount int, charCount int) {
	switch str(b.Val("type")) {
	case "paragraph", "heading", "pre", "footer":
		return 1, richTextRuneCount(b.Val("text"))
	case "divider":
		return 1, 0
	case "mathematical_expression":
		return 1, utf8.RuneCountInString(str(b.Val("expression")))
	case "table":
		rows, _ := b.Val("cells").([]any)
		chars := richTextRuneCount(b.Val("caption"))
		for _, r := range rows {
			cells, _ := r.([]any)
			for _, c := range cells {
				if co, ok := jsonx.AsObject(c); ok {
					chars += richTextRuneCount(co.Val("text"))
				}
			}
		}
		return 1 + len(rows), chars
	case "list":
		items, _ := b.Val("items").([]any)
		blocks := 1
		chars := 0
		for _, it := range items {
			blocks++ // list item itself counts toward the 500-block limit
			if io, ok := jsonx.AsObject(it); ok {
				sub, _ := io.Val("blocks").([]any)
				for _, sb := range sub {
					if sbo, ok := jsonx.AsObject(sb); ok {
						bc, cc := richBlockMetrics(sbo)
						blocks += bc
						chars += cc
					}
				}
			}
		}
		return blocks, chars
	case "blockquote", "expandable_blockquote", "details":
		sub, _ := b.Val("blocks").([]any)
		blocks := 1
		chars := richTextRuneCount(b.Val("summary")) + richTextRuneCount(b.Val("credit"))
		for _, sb := range sub {
			if sbo, ok := jsonx.AsObject(sb); ok {
				bc, cc := richBlockMetrics(sbo)
				blocks += bc
				chars += cc
			}
		}
		return blocks, chars
	default:
		return 1, richTextRuneCount(b.Val("text"))
	}
}

func splitRunes(s string, maxRunes int) []string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return []string{s}
	}
	var out []string
	for s != "" {
		if utf8.RuneCountInString(s) <= maxRunes {
			out = append(out, s)
			break
		}
		// Cut at maxRunes, preferring a newline near the end of the chunk.
		cutIdx := 0
		count := 0
		lastNL := -1
		for idx, r := range s {
			if count == maxRunes {
				cutIdx = idx
				break
			}
			if r == '\n' && count >= maxRunes/2 {
				lastNL = idx
			}
			count++
		}
		if lastNL > 0 {
			out = append(out, s[:lastNL])
			s = s[lastNL+1:]
		} else {
			out = append(out, s[:cutIdx])
			s = s[cutIdx:]
		}
	}
	return out
}

func rowRuneCount(row any) int {
	cells, _ := row.([]any)
	total := 0
	for _, c := range cells {
		if co, ok := jsonx.AsObject(c); ok {
			total += richTextRuneCount(co.Val("text"))
		}
	}
	return total
}

func isHeaderRow(row any) bool {
	cells, _ := row.([]any)
	if len(cells) == 0 {
		return false
	}
	for _, c := range cells {
		if co, ok := jsonx.AsObject(c); !ok || co.Val("is_header") != true {
			return false
		}
	}
	return true
}

func splitOversizedBlock(b *jsonx.Object) []*jsonx.Object {
	bc, cc := richBlockMetrics(b)
	if bc <= maxRichMessageBlocks && cc <= maxRichMessageChars {
		return []*jsonx.Object{b}
	}

	switch str(b.Val("type")) {
	case "table":
		rows, _ := b.Val("cells").([]any)
		if len(rows) <= 1 {
			return []*jsonx.Object{b}
		}
		var header any
		startIdx := 0
		headerChars := 0
		if isHeaderRow(rows[0]) {
			header = rows[0]
			headerChars = rowRuneCount(header)
			startIdx = 1
		}
		var out []*jsonx.Object
		var cur []any
		curBlocks := 1
		curChars := 0
		flush := func() {
			if len(cur) == 0 {
				return
			}
			t := obj("type", "table", "cells", cur, "is_bordered", true, "is_striped", true)
			out = append(out, t)
			cur = nil
			curBlocks = 1
			curChars = 0
		}
		for idx := startIdx; idx < len(rows); idx++ {
			rc := rowRuneCount(rows[idx])
			needBlocks := 1
			needChars := rc
			if len(cur) == 0 && header != nil {
				needBlocks++
				needChars += headerChars
			}
			if len(cur) > 0 && (curBlocks+1 > maxRichMessageBlocks || curChars+rc > maxRichMessageChars) {
				flush()
				needBlocks = 1
				needChars = rc
				if header != nil {
					needBlocks++
					needChars += headerChars
				}
			}
			if len(cur) == 0 && header != nil {
				cur = append(cur, header)
			}
			cur = append(cur, rows[idx])
			curBlocks += needBlocks
			curChars += needChars
		}
		flush()
		if len(out) > 0 {
			return out
		}
	case "list":
		items, _ := b.Val("items").([]any)
		if len(items) <= 1 {
			return []*jsonx.Object{b}
		}
		var out []*jsonx.Object
		var cur []any
		curBlocks := 1
		curChars := 0
		flush := func() {
			if len(cur) == 0 {
				return
			}
			out = append(out, obj("type", "list", "items", cur))
			cur = nil
			curBlocks = 1
			curChars = 0
		}
		for _, it := range items {
			ib := 1
			ic := 0
			if io, ok := jsonx.AsObject(it); ok {
				sub, _ := io.Val("blocks").([]any)
				for _, sb := range sub {
					if sbo, ok := jsonx.AsObject(sb); ok {
						sbc, scc := richBlockMetrics(sbo)
						ib += sbc
						ic += scc
					}
				}
			}
			if len(cur) > 0 && (curBlocks+ib > maxRichMessageBlocks || curChars+ic > maxRichMessageChars) {
				flush()
			}
			cur = append(cur, it)
			curBlocks += ib
			curChars += ic
		}
		flush()
		if len(out) > 0 {
			return out
		}
	case "pre":
		if text, ok := b.Val("text").(string); ok {
			lang := str(b.Val("language"))
			parts := splitRunes(text, maxRichMessageChars)
			out := make([]*jsonx.Object, 0, len(parts))
			for _, p := range parts {
				if p == "" {
					continue
				}
				nb := obj("type", "pre", "text", p)
				if lang != "" {
					nb.Set("language", lang)
				}
				out = append(out, nb)
			}
			if len(out) > 0 {
				return out
			}
		}
	case "paragraph":
		if text, ok := b.Val("text").(string); ok {
			parts := splitRunes(text, maxRichMessageChars)
			out := make([]*jsonx.Object, 0, len(parts))
			for _, p := range parts {
				if strings.TrimSpace(p) != "" {
					out = append(out, obj("type", "paragraph", "text", p))
				}
			}
			if len(out) > 0 {
				return out
			}
		}
	}

	return []*jsonx.Object{b}
}

func splitRichBlocks(blocks []*jsonx.Object) []*jsonx.Object {
	var normalized []*jsonx.Object
	for _, b := range blocks {
		normalized = append(normalized, splitOversizedBlock(b)...)
	}

	var msgs []*jsonx.Object
	var cur []any
	curBlocks := 0
	curChars := 0
	flush := func() {
		if len(cur) == 0 {
			return
		}
		msgs = append(msgs, obj("blocks", cur))
		cur = nil
		curBlocks = 0
		curChars = 0
	}
	for _, b := range normalized {
		bc, cc := richBlockMetrics(b)
		if len(cur) > 0 && (curBlocks+bc > maxRichMessageBlocks || curChars+cc > maxRichMessageChars) {
			flush()
		}
		cur = append(cur, b)
		curBlocks += bc
		curChars += cc
	}
	flush()
	return msgs
}
