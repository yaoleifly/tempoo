package searchlist

import (
	"bytes"
	"os"
	"testing"
)

// The server's copy is the one its cases test.
func TestSameAsTheServers(t *testing.T) {
	ours, err := os.ReadFile("searchlist.go")
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := os.ReadFile("../../../server-go/internal/searchlist/searchlist.go")
	if os.IsNotExist(err) {
		t.Skip("no server-go beside desktop-native")
	}
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ours, theirs) {
		t.Fatal("searchlist.go differs from server-go/internal/searchlist: copy it over")
	}
}
