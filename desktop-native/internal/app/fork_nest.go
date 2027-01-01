package app

// A conversation forked from another (Create Branch, /fork, a side chat)
// files under the one it came from in the sidebar, as a lead's threads do
// (lead_nest.go): indented under its source, which folds them with its
// chevron (X: @Xezn_w). In every layout: the plain list, Projects and GTD.
// A fork nests only where its source is in the same list; elsewhere it is
// a row like any other.

import (
	"bytes"
	"encoding/json"
	"strings"
	"unsafe"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// sbForkKey is what the forks were read from.
type sbForkKey struct {
	ptr     unsafe.Pointer
	n, ver  int
	leadVer int
	sides   int
}

// sbForkOf is the thread t was forked from, "" for one that was not. The
// server stamps a fork's metadata with branchOf; parentThreadId alone is
// also how a Telegram or Discord /new continues a chat, so an older fork
// is known by its default title, and a side chat by the record kept here.
// A routine's run the person wrote in belongs under its conversation too.
func sbForkOf(t *api.Thread) string {
	if bytes.Contains(t.Metadata, []byte(`"branchOf"`)) {
		var m struct {
			BranchOf string `json:"branchOf"`
		}
		if json.Unmarshal(t.Metadata, &m) == nil && m.BranchOf != "" && m.BranchOf != t.ID {
			return m.BranchOf
		}
	}
	if pid := t.ParentThreadID; pid != nil && *pid != "" && *pid != t.ID && strings.HasPrefix(t.Title, "Branch of ") {
		return *pid
	}
	if s := ux34Of(t.ID); s != nil && s.Parent != t.ID {
		return s.Parent
	}
	if bytes.Contains(t.Metadata, []byte(`"cronFollowUp"`)) {
		if m := sbThreadMeta(t); m.CronFollowUp && m.CronFor != t.ID {
			return m.CronFor
		}
	}
	return ""
}

// sbLeadParentOf is the Alma lead thread persisted on t's metadata
// (metadata.leadParentId), "" when none. Survives lead panel archive,
// stopLead, restart, and lazy /api/lead/all loading (X: @CaptainXTop).
func sbLeadParentOf(t *api.Thread) string {
	if t == nil || !bytes.Contains(t.Metadata, []byte(`"leadParentId"`)) {
		return ""
	}
	var m struct {
		LeadParentID string `json:"leadParentId"`
	}
	if json.Unmarshal(t.Metadata, &m) == nil {
		pid := strings.TrimSpace(m.LeadParentID)
		if pid != "" && pid != t.ID {
			return pid
		}
	}
	return ""
}

// sbLeadParentMap returns ONLY Lead parent edges (childID -> leadParentID),
// combining live leadHub entries with persisted metadata.leadParentId.
// Forks are excluded so status cascades and Lead-tree GTD grouping act
// strictly on Lead children.
func (a *App) sbLeadParentMap() map[string]string {
	h := a.leadHub()
	leads := a.leadNestParents(h)
	out := make(map[string]string, len(leads))
	for cid, lid := range leads {
		out[cid] = lid
	}
	for i := range a.threads {
		t := &a.threads[i]
		if _, ok := out[t.ID]; ok {
			continue
		}
		pid := sbLeadParentOf(t)
		if pid == "" {
			continue
		}
		loop := false
		for up, d := pid, 0; up != "" && d <= len(a.threads); up, d = out[up], d+1 {
			if up == t.ID {
				loop = true
				break
			}
		}
		if !loop {
			out[t.ID] = pid
		}
	}
	return out
}

// sbNestParents maps each thread nested in the sidebar to the row it sits
// under: a lead's threads (live or persisted via metadata.leadParentId) to
// the lead, then each fork to its source.
func (a *App) sbNestParents() map[string]string {
	h := a.leadHub()
	n := &h.nest
	leads := a.leadNestParents(h)
	k := sbForkKey{n: len(a.threads), ver: a.sb.ver, leadVer: h.allVer, sides: len(ux34Load())}
	if len(a.threads) > 0 {
		k.ptr = unsafe.Pointer(&a.threads[0])
	}
	if n.all != nil && n.allKey == k {
		return n.all
	}
	n.allKey = k
	all := make(map[string]string, len(leads))
	n.leads = map[string]bool{}
	for cid, lid := range leads {
		all[cid] = lid
		n.leads[lid] = true
	}
	// Persisted metadata.leadParentId keeps Lead children nested even after
	// lead panel archive, stopLead, restart, or before /api/lead/all lands.
	for i := range a.threads {
		t := &a.threads[i]
		if _, ok := all[t.ID]; ok {
			continue
		}
		pid := sbLeadParentOf(t)
		if pid == "" {
			continue
		}
		loop := false
		for up, d := pid, 0; up != "" && d <= len(a.threads); up, d = all[up], d+1 {
			if up == t.ID {
				loop = true
				break
			}
		}
		if !loop {
			all[t.ID] = pid
			n.leads[pid] = true
		}
	}
	for i := range a.threads {
		t := &a.threads[i]
		if _, ok := all[t.ID]; ok {
			continue
		}
		pid := sbForkOf(t)
		if pid == "" {
			continue
		}
		loop := false
		for up, d := pid, 0; up != "" && d <= len(a.threads); up, d = all[up], d+1 {
			if up == t.ID {
				loop = true
				break
			}
		}
		if !loop {
			all[t.ID] = pid
		}
	}
	n.all = all
	return all
}

// sbNestMark is a row's place in a nested list: how deep it sits, how many
// rows it has under it, and whether it is a Legion Level-2+ leaf sub-session.
type sbNestMark struct {
	depth, kids int
	isLgLeaf    bool
	lgLeaf      lgLeafInfo
}

// sbNestList nests list's forks (and leads' threads) under their rows, for
// the layouts that build their rows ahead (GTD, Projects): marks gets each
// nested or parent row's place, by thread id. keepCurrent keeps the open
// conversation under a folded row, for a layout rebuilt when it changes.
func (a *App) sbNestList(list []int, keepCurrent bool, marks map[string]sbNestMark) []int {
	return a.sbNestOrder(list, a.sbNestParents(), keepCurrent, func(id string, d, kids int) {
		if d > 0 || kids > 0 {
			marks[id] = sbNestMark{depth: d, kids: kids}
		}
	})
}
