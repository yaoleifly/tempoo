package threadshttp

// B22: the thread routes that are not generation control (PLAN.md "B22
// design"):
//
//	GET  /api/threads/:id                    getThread
//	POST /api/threads/:id/branch             branchThread
//	POST /api/threads/:id/activate           activateThread
//	POST /api/messages/:messageId/rollback   rollbackToMessage
//
// The reader reproduces only the pure read of getThreadWithMessages and
// getThread: whenever Node's read would write (a path repair, the
// chronology refresh, an image rewrite, an artifact workspace) it defers
// before reading anything into the response. Branch writes the new thread,
// its copies and the final metadata in one transaction (CLAUDE.md rule 9:
// no reader ever sees a half-built branch). Rollback asks Node, in one
// synchronous step, whether a generation is active on the thread before
// anything is restored or deleted; if one is, the whole request is Node's.

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/sidechat"
)

// GroupB22 is the B22 routes' kill-switch name.
const GroupB22 = "threads-b22"

func registerB22(r *router.Registry, s *Service) {
	r.Handle(http.MethodGet, "/api/threads/:id", GroupB22, false, s.getThread)
	r.Handle(http.MethodPost, "/api/threads/:id/branch", GroupB22, true, s.branch)
	r.Handle(http.MethodPost, "/api/threads/:id/activate", GroupB22, true, s.activate)
	r.Handle(http.MethodPost, "/api/messages/:messageId/rollback", GroupB22, true, s.rollback)
}

// threadsRT is one op on Node's /__alma_go/threads-rt; nil Node defers.
func (s *Service) threadsRT(ctx context.Context, op string, kv ...any) (*jsonx.Object, error) {
	if s.Node == nil {
		return nil, httpx.ErrDefer
	}
	b := jsonx.NewObject()
	b.Set("op", op)
	for i := 0; i+1 < len(kv); i += 2 {
		b.Set(kv[i].(string), kv[i+1])
	}
	return s.Node(ctx, b)
}

// threadsRTLong is threadsRT on NodeLong when there is one.
func (s *Service) threadsRTLong(ctx context.Context, op string, kv ...any) (*jsonx.Object, error) {
	if s.NodeLong == nil {
		return s.threadsRT(ctx, op, kv...)
	}
	b := jsonx.NewObject()
	b.Set("op", op)
	for i := 0; i+1 < len(kv); i += 2 {
		b.Set(kv[i].(string), kv[i+1])
	}
	return s.NodeLong(ctx, b)
}

// ---- the reader ------------------------------------------------------------

// lightRow is one chat_messages row without its message column.
type lightRow struct {
	id, slot, parent, parentTool, createdAt, timestamp string
	hasParent                                          bool
}

func (m lightRow) slotKey() string {
	if m.slot != "" {
		return m.slot
	}
	return m.id
}

// lightRows reads every row of the thread (Drizzle's select … where, no
// ORDER BY: SQLite's order, as Node sees it). A createdAt that is not
// toISOString() output defers (localeCompare would not be byte order).
func lightRows(tx dbtx, threadID string) ([]lightRow, error) {
	if m, ok := tx.(*lightMemo); ok {
		if m.ok && m.id == threadID {
			return m.rows, nil
		}
		rows, err := readLightRows(m.dbtx, threadID)
		if err == nil {
			m.id, m.rows, m.ok = threadID, rows, true
		}
		return rows, err
	}
	return readLightRows(tx, threadID)
}

// lightMemo is a read transaction that remembers its last lightRows
// answer: getThread's path checks and its read ask for the same rows of
// the same snapshot, and created_at and parent_tool_call_id sit after the
// message column, so each read walks every row's overflow pages (a long
// thread's MBs). A write through it forgets the rows. The rows are shared:
// callers only read them.
type lightMemo struct {
	dbtx
	id   string
	rows []lightRow
	ok   bool
}

func (m *lightMemo) Exec(q string, args ...any) (sql.Result, error) {
	m.ok, m.rows = false, nil
	return m.dbtx.Exec(q, args...)
}

func (m *lightMemo) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	m.ok, m.rows = false, nil
	return m.dbtx.ExecContext(ctx, q, args...)
}

