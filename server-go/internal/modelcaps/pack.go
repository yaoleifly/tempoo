package modelcaps

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// pack is the whole catalog in five blocks. It holds ~15,000 keys, of which
// a computer asks for a few hundred: kept parsed, every entry is an object
// of its own (11 MB for a feed whose distinct entries come to 1.4 MB),
// with an index over the keys beside it (3.6 MB). Here the keys lie in one
// string, each distinct capabilities JSON once in another, and one table
// answers both questions asked of the keys: the entry of a key, and the
// longest known id inside some other id.
type pack struct {
	keys    string   // every key, one after another, in key order
	keyEnd  []uint32 // key i ends here
	caps    string   // every distinct capabilities JSON
	capEnd  []uint32
	capOf   []uint32 // key i's JSON
	table   []uint32 // by hash of the lowercase key: a tag, and the key's number + 1
	longest int      // bytes of the longest lowercase key
}

const (
	packKeyBits = 20 // of a table slot: the key's number + 1
	packKeyMask = 1<<packKeyBits - 1
	packTagMask = ^uint32(packKeyMask)

	// undefMark is a key's value undefined inside a pack's JSON. No feed
	// holds it: a NUL in one would be written as an escape.
	undefMark = "\x00undefined"
)

// packer builds a pack; a key added twice keeps its place and takes the
// later JSON, as an object's key does.
type packer struct {
	keys, caps strings.Builder
	p          pack
	at         map[string]uint32 // a key's number, while building
	cap        map[string]uint32 // a JSON's number
}

func newPacker() *packer {
	return &packer{at: map[string]uint32{}, cap: map[string]uint32{}}
}

func (b *packer) add(key, caps string) {
	c, ok := b.cap[caps]
	if !ok {
		c = uint32(len(b.p.capEnd))
		b.caps.WriteString(caps)
		b.p.capEnd = append(b.p.capEnd, uint32(b.caps.Len()))
		b.cap[strings.Clone(caps)] = c
	}
	if i, ok := b.at[key]; ok {
		b.p.capOf[i] = c
		return
	}
	if len(b.p.keyEnd) >= packKeyMask {
		return // over a million models: not a feed that exists
	}
	b.at[strings.Clone(key)] = uint32(len(b.p.keyEnd))
	b.keys.WriteString(key)
	b.p.keyEnd = append(b.p.keyEnd, uint32(b.keys.Len()))
	b.p.capOf = append(b.p.capOf, c)
}

func (b *packer) done() *pack {
	p := &pack{
		// Clones: a builder's string keeps the room it grew into.
		keys: strings.Clone(b.keys.String()), caps: strings.Clone(b.caps.String()),
		keyEnd: append([]uint32(nil), b.p.keyEnd...),
		capEnd: append([]uint32(nil), b.p.capEnd...),
		capOf:  append([]uint32(nil), b.p.capOf...),
	}
	size := 16
	for size < 2*len(p.keyEnd) {
		size *= 2
	}
	p.table = make([]uint32, size)
	for i := range p.keyEnd {
		l := jsLower(p.key(i))
		p.longest = max(p.longest, len(l))
		h := hashSeed
		for j := 0; j < len(l); j++ {
			h = hashByte(h, l[j])
		}
		slot, tag := p.slot(h)
		for p.table[slot] != 0 {
			slot = (slot + 1) & (len(p.table) - 1)
		}
		p.table[slot] = tag | uint32(i+1)
	}
	return p
}

func (p *pack) len() int { return len(p.keyEnd) }

func piece(s string, end []uint32, i int) string {
	from := uint32(0)
	if i > 0 {
		from = end[i-1]
	}
	return s[from:end[i]]
}

func (p *pack) key(i int) string  { return piece(p.keys, p.keyEnd, i) }
func (p *pack) json(i int) string { return piece(p.caps, p.capEnd, int(p.capOf[i])) }

const hashSeed = uint64(14695981039346656037)

func hashByte(h uint64, c byte) uint64 { return (h ^ uint64(c)) * 1099511628211 }

// slot is where a hash's probe starts, and the tag its entries carry.
func (p *pack) slot(h uint64) (int, uint32) {
	h ^= h >> 29
	h *= 0x9E3779B97F4A7C15
	return int(h>>32) & (len(p.table) - 1), uint32(h) & packTagMask
}

// find is the number of a key, -1 without one.
func (p *pack) find(key string) int {
	l := jsLower(key)
	h := hashSeed
	for j := 0; j < len(l); j++ {
		h = hashByte(h, l[j])
	}
	slot, tag := p.slot(h)
	for ; p.table[slot] != 0; slot = (slot + 1) & (len(p.table) - 1) {
		if e := p.table[slot]; e&packTagMask == tag {
			if i := int(e&packKeyMask) - 1; p.key(i) == key {
				return i
			}
		}
	}
	return -1
}

// longestIn is the key a scan in key order picks by
//
//	if len(kl) > bestLen && strings.Contains(lower, kl) { best, bestLen = k, len(kl) }
//
// kl being the key in lowercase: the longest inside lower, the first of
// equal length. Every piece of lower is looked up, its hash carried along
// byte by byte: an id's ~1,000 pieces take microseconds, and no index
// beyond the table is kept.
func (p *pack) longestIn(lower string) (string, int) {
	best, bestLen := -1, 0
	for from := 0; from < len(lower); from++ {
		h := hashSeed
		for to := from; to < len(lower) && to-from < p.longest; to++ {
			h = hashByte(h, lower[to])
			n := to + 1 - from
			if n < bestLen {
				continue
			}
			slot, tag := p.slot(h)
			for ; p.table[slot] != 0; slot = (slot + 1) & (len(p.table) - 1) {
				e := p.table[slot]
				if e&packTagMask != tag {
					continue
				}
				i := int(e&packKeyMask) - 1
				if n == bestLen && i >= best || !lowerIs(p.key(i), lower[from:to+1]) {
					continue
				}
				best, bestLen = i, n
			}
		}
	}
	if best < 0 {
		return "", 0
	}
	return p.key(best), bestLen
}

// lowerIs is jsLower(key) == lower, without the lowercase copy for the
// ASCII keys (all of today's).
func lowerIs(key, lower string) bool {
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c >= 0x80 {
			return jsLower(key) == lower
		}
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if i >= len(lower) || c != lower[i] {
			return false
		}
	}
	return len(key) == len(lower)
}

// packJSON is an entry's JSON for a pack: a key whose value is undefined
// keeps its place, which decides what a spread of the entry overrides.
func packJSON(o *object) string {
	marked := o
	for _, k := range o.Keys() {
		if o.Val(k) != undef {
			continue
		}
		marked = newObject()
		for _, k := range o.Keys() {
			v := o.Val(k)
			if v == undef {
				v = undefMark
			}
			marked.Set(k, v)
		}
		break
	}
	return jsonx.MarshalString(strip(marked))
}

// unpackJSON is packJSON's other way; ok=false for JSON that does not parse
// (a row of the database).
func unpackJSON(s string) (any, bool) {
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		return nil, false
	}
	if o, ok := jsonx.AsObject(v); ok {
		for _, k := range o.Keys() {
			if o.Val(k) == undefMark {
				o.Set(k, undef)
			}
		}
	}
	return v, true
}
