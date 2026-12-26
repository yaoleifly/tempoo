// Package sidechat knows the chats opened beside a coding agent's session
// (metadata.sideChat {host, pane, session, agent, cwd, title}). Such a chat
// is reached from the session it belongs to, in the side panel, and from
// search; the list of the user's own chats leaves it out, and a client is
// not told of its row, which would put it there
// (threads.Service.UnlistedThread). A side chat of an Alma chat is an
// ordinary branch and is not marked.
package sidechat

// Key is the metadata key.
const Key = "sideChat"

// IDs selects every such chat's id. The instr keeps rows without the key
// (nearly all) from having their metadata parsed, and CASE keeps
// json_extract off text that is not JSON.
const IDs = `SELECT id FROM chat_threads WHERE CASE WHEN instr(metadata, '"sideChat"') > 0 AND json_valid(metadata) THEN json_extract(metadata, '$.sideChat') END IS NOT NULL`
