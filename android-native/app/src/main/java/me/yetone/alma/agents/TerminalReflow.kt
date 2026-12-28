// A pane's screen laid out again at the phone's width. Lines the Mac's pane
// wrapped (the terminal's own soft wrap, or a TUI wrapping its paragraphs)
// are joined back into paragraphs, then wrapped at the phone's columns,
// keeping each paragraph's hanging indent, colors and styles.
// Port of Agents/TerminalReflow.swift. A Swift Character is a grapheme
// cluster; here each is a String from `graphemes`.

package me.yetone.alma.agents

import java.text.BreakIterator

/** Characters that are always one user-perceived character by themselves,
 *  whatever stands beside them: letters, signs, box drawing, CJK. Combining
 *  marks, joiners, variation selectors and surrogates are not. */
internal fun standsAlone(c: Char): Boolean = when (c.code) {
    0x0D -> false
    in 0x0000..0x02FF, in 0x2010..0x2027, in 0x2030..0x205E, in 0x20A0..0x20C0, in 0x2100..0x2BFF,
    in 0x3000..0x3029, in 0x3030..0x303F, in 0x3041..0x3096, in 0x309B..0x30FF, in 0x3100..0x312F,
    in 0x3400..0x9FFF, in 0xAC00..0xD7A3, in 0xE000..0xF8FF, in 0xFF01..0xFF60 -> true
    else -> false
}

/** Whether every character of `s` stands alone. */
internal fun isPlain(s: String): Boolean {
    for (c in s) if (!standsAlone(c)) return false
    return true
}

private val asciiStrings = Array(128) { it.toChar().toString() }

/** `c` as a string, without making a new one for ASCII. */
internal fun stringOf(c: Char): String = if (c.code < 128) asciiStrings[c.code] else c.toString()

/** A string's user-perceived characters (Swift's `Array(string)`). */
internal fun graphemes(s: String): List<String> {
    if (s.isEmpty()) return emptyList()
    val out = ArrayList<String>(s.length)
    if (isPlain(s)) {
        for (c in s) out.add(stringOf(c))
        return out
    }
    val it = BreakIterator.getCharacterInstance()
    it.setText(s)
    var start = it.first()
    var end = it.next()
    while (end != BreakIterator.DONE) {
        out.add(s.substring(start, end))
        start = end
        end = it.next()
    }
    return out
}

object TerminalReflow {
    private sealed class Token {
        data class Escape(val s: String) : Token()
        data class Char(val c: String, val width: Int) : Token()
    }

    private val ascii = Array(128) { Token.Char(asciiStrings[it], 1) }
    private val space = ascii[0x20]

    private fun Token.isSpace() = this is Token.Char && c == " "

    /** A space drawn on a background, such as the empty part of a meter or
     *  the padding of a highlighted tab: it shows, so it is never a place to
     *  break or a gap to close. */
    private const val painted = "\u00A0"

    /** What a meter is drawn with. */
    private val barCells = setOf("█", "▉", "▊", "▋", "▌", "▍", "▎", "▏", "░", "▒", "▓", painted)

    /** Box edges and rules: such lines are drawn, not written, so they are
     *  never joined to their neighbours. */
    private val boxLeading = setOf("│", "┃", "║", "╭", "╮", "╰", "╯", "├", "┤", "┌", "┐", "└", "┘", "─", "━", "═", "▐", "▌", "█", painted)
    private val boxTrailing = setOf("│", "┃", "║", "╮", "╯", "┐", "┘", "┤", "─", "━", "═")

    private val markerPattern = Regex("""\d{1,3}[.)]|[^\p{L}\p{N}]{1,2}""")

    private class Line(val tokens: List<Token>) {
        val text: String
            get() {
                val out = StringBuilder(tokens.size + 16)
                for (t in tokens) out.append(if (t is Token.Char) t.c else (t as Token.Escape).s)
                return out.toString()
            }

