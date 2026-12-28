package threadshttp

import (
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/fsanswer"
)

// A snapshot of a folder that never answers says so instead of holding the
// turn (#585).
func TestSnapshotOfASilentFolder(t *testing.T) {
	root := t.TempDir()
	t.Cleanup(fsanswer.Silence(root))
	w := httptest.NewRecorder()
	start := time.Now()
	ServeSnapshot(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"workspacePath":`+strconv.Quote(root)+`,"message":"m"}`)))
	if d := time.Since(start); d > 8*time.Second {
		t.Fatalf("took %v", d)
	}
	if b := w.Body.String(); !strings.Contains(b, `"error"`) || !strings.Contains(b, "waiting for permission") {
		t.Fatal(b)
	}
}
