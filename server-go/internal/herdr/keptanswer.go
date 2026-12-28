package herdr

import (
	"bytes"
	"hash/maphash"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// keptAnswer keeps a call's last answer, parsed. The hub asks herdr-core
// for its terminals and Herdr.app's layout every two seconds; with 400
// terminals that is 300 KB, and nine times in ten the same bytes as before,
// which were parsed into ten thousand new values each time.
//
// What parse gives is shared by every read that got the same bytes: never
// write to it, at any depth. Snapshot copies each terminal, the one thing it
// changes; the tests check the kept answer against its bytes on every reuse.
type keptAnswer struct {
	mu  sync.Mutex
	sum uint64
	n   int
	v   any
}

var keptSeed = maphash.MakeSeed()

// keptReused, when a test sets it, sees each answer given again.
var keptReused func(line []byte, v any)

func (k *keptAnswer) parse(line []byte) (any, error) {
	// {"id":N,"jsonrpc":"2.0","result":…}: the id is another each time.
	i := bytes.Index(line[:min(len(line), 80)], []byte(`"result":`))
	if i < 0 {
		return jsonx.Parse(line)
	}
	n, sum := len(line)-i, maphash.Bytes(keptSeed, line[i:])
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.v != nil && k.n == n && k.sum == sum {
		if keptReused != nil {
			keptReused(line, k.v)
		}
		return k.v, nil
	}
	v, err := jsonx.Parse(line)
	if err != nil {
		return nil, err
	}
	jsonx.Share(v)
	k.n, k.sum, k.v = n, sum, v
	return v, nil
}

// parsingCaller is a CoreCaller whose answers can be parsed by someone else
// (CoreClient; a test's stand-in answers with values it made itself).
type parsingCaller interface {
	callWith(method string, params any, timeout time.Duration, parse func(line []byte) (any, error)) (any, error)
}

// callKept asks hc for method, whose answer k keeps.
func (s *CoreSource) callKept(k *keptAnswer, method string, params any) (any, error) {
	if c, ok := s.client.(parsingCaller); ok {
		return c.callWith(method, params, 5*time.Second, k.parse)
	}
	return s.client.Call(method, params, 5*time.Second)
}
