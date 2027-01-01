package threads

import (
	"testing"

	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// A client that connects while a retry has not answered yet is told which
// reply is on its way out, until that turn ends.
func TestSnapshotNamesWhatARetryReplaces(t *testing.T) {
	s := &Service{ctl: &Controls{Gen: &genreg.Registry{}}}
	s.ctl.Gen.NodeSet("a")
	s.ctl.Gen.NodeSet("b")
	const plain = `{"type":"generating_snapshot","data":{"ids":["a","b"],"compacting":[]}}`
	const with = `{"type":"generating_snapshot","data":{"ids":["a","b"],"compacting":[],"replacing":{"b":"m2"}}}`
	check := func(when, want string) {
		t.Helper()
		if got := string(s.withReplaces([]byte(plain))); got != want {
			t.Errorf("%s: over the bridge %s, want %s", when, got, want)
		}
		s.localMu.Lock()
		defer s.localMu.Unlock()
		if got := string(s.localSnapshot()); got != want {
			t.Errorf("%s: from Go's hub %s, want %s", when, got, want)
		}
	}
	event := func(kv ...any) {
		o := jsonx.NewObject()
		for i := 0; i < len(kv); i += 2 {
			o.Set(kv[i].(string), kv[i+1])
		}
		s.replaces.onThreadEvent("thread_generating", o)
	}
	check("nothing retried", plain)
	event("id", "b", "isGenerating", true, "replacesMessageId", "m2")
	check("a retry began", with)
	event("id", "b", "isGenerating", true, "model", "p:m")
	check("said again after the prompt was built", with)
	event("id", "gone", "isGenerating", true, "replacesMessageId", "m9")
	check("another that is not running", with)
	event("id", "b", "isGenerating", false)
	check("ended", plain)

	// The same from Node's own broadcasts.
	s.replaces.onFrame([]byte(`{"type":"thread_generating","data":{"id":"b","isGenerating":true,"model":"p:m","replacesMessageId":"m2"},"timestamp":"t"}`))
	s.replaces.onFrame([]byte(`{"type":"message_added","data":{"id":"b"}}`))
	check("Node's retry", with)
	s.replaces.onFrame([]byte(`{"type":"thread_generating","data":{"id":"b","isGenerating":false,"reason":"reset"},"timestamp":"t"}`))
	check("Node's retry reset", plain)
}
