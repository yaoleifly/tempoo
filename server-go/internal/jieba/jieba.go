// Package jieba is jieba-rs's Jieba::cut(sentence, hmm=true) as jieba-wasm
// 2.4.0 (fengkx/jieba-wasm, jieba-rs submodule 7f3b27375b63, jieba-rs
// 0.7.0) runs it for electron/tokenizer.ts: the prefix-dictionary DAG, the
// max-probability route, HMM Viterbi for runs of single characters the
// dictionary does not know, and jieba-rs's regex block splitting.
//
// The dictionary (src/data/dict.txt) and HMM model (src/data/hmm.model)
// are jieba-rs's, embedded gzip-compressed and parsed on first use.
// Output is byte-identical to jieba-wasm's; testdata holds the
// differential corpus that proves it.
package jieba

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

//go:embed data/dict.txt.gz
var dictGz []byte

//go:embed data/hmm.model.gz
var hmmGz []byte

// jieba-rs RE_HAN_DEFAULT and RE_SKIP_DEFAULT. Rust's \s is Unicode
// White_Space, spelled out here (Go's \s is ASCII only).
var (
	reHanDefault  = lazyre.New(`[\x{3400}-\x{4DBF}\x{4E00}-\x{9FFF}\x{F900}-\x{FAFF}\x{20000}-\x{2A6DF}\x{2A700}-\x{2B73F}\x{2B740}-\x{2B81F}\x{2B820}-\x{2CEAF}\x{2CEB0}-\x{2EBEF}\x{2F800}-\x{2FA1F}a-zA-Z0-9+#&\._%\-]+`)
	reSkipDefault = lazyre.New(`\r\n|[\t\n\x{0B}\f\r \x{85}\x{A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}]`)
)

type dictionary struct {
	blob     string   // the words, sorted, concatenated
	off      []uint32 // word i is blob[off[i]:off[i+1]]
	freq     []uint32
	logTotal float64
}

// tables are what a cut reads. They take 8 MB, and a cut comes with a
// message or a search: they go when none has come for a while, and are read
// again, in under 100 ms, for the next.
type tables struct {
	dict  *dictionary
	model *hmmModel
}

const tablesIdle = 5 * time.Minute

var (
	heldMu sync.Mutex
	held   *tables
	idle   *time.Timer
)

func load() *tables {
	heldMu.Lock()
	defer heldMu.Unlock()
	if held == nil {
		held = &tables{loadDict(gunzip(dictGz)), loadHMM(gunzip(hmmGz))}
	}
	if idle == nil {
		idle = time.AfterFunc(tablesIdle, drop)
	} else {
		idle.Reset(tablesIdle)
	}
	return held
}

func drop() {
	heldMu.Lock()
	held = nil
	heldMu.Unlock()
}

func gunzip(b []byte) []byte {
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		panic(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		panic(err)
	}
	return out
}

// loadDict is Jieba::load_dict: "word [freq [tag]]" a line, a repeated word
// keeps its first slot and takes the last frequency, the total is the sum
// of the kept frequencies.
func loadDict(data []byte) *dictionary {
	type entry struct {
		word string
		freq uint32
	}
	var es []entry
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 {
			continue
		}
		var n uint64
		if len(f) > 1 {
			var err error
			if n, err = strconv.ParseUint(f[1], 10, 32); err != nil {
				panic("jieba: bad dict frequency " + f[1])
			}
		}
		es = append(es, entry{f[0], uint32(n)})
	}
	sort.SliceStable(es, func(i, j int) bool { return es[i].word < es[j].word })
	d := &dictionary{}
	var blob strings.Builder
	var total uint64
	for i, e := range es {
		if i+1 < len(es) && es[i+1].word == e.word {
			continue // the last duplicate's frequency wins
		}
		d.off = append(d.off, uint32(blob.Len()))
		blob.WriteString(e.word)
		d.freq = append(d.freq, e.freq)
		total += uint64(e.freq)
	}
	d.off = append(d.off, uint32(blob.Len()))
	d.blob = blob.String()
	d.logTotal = ln(float64(total))
	return d
}

func (d *dictionary) word(i int) string { return d.blob[d.off[i]:d.off[i+1]] }

