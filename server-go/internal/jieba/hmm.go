package jieba

import (
	"bufio"
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// jieba-rs src/hmm.rs: states Begin, End, Middle, Single as 0-3.
const (
	stB = iota
	stE
	stM
	stS
	numStates
)

// allowedPrev is ALLOWED_PREV_STATUS.
var allowedPrev = [numStates][2]int{
	stB: {stE, stS},
	stE: {stB, stM},
	stM: {stM, stB},
	stS: {stS, stE},
}

const minFloat = -3.14e100

// hmm.rs RE_HAN and RE_SKIP. Rust's \d is Unicode Nd.
var (
	reHan  = lazyre.New(`[\x{4E00}-\x{9FD5}]+`)
	reSkip = lazyre.New(`[a-zA-Z0-9]+(?:.\p{Nd}+)?%?`)
)

type hmmModel struct {
	start [numStates]float64
	trans [numStates][numStates]float64
	emit  [numStates]map[string]float64
}

// loadHMM reads hmm.model as jieba-rs's build.rs does: after the leading
// comments, the start line, then the transition lines up to the next
// comment, then one emission line per state, "char:prob" comma-separated.
func loadHMM(data []byte) *hmmModel {
	var lines []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 1<<20), 1<<20)
	for sc.Scan() {
		lines = append(lines, strings.TrimSuffix(sc.Text(), "\r"))
	}
	i := 0
	for i < len(lines) && strings.HasPrefix(lines[i], "#") {
		i++
	}
	m := &hmmModel{}
	for k, f := range strings.Split(lines[i], " ") {
		m.start[k] = parseFloat(f)
	}
	i++
	for i < len(lines) && strings.HasPrefix(lines[i], "#") {
		i++
	}
	for row := 0; i < len(lines) && !strings.HasPrefix(lines[i], "#"); row, i = row+1, i+1 {
		for k, f := range strings.Split(lines[i], " ") {
			m.trans[row][k] = parseFloat(f)
		}
	}
	i++ // take_while consumed the comment that ended the matrix
	st := 0
	for ; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "#") {
			continue
		}
		m.emit[st] = map[string]float64{}
		for _, wp := range strings.Split(lines[i], ",") {
			parts := strings.Split(wp, ":")
			m.emit[st][parts[0]] = parseFloat(parts[1])
		}
		st++
	}
	if st != numStates {
		panic("jieba: hmm.model has " + strconv.Itoa(st) + " emission lines")
	}
	return m
}

func parseFloat(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		panic("jieba: bad hmm.model number " + s)
	}
	return f
}

func (m *hmmModel) emitProb(state int, ch string) float64 {
	if p, ok := m.emit[state][ch]; ok {
		return p
	}
	return minFloat
}

// hmmCut is hmm::cut_with_allocated_memory: Han runs of more than one
// character go through Viterbi, everything else is split by RE_SKIP.
func (m *hmmModel) cut(s string, words []string) []string {
	split(reHan, s, func(block string, _ bool) {
		if reHan.MatchString(block) {
			if utf8.RuneCountInString(block) > 1 {
				words = m.viterbiCut(block, words)
			} else {
				words = append(words, block)
			}
			return
		}
		split(reSkip, block, func(x string, _ bool) { words = append(words, x) })
	})
	return words
}

// viterbiCut is hmm::viterbi plus hmm::cut_internal on a run of two or
// more characters.
func (m *hmmModel) viterbiCut(s string, words []string) []string {
	var chars []string
	var offs []int
	for i := range s {
		offs = append(offs, i)
	}
	for k, o := range offs {
		end := len(s)
		if k+1 < len(offs) {
			end = offs[k+1]
		}
		chars = append(chars, s[o:end])
	}
	n := len(chars)
	v := make([][numStates]float64, n)
	prev := make([][numStates]int, n)
	for y := 0; y < numStates; y++ {
		v[0][y] = m.start[y] + m.emitProb(y, chars[0])
	}
	for t := 1; t < n; t++ {
		for y := 0; y < numStates; y++ {
			em := m.emitProb(y, chars[t])
			var best float64
			bestState := 0
			for i, y0 := range allowedPrev[y] {
				p := v[t-1][y0] + m.trans[y0][y] + em
				// max_by over (prob, state) tuples: a tie goes to the
				// higher state index, whatever the list order
				if i == 0 || p > best || p == best && y0 > bestState {
					best, bestState = p, y0
				}
			}
			v[t][y] = best
			prev[t][y] = bestState
		}
	}
	state := stE // (prob, state) tuples again: Single wins a tie
	if v[n-1][stS] >= v[n-1][stE] {
		state = stS
	}
	path := make([]int, n)
	for t := n - 1; ; t-- {
		path[t] = state
		if t == 0 {
			break
		}
		state = prev[t][state]
	}

	begin, next := 0, 0
	for i, o := range offs {
		end := o + len(chars[i])
		switch path[i] {
		case stB:
			begin = o
		case stE:
			words = append(words, s[begin:end])
			next = end
		case stS:
			words = append(words, s[o:end])
			next = end
		}
	}
	if next < len(s) {
		words = append(words, s[next:])
	}
	return words
}