        /** Cells up to the last character that isn't a space. */
        val width: Int
            get() {
                var all = 0
                var written = 0
                for (t in tokens) {
                    if (t !is Token.Char) continue
                    all += t.width
                    if (t.c != " " && t.c != painted) written = all
                }
                return written
            }

        val isBlank: Boolean get() = tokens.all { it !is Token.Char || it.c == " " }

        fun trimmingTrailingSpaces(): Line = Line(ArrayList(tokens).also(::trimTrailingSpaces))

        fun droppingIndent(n: Int): List<Token> {
            var left = n
            return tokens.filter { tok ->
                if (left > 0 && tok.isSpace()) { left -= 1; false } else true
            }
        }

        companion object {
            fun parsing(row: String): Line {
                val tokens = ArrayList<Token>(row.length)
                if (isPlain(row)) {
                    var i = 0
                    while (i < row.length) {
                        val c = row[i]
                        if (c == ESC) {
                            val j = past(i, row.length) { row[it] }
                            tokens.add(Token.Escape(row.substring(i, j)))
                            i = j
                            continue
                        }
                        tokens.add(if (c.code < 128) ascii[c.code] else Token.Char(c.toString(), TerminalCells.width(c)))
                        i += 1
                    }
                    return Line(tokens)
                }
                val it = graphemes(row)
                var i = 0
                while (i < it.size) {
                    val c = it[i]
                    if (c == "\u001b") {
                        val j = past(i, it.size) { k -> single(it[k]) }
                        tokens.add(Token.Escape(it.subList(i, j).joinToString("")))
                        i = j
                        continue
                    }
                    if (c != "\r") tokens.add(Token.Char(c, TerminalCells.width(c)))
                    i += 1
                }
                return Line(tokens)
            }
        }
    }

    /** Drops the spaces at the end, keeping escapes that follow them. */
    private fun trimTrailingSpaces(t: ArrayList<Token>) {
        var end = t.size
        var chars = false
        while (end > 0) {
            val last = t[end - 1]
            if (last is Token.Char) {
                if (last.c != " " && last.c != painted) break
                chars = true
            }
            end -= 1
        }
        if (!chars) return
        val kept = t.subList(end, t.size).filterIsInstance<Token.Escape>()
        t.subList(end, t.size).clear()
        t.addAll(kept)
    }

    private const val ESC = '\u001b'

    /** Stands for a character made of several units: it equals none of the
     *  characters rows are looked through for. */
    private const val several = '\uFFFF'

    private fun single(s: String): Char = if (s.length == 1) s[0] else several

    /** Past the escape sequence at `i`, whatever it is. */
    private inline fun past(i: Int, count: Int, at: (Int) -> Char): Int {
        var j = i + 1
        if (j < count && at(j) == '[') {
            j += 1
            while (j < count && at(j).code !in 0x40..0x7E) j += 1
            j += 1
        } else if (j < count && at(j) == ']') {
            while (j < count && at(j) != '\u0007' && !(at(j) == ESC && j + 1 < count && at(j + 1) == '\\')) j += 1
            j += if (j < count && at(j) == ESC) 2 else 1
        } else {
            j += 1
        }
        return minOf(j, count)
    }

    /** What decides whether a row goes on from the one above it, and whether
     *  it can stay as it was written. */
    private class Shape {
        /** Drawn, not written: a box's edge or a rule. */
        var boxy = false
        var blank = true

        /** Cells up to the last character that isn't a space. */
        var width = 0
        var indent = 0

        /** Where the text starts after a list marker (`⏺ `, `- `, `1. `,
         *  `⎿  `), so wrapped lines line up under it. */
        var textStart = 0

        /** The cells the first word takes: what didn't fit on the line above
         *  if this one is its continuation. A wide (CJK) character is a word
         *  by itself. */
        var firstWord = 0
        var firstWide = false
        var endsWide = false

        /** Characters in it, the spaces at its end too, and the cells they take. */
        var count = 0
        var cells = 0

