package threadshttp

import (
	"context"
	"database/sql"
	"errors"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// ThreadRow is databaseService.getThreadById(id): nil when absent,
// httpx.ErrDefer where drizzle's JSON.parse would throw.
func ThreadRow(tx *sql.Tx, id string) (*jsonx.Object, error) {
	return threadsTable.One(tx, `WHERE "id" = ?`, id)
}

// RepairForRead is the writes databaseService.getThreadWithMessages(id)
// makes before it answers, where Go makes them as Node does: the one-time
// activePath migration — a settled thread with no messages
// (migrateEmptyPath), or one with messages and an activePath array
// (migrateTreePath, the tree walk; kill switch ALMA_NODE_GEN_PATH_MIGRATE=1)
// — then, when the chronology is the only stale field, the refresh
// (refreshChronology; kill switch ALMA_NODE_GEN_THREAD_REFRESH=1). Neither
// is broadcast: only GET /api/threads/:id sends thread_updated, and Node's
// other callers (the refs providers) do not. Any other repair is left for
// ReadThread to defer; a missing thread is no error.
func RepairForRead(ctx context.Context, db *sql.DB, id string) error {
	return repairForRead(ctx, db, id, false)
}

func repairForRead(ctx context.Context, db *sql.DB, id string, live bool) error {
	_, err := repairAndRead(ctx, db, id, live)
	return err
}

// repairAndRead is repairForRead that hands over the thread its last look
// read, when that read was whole: nil when a repair wrote, or the read is
// deferred. The look reads and parses every message on the path to compare
// the chronology; a caller that wants the thread then did all of it a second
// time.
func repairAndRead(ctx context.Context, db *sql.DB, id string, live bool) (*jsonx.Object, error) {
	var empty, tree, heal bool
	if err := readTx(ctx, db, func(tx dbtx) error {
		m, err := emptyPathMigrates(tx, id)
		if err != nil || m {
			empty = m
			return err
		}
		if _, _, tree, err = treePathMigration(tx, id, live); err != nil || tree {
			return err
		}
		h, err := planPathHeal(tx, id)
		heal = h != nil
		return err
	}); err != nil {
		return nil, err
	}
	switch {
	case heal:
		// G458; a dropped entry leaves the path to the one-time migration,
		// which the next pass makes.
		if err := writeTx(ctx, db, func(tx *sql.Tx) error { return healPath(tx, id) }); err != nil {
			if errors.Is(err, errDefer) {
				return nil, nil
			}
			return nil, err
		}
		return repairAndRead(ctx, db, id, live)
	case empty:
		return nil, writeTx(ctx, db, func(tx *sql.Tx) error { _, err := migrateEmptyPath(tx, id); return err })
	case tree:
		// The migration and its chronology refresh, in one transaction; a
		// read Go does not make whole leaves both to Node.
		var migrated bool
		err := writeTx(ctx, db, func(tx *sql.Tx) (err error) { _, migrated, err = migrateTreeRead(tx, id, live); return err })
		if err == nil && migrated {
			pathMigrated(id)
		} else if errors.Is(err, errDefer) {
			return nil, nil
		}
		return nil, err
	}
	var th *jsonx.Object
	var stale bool
	if err := readTx(ctx, db, func(tx dbtx) error {
		t, err := readThread(tx, id, live)
		if err == nil {
			th = t
		}
		var sc *staleChronology
		stale = errors.As(err, &sc)
		return nil
	}); err != nil {
		return nil, err
	}
	if stale && ChronologyRefreshEnabled() {
		return nil, writeTx(ctx, db, func(tx *sql.Tx) error { _, _, err := refreshChronology(tx, id, live); return err })
	}
	return th, nil
}

// ReadThread is databaseService.getThreadWithMessages(id) when that call
// would not write (see readThread): nil when the thread does not exist,
// httpx.ErrDefer whenever Node's read would repair or refresh anything.
func ReadThread(tx *sql.Tx, id string) (*jsonx.Object, error) {
	return readThread(tx, id)
}

// ReadThreadLive is ReadThread that also reads a thread whose turn is
// running (its stored rows, as getThreadWithMessages does then).
func ReadThreadLive(tx *sql.Tx, id string) (*jsonx.Object, error) {
	return readThread(tx, id, true)
}

// UpdateThread is databaseService.updateThread(id, updates) inside tx
// (metadata merged, the path check, updatedAt unless skipUpdatedAt): the
// row after, nil when the thread is gone; httpx.ErrDefer where Node's
// update would differ.
func UpdateThread(tx *sql.Tx, id string, updates *jsonx.Object, skipUpdatedAt bool) (*jsonx.Object, error) {
	return updateRow(tx, id, updates, skipUpdatedAt)
}

// MessageBySlot is databaseService.resolveMessageBySlot(threadID, slotID):
// the newest row of the slot (or with that id), preferring one on the
// thread's active path; nil when there is none.
func MessageBySlot(tx *sql.Tx, threadID, slotID string) (*jsonx.Object, error) {
	rows, err := messagesTable.All(tx, `WHERE ("thread_id" = ? AND ("slot_id" = ? OR "id" = ?)) ORDER BY "created_at" DESC`, threadID, slotID, slotID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	t, err := ThreadRow(tx, threadID)
	if err != nil {
		return nil, err
	}
	if t != nil {
		if meta, ok := jsonx.AsObject(t.Val("metadata")); ok {
			if path, ok := meta.Val("activePath").([]any); ok && len(path) > 0 {
				on := map[string]bool{}
				for _, v := range path {
					if s, ok := v.(string); ok {
						on[s] = true
					}
				}
				for _, r := range rows {
					if on[r.(*jsonx.Object).Val("id").(string)] {
						return r.(*jsonx.Object), nil
					}
				}
			}
		}
	}
	return rows[0].(*jsonx.Object), nil
}

// WriteTx is writeTx: fn in one transaction on a connection with
// foreign_keys on; any error rolls back and comes back as httpx.ErrDefer.
func WriteTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	return writeTx(ctx, db, fn)
}

// MarkRecipeState is references/recipes.ts markRecipeState inside tx:
// thread.metadata.recipeState[recipeID] = value, written through
// updateThread(…, {skipUpdatedAt: true}). A missing thread is a no-op;
// httpx.ErrDefer where Node's spread or assignment would differ.
func MarkRecipeState(tx *sql.Tx, threadID, recipeID, value string) error {
	if recipeID == "__proto__" {
		return errDefer // the assignment sets the prototype
	}
	t, err := threadsTable.One(tx, `WHERE "id" = ?`, threadID)
	if err != nil || t == nil {
		return err
	}
	meta, ok := spreadBase(t.Val("metadata"))
	if !ok {
		return errDefer
	}
	state, ok := spreadBase(meta.Val("recipeState"))
	if !ok {
		return errDefer
	}
	state.Set(recipeID, value)
	meta.Set("recipeState", state)
	updates := jsonx.NewObject()
	updates.Set("metadata", meta)
	_, err = updateRow(tx, threadID, updates, true)
	return err
}