func isStrictISO(s string) bool {
	if len(s) != 24 || s[4] != '-' || s[7] != '-' || s[10] != 'T' || s[13] != ':' || s[16] != ':' || s[19] != '.' || s[23] != 'Z' {
		return false
	}
	for _, i := range [17]int{0, 1, 2, 3, 5, 6, 8, 9, 11, 12, 14, 15, 17, 18, 20, 21, 22} {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func readLightRows(tx dbtx, threadID string) ([]lightRow, error) {
	rows, err := tx.Query(`SELECT "id", "slot_id", "parent_id", "parent_tool_call_id", "created_at", "timestamp" FROM "chat_messages" WHERE "thread_id" = ?`, threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []lightRow
	for rows.Next() {
		var m lightRow
		var slot, parent, tool, ts sql.NullString
		if err := rows.Scan(&m.id, &slot, &parent, &tool, &m.createdAt, &ts); err != nil {
			return nil, deferWhy("row scan")
		}
		if !isStrictISO(m.createdAt) {
			return nil, deferWhy("createdAt not strict ISO")
		}
		m.slot, m.parent, m.hasParent, m.parentTool, m.timestamp = slot.String, parent.String, parent.Valid, tool.String, ts.String
		out = append(out, m)
	}
	return out, rows.Err()
}

// latestFirst is pool.sort((a, b) => b.createdAt.localeCompare(a.createdAt))[0]
// (a stable sort).
func latestFirst(pool []lightRow) lightRow {
	best := pool[0]
	for _, m := range pool[1:] {
		if m.createdAt > best.createdAt {
			best = m
		}
	}
	return best
}

// auditExtends is getThreadWithMessages' tree walk: true when the settled
// audit would replace activePath with a strict extension of it (a write).
func auditExtends(all []lightRow, path []string) (bool, error) {
	rebuilt, reliable, err := walkPath(all, path)
	if err != nil || !reliable || len(rebuilt) <= len(path) {
		return false, err
	}
	for i, id := range path {
		if rebuilt[i] != id {
			return false, nil
		}
	}
	return true, nil
}

// walkPath is getThreadWithMessages' tree walk from the root, picking at
// each slot the version on path (else the latest). reliable is
// treeIsReliable: the top-level rows have exactly one root slot; when it is
// false Node keeps the path as it is. A parent cycle defers (Node's walk
// never ends).
func walkPath(all []lightRow, path []string) (rebuilt []string, reliable bool, err error) {
	var top []lightRow
	for _, m := range all {
		if m.parentTool == "" {
			top = append(top, m)
		}
	}
	rootSlots := map[string]bool{}
	for _, m := range top {
		if !m.hasParent {
			rootSlots[m.slotKey()] = true
		}
	}
	if len(rootSlots) != 1 {
		return nil, false, nil
	}
	inPath := map[string]bool{}
	for _, id := range path {
		inPath[id] = true
	}
	// childrenOf is keyed by parent_id; "\x00" stands for null (an empty
	// string is its own key in a JS Map).
	const null = "\x00"
	childrenOf := map[string][]lightRow{}
	for _, m := range top {
		k := null
		if m.hasParent {
			k = m.parent
		}
		childrenOf[k] = append(childrenOf[k], m)
	}
	cur := null
	for {
		children := childrenOf[cur]
		if len(children) == 0 {
			break
		}
		if len(rebuilt) > len(top) {
			return nil, false, deferWhy("parent cycle") // Node's walk never ends
		}
		var order []string
		bySlot := map[string][]lightRow{}
		for _, c := range children {
			k := c.slotKey()
			if _, ok := bySlot[k]; !ok {
				order = append(order, k)
			}
			bySlot[k] = append(bySlot[k], c)
		}
		var picks []lightRow
		for _, k := range order {
			sibs := bySlot[k]
			if len(sibs) == 1 {
				picks = append(picks, sibs[0])
				continue
			}
			var in []lightRow
			for _, s := range sibs {
				if inPath[s.id] {
					in = append(in, s)
				}
			}
			switch {
			case len(in) == 1:
				picks = append(picks, in[0])
			case len(in) > 1:
				picks = append(picks, latestFirst(in))
			default:
				picks = append(picks, latestFirst(sibs))
			}
		}
		pick := picks[0]
		if len(picks) > 1 {
			found := false
			for _, p := range picks {
				if inPath[p.id] {
					pick, found = p, true
					break
				}
			}
			if !found {
				pick = latestFirst(picks)
			}
		}
		rebuilt = append(rebuilt, pick.id)
		cur = pick.id
	}
	return rebuilt, true, nil
}

// surrogateCols finds a stored lone \uD8xx-\uDFxx escape in the message
// or metadata column of the given rows (JSON.parse keeps a lone surrogate
// that Go's decoder replaces; a well-formed pair decodes alike, G259).
func surrogateCols(tx dbtx, ids []string) (bool, error) {
	if len(ids) == 0 {
		return false, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	// One LIKE per column narrows to the rows with any \ud (LIKE is ASCII
	// case-insensitive); the escape is then matched exactly here.
	rows, err := tx.Query(`SELECT "message", "metadata" FROM "chat_messages" WHERE "id" IN (?`+strings.Repeat(", ?", len(ids)-1)+`) AND ("message" LIKE '%\ud%' OR "metadata" LIKE '%\ud%')`, args...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var msg, meta sql.NullString
		if err := rows.Scan(&msg, &meta); err != nil {
			return false, err
		}
		if loneSurrogateEscape(msg.String) || loneSurrogateEscape(meta.String) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// surrogateEscape is a \uD800-\uDFFF escape, in any case.
var surrogateEscape = lazyre.New(`(?i)\\ud[89a-f]`)

// readThread is getThreadWithMessages(id) when that call would not write:
// nil (no error) when the thread does not exist, errDefer whenever Node's
// read would repair, migrate or refresh anything.
//
// live (B26): a Go turn owns the thread's running generation, so its rows
// are written by Go (msgtree) and a generating thread is read here too, the
// settled-prefix audit skipped exactly as Node skips it while isGenerating.
func readThread(tx dbtx, id string, live ...bool) (*jsonx.Object, error) {
	return readThreadWindow(tx, id, nil, live...)
}

// readThreadWindow is readThread with an optional window onto the active
// path (electron/threadWindow.ts): only the window's messages are read and
// returned, with messagesOffset and messagesTotal. A window whose before-
// anchor is not on the path returns errWindowGone.
func readThreadWindow(tx dbtx, id string, win *threadWindowReq, live ...bool) (*jsonx.Object, error) {
	return readThreadWindowAt(tx, id, win, false, live...)
}

// readThreadWindowAt is readThreadWindow; repaired is the read right after
// getThread's dead-path repair (G258), which leaves _activePathRebuilt
// false as Node's read does and answers in that same read: the rebuilt
// check and the settled audit (Node's ran before its repairs) are skipped.
func readThreadWindowAt(tx dbtx, id string, win *threadWindowReq, repaired bool, live ...bool) (*jsonx.Object, error) {
	return readThreadWindowWF(tx, id, win, repaired, false, live...)
}

// readThreadWindowWF is readThreadWindowAt; wellFormed is a read answered
// only as a well-formed JSON response (G262), where a lone surrogate comes
// out as U+FFFD in Node too.
func readThreadWindowWF(tx dbtx, id string, win *threadWindowReq, repaired, wellFormed bool, live ...bool) (*jsonx.Object, error) {
	t, err := threadsTable.One(tx, `WHERE "id" = ?`, id)
	if err != nil || t == nil {
		return nil, err
	}
	if ok, err := rawMetadataOK(tx, id); err != nil || !ok {
		return nil, deferWhy("metadata unreadable")
	}
	meta, ok := jsonx.AsObject(t.Val("metadata"))
	if !ok {
		return nil, deferWhy("metadata not an object") // the lazy activePath migration writes
	}
	raw, ok := meta.Val("activePath").([]any)
	if !ok {
		return nil, deferWhy("no activePath array")
	}
	path := make([]string, len(raw))
	for i, v := range raw {
		if path[i], ok = v.(string); !ok {
			return nil, deferWhy("activePath entry not a string")
		}
	}
	// The one-time migration writes; a live turn's thread is Node's (its
	// audit is skipped there and its rows are being written).
	generating := jsonx.Truthy(t.Val("isGenerating"))
	if !repaired && !jsonx.Truthy(meta.Val("_activePathRebuilt")) {
		return nil, deferWhy(notRebuiltWhy(tx, id, generating && !(len(live) > 0 && live[0]))) // G469
	}
	if generating && !(len(live) > 0 && live[0]) {
		return nil, deferWhy("generating in Node")
	}
	all, err := lightRows(tx, id)
	if err != nil {
		return nil, err
	}
	if len(path) > 0 && !generating && !repaired {
		if ext, err := auditExtends(all, path); err != nil || ext {
			return nil, deferWhy("path audit extends")
		}
	}

	// versionInfo: lightRows already walked chat_messages in timestamp ASC order,
	// so we build byID and bySlot in one pass without a second SQLite query.
	byID := make(map[string]lightRow, len(all))
	bySlot := make(map[string][]lightRow, len(all))
	for _, m := range all {
		byID[m.id] = m
		k := m.slotKey()
		bySlot[k] = append(bySlot[k], m)
	}
	for _, sibs := range bySlot {
		if len(sibs) > 1 {
			sort.SliceStable(sibs, func(i, j int) bool {
				if sibs[i].createdAt != sibs[j].createdAt {
					return sibs[i].createdAt < sibs[j].createdAt
				}
				return sibs[i].timestamp < sibs[j].timestamp
			})
		}
	}

	// The slot dedupe, the orphan re-parent and the dangling-entry drop
	// all write.
	seenSlot := map[string]bool{}
	for _, mid := range path {
		m, ok := byID[mid]
		if !ok {
			return nil, deferWhy("dangling path entry") // dangling
		}
		if seenSlot[m.slotKey()] {
			return nil, deferWhy("duplicate slot")
		}
		seenSlot[m.slotKey()] = true
	}
	for _, m := range all {
		if m.parentTool == "" && m.parent != "" {
			if _, ok := byID[m.parent]; !ok {
				return nil, deferWhy("orphan re-parent")
			}
		}
	}

	offset, total := 0, len(path)
	if win != nil {
		var ok bool
		if path, offset, ok = win.slice(path); !ok {
			return nil, errWindowGone
		}
	}
	if !wellFormed || !loneSurrogateWellFormedInGo() {
		if bad, err := surrogateCols(tx, path); err != nil || bad {
			return nil, deferWhy("surrogate column")
		}
	}
	messages := make([]any, 0, len(path))
	if len(path) > 0 {
		args := make([]any, len(path))
		for i, mid := range path {
			args[i] = mid
		}
		var (
			rows []any
			err  error
		)
		if wellFormed {
			rows, err = messagesTable.AllRaw(tx, `WHERE "id" IN (?`+strings.Repeat(", ?", len(path)-1)+`)`, args...)
		} else {
			rows, err = messagesTable.All(tx, `WHERE "id" IN (?`+strings.Repeat(", ?", len(path)-1)+`)`, args...)
		}
		if err != nil {
			return nil, err
		}
		got := make(map[string]*jsonx.Object, len(rows))
		for _, v := range rows {
			o := v.(*jsonx.Object)
			got[o.Val("id").(string)] = o
		}
		for _, mid := range path {
			if o, ok := got[mid]; ok {
				messages = append(messages, o)
			}
		}
	}
	for _, v := range messages {
		m := v.(*jsonx.Object)
		mid := m.Val("id").(string)
		slot := byID[mid].slotKey()
		sibs := bySlot[slot]
		idx := 0
		for i, s := range sibs {
			if s.id == mid {
				idx = i
				break
			}
		}
		em, ok := spreadBase(m.Val("metadata"))
		if !ok {
			return nil, deferWhy("metadata spread")
		}
		em.Set("slotId", slot)
		em.Set("depth", m.Val("depth"))
		em.Set("versionIndex", float64(idx))
		em.Set("versionCount", float64(len(sibs)))
		m.Set("metadata", em)
	}

	if win != nil {
		// Node's windowed read skips the chronology refresh: a page cannot
		// tell the whole conversation's chronology.
		t.Set("messages", messages)
		t.Set("messagesOffset", float64(offset))
		t.Set("messagesTotal", float64(total))
		return t, nil
	}
	chron, err := chronology(messages)
	if err != nil {
		return nil, err
	}
	stored, has := meta.Get("chronology")
	if !has || string(jsonx.Marshal(stored)) != string(jsonx.Marshal(chron)) {
		return nil, &staleChronology{deferReason{"chronology refresh"}, chron} // the refresh writes (and getThread broadcasts it)
	}
	t.Set("messages", messages)
	return t, nil
}

// cronEnvelope is the injected envelope of older cron jobs.
const cronEnvelope = `[System Event - CronJob "`

var automatedSources = map[string]bool{"cron": true, "heartbeat": true, "system": true, "loop": true, "goal": true, "background-resume": true, "auto": true}

// userParticipation is shared/lib/conversationTime.ts isUserParticipation;
// errDefer where Node's would throw.
func userParticipation(row *jsonx.Object) (bool, error) {
	msgVal := row.Val("message")
	if raw, isRaw := msgVal.(jsonx.Raw); isRaw {
		s := string(raw)
		if len(s) < 2 || s[0] != '{' {
			return false, errDefer
		}
		// Fast path: canonical JSON for non-user roles skips full AST parse.
		if !strings.Contains(s, `"role":"user"`) {
			return false, nil
		}
		if jsonx.Truthy(row.Val("parentToolCallId")) {
			return false, nil
		}
		if role, ok := jsonx.RawField(raw, "role"); ok {
			if role != "user" {
				return false, nil
			}
			meta, _ := jsonx.AsObject(row.Val("metadata"))
			if meta != nil {
				if jsonx.Truthy(meta.Val("isCompactionIndicator")) || jsonx.Truthy(meta.Val("automated")) {
					return false, nil
				}
				switch src := meta.Val("source").(type) {
				case string:
					if automatedSources[src] {
						return false, nil
					}
				case []any:
					return false, errDefer
				}
			}
			if !strings.Contains(s, cronEnvelope) &&
				(!strings.Contains(s, `"parts":`) || strings.Contains(s, `"parts":[{`) || strings.Contains(s, `"parts":[]`) || strings.Contains(s, `"parts":null`)) &&
				!strings.Contains(s, `"parts":[null`) {
				return true, nil
			}
		}
		parsed, err := jsonx.Parse([]byte(s))
		if err != nil {
			return false, errDefer
		}
		msgVal = parsed
	}
	msg, ok := jsonx.AsObject(msgVal)
	if !ok {
		return false, errDefer
	}
	if msg.Val("role") != "user" || jsonx.Truthy(row.Val("parentToolCallId")) {
		return false, nil
	}
	meta, _ := jsonx.AsObject(row.Val("metadata"))
	if meta != nil {
		if jsonx.Truthy(meta.Val("isCompactionIndicator")) || jsonx.Truthy(meta.Val("automated")) {
			return false, nil
		}
		switch src := meta.Val("source").(type) {
		case string:
			if automatedSources[src] {
				return false, nil
			}
		case []any:
			return false, errDefer // String([…]) joins
		}
	}
	parts, has := msg.Get("parts")
	if !has || parts == nil {
		return true, nil
	}
	list, ok := parts.([]any)
	if !ok {
		return false, errDefer
	}
	for _, p := range list {
		if p == nil {
			return false, errDefer
		}
		if po, ok := jsonx.AsObject(p); ok && po.Val("type") == "text" {
			text, ok := po.Val("text").(string)
			return !ok || !strings.HasPrefix(text, cronEnvelope), nil
		}
	}
	return true, nil
}

const isoLayout = "2006-01-02T15:04:05.000Z"

// chronology is conversationChronology(rows) over strict-ISO send times.
func chronology(rows []any) (*jsonx.Object, error) {
	var firstAt, lastAt string
	var firstMs, lastMs int64
	hasUser := false
	for _, v := range rows {
		row := v.(*jsonx.Object)
		user, err := userParticipation(row)
		if err != nil {
			return nil, err
		}
		if !user {
			continue
		}
		at, _ := row.Val("createdAt").(string)
		ms, ok := parseStrictISOMilli(at)
		if !ok {
			return nil, errDefer
		}
		if !hasUser {
			firstAt, lastAt = at, at
			firstMs, lastMs = ms, ms
			hasUser = true
			continue
		}
		if ms < firstMs {
			firstMs, firstAt = ms, at
		}
		if ms > lastMs {
			lastMs, lastAt = ms, at
		}
	}
	out := jsonx.NewObject()
	if hasUser {
		out.Set("firstUserMessageAt", firstAt)
		out.Set("lastUserMessageAt", lastAt)
	} else {
		out.Set("firstUserMessageAt", nil)
		out.Set("lastUserMessageAt", nil)
	}
	out.Set("coverage", "active-path")
	return out, nil
}

// imageLike reports a part extractAndPersistImages, persistUIMessageImages
// or slimMessageImagesForRenderer could rewrite (any file part, any tool
// output carrying an image): those reads and copies stay Node's. A part
// whose shape would make those helpers throw defers too.
func imageLike(msg any) (bool, error) {
	if raw, isRaw := msg.(jsonx.Raw); isRaw {
		s := string(raw)
		if len(s) < 2 || s[0] != '{' {
			return false, errDefer
		}
		if !strings.Contains(s, `"type":"file"`) && !strings.Contains(s, `"image_`) &&
			(!strings.Contains(s, `"parts":`) || strings.Contains(s, `"parts":[{`) || strings.Contains(s, `"parts":[]`) || strings.Contains(s, `"parts":null`)) {
			return false, nil
		}
		parsed, err := jsonx.Parse([]byte(s))
		if err != nil {
			return false, errDefer
		}
		msg = parsed
	}
	m, ok := jsonx.AsObject(msg)
	if !ok {
		return false, errDefer
	}
	parts, has := m.Get("parts")
	if !has || parts == nil {
		return false, nil
	}
	list, ok := parts.([]any)
	if !ok {
		return false, errDefer
	}
	for _, p := range list {
		po, ok := jsonx.AsObject(p)
		if !ok {
			return false, errDefer
		}
		if po.Val("type") == "file" {
			return true, nil
		}
		if out, ok := jsonx.AsObject(po.Val("output")); ok && (out.Has("image_base64") || out.Has("image_cache_file")) {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) getThread(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	id := router.Param(r, "id")
	live := s.GoOwned != nil && s.GoOwned(id)
	win := parseThreadWindow(r.URL.Query())
	var migrate, tree, dead, heal bool
	var t *jsonx.Object
	gone, stale, repair, gallery := false, false, false, false
	var fixed []string // G376: the rows a write transaction below rewrote
	artDir := s.artifactDir()
	// read is the thread read below; when the checks find nothing to
	// write it runs in their transaction (one snapshot, and lightRows read
	// once), else in its own after the write.
	read := func(tx dbtx, repaired bool) error {
		var err error
		if t, err = readGetThreadImagesAt(tx, id, live, s.threadImages(), win, repaired); err != nil || t == nil {
			gone = errors.Is(err, errWindowGone)
			var sc *staleChronology
			var sa *staleArtifact
			var sg *staleGallery
			stale = errors.As(err, &sc) && ChronologyRefreshEnabled()
			repair = errors.As(err, &sa) && artDir != ""
			gallery = errors.As(err, &sg) && s.galleryFixOn()
			if !stale && !repair && !gallery {
				logDefer(id, err)
			}
			return err
		}
		return nil
	}
	var readErr error
	readDone := false
	if err := readTx(r.Context(), db, func(tx dbtx) (err error) {
		tx = &lightMemo{dbtx: tx}
		if migrate, err = emptyPathMigrates(tx, id); err != nil || migrate {
			return err
		}
		if _, _, tree, err = treePathMigration(tx, id, live); err != nil || tree {
			return err
		}
		if _, _, dead, err = deadPath(tx, id); err != nil || dead {
			return err
		}
		h, err := planPathHeal(tx, id)
		if heal = h != nil; err != nil || heal {
			return err
		}
		if readErr, readDone = read(tx, false), true; readErr != nil {
			readErr = keepWhy(readErr) // as readTx hands it back
		}
		return nil
	}); err != nil {
		logDefer(id, err)
		return err
	}
	if migrate {
		var synced *jsonx.Object
		if err := writeTx(r.Context(), db, func(tx *sql.Tx) (err error) { synced, err = migrateEmptyPath(tx, id); return err }); err != nil {
			return err
		}
		if synced != nil && s.ThreadSync != nil {
			// getThread: the chronology the read stored differs from the one
			// before it.
			if err := s.ThreadSync(r.Context(), "thread_updated", synced); err != nil {
				log.Printf("[threads-http] thread %s: thread_updated: %v", id, err)
			}
		}
	} else if tree {
		// A thread with messages but no _activePathRebuilt: the one-time
		// migration and the chronology refresh after it, in one transaction.
		var synced *jsonx.Object
		var migrated bool
		if err := writeTx(r.Context(), db, func(tx *sql.Tx) (err error) {
			synced, migrated, err = migrateTreeRead(tx, id, live)
			return err
		}); err != nil {
			logDefer(id, err)
			return err
		}
		if migrated {
			pathMigrated(id)
		}
		if synced != nil && s.ThreadSync != nil {
			if err := s.ThreadSync(r.Context(), "thread_updated", synced); err != nil {
				log.Printf("[threads-http] thread %s: thread_updated: %v", id, err)
			}
		}
	} else if dead {
		// G258: a thread whose path names only messages that are gone.
		var synced *jsonx.Object
		if err := writeTx(r.Context(), db, func(tx *sql.Tx) (err error) { synced, err = repairDeadPath(tx, id, win == nil); return err }); err != nil {
			logDefer(id, err)
			return err
		}
		if synced != nil && s.ThreadSync != nil {
			if err := s.ThreadSync(r.Context(), "thread_updated", synced); err != nil {
				log.Printf("[threads-http] thread %s: thread_updated: %v", id, err)
			}
		}
	} else if heal {
		// G458: the slot dedupe and the dangling-entry drop.
		if err := writeTx(r.Context(), db, func(tx *sql.Tx) error { return healPath(tx, id) }); err != nil {
			logDefer(id, err)
			return err
		}
	}
	// The read after a repair answers the state it left, as Node's does.
	repaired := dead || heal
	if !readDone {
		readErr = readTx(r.Context(), db, func(tx dbtx) error { return read(tx, repaired) })
	}
	if err := readErr; err != nil && repair {
		// G229: the stale artifact workspace repair in Go.
		if werr := writeTx(r.Context(), db, func(tx *sql.Tx) (err error) {
			fixed = fixed[:0]
			t, err = repairedRead(tx, artDir, func() (*jsonx.Object, error) {
				return readGetThreadImagesAt(tx, id, live, s.galleryFixImages(r.Context(), tx, &fixed), win, repaired)
			})
			logDefer(id, err)
			return err
		}); werr != nil {
			return werr
		}
		s.reindexFixed(r.Context(), db, fixed)
	} else if err != nil && gallery {
		// G376: extractAndPersistImages' gallery URL rewrite in Go.
		if werr := writeTx(r.Context(), db, func(tx *sql.Tx) (err error) {
			fixed = fixed[:0]
			t, err = readGetThreadImagesAt(tx, id, live, s.galleryFixImages(r.Context(), tx, &fixed), win, repaired)
			logDefer(id, err)
			return err
		}); werr != nil {
			return werr
		}
		s.reindexFixed(r.Context(), db, fixed)
	} else if err != nil && stale {
		// G7 part 5: getThreadWithMessages' chronology refresh in Go, so a
		// read after a turn does not need Node.
		var synced *jsonx.Object
		if werr := writeTx(r.Context(), db, func(tx *sql.Tx) (err error) {
			fixed = fixed[:0]
			t, synced, err = refreshThreadChronology(tx, id, func() (*jsonx.Object, error) {
				return repairedRead(tx, artDir, func() (*jsonx.Object, error) {
					return readGetThreadImagesAt(tx, id, live, s.galleryFixImages(r.Context(), tx, &fixed), nil, repaired)
				})
			})
			logDefer(id, err)
			return err
		}); werr != nil {
			return werr
		}
		s.reindexFixed(r.Context(), db, fixed)
		if synced != nil && s.ThreadSync != nil {
			if err := s.ThreadSync(r.Context(), "thread_updated", synced); err != nil {
				log.Printf("[threads-http] thread %s: thread_updated: %v", id, err)
			}
		}
	} else if err != nil {
		if gone {
			httpx.Send(w, r, 409, "application/json; charset=utf-8", []byte(`{"error":"Message is no longer on the thread path","code":"window_anchor_gone"}`))
			return nil
		}
		return err
	}
	if t == nil {
		httpx.Error(w, r, 404, "Thread not found")
		return nil
	}
	body := jsonx.Marshal(t)
	if live && win == nil && jsonx.Truthy(t.Val("isGenerating")) {
		log.Printf("[threads-http] thread %s: GET while generating served in Go", id)
		if s.ShadowGet != nil && s.NodeIdle != nil && s.NodeIdle() {
			log.Printf("[threads-http] thread %s: GET while generating not compared (Node not started)", id)
		} else if s.ShadowGet != nil {
			// At most shadowSlots compares at once: a poller's burst of
			// reads must not flood Node's accept queue (the extra reads
			// are simply not compared).
			select {
			case shadowSlots <- struct{}{}:
				go func() {
					defer func() { <-shadowSlots }()
					s.shadowGetThread(id, db, body)
				}()
			default:
			}
		}
	}
	if s.OverlayLive != nil && s.OverlayLive(id, t) {
		body = jsonx.Marshal(t)
	}
	httpx.Send(w, r, 200, "application/json; charset=utf-8", body)
	return nil
}

var shadowSlots = make(chan struct{}, 4)

// deferWhy is errDefer carrying why the read is Node's; getThread logs it
// under ALMA_GO_LAZY_TRACE / ALMA_GO_BRIDGE_TRACE (G7 part 5's tally).
func deferWhy(why string) error { return &deferReason{why} }

type deferReason struct{ why string }

func (d *deferReason) Error() string { return "deferred to Node: " + d.why }
func (d *deferReason) Unwrap() error { return errDefer }

// DeferWhy puts the why in the Node wake reason (httpx.DeferWhy): every
// deferWhy phrase is fixed text from this package, never thread data.
func (d *deferReason) DeferWhy() string { return d.why }

// deferTrace is set when getThread logs its deferrals.
var deferTrace = os.Getenv("ALMA_GO_LAZY_TRACE") == "1" || os.Getenv("ALMA_GO_BRIDGE_TRACE") == "1"

func logDefer(id string, err error) {
	if !errors.Is(err, errDefer) {
		return
	}
	why := "unnamed"
	var d *deferReason
	if errors.As(err, &d) {
		why = d.why
	}
	// G246: without the trace, each thread's reason is logged once (a read
	// Go hands back wakes Node, so the log says which rule did it).
	if !deferTrace && !deferFirst(id, why) {
		return
	}
	log.Printf("[threads-http] thread %s: GET defers to Node (%s)", id, why)
}

// deferSeen is the thread/reason pairs logged without the trace (at most
// deferSeenMax; past that, nothing more is logged).
var (
	deferSeenMu sync.Mutex
	deferSeen   = map[string]bool{}
)

const deferSeenMax = 512

func deferFirst(id, why string) bool {
	deferSeenMu.Lock()
	defer deferSeenMu.Unlock()
	k := id + "\x00" + why
	if deferSeen[k] || len(deferSeen) >= deferSeenMax {
		return false
	}
	deferSeen[k] = true
	return true
}

// shadowGetThread (contract runs only: ALMA_CT_SHADOW_READS=1) asks Node for
// the read Go just served and logs whether the two answers are the same
// bytes. A turn is writing rows while it runs, so a compare only counts when
// Go's own read is the same before and after Node's: then the two servers
// read the same state and any difference is real ("differs"). When the
// thread changed around Node's read (or Node could not answer: a deleted
// thread, a server shutting down) the compare is retried and, after three
// tries, logged as "inconclusive".
func (s *Service) shadowGetThread(id string, db *sql.DB, goBody []byte) {
	reread := func() []byte {
		var t *jsonx.Object
		if err := readTx(context.Background(), db, func(tx dbtx) error {
			var err error
			t, err = readGetThreadImages(tx, id, true, s.threadImages())
			return err
		}); err != nil || t == nil {
			return nil
		}
		return jsonx.Marshal(t)
	}
	why := ""
	for attempt := 1; attempt <= 3; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		status, nodeBody, err := s.ShadowGet(ctx, "/api/threads/"+url.PathEscape(id))
		cancel()
		after := reread()
		switch {
		case err == nil && status == 200 && bytes.Equal(bytes.TrimSpace(nodeBody), goBody):
			log.Printf("[threads-http] thread %s: GET while generating identical to Node", id)
			return
		case err == nil && status == 200 && after != nil && bytes.Equal(after, goBody):
			log.Printf("[threads-http] thread %s: GET while generating differs from Node (%d vs %d bytes)", id, len(goBody), len(nodeBody))
			return
		case err != nil:
			why = "node: " + err.Error()
		case status != 200:
			why = "node status " + strconv.Itoa(status)
		default:
			why = "thread changed during the compare"
		}
		if after == nil {
			break
		}
		goBody = after
	}
	log.Printf("[threads-http] thread %s: GET while generating compare inconclusive (%s)", id, why)
}

// staleChronology is the chronology refresh getThreadWithMessages would
// write: the conversation's chronology differs from the stored one.
type staleChronology struct {
	deferReason
	chron *jsonx.Object
}

func (e *staleChronology) Unwrap() error { return errDefer }

// ChronologyRefreshEnabled: GET /api/threads/:id writes the chronology
// refresh in Go (G7 part 5). Kill switch ALMA_NODE_GEN_THREAD_REFRESH=1
// (OWNER / REGISTRY imply it): such a read defers to Node, as before.
func ChronologyRefreshEnabled() bool {
	return os.Getenv("ALMA_NODE_GEN_THREAD_REFRESH") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// refreshChronology is getThread's read when the only write it needs is the
// chronology refresh: inside the write transaction it reads again, stores
// {metadata: {chronology}} with skipUpdatedAt (updateThread's merge) and
// reads once more, which is the thread Node answers. It also answers the
// row getThread broadcasts as thread_updated (getThreadById after the
// write). Any other write the read needs (a second stale field, image
// parts, the artifact workspace repair) rolls the whole read back to Node.
func refreshChronology(tx *sql.Tx, id string, live bool) (*jsonx.Object, *jsonx.Object, error) {
	return refreshThreadChronology(tx, id, func() (*jsonx.Object, error) { return readGetThread(tx, id, live) })
}

// refreshThreadChronology is refreshChronology with the read given: GET
// /api/threads/:id's (readGetThread) or getThreadWithMessages' own
// (readThread, the context gauge's).
func refreshThreadChronology(tx *sql.Tx, id string, read func() (*jsonx.Object, error)) (*jsonx.Object, *jsonx.Object, error) {
	_, err := read()
	var sc *staleChronology
	if !errors.As(err, &sc) {
		if err == nil {
			err = deferWhy("chronology changed before the write")
		}
		return nil, nil, err
	}
	cm := jsonx.NewObject()
	cm.Set("chronology", sc.chron)
	upd := jsonx.NewObject()
	upd.Set("metadata", cm)
	synced, err := updateRow(tx, id, upd, true)
	if err != nil {
		return nil, nil, err
	}
	t, err := read()
	if err != nil || t == nil {
		if err == nil {
			err = deferWhy("thread gone during the refresh")
		}
		return nil, nil, err
	}
	return t, synced, nil
}

// migrateEmptyPath is getThreadWithMessages' writes for a settled thread
// with no message rows (a thread just created, whose metadata is {}): the
// one-time activePath migration, activePath [] and then {...metadata,
// activePath: [], _activePathRebuilt: true} (the tree walk finds no root, so
// the path stays empty), then the chronology refresh, all with
// skipUpdatedAt. It returns the row getThread broadcasts as thread_updated
// when the stored chronology changed, else nil. Any other thread is left as
// it is, and readThread defers it to Node when its read would write.
func migrateEmptyPath(tx *sql.Tx, id string) (*jsonx.Object, error) {
	ok, err := emptyPathMigrates(tx, id)
	if err != nil || !ok {
		return nil, err
	}
	t, err := threadsTable.One(tx, `WHERE "id" = ?`, id)
	if err != nil {
		return nil, err
	}
	meta, _ := jsonx.AsObject(t.Val("metadata"))
	prev, hadChron := meta.Get("chronology")
	next := meta.Clone()
	next.Set("activePath", []any{})
	next.Set("_activePathRebuilt", true)
	upd := jsonx.NewObject()
	upd.Set("metadata", next)
	if _, err := updateRow(tx, id, upd, true); err != nil {
		return nil, err
	}
	chron, err := chronology(nil)
	if err != nil {
		return nil, err
	}
	if hadChron && string(jsonx.Marshal(prev)) == string(jsonx.Marshal(chron)) {
		return nil, nil
	}
	cm := jsonx.NewObject()
	cm.Set("chronology", chron)
	upd = jsonx.NewObject()
	upd.Set("metadata", cm)
	return updateRow(tx, id, upd, true)
}

// emptyPathMigrates is migrateEmptyPath's condition.
func emptyPathMigrates(tx dbtx, id string) (bool, error) {
	t, err := threadsTable.One(tx, `WHERE "id" = ?`, id)
	if err != nil || t == nil || jsonx.Truthy(t.Val("isGenerating")) {
		return false, err
	}
	if ok, err := rawMetadataOK(tx, id); err != nil || !ok {
		return false, err
	}
	meta, ok := jsonx.AsObject(t.Val("metadata"))
	if !ok || jsonx.Truthy(meta.Val("_activePathRebuilt")) {
		return false, nil
	}
	if p, has := meta.Get("activePath"); has {
		if list, ok := p.([]any); !ok || len(list) > 0 {
			return false, nil
		}
	}
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM "chat_messages" WHERE "thread_id" = ?`, id).Scan(&n); err != nil {
		return false, err
	}
	return n == 0, nil
}

// readGetThread is getThread's read: readThread plus the checks for what
// Node's handler would write (errDefer).
func readGetThread(tx dbtx, id string, live bool, win ...*threadWindowReq) (*jsonx.Object, error) {
	return readGetThreadImages(tx, id, live, nil, win...)
}

// readGetThreadImages is readGetThread with getThread's image pass (G228):
// a row with image parts is answered as extractAndPersistImages +
// slimMessageForRenderer answer it when images says the row needs no
// rewrite (changing it in place); nil, or a row it refuses, is Node's.
func readGetThreadImages(tx dbtx, id string, live bool, images func(dbtx, *jsonx.Object) string, win ...*threadWindowReq) (*jsonx.Object, error) {
	var w *threadWindowReq
	if len(win) > 0 {
		w = win[0]
	}
	return readGetThreadImagesAt(tx, id, live, images, w, false)
}

// readGetThreadImagesAt is readGetThreadImages after a dead-path repair
// when repaired (readThreadWindowAt).
func readGetThreadImagesAt(tx dbtx, id string, live bool, images func(dbtx, *jsonx.Object) string, w *threadWindowReq, repaired bool) (*jsonx.Object, error) {
	t, err := readThreadWindowWF(tx, id, w, repaired, true, live)
	if err != nil || t == nil {
		return t, err
	}
	// The stale artifact workspace repair writes.
	if jsonx.Truthy(t.Val("enableArtifacts")) {
		if ws, _ := t.Val("artifactWorkspaceId").(string); ws != "" {
			ok, err := workspaceExists(tx, ws)
			if err != nil {
				return nil, deferWhy("stale artifact workspace")
			}
			if !ok {
				title, named := t.Val("title").(string)
				if !named {
					return nil, deferWhy("stale artifact workspace")
				}
				return nil, &staleArtifact{deferReason{"stale artifact workspace"}, id, title, ws} // G229
			}
		}
	}
	for _, v := range t.Val("messages").([]any) {
		row := v.(*jsonx.Object)
		img, err := imageLike(row.Val("message"))
		if err != nil || !img {
			if err != nil {
				return nil, deferWhy("image parts")
			}
			continue
		}
		if images == nil {
			return nil, deferWhy("image parts")
		}
		if raw, isRaw := row.Val("message").(jsonx.Raw); isRaw {
			parsed, perr := jsonx.Parse([]byte(raw))
			if perr != nil {
				return nil, deferWhy("image parts")
			}
			row.Set("message", parsed)
		}
		if why := images(tx, row); why != "" {
			if why == staleGalleryWhy {
				return nil, &staleGallery{deferReason{"image parts: " + why}} // G376
			}
			return nil, deferWhy("image parts: " + why) // G375b: which case
		}
	}
	return t, nil
}

// threadImages is getThread's image pass: the broadcast's (same rules, same
// gallery cache). Kill switch ALMA_NODE_GET_THREAD_IMAGES=1: image threads
// are read by Node, as before.
func (s *Service) threadImages() func(dbtx, *jsonx.Object) string {
	if os.Getenv("ALMA_NODE_GET_THREAD_IMAGES") == "1" {
		return nil
	}
	return s.imageRowWhy
}

// ---- branch ------------------------------------------------------------------

// branchTxHook, when set (tests), runs inside the branch transaction after
// every row is written and before the commit.
var branchTxHook func()

// branchTitle is buildBranchTitle; ok false defers.
func branchTitle(srcTitle string, anchor *jsonx.Object) (string, bool) {
	msg, ok := jsonx.AsObject(anchor.Val("message"))
	if !ok {
		return "", false
	}
	preview := ""
	if parts, has := msg.Get("parts"); has && parts != nil {
		list, ok := parts.([]any)
		if !ok {
			return "", false
		}
		for _, p := range list {
			po, ok := jsonx.AsObject(p)
			if !ok {
				return "", false
			}
			if po.Val("type") != "text" {
				continue
			}
			switch text := po.Val("text").(type) {
			case nil:
			case string:
				u := utf16.Encode([]rune(text))
				if len(u) > 30 {
					if utf16.IsSurrogate(rune(u[29])) && u[29] < 0xdc00 {
						return "", false // the slice cuts a pair
					}
					u = u[:30]
				}
				preview = string(utf16.Decode(u))
			default:
				return "", false
			}
			break
		}
	}
	title := "Branch of " + srcTitle
	if preview != "" {
		title += " - " + preview
		if len(utf16.Encode([]rune(preview))) >= 30 {
			title += "..."
		}
	}
	return title, true
}

// branchBot is the bot a branch of srcID goes on with, "" for Alma: the one
// whose DM, routine run or branch the source is. Before, a bot's DM branched
// into a chat Alma answered (Discord: Taichi94). Not a room's: there several
// bots speak.
func branchBot(tx *sql.Tx, srcID string, meta any) string {
	if md, ok := jsonx.AsObject(meta); ok && md != nil {
		for _, key := range []string{"botDm", "botRoutine", "botChat"} {
			if o, ok := jsonx.AsObject(md.Val(key)); ok && o != nil {
				if id, _ := o.Val("botId").(string); id != "" {
					return id
				}
			}
		}
	}
	// A DM from before metadata.botDm: the bot's row names it. No bots
	// table yet reads as no bot.
	var id string
	if tx.QueryRow(`SELECT "id" FROM "bots" WHERE "dm_thread_id" = ? AND "is_default" = 0 LIMIT 1`, srcID).Scan(&id) != nil {
		return ""
	}
	return id
}

func (s *Service) branch(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	in, ok := jsonBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	db, err := s.writeDB()
	if err != nil {
		return err
	}
	if s.Node == nil {
		return httpx.ErrDefer // the copies' indexers are Node's
	}
	if !jsonx.Truthy(in.Val("targetMessageId")) {
		httpx.Error(w, r, 400, "targetMessageId is required")
		return nil
	}
	target, ok := in.Val("targetMessageId").(string)
	if !ok {
		return httpx.ErrDefer
	}
	title := ""
	if v := in.Val("title"); jsonx.Truthy(v) {
		if title, ok = v.(string); !ok {
			return httpx.ErrDefer
		}
	}
	srcID := router.Param(r, "id")
	sideRun, isSide := sidechat.Asked(in.Val(sidechat.RecordKey))

	status := 0
	var branch *jsonx.Object
	var copyIDs []any
	if err := writeTx(r.Context(), db, func(tx *sql.Tx) error {
		src, err := readThread(tx, srcID)
		if err != nil {
			return err
		}
		if src == nil {
			status = 404
			return nil
		}
		msgs := src.Val("messages").([]any)
		idx := -1
		for i, v := range msgs {
			if v.(*jsonx.Object).Val("id") == target {
				idx = i
				break
			}
		}
		if idx == -1 {
			status = -404
			return nil
		}
		if title == "" {
			srcTitle, ok := src.Val("title").(string)
			if !ok {
				return errDefer
			}
			if title, ok = branchTitle(srcTitle, msgs[idx].(*jsonx.Object)); !ok {
				return errDefer
			}
		}
		var model any
		if m := src.Val("model"); jsonx.Truthy(m) {
			if model, ok = m.(string); !ok {
				return errDefer
			}
		}
		// A branch keeps its source's project and names its source as its
		// parent, as branchThread's createThread call does.
		var workspace any
		if v := src.Val("workspaceId"); jsonx.Truthy(v) {
			if workspace, ok = v.(string); !ok {
				return errDefer
			}
		}

		// The copies, as branchThread's addMessage calls make them.
		type copyRow struct {
			id   string
			msg  *jsonx.Object
			meta any
			from any // the source's UI message id, its turn context's key
		}
		var copies []copyRow
		for _, v := range msgs[:idx+1] {
			m := v.(*jsonx.Object)
			um, ok := jsonx.AsObject(m.Val("message"))
			if !ok {
				return errDefer
			}
			parts, _ := um.Val("parts").([]any)
			if p := um.Val("parts"); p != nil && parts == nil {
				if !jsonx.Truthy(p) {
					continue
				}
				return errDefer // a non-array parts
			}
			if len(parts) == 0 {
				continue
			}
			if img, err := imageLike(um); err != nil || img {
				return errDefer // persistUIMessageImages
			}
			role, ok := um.Val("role").(string)
			if !ok {
				return errDefer
			}
			norm := make([]any, len(parts))
			for i, p := range parts {
				po := p.(*jsonx.Object)
				if po.Val("type") == "reasoning" && po.Val("state") == "streaming" {
					po = po.Clone()
					po.Set("state", "done")
				}
				norm[i] = po
			}
			ui := jsonx.NewObject()
			ui.Set("id", dbrow.NewID())
			ui.Set("role", role)
			ui.Set("parts", norm)
			copies = append(copies, copyRow{msg: ui, meta: m.Val("metadata"), from: um.Val("id")})
		}
		if len(copies) == 0 {
			return errDefer // Node's empty branch goes through the lazy migration
		}

		newID := dbrow.NewID()
		base := time.Now().UTC().Truncate(time.Millisecond)
		at := func(k int) string { return base.Add(time.Duration(k) * time.Millisecond).Format(isoLayout) }

		// The final metadata, keys in the order Node's successive merges
		// leave them: the fork's branchOf (what nests it under its source;
		// parentThreadId alone is also a channel's /new continuation),
		// addMessage's chronology (user participations),
		// the activePath append, the hydrated read's _activePathRebuilt,
		// then the chronology refresh (in place, or appended).
		path := make([]any, len(copies))
		rows := make([]any, len(copies))
		firstUser := -1
		for k := range copies {
			copies[k].id = newID + "--" + copies[k].msg.Val("id").(string)
			path[k] = copies[k].id
			row := jsonx.NewObject()
			row.Set("message", copies[k].msg)
			row.Set("metadata", copies[k].meta)
			row.Set("createdAt", at(k+1))
			rows[k] = row
			user, err := userParticipation(row)
			if err != nil {
				return err
			}
			if user && firstUser == -1 {
				firstUser = k
			}
		}
		chron, err := chronology(rows)
		if err != nil {
			return err
		}
		meta := jsonx.NewObject()
		meta.Set("branchOf", srcID)
		if isSide {
			meta.Set(sidechat.RecordKey, sidechat.Record(srcID, len(copies), sideRun))
		}
		if srcMeta, ok := jsonx.AsObject(src.Val("metadata")); ok {
			if tg, ok := jsonx.AsObject(srcMeta.Val("threadGroup")); ok {
				if id, ok1 := tg.Val("id").(string); ok1 && strings.TrimSpace(id) != "" {
					if name, ok2 := tg.Val("name").(string); ok2 && strings.TrimSpace(name) != "" {
						tgCopy := jsonx.NewObject()
						tgCopy.Set("id", strings.TrimSpace(id))
						tgCopy.Set("name", strings.TrimSpace(name))
						meta.Set("threadGroup", tgCopy)
					}
				}
			}
		}
		if botID := branchBot(tx, srcID, src.Val("metadata")); botID != "" {
			o := jsonx.NewObject()
			o.Set("botId", botID)
			meta.Set("botChat", o)
		}
		// A context window set for the chat is this one's too.
		if srcMeta, ok := jsonx.AsObject(src.Val("metadata")); ok && srcMeta != nil {
			if own, ok := jsonx.AsObject(srcMeta.Val("contextWindows")); ok && own != nil {
				meta.Set("contextWindows", own.Clone())
			}
			if srcMeta.Val(UltrafastKey) == true {
				meta.Set(UltrafastKey, true)
			}
		}
		if firstUser == 0 {
			meta.Set("chronology", chron)
		}
		meta.Set("activePath", path)
		if firstUser > 0 {
			meta.Set("chronology", chron)
		}
		meta.Set("_activePathRebuilt", true)
		meta.Set("chronology", chron)

		last := at(len(copies))
		if _, err := tx.Exec(`INSERT INTO "chat_threads" ("id", "title", "model", "tools", "tools_compact_view", "prompt_app_id", "workspace_id", "artifact_workspace_id", "is_generating", "is_favorited", "is_favorite_pinned", "favorite_pinned_order", "sidebar_pin_slot", "is_incognito", "enable_artifacts", "parent_thread_id", "reasoning_effort", "fast_mode", "skill_ids", "metadata", "created_at", "updated_at")
			VALUES (?, ?, ?, NULL, NULL, NULL, ?, NULL, 0, 0, 0, NULL, NULL, 0, 0, ?, 'medium', NULL, NULL, ?, ?, ?)`,
			newID, title, model, workspace, srcID, string(jsonx.Marshal(meta)), at(0), last); err != nil {
			return err
		}
		var parent any
		for k, c := range copies {
			metaText := "{}"
			if o, ok := jsonx.AsObject(c.meta); ok {
				metaText = string(jsonx.Marshal(o))
			}
			if _, err := tx.Exec(`INSERT INTO "chat_messages" ("id", "thread_id", "parent_id", "slot_id", "depth", "parent_tool_call_id", "message", "timestamp", "metadata", "created_at", "updated_at")
				VALUES (?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?)`,
				c.id, newID, parent, c.id, k, string(jsonx.Marshal(c.msg)), at(k+1), metaText, at(k+1), at(k+1)); err != nil {
				return err
			}
			parent = c.id
			copyIDs = append(copyIDs, c.id)
			// Each copy keeps the turn context its source was sent with:
			// replayed byte for byte, the branch's history is its source's
			// and the provider's prompt cache carries over (Discord: Kayphoon).
			if from, ok := c.from.(string); ok {
				tx.Exec(`INSERT OR IGNORE INTO turn_contexts (message_id, thread_id, memory, dynamic, created_at)
					SELECT ?, ?, memory, dynamic, ? FROM turn_contexts WHERE thread_id = ? AND message_id = ?`,
					c.msg.Val("id"), newID, dbrow.Now(), srcID, from) //nolint:errcheck
			}
		}
		// Its reasoning level, Fast mode and skills are its source's, as
		// branchThread's updateThread sets them: a side chat asks the way its
		// thread was asking, and the same skills keep the same system prompt.
		if _, err := tx.Exec(`UPDATE "chat_threads" SET
			"reasoning_effort" = COALESCE(NULLIF((SELECT "reasoning_effort" FROM "chat_threads" WHERE "id" = ?), ''), "reasoning_effort"),
			"fast_mode" = COALESCE((SELECT "fast_mode" FROM "chat_threads" WHERE "id" = ?), "fast_mode"),
			"skill_ids" = COALESCE((SELECT "skill_ids" FROM "chat_threads" WHERE "id" = ?), "skill_ids")
			WHERE "id" = ?`, srcID, srcID, srcID, newID); err != nil {
			return err
		}
		if branchTxHook != nil {
			branchTxHook()
		}
		// The hydrated branch, read back inside the transaction.
		if branch, err = readThread(tx, newID); err != nil || branch == nil {
			return errDefer
		}
		return nil
	}); err != nil {
		return err
	}
	switch status {
	case 404:
		httpx.Error(w, r, 404, "Source thread not found")
		return nil
	case -404:
		httpx.Error(w, r, 404, "Target message not found in source thread")
		return nil
	}
	if rest := s.indexCopies(r.Context(), db, copyIDs); len(rest) > 0 {
		if _, err := s.threadsRT(r.Context(), "index-messages", "messageIds", rest); err != nil {
			log.Printf("[threads-b22] branch: indexing the copies: %v", err)
		}
	}
	s.broadcast(r.Context(), "thread_created", branch)
	httpx.JSON(w, r, 201, branch)
	return nil
}

// ---- activate ----------------------------------------------------------------

func (s *Service) activate(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if len(body) > 0 || over {
		if _, ok := jsonBody(r, body, over); !ok {
			return httpx.ErrDefer
		}
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	if s.Node == nil {
		return httpx.ErrDefer
	}
	id := router.Param(r, "id")
	t, err := threadsTable.One(db, `WHERE "id" = ?`, id)
	if err != nil {
		return httpx.ErrDefer
	}
	if t == nil {
		httpx.Error(w, r, 404, "Thread not found")
		return nil
	}
	if s.activateInGo(r.Context(), id) {
		ok := jsonx.NewObject()
		ok.Set("success", true)
		httpx.JSON(w, r, 200, ok)
		return nil
	}
	out, err := s.threadsRT(r.Context(), "activate", "threadId", id)
	if err != nil || out.Val("found") != true {
		return httpx.ErrDefer
	}
	ok := jsonx.NewObject()
	ok.Set("success", true)
	httpx.JSON(w, r, 200, ok)
	return nil
}

// ---- rollback ----------------------------------------------------------------

// rollbackTxHook, when set (tests), runs inside the message-deleting
// transaction after the deletes and before the commit.
var rollbackTxHook func()

// deleteMessageRow is databaseService.deleteMessage's writes for one row
// known to exist: the row, its gallery images, FTS entry and reference
// links, and the thread's updatedAt.
func deleteMessageRow(ctx context.Context, tx dbtx, id, threadID string) (bool, error) {
	res, err := tx.Exec(`DELETE FROM "chat_messages" WHERE "id" = ?`, id)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if _, err := tx.Exec(`DELETE FROM gallery_images WHERE message_id = ?`, id); err != nil {
		return false, err
	}
	deleteMessageFTS(ctx, tx, id)
	tx.Exec(`DELETE FROM reference_links WHERE message_id = ?`, id) //nolint:errcheck
	_, err = tx.Exec(`UPDATE "chat_threads" SET "updated_at" = ? WHERE "id" = ?`, dbrow.Now(), threadID)
	return err == nil, err
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func (s *Service) rollback(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	in, ok := jsonBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	db, err := s.writeDB()
	if err != nil {
		return err
	}
	if s.Node == nil {
		return httpx.ErrDefer
	}
	mode, _ := in.Val("mode").(string)
	if mode != "files-only" && mode != "files-and-messages" {
		httpx.Error(w, r, 400, `Invalid mode. Must be "files-only" or "files-and-messages"`)
		return nil
	}
	msgID := router.Param(r, "messageId")

	var threadID, targetTS, wsPath string
	var snapshotID any
	status, errText := 0, ""
	if err := readTx(r.Context(), db, func(tx dbtx) error {
		m, err := messagesTable.One(tx, `WHERE "id" = ?`, msgID)
		if err != nil {
			return err
		}
		if m == nil {
			status, errText = 404, "Message not found"
			return nil
		}
		threadID, _ = m.Val("threadId").(string)
		targetTS, _ = m.Val("timestamp").(string)
		if snapshotID = metaField(m, "snapshotId"); !jsonx.Truthy(snapshotID) {
			status, errText = 400, "No snapshot associated with this message. Cannot rollback."
			return nil
		}
		t, err := threadsTable.One(tx, `WHERE "id" = ?`, threadID)
		if err != nil {
			return err
		}
		if t == nil {
			status, errText = 404, "Thread not found"
			return nil
		}
		for _, k := range []string{"artifactWorkspaceId", "workspaceId"} {
			ws, _ := t.Val(k).(string)
			if ws == "" || wsPath != "" {
				continue
			}
			var p sql.NullString
			err := tx.QueryRow(`SELECT "path" FROM "workspaces" WHERE "id" = ?`, ws).Scan(&p)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			wsPath = p.String
		}
		if wsPath == "" {
			status, errText = 400, "No workspace associated with this thread. Cannot rollback files."
			return nil
		}
		if mode == "files-and-messages" {
			// getMessagesByThreadId JSON.parses every row: a row it would
			// throw on makes Node answer 500 after the files are restored.
			var bad int
			if err := tx.QueryRow(`SELECT count(*) FROM "chat_messages" WHERE "thread_id" = ? AND (json_valid("message") = 0 OR ("metadata" IS NOT NULL AND json_valid("metadata") = 0))`, threadID).Scan(&bad); err != nil || bad > 0 {
				return errDefer
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if status != 0 {
		httpx.Error(w, r, status, errText)
		return nil
	}
	if !isASCII(targetTS) {
		return httpx.ErrDefer // JS string order vs SQLite's
	}

	if s.Busy != nil && s.Busy(threadID) {
		// A generation is running, or a send is being prepared: Node's answer.
		log.Printf("[threads-http] thread %s: rollback deferred to Node (generation running)", threadID)
		return httpx.ErrDefer
	}
	// Node checks for a live generation and restores the files in one step;
	// while it is idle (no Node turn can run), Go restores them (G232).
	out, err := s.rollbackFilesInGo(snapshotID, wsPath)
	if errors.Is(err, errNodeRollback) {
		out, err = s.threadsRTLong(r.Context(), "rollback-files", "threadId", threadID, "workspacePath", wsPath, "snapshotId", snapshotID)
	}
	if err != nil || out.Val("busy") == true {
		return httpx.ErrDefer
	}
	if thrown, ok := out.Val("thrown").(string); ok {
		httpx.Error(w, r, 500, "Failed to rollback to message: "+thrown)
		return nil
	}
	res, ok := jsonx.AsObject(out.Val("result"))
	if !ok {
		httpx.Error(w, r, 500, "Failed to rollback to message: the Node bridge answered nothing")
		return nil
	}
	if !jsonx.Truthy(res.Val("success")) {
		msg := "Failed to rollback files"
		if e := res.Val("error"); jsonx.Truthy(e) {
			msg = jsonx.ToString(e)
		}
		httpx.Error(w, r, 500, msg)
		return nil
	}

	deleted := []any{}
	if mode == "files-and-messages" {
		if err := writeTx(r.Context(), db, func(tx *sql.Tx) error {
			deleted = []any{}
			rows, err := tx.Query(`SELECT "id", "timestamp" FROM "chat_messages" WHERE "thread_id" = ? ORDER BY "timestamp" ASC`, threadID)
			if err != nil {
				return err
			}
			var later []string
			for rows.Next() {
				var id, ts string
				if err := rows.Scan(&id, &ts); err != nil {
					rows.Close()
					return err
				}
				if !isASCII(ts) {
					rows.Close()
					return errDefer
				}
				if ts > targetTS {
					later = append(later, id)
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			for _, id := range later {
				ok, err := deleteMessageRow(r.Context(), tx, id, threadID)
				if err != nil {
					return err
				}
				if ok {
					deleted = append(deleted, id)
				}
			}
			if rollbackTxHook != nil {
				rollbackTxHook()
			}
			return nil
		}); err != nil {
			// The files are restored already: Node's handler would answer
			// its catch-all 500 after a failed delete, too.
			httpx.Error(w, r, 500, "Failed to rollback to message: the message delete failed")
			return nil
		}
	}

	ev := jsonx.NewObject()
	ev.Set("messageId", msgID)
	ev.Set("threadId", threadID)
	ev.Set("mode", mode)
	if v, has := res.Get("restoredFiles"); has {
		ev.Set("restoredFiles", v)
	}
	ev.Set("deletedMessageIds", deleted)
	s.broadcast(r.Context(), "message_rollback", ev)

	resp := jsonx.NewObject()
	resp.Set("success", true)
	resp.Set("mode", mode)
	if v, has := res.Get("restoredFiles"); has {
		resp.Set("restoredFiles", v)
	}
	resp.Set("deletedMessageIds", deleted)
	if v, has := res.Get("backupPath"); has {
		resp.Set("backupPath", v)
	}
	httpx.JSON(w, r, 200, resp)
	return nil
}
