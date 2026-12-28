package app

// The versions of the coding agents in Settings → General, and their
// updates (Discord: jjb). The computer's own Alma looks them up and runs
// each CLI's own update command (/api/herdr/agents/versions and …/update),
// so the list is the same for another computer and on the phone; an older
// Alma answers 404 and the list stays what it was.

import (
	"context"
	"errors"
	"log"
	"slices"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// hdsAgentVersions is what this App's computer said last.
type hdsAgentVersions struct {
	list []api.AgentVersion
	// old: its Alma doesn't know versions.
	old   bool
	asked time.Time
	// following: a goroutine is asking until nothing is under way.
	following bool
	// seq numbers the questions; an answer to one before floor, the last
	// update asked for, is out of date.
	seq   atomic.Int64
	floor int64
}

// hdsVersionsEvery is how often the list is asked while something is being
// done to it.
var hdsVersionsEvery = 1500 * time.Millisecond

// hdsVersionsAsk asks for the versions, at most every 30 s, and goes on
// asking while an update or install is under way (installing: one started
// by the agents' setup card).
func (a *App) hdsVersionsAsk(installing bool) {
	v := &a.hds.versions
	wait := 30 * time.Second
	if !v.old && (installing || slices.ContainsFunc(v.list, api.AgentVersion.Busy)) {
		wait = hdsVersionsEvery
	}
	if v.following || time.Since(v.asked) < wait || a.client == nil {
		return
	}
	a.hdsVersionsFollow(nil)
}

// hdsAgentsUpdate updates kinds, or installs the ones that aren't there.
func (a *App) hdsAgentsUpdate(kinds ...string) {
	v := &a.hds.versions
	// Seen at once: the answer comes a moment later.
	list := append([]api.AgentVersion(nil), v.list...)
	for i := range list {
		for _, k := range kinds {
			if list[i].Kind == k && !list[i].Busy() {
				list[i].Phase, list[i].Error, list[i].Code = "queued", "", ""
			}
		}
	}
	v.list = list
	a.hdsVersionsFollow(kinds)
}

// hdsVersionsFollow asks for an update of kinds (none: only asks), then for
// the list until nothing is under way.
func (a *App) hdsVersionsFollow(kinds []string) {
	v := &a.hds.versions
	client := a.client
	v.asked = time.Now()
	follow := !v.following
	v.following = true
	seq := v.seq.Add(1)
	if len(kinds) > 0 {
		v.floor = seq
	}
	// take keeps an answer, and is whether something is under way.
	take := func(seq int64, list []api.AgentVersion, err error) bool {
		done := make(chan bool, 1)
		a.update(func() {
			switch {
			case seq < v.floor:
			case errors.Is(err, api.ErrNoAgentVersions):
				v.old, v.list = true, nil
			case err == nil:
				v.old, v.list, v.asked = false, list, time.Now()
			}
			busy := slices.ContainsFunc(v.list, api.AgentVersion.Busy)
			if follow && !busy {
				v.following = false
			}
			done <- busy
		})
		select {
		case busy := <-done:
			return busy
		case <-time.After(time.Minute):
			return false // the window is gone
		}
	}
	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			var list []api.AgentVersion
			var err error
			if len(kinds) > 0 {
				list, err = client.UpdateAgents(ctx, kinds)
				kinds = nil
			} else {
				list, err = client.AgentVersions(ctx)
			}
			cancel()
			wait := hdsVersionsEvery
			if err != nil && !errors.Is(err, api.ErrNoAgentVersions) {
				log.Printf("coding agents: %v", err)
				wait *= 4
			}
			if !take(seq, list, err) || !follow {
				return
			}
			time.Sleep(wait)
			seq = v.seq.Add(1)
		}
	}()
}

// hdsVersionLines is the computer's agents for the list, in menu order; nil
// when it didn't say.
func hdsVersionLines(list []api.AgentVersion) []hdsAgentsLine {
	var out []hdsAgentsLine
	for _, k := range herdr.AgentKinds {
		for _, v := range list {
			if v.Kind != string(k.Kind) {
				continue
			}
			l := hdsAgentsLine{kind: k.Kind, title: k.Title, installed: v.Installed, version: v.Version}
			if v.Update {
				l.latest = v.Latest
			}
			if v.Phase != "" {
				l.job = &herdr.AgentInstall{Kind: k.Kind, Name: v.Name, Phase: v.Phase, Progress: -1, Error: v.Error, Code: v.Code, Log: v.Log}
				if v.Progress != nil {
					l.job.Step, l.job.Progress = "download", *v.Progress
				}
			}
			out = append(out, l)
		}
	}
	return out
}

// hdsVersionText is an agent's version, and the one it can be updated to.
func hdsVersionText(l hdsAgentsLine) string {
	if l.latest == "" {
		return l.version
	}
	return l.version + " → " + l.latest
}

// hdsJobStatus is what is being done to an agent, in a word.
func hdsJobStatus(j *herdr.AgentInstall) string {
	if j != nil {
		switch j.Phase {
		case "queued":
			return i18n.T("settings.general.agentQueued", "Waiting")
		case "updating":
			return i18n.T("settings.general.agentUpdating", "Updating")
		}
	}
	return i18n.T("herdr.onboard.installing", "Installing")
}
