package discordbridge

import (
	"os"
	"slices"
	"time"
)

// With settings.discord.allowedGuildIds or allowedChannelIds set, a direct
// message is answered only for the owner and for the members of those
// servers (a listed channel stands for its server). Anybody can add a bot
// to a server of their own and write to it from there, so a direct message
// alone says nothing about who is writing.

const (
	dmYesFor = 10 * time.Minute
	dmNoFor  = time.Minute
)

type dmAnswer struct {
	ok    bool
	until time.Time
}

// dmChecked reports whether a list of servers or channels is on.
func (b *Bot) dmChecked() bool { return len(b.oc.guilds) > 0 || len(b.oc.channels) > 0 }

// dmKnown is the answer kept for a user, if there is one.
func (b *Bot) dmKnown(userID string) (ok, known bool) {
	if !b.dmChecked() {
		return true, true
	}
	b.in.mu.Lock()
	defer b.in.mu.Unlock()
	a, kept := b.in.dms[userID]
	if !kept || time.Now().After(a.until) {
		return false, false
	}
	return a.ok, true
}

// dmAllowed asks Discord when no answer is kept. An answer that does not
// come refuses this message only.
func (b *Bot) dmAllowed(userID string) bool {
	if ok, known := b.dmKnown(userID); known {
		return ok
	}
	if home, err := os.UserHomeDir(); err == nil && userID != "" && userID == readOwnerInfo(home).discordID {
		return true
	}
	servers := b.dmServers()
	ok, sure := false, len(servers) > 0
	for _, gid := range servers {
		ctx, cancel := b.opCtx()
		in, err := b.own.GuildMember(ctx, gid, userID)
		cancel()
		if err != nil {
			b.logf("direct message of %s: member of %s? %v", userID, gid, err)
			sure = false
			continue
		}
		if in {
			ok, sure = true, true
			break
		}
	}
	if !ok {
		b.logf("direct message of %s refused: not in an allowed server", userID)
	}
	if sure {
		keep := dmNoFor
		if ok {
			keep = dmYesFor
		}
		now := time.Now()
		b.in.mu.Lock()
		for id, a := range b.in.dms {
			if now.After(a.until) {
				delete(b.in.dms, id)
			}
		}
		b.in.dms[userID] = dmAnswer{ok: ok, until: now.Add(keep)}
		b.in.mu.Unlock()
	}
	return ok
}

// dmServers is the listed servers; with only channels listed, theirs.
func (b *Bot) dmServers() []string {
	var out []string
	for id := range b.oc.guilds {
		out = append(out, id)
	}
	if len(out) == 0 {
		for id := range b.oc.channels {
			if gid := b.own.ChannelGuild(id); gid != "" && !slices.Contains(out, gid) {
				out = append(out, gid)
			}
		}
	}
	slices.Sort(out)
	return out
}
