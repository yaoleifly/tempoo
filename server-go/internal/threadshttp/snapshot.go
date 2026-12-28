package threadshttp

// Turn begin S2 (PLAN.md "Turn begin in Go"): a turn's pre-generation
// workspace snapshot (server.ts prepareTurn → snapshotService.createSnapshot)
// is made here (internal/snapshots). Node's prepareTurn POSTs {workspacePath,
// message} to SnapshotPath and gets {"snapshot": {id, ...}} — then writes
// the id into the user message's metadata and broadcasts message_updated
// as before —, {"error": text} where Node's createSnapshot would throw
// (logged by its catch, no snapshot), or {"fallback": reason} when the body
// is unreadable and Node snapshots itself.
//
// Kill switch ALMA_NODE_GEN_SNAPSHOT=1 (or the lifecycle endgame's
// ALMA_NODE_GEN_OWNER=1, ALMA_NODE_GEN_REGISTRY=1): Go does not hand Node
// SnapshotEnv, and Node snapshots itself.

import (
	"io"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/yetone/alma/server-go/internal/fsanswer"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/snapshots"
)

const (
	// GroupSnapshot is turn begin S2's route-group name (go-proxy leaves it
	// in Node).
	GroupSnapshot = "turn-snapshot"
	// SnapshotPath is where Node's prepareTurn asks for a snapshot.
	SnapshotPath = "/__alma_go/turn/snapshot"
	// SnapshotEnv tells the Node child Go makes snapshots.
	SnapshotEnv = "ALMA_GO_SNAPSHOT_URL"
)

// SnapshotEnabled: turn begin S2 is on.
func SnapshotEnabled() bool {
	return os.Getenv("ALMA_NODE_GEN_SNAPSHOT") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// ServeSnapshot answers SnapshotPath.
func ServeSnapshot(w http.ResponseWriter, r *http.Request) {
	o := jsonx.NewObject()
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var root, message string
	okRoot, okMsg := false, false
	if err == nil {
		if v, err := jsonx.Parse(raw); err == nil {
			if in, ok := jsonx.AsObject(v); ok {
				root, okRoot = in.Val("workspacePath").(string)
				message, okMsg = in.Val("message").(string)
			}
		}
	}
	if !okRoot || root == "" || !okMsg {
		o.Set("fallback", "body")
		httpx.JSON(w, r, 200, o)
		return
	}
	// A folder whose reads never return held this answer until Node gave up
	// on it 120 s later and walked the same folder itself (#585).
	err = fsanswer.Check(root, 5*time.Second)
	var snap *snapshots.Snapshot
	if err == nil {
		snap, err = snapshots.Get(root).Create(message)
	}
	if err != nil {
		o.Set("error", err.Error())
		log.Printf("[Snapshot] create failed in Go: %v", err)
		httpx.JSON(w, r, 200, o)
		return
	}
	out := jsonx.NewObject()
	out.Set("id", snap.ID)
	out.Set("timestamp", snap.Timestamp)
	out.Set("parentId", snap.ParentID)
	o.Set("snapshot", out)
	log.Printf("[Snapshot] created in Go: %s", snap.ID)
	httpx.JSON(w, r, 200, o)
}