// lookup is cedar's exact_match_search.
func (d *dictionary) lookup(w string) (uint32, bool) {
	n := len(d.freq)
	i := sort.Search(n, func(i int) bool { return d.word(i) >= w })
	if i < n && d.word(i) == w {
		return d.freq[i], true
	}
	return 0, false
}

// prefixes calls fn with the byte length of each dictionary word that is a
// prefix of s, shortest first (cedar's common_prefix_iter).
func (d *dictionary) prefixes(s string, fn func(end int)) {
	lo, hi := 0, len(d.freq)
	for e := 0; e < len(s); {
		_, size := utf8.DecodeRuneInString(s[e:])
		e += size
		p := s[:e]
		lo += sort.Search(hi-lo, func(i int) bool { return d.word(lo+i) >= p })
		hi = lo + sort.Search(hi-lo, func(i int) bool { return !strings.HasPrefix(d.word(lo+i), p) })
		if lo == hi {
			return
		}
		if d.word(lo) == p {
			fn(e)
		}
	}
}

// Cut is jieba-wasm's cut(sentence, true). sentence must be valid UTF-8
// (a JS string reaches the wasm as UTF-8 with lone surrogates replaced).
func Cut(sentence string) []string {
	t := load()
	words := make([]string, 0, len(sentence)/2)
	split(reHanDefault, sentence, func(block string, matched bool) {
		if matched {
			words = t.cutDAGHMM(block, words)
			return
		}
		split(reSkipDefault, block, func(w string, _ bool) {
			if reSkipDefault.MatchString(w) {
				words = append(words, w)
				return
			}
			words = appendChars(words, w)
		})
	})
	return words
}

// split is jieba-rs's SplitMatches: the text cut into the regex's matches
// and the pieces between them, in order, empty pieces left out.
func split(re *lazyre.Regexp, s string, fn func(piece string, matched bool)) {
	last := 0
	for _, m := range re.FindAllStringIndex(s, -1) {
		if m[0] > last {
			fn(s[last:m[0]], false)
		}
		fn(s[m[0]:m[1]], true)
		last = m[1]
	}
	if last < len(s) {
		fn(s[last:], false)
	}
}

func appendChars(words []string, s string) []string {
	for i := 0; i < len(s); {
		_, size := utf8.DecodeRuneInString(s[i:])
		words = append(words, s[i:i+size])
		i += size
	}
	return words
}

type route struct {
	logp float64
	end  int
}

// cutDAGHMM is Jieba::cut_dag_hmm on one RE_HAN_DEFAULT block.
func (t *tables) cutDAGHMM(s string, words []string) []string {
	d := t.dict
	// calc: the best route from each character start to the end, computed
	// right to left over the DAG of dictionary words.
	rt := make([]route, len(s)+1)
	var starts []int
	for i := range s {
		starts = append(starts, i)
	}
	next := len(s)
	var ends []int
	for k := len(starts) - 1; k >= 0; k-- {
		start := starts[k]
		ends = ends[:0]
		d.prefixes(s[start:], func(e int) { ends = append(ends, start+e) })
		if len(ends) == 0 {
			rt[start] = route{ln(1) - d.logTotal + rt[next].logp, next}
		} else {
			best := route{}
			for i, end := range ends {
				f, _ := d.lookup(s[start:end])
				p := ln(float64(f)) - d.logTotal + rt[end].logp
				// max_by over (prob, end) tuples: a tie goes to the
				// longer word (ends come in ascending order)
				if i == 0 || p >= best.logp {
					best = route{p, end}
				}
			}
			rt[start] = best
		}
		next = start
	}

	left := -1
	flush := func(word string) {
		switch {
		case utf8.RuneCountInString(word) == 1:
			words = append(words, word)
		default:
			if _, ok := d.lookup(word); !ok {
				words = t.model.cut(word, words)
			} else {
				words = appendChars(words, word)
			}
		}
	}
	for x := 0; x < len(s); {
		y := rt[x].end
		if utf8.RuneCountInString(s[x:y]) == 1 {
			if left < 0 {
				left = x
			}
		} else {
			if left >= 0 {
				flush(s[left:x])
				left = -1
			}
			words = append(words, s[x:y])
		}
		x = y
	}
	if left >= 0 {
		flush(s[left:])
	}
	return words
}