        /** Nothing to take off: no spaces at its end, no carriage return. */
        var clean = true
    }

    /** Looks rows over, one after another, in the same buffers. */
    private class Scan {
        private var cs = CharArray(256)
        private var ws = ByteArray(256)
        private var n = 0

        private fun add(c: Char, width: Int) {
            if (n == cs.size) {
                cs = cs.copyOf(n * 2)
                ws = ws.copyOf(n * 2)
            }
            cs[n] = c
            ws[n] = width.toByte()
            n += 1
        }

        fun shape(row: String): Shape {
            val s = Shape()
            n = 0
            var whole: ArrayList<String>? = null
            if (isPlain(row)) {
                var i = 0
                while (i < row.length) {
                    val c = row[i]
                    if (c == ESC) { i = past(i, row.length) { row[it] }; continue }
                    add(c, TerminalCells.width(c))
                    i += 1
                }
            } else {
                val it = graphemes(row)
                val all = ArrayList<String>(it.size)
                var i = 0
                while (i < it.size) {
                    val c = it[i]
                    if (c == "\u001b") { i = past(i, it.size) { k -> single(it[k]) }; continue }
                    if (c == "\r") s.clean = false else {
                        add(single(c), TerminalCells.width(c))
                        all.add(c)
                    }
                    i += 1
                }
                whole = all
            }
            s.count = n
            for (k in 0 until n) s.cells += ws[k]
            var first = 0
            while (first < n && cs[first] == ' ') first += 1
            s.indent = first
            s.textStart = first
            if (first == n) {
                if (n > 0) s.clean = false
                return s
            }
            s.blank = false
            var last = n - 1
            while (cs[last] == ' ') last -= 1
            s.endsWide = ws[last].toInt() == 2
            s.boxy = cs[first] in leading || cs[last] in trailing
            var written = last
            while (written >= 0 && (cs[written] == ' ' || cs[written] == PAINTED)) written -= 1
            for (k in 0..written) s.width += ws[k]
            if (written < n - 1) s.clean = false
            if (ws[first].toInt() == 2) {
                s.firstWord = 2
                s.firstWide = true
            } else {
                var k = first
                while (k < n && cs[k] != ' ' && ws[k].toInt() == 1) k += 1
                s.firstWord = k - first
            }
            var end = first
            while (end < n && cs[end] != ' ') end += 1
            if (end - first >= 5) return s
            var text = end
            while (text < n && cs[text] == ' ') text += 1
            if (text < n && marks(first, end, whole)) s.textStart = text
            return s
        }

        /** A list marker: up to three digits and a dot or bracket, or one or
         *  two signs. */
        private fun marks(from: Int, to: Int, whole: List<String>?): Boolean {
            var ascii = true
            for (k in from until to) if (cs[k].code >= 128) ascii = false
            if (!ascii) return markerPattern.matches(whole?.subList(from, to)?.joinToString("") ?: String(cs, from, to - from))
            val size = to - from
            var signs = size <= 2
            var digits = size >= 2 && (cs[to - 1] == '.' || cs[to - 1] == ')')
            for (k in from until to) {
                val c = cs[k]
                if (c in '0'..'9' || c in 'A'..'Z' || c in 'a'..'z') signs = false
                if (k < to - 1 && c !in '0'..'9') digits = false
            }
            return signs || digits
        }
    }

    private const val PAINTED = '\u00A0'
    private val leading = boxLeading.joinToString("")
    private val trailing = boxTrailing.joinToString("")

    /** The rows of a text as the pane drew them. */
    fun rows(raw: String): List<String> = raw.split('\n')

    /** The cells a row takes, its escapes and the spaces at its end aside. */
    fun width(row: String): Int = Scan().shape(row).width

    /** The cells the widest of `rows` takes, the spaces at its end aside. */
    fun width(rows: List<String>): Int {
        val scan = Scan()
        return rows.maxOfOrNull { scan.shape(it).width } ?: 0
    }

