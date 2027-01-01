package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Raft (raft.build): Alma joins a Raft server as an External Agent. The
// agent credential (sk_agent_*) comes from the Raft server's agent page;
// the server side is electron/channels/raft-bridge.ts.

const chRaftSite = "https://raft.build"

type chRaftState struct {
	status     *api.CHRaftStatus
	statusPoll chPoll
}

func (a *App) chRaftFetchStatus(rf *chRaftState) {
	client := a.client
	if client == nil {
		return
	}
	rf.statusPoll.busy = true
	go func() {
		r, err := client.CHRaftStatus(a.ctx)
		a.update(func() {
			rf.statusPoll.busy, rf.statusPoll.at = false, time.Now()
			rf.status = r
			if err != nil {
				rf.status = nil
			}
		})
	}()
}

func (a *App) chRaft(c *ui.Context, p *theme.Palette, st *chState) {
	s := &a.sw
	T := i18n.T
	rf := &st.rf
	on := s.on("raft.enabled")
	if on && a.client != nil && rf.statusPoll.due(c, 5*time.Second) {
		a.chRaftFetchStatus(rf)
	}
	if !on {
		rf.status, rf.statusPoll.at = nil, time.Time{}
	}
	bot := chBot{icon: siChBot, name: chBotName("Raft"), on: on,
		desc: T("settings.raft.enableDescription", "Alma answers its DMs and mentions on your Raft server as an External Agent")}
	if s.str("raft.credential") != "" {
		bot.state = chRaftConn(rf.status)
	}
	sGroup(c.Key("rf-agent"), p, "", func() {
		if chBotRow(c, p, bot) {
			chUpdate(s, "raft", "enabled", !on)
		}
		if on {
			a.chSecretRow(c, p, st, "raft", "credential", "sk_agent_…", sRowSpec{title: T("settings.raft.credential", "Agent credential"),
				desc: T("settings.raft.credentialHintBefore", "Create an External Agent on your server at"), link: chRaftSite, linkText: "raft.build"}, nil)
			a.chModelRow(c, p, st, "raft")
		}
		a.chShowInList(c, p)
	})
	if on {
		a.chBindings(c.Key("rf-bind"), p, st, "raft", T("settings.raft.conversation", "Conversation"), "#general")
	}
}

// chRaftConn: connected as @agent on the server, connecting, or the error.
func chRaftConn(s *api.CHRaftStatus) chConn {
	T := i18n.T
	if s != nil && s.Connected && s.AgentName != nil {
		text := T("settings.raft.connectedAs", "Connected as @{{name}}", "name", *s.AgentName)
		if s.ServerName != nil && *s.ServerName != "" {
			text += " · " + *s.ServerName
		}
		return chConn{dot: g5Green500, text: text}
	}
	conn := chConn{dot: g5Amber500, text: T("settings.raft.connecting", "Connecting…")}
	if s != nil && s.LastError != nil {
		conn.alert = *s.LastError
	}
	return conn
}
