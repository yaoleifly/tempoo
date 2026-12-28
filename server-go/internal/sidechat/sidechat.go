// Package sidechat knows the side chats: quick questions asked beside a main
// chat, or beside a coding agent's session, without interrupting it.
//
// Two marks in a thread's metadata say what it is:
//
//   - side {parent, base, run} is every side chat's record, the same one the
//     desktop and the phones read (GET /api/side-chats): what it is beside,
//     how many of its first messages are the copied history nobody needs to
//     see again, and whether it may run commands. A side chat made before the
//     mark has none until the desktop that made it adds it.
//   - sideChat {host, pane, session, agent, cwd, title, away} is there too when
//     it is beside a coding agent's session. Such a chat is reached from the
//     session it belongs to and from search; the list of the user's own chats
//     leaves it out, and a client is not told of its row, which would put it
//     there (threads.Service.UnlistedThread).
//
// A side chat of an Alma chat is a branch and stays in the list as one.
package sidechat

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Key is the metadata key of the agent's session a side chat is beside.
const Key = "sideChat"

// RecordKey is the metadata key of a side chat's record.
const RecordKey = "side"

// AgentPrefix starts the parent of an agent session's side chats:
// "agent:<host>:<session>".
const AgentPrefix = "agent:"

// IDs selects every chat beside an agent's session. The instr keeps rows
// without the key (nearly all) from having their metadata parsed, and CASE
// keeps json_extract off text that is not JSON.
const IDs = `SELECT id FROM chat_threads WHERE CASE WHEN instr(metadata, '"sideChat"') > 0 AND json_valid(metadata) THEN json_extract(metadata, '$.sideChat') END IS NOT NULL`

// Beside selects the side chats of the parent bound to it, the latest first.
// One made before the record is found by the session its sideChat names.
const Beside = `SELECT "id", "title", "model", "is_generating", "updated_at", json_extract("metadata", '$.side'), json_extract("metadata", '$.sideChat')
	FROM "chat_threads"
	WHERE CASE WHEN (instr("metadata", '"side":') > 0 OR instr("metadata", '"sideChat":') > 0) AND json_valid("metadata") THEN
		COALESCE(json_extract("metadata", '$.side.parent'),
			'agent:' || json_extract("metadata", '$.sideChat.host') || ':' || json_extract("metadata", '$.sideChat.session')) END = ?
	ORDER BY "updated_at" DESC, "id"`

// Record is a side chat's mark.
func Record(parent string, base int, run bool) *jsonx.Object {
	o := jsonx.NewRecord(3)
	o.Set("parent", parent)
	o.Set("base", base)
	o.Set("run", run)
	return o
}

// Asked reads the side field of a request that makes a thread: true, or
// {run}. ok is false when the thread is to be no side chat.
func Asked(v any) (run, ok bool) {
	if v == true {
		return false, true
	}
	o, is := jsonx.AsObject(v)
	if !is || o == nil {
		return false, false
	}
	return o.Val("run") == true, true
}

// AgentParent is the parent of the side chats beside the session a sideChat
// mark names, "" when it names none.
func AgentParent(mark *jsonx.Object) string {
	if mark == nil {
		return ""
	}
	host, _ := mark.Val("host").(string)
	session, _ := mark.Val("session").(string)
	if strings.TrimSpace(host) == "" || strings.TrimSpace(session) == "" {
		return ""
	}
	return AgentPrefix + host + ":" + session
}