    /** The cells the widest of `rows` takes, the spaces at its end too. */
    fun widest(rows: List<String>): Int {
        val scan = Scan()
        return rows.maxOfOrNull { scan.shape(it).cells } ?: 0
    }

    /** `raw` as the pane drew it at `paneColumns`, laid out at `width`. */
    fun reflow(raw: String, paneColumns: Int, width: Int): String = rows(raw, paneColumns, width).joinToString("\n")

    /** The size a screen is laid out at: the pane's columns, where the text in
     *  it breaks, and the columns it gets (0 leaves it as the pane drew it). */
    private data class Room(val columns: Int, val wrapAt: Int, val width: Int)

    private fun room(shapes: List<Shape>, columns: Int, width: Int): Room {
        // A TUI often wraps a little short of the pane's edge: the widest
        // written line says where.
        var written = -1
        if (width > 0) for (s in shapes) if (!s.boxy) written = maxOf(written, s.width)
        if (written < 0) written = columns
        return Room(columns, maxOf(1, minOf(columns, if (written >= columns * 3 / 5) written else columns)), width)
    }

    /** `raw` as the pane drew it at `paneColumns`, laid out at `width`, row
     *  by row. A row is taken apart only when it has to be joined to another
     *  or broken: most of a long history stays as it was written. */
    fun rows(raw: String, paneColumns: Int, width: Int): List<String> {
        if (width < 8) return rows(raw)
        val brush = Brush()
        val scan = Scan()
        val rows = rows(raw).map { brush.painting(it) }
        val shapes = rows.map { scan.shape(it) }
        val room = room(shapes, paneColumns, width)
        val out = ArrayList<String>(rows.size)
        var i = 0
        while (i < rows.size) {
            val n = paragraph(shapes, i, room)
            lay(rows, shapes, i, n, room, out)
            i += n
        }
        return out
    }

    private enum class Join {
        /** The terminal's own wrap: the row filled the pane, and the rest
         *  went on the next row from its first column. */
        Soft,
        /** A TUI's wrap: what follows lines up under the text, is no new
         *  list item, and its first word didn't fit. */
        Hard,
    }

    /** Whether `next` goes on with the paragraph `row` is the last row of,
     *  whose text starts at `hang`. */
    private fun join(row: Shape, next: Shape, hang: Int, room: Room): Join? {
        if (next.blank || next.boxy) return null
        if (row.width >= room.columns && next.indent == 0) return Join.Soft
        if (next.indent != hang || next.textStart != next.indent) return null
        val need = (if (next.firstWide || row.endsWide) 0 else 1) + next.firstWord
        val slack = 3
        return if (row.width + need > room.wrapAt - slack) Join.Hard else null
    }

    /** How many rows the paragraph that begins at row `first` takes. */
    private fun paragraph(shapes: List<Shape>, first: Int, room: Room): Int {
        var n = 1
        if (room.width == 0 || shapes[first].boxy) return n
        var hang = shapes[first].textStart
        while (first + n < shapes.size) {
            val join = join(shapes[first + n - 1], shapes[first + n], hang, room) ?: break
            if (join == Join.Soft) hang = 0
            n += 1
        }
        return n
    }

    /** Adds the `n` rows from `first` on, one paragraph, to `out` as laid out. */
    private fun lay(rows: List<String>, shapes: List<Shape>, first: Int, n: Int, room: Room, out: ArrayList<String>) {
        val shape = shapes[first]
        val width = room.width
        if (shape.boxy) {
            if (shape.clean && shape.width <= width && shape.count <= width) out.add(rows[first])
            else out.addAll(wrap(fitBox(Line.parsing(rows[first]), width), 0, width))
            return
        }
        if (n == 1 && shape.clean && shape.width <= width) { out.add(rows[first]); return }
        val tokens = ArrayList(Line.parsing(rows[first]).tokens)
        var hang = shape.textStart
        for (i in first + 1 until first + n) {
            val row = shapes[i - 1]
            val next = shapes[i]
            if (join(row, next, hang, room) == Join.Soft) hang = 0 else {
                trimTrailingSpaces(tokens)
                if (!(next.firstWide || row.endsWide)) tokens.add(space)
            }
            tokens.addAll(Line.parsing(rows[i]).droppingIndent(hang))
        }
        out.addAll(wrap(Line(tokens).trimmingTrailingSpaces(), minOf(hang, width / 3), width))
    }

