package herdr

import (
	"bytes"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// checkKept makes every kept answer given again in this test prove that
// nobody has written to it: it must still be what its bytes say.
func checkKept(t *testing.T) *atomic.Int64 {
	t.Helper()
	var reused atomic.Int64
	keptReused = func(line []byte, v any) {
		reused.Add(1)
		fresh, err := jsonx.Parse(line)
		if err != nil {
			t.Errorf("kept answer's line: %v", err)
			return
		}
		// The id is another in every line.
		objOf(fresh).Set("id", objOf(v).Val("id"))
		if a, b := jsonx.Marshal(fresh), jsonx.Marshal(v); !bytes.Equal(a, b) {
			i := 0
			for i < len(a) && i < len(b) && a[i] == b[i] {
				i++
			}
			t.Errorf("a kept answer was written to: said %.120s, now %.120s", a[max(0, i-40):], b[max(0, i-40):])
		}
	}
	t.Cleanup(func() { keptReused = nil })
	return &reused
}

func TestKeptAnswer(t *testing.T) {
	reused := checkKept(t)
	var k keptAnswer
	get := func(line string) *jsonx.Object {
		t.Helper()
		v, err := k.parse([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		return objOf(v)
	}
	a := get(`{"id":1,"jsonrpc":"2.0","result":{"terminals":[{"address":"t1"}]}}`)
	b := get(`{"id":27,"jsonrpc":"2.0","result":{"terminals":[{"address":"t1"}]}}`)
	if a != b || reused.Load() != 1 {
		t.Fatalf("the same answer under another id was parsed again (%d kept)", reused.Load())
	}
	c := get(`{"id":28,"jsonrpc":"2.0","result":{"terminals":[{"address":"t2"}]}}`)
	if got := jsonx.MarshalString(c.Val("result")); got != `{"terminals":[{"address":"t2"}]}` {
		t.Fatalf("a changed answer: %s", got)
	}
	// An error is never kept, and doesn't cost the kept answer.
	if _, err := k.parse([]byte(`{"id":29,"jsonrpc":"2.0","result":{"terminals":[`)); err == nil {
		t.Fatal("half an answer was parsed")
	}
	e := get(`{"id":30,"jsonrpc":"2.0","error":{"code":-1,"message":"no"}}`)
	if e.Val("error") == nil || e.Val("result") != nil {
		t.Fatalf("an error answer: %s", jsonx.MarshalString(e))
	}
	if d := get(`{"id":31,"jsonrpc":"2.0","result":{"terminals":[{"address":"t2"}]}}`); d != c {
		t.Fatal("the answer before the error was let go")
	}
}

// Many readers of one kept answer: an object of over 32 keys builds its
// index on first use, which Share does before anybody else can see it.
func TestKeptAnswerManyReaders(t *testing.T) {
	line := []byte(`{"id":1,"jsonrpc":"2.0","result":{"a":0`)
	for c := 'b'; c <= 'z'; c++ {
		line = append(line, `,"`+string(c)+`":1,"`+string(c)+string(c)+`":2`...)
	}
	line = append(line, `}}`...)
	var k keptAnswer
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				v, err := k.parse(line)
				if err != nil {
					t.Error(err)
					return
				}
				if objOf(objOf(v).Val("result")).Val("zz") != 2.0 {
					t.Error("a key is missing")
				}
			}
		}()
	}
	wg.Wait()
}
