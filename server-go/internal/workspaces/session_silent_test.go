package workspaces

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/fsanswer"
)

// A new chat whose folder is in a place that never answers gets an error in
// a few seconds, and leaves neither a row nor the empty folders (#585).
func TestCreateSessionInASilentFolder(t *testing.T) {
	db, root := sessionDB(t), t.TempDir()
	t.Cleanup(fsanswer.Silence(root))
	start := time.Now()
	ws, err := CreateSession(context.Background(), db, root, "Fix it", "")
	if !errors.Is(err, fsanswer.ErrSilent) || ws != nil {
		t.Fatalf("got %v, %v", ws, err)
	}
	if d := time.Since(start); d > sessionWait+2*time.Second {
		t.Fatalf("took %v", d)
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM workspaces`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d rows, %v", n, err)
	}
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if left := emptyLeaves(t, root); left == 0 {
			break
		} else if time.Now().After(end) {
			t.Fatalf("%d empty chat folders left", left)
		}
	}
}

// emptyLeaves counts chat folders (root/date/slug) still there.
func emptyLeaves(t *testing.T, root string) (n int) {
	days, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range days {
		chats, _ := os.ReadDir(root + "/" + d.Name())
		n += len(chats)
	}
	return n
}