    /** Lays a live screen out each time it changes, and keeps what it made of
     *  the rows: a screen that comes again with one row changed costs the
     *  paragraph that row is in (postmortem 649). */
    class Reflower {
        /** A row as it is laid out, and what it leaves the next one in. */
        class Laid internal constructor(val text: String, val width: Int) {
            private var from: ANSIText.Style? = null
            private var to = ANSIText.Style.plain

            /** What the next row begins in when this one begins in `style`. */
            fun carry(style: ANSIText.Style): ANSIText.Style {
                if (from != style) {
                    from = style
                    to = ANSIText.carry(text, style)
                }
                return to
            }
        }

        /** A row, and what those above it left on. */
        private data class Key(val line: String, val brush: Int)

        private class Row(val line: String, val text: String, val shape: Shape, val cells: Int, val brush: Int, val id: Int) {
            var seen = 0
            /** The rows of the paragraph it last began, and that laid out. */
            var paragraph = IntArray(0)
            var room: Room? = null
            var laid: List<Laid> = emptyList()
        }

        private val kept = HashMap<Key, Row>()
        private val rows = ArrayList<Row>()
        private val texts = ArrayList<String>()
        private val shapes = ArrayList<Shape>()
        private val scan = Scan()
        private var pass = 0
        private var made = 0

        /** The cells the widest row of `raw` takes, the spaces at its end too. */
        fun widest(raw: String): Int {
            read(raw)
            return rows.maxOfOrNull { it.cells } ?: 0
        }

        /** Hands on the rows of `raw`, drawn at `paneColumns`, as they are at
         *  `width`, or as the pane drew them. */
        fun lay(raw: String, paneColumns: Int, width: Int?, each: (Laid) -> Unit) {
            read(raw)
            val room = room(shapes, paneColumns, if (width == null || width < 8) 0 else width)
            var i = 0
            while (i < rows.size) {
                val n = paragraph(shapes, i, room)
                val first = rows[i]
                if (first.room != room || !same(first.paragraph, i, n)) {
                    first.room = room
                    first.paragraph = IntArray(n) { rows[i + it].id }
                    val out = ArrayList<String>()
                    if (room.width == 0) out.add(first.line) else lay(texts, shapes, i, n, room, out)
                    first.laid = out.map { Laid(it, if (it === first.text) first.shape.width else scan.shape(it).width) }
                }
                for (row in first.laid) each(row)
                i += n
            }
        }

        private fun same(ids: IntArray, first: Int, n: Int): Boolean {
            if (ids.size != n) return false
            for (k in 0 until n) if (ids[k] != rows[first + k].id) return false
            return true
        }

        /** Makes `rows` of the text. */
        private fun read(raw: String) {
            pass += 1
            rows.clear(); texts.clear(); shapes.clear()
            val brush = Brush()
            for (line in rows(raw)) {
                val key = Key(line, brush.state)
                val row = kept[key]?.also { brush.state = it.brush } ?: run {
                    val text = brush.painting(line)
                    val shape = scan.shape(text)
                    made += 1
                    Row(line, text, shape, if (text === line) shape.cells else scan.shape(line).cells, brush.state, made).also { kept[key] = it }
                }
                row.seen = pass
                rows.add(row); texts.add(row.text); shapes.add(row.shape)
            }
            // Those of the last screens stay: a spinner comes round again.
            if (kept.size > 2 * rows.size + 32) kept.values.removeAll { pass - it.seen >= 8 }
        }
    }

    /** Whether spaces show, the style carried from row to row. */
    private class Brush {
        private var bg = false
        private var reverse = false

