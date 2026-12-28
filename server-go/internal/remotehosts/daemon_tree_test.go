package remotehosts

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func packTree(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	if _, err := z.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"encoding": "gzip", "b64": base64.StdEncoding.EncodeToString(buf.Bytes())})
	return raw
}

func TestDaemonCompressedTreeCompatibilityAndBounds(t *testing.T) {
	want := []byte(`[{"name":"src","path":"src","type":"directory","children":[]}]`)
	for _, raw := range [][]byte{want, packTree(t, want)} {
		got, err := decodeDaemonTree(raw)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("tree: %s %v", got, err)
		}
	}
	for name, raw := range map[string][]byte{
		"invalid gzip": []byte(`{"encoding":"gzip","b64":"broken"}`),
		"not a tree":   packTree(t, []byte(`{"not":"tree"}`)),
		"oversized":    packTree(t, []byte(`["`+strings.Repeat("x", 32*1024*1024)+`"]`)),
	} {
		if _, err := decodeDaemonTree(raw); err == nil {
			t.Errorf("%s: invalid response was accepted", name)
		}
	}
}
