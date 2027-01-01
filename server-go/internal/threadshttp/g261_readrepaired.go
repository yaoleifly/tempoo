package threadshttp

import (
	"context"
	"database/sql"
	"os"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// G261: a caller outside GET /api/threads/:id (a cron routine's prompt and
// reply, a herdr follow-up's snapshot and attachments, the personal agent's
// notices, crystal's extractor) read with ReadThreadLive, which defers
// wherever Node's getThreadWithMessages would write first: so a thread not
// yet migrated woke Node on every such read, though GET makes the same
// writes in Go. ReadThreadRepaired makes them first, as RepairForRead does
// for the refs providers, and a dead path's (G258) in the read's own
// transaction, as Node does. Nothing is broadcast (only GET does). Kill
// switch ALMA_NODE_READ_REPAIR=1: ReadThreadLive alone, as before.

func readRepairInGo() bool { return os.Getenv("ALMA_NODE_READ_REPAIR") != "1" }

// ReadThreadRepaired is databaseService.getThreadWithMessages(id) with its
// lazy repairs made in Go, then ReadThreadLive's read: nil when the thread
// does not exist, httpx.ErrDefer where a repair or the read is Node's. A
// generating thread is never repaired here (the read defers as before).
func ReadThreadRepaired(ctx context.Context, db *sql.DB, id string) (*jsonx.Object, error) {
	if readRepairInGo() {
		// A whole read needs no second one: only a dead path or a running
		// turn, which that read defers, is looked at below.
		if th, err := repairAndRead(ctx, db, id, false); err != nil || th != nil {
			return th, err
		}
	}
	var th *jsonx.Object
	var dead bool
	if err := readTx(ctx, db, func(tx dbtx) error {
		var err error
		if readRepairInGo() {
			if _, _, dead, err = deadPath(tx, id); err != nil || dead {
				return err
			}
		}
		th, err = readThread(tx, id, true)
		return err
	}); err != nil || !dead {
		return th, err
	}
	err := writeTx(ctx, db, func(tx *sql.Tx) error {
		if _, err := repairDeadPath(tx, id, true); err != nil {
			return err
		}
		var err error
		th, err = readThreadWindowAt(tx, id, nil, true, true)
		return err
	})
	return th, err
}