        /** Both, to go on from. */
        var state: Int
            get() = (if (bg) 1 else 0) or (if (reverse) 2 else 0)
            set(v) { bg = v and 1 != 0; reverse = v and 2 != 0 }

        /** The number in `row[from, to)`, 0 for anything else. */
        private fun number(row: String, from: Int, to: Int): Int {
            var n = 0
            for (k in from until to) {
                val c = row[k]
                if (c !in '0'..'9' || n > 1_000_000) return 0
                n = n * 10 + (c - '0')
            }
            return n
        }

        /** The parameters of an `ESC [ … m`, at `row[from, to)`. */
        private fun apply(row: String, from: Int, to: Int) {
            var skip = 0
            var at = from
            while (at <= to) {
                var end = at
                var colon = -1
                while (end < to && row[end] != ';') {
                    if (row[end] == ':' && colon < 0) colon = end
                    end += 1
                }
                val here = at
                at = end + 1
                if (skip > 0) { skip -= 1; continue }
                when (val code = number(row, here, if (colon < 0) end else colon)) {
                    0 -> { bg = false; reverse = false }
                    7 -> reverse = true
                    27 -> reverse = false
                    in 40..47, in 100..107 -> bg = true
                    49 -> bg = false
                    38, 48, 58 -> {
                        if (code == 48) bg = true
                        // `48:5:102` carries its color in one parameter, `48;5;102` in the next ones.
                        if (colon < 0 && at <= to) skip = if (row[at] == '5' && (at + 1 == to || row[at + 1] == ';')) 2 else 4
                    }
                }
            }
        }

        /** `row` with each space drawn on a background (or in reverse video)
         *  made `painted`. */
        fun painting(row: String): String {
            if (!bg && !reverse && row.indexOf(ESC) < 0) return row
            // Escapes and spaces are ASCII, so UTF-16 units are safe here.
            var out: StringBuilder? = null
            var i = 0
            while (i < row.length) {
                val c = row[i]
                if (c == ESC && i + 1 < row.length && row[i + 1] == '[') {
                    var j = i + 2
                    while (j < row.length && row[j].code !in 0x40..0x7E) j += 1
                    if (j < row.length && row[j] == 'm') apply(row, i + 2, j)
                    i = minOf(j + 1, row.length)
                    continue
                }
                if (c == ' ' && (bg || reverse)) (out ?: StringBuilder(row).also { out = it }).setCharAt(i, PAINTED)
                i += 1
            }
            return out?.toString() ?: row
        }
    }

    /** A meter wider than the phone: shrunk to fit, keeping evenly spaced
     *  cells so it stays as full as it was. */
    private fun shrinkingBars(line: Line, width: Int): Line {
        var excess = line.width - width
        if (excess <= 0) return line
        val runs = ArrayList<List<Int>>()
        var run = ArrayList<Int>()
        line.tokens.forEachIndexed { k, tok ->
            if (tok !is Token.Char) return@forEachIndexed
            if (tok.c in barCells) run.add(k) else {
                if (run.size >= 10) runs.add(run)
                run = ArrayList()
            }
        }
        if (run.size >= 10) runs.add(run)
        val drop = HashSet<Int>()
        for (r in runs.sortedByDescending { it.size }) {
            if (excess <= 0) break
            val keep = maxOf(8, r.size - excess)
            if (keep >= r.size) continue
            val kept = (0 until keep).map { r[it * r.size / keep] }.toHashSet()
            drop.addAll(r.filter { it !in kept })
            excess -= r.size - keep
        }
        if (drop.isEmpty()) return line
        return Line(line.tokens.filterIndexed { k, _ -> k !in drop })
    }

    /** A boxed line made to fit: rules shortened and the padding before
     *  the right edge taken in. */
    private fun fitBox(line: Line, width: Int): Line {
        val fitted = Line.parsing(fittingRules(line.text, width)).trimmingTrailingSpaces()
        var excess = fitted.width - width
        val edge = fitted.tokens.indexOfLast { it is Token.Char && it.c in boxTrailing }
        if (excess <= 0 || edge < 0) return fitted
        val tokens = fitted.tokens.toMutableList()
        var k = edge - 1
        val gap = ArrayList<Int>()
        while (k >= 0) {
            val t = tokens[k]
            if (t.isSpace()) gap.add(k) else if (t is Token.Char) break
            k -= 1
        }
        // Indices descend, so removing in order keeps the rest valid.
        for (idx in gap.dropLast(1).take(excess)) {
            tokens.removeAt(idx)
            excess -= 1
        }
        return Line(tokens)
    }

    /** A line too wide for the phone with wide gaps in it, such as a prompt
     *  with a part pushed to the right edge: the widest gaps close to two
     *  spaces, as far as it takes to fit. */
    private fun closingGaps(line: Line, width: Int): Line {
        var excess = line.width - width
        if (excess <= 0) return line
        val leadIdx = line.tokens.indexOfFirst { it is Token.Char && it.c != " " }
        val lead = if (leadIdx < 0) 0 else leadIdx
        val gaps = ArrayList<List<Int>>()
        var run = ArrayList<Int>()
        line.tokens.forEachIndexed { k, tok ->
            if (k < lead || tok !is Token.Char) return@forEachIndexed
            if (tok.c == " ") run.add(k) else {
                if (run.size >= 4) gaps.add(run)
                run = ArrayList()
            }
        }
        if (gaps.isEmpty()) return line
        val drop = HashSet<Int>()
        for (gap in gaps.sortedByDescending { it.size }) {
            if (excess <= 0) break
            val cut = minOf(excess, gap.size - 2)
            drop.addAll(gap.take(cut))
            excess -= cut
        }
        return Line(line.tokens.filterIndexed { k, _ -> k !in drop })
    }

    /** One logical line broken into rows of at most `width` cells, at
     *  spaces where it can and around wide characters, each continuation
     *  indented by `hang`. */
    private fun wrap(input: Line, hang: Int, width: Int): List<String> {
        val line = closingGaps(shrinkingBars(input, width), width)
        if (line.width <= width) return listOf(line.text)
        val rows = ArrayList<String>()
        var current = ArrayList<Token>()
        var used = 0
        // Where the next row could start: the token index, and whether the
        // token before it is a space to drop.
        var breakAt: Pair<Int, Boolean>? = null
        val pad = List(hang) { space }

        fun emit(upTo: Int, dropSpace: Boolean) {
            val head = Line(current.subList(0, if (dropSpace) upTo - 1 else upTo).toList()).trimmingTrailingSpaces()
            rows.add(head.text)
            // Escapes on the row just written still apply to the next one,
            // as the parser carries style across lines.
            val rest = current.subList(upTo, current.size).dropWhile { it.isSpace() }
            current = ArrayList(pad + rest)
            used = current.sumOf { (it as? Token.Char)?.width ?: 0 }
            breakAt = null
        }

        for (tok in line.tokens) {
            if (tok !is Token.Char) {
                current.add(tok)
                continue
            }
            val c = tok.c
            val w = tok.width
            if (used + w > width && used > hang) {
                if (c == " ") { emit(current.size, false); continue }
                // Break at the last space unless that leaves the row mostly
                // empty; a word longer than that is cut where it is.
                val b = breakAt
                if (b != null && b.first > hang && Line(current.subList(0, b.first).toList()).width * 2 >= width) emit(b.first, b.second)
                else emit(current.size, false)
            }
            if (w == 2 && used > hang) breakAt = current.size to false
            current.add(tok)
            used += w
            if (c == " ") breakAt = current.size to true else if (w == 2) breakAt = current.size to false
        }
        val tail = Line(current).trimmingTrailingSpaces()
        if (!tail.isBlank || rows.isEmpty()) rows.add(tail.text)
        return rows
    }
}
