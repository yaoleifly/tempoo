package app

// The Outputs of the runs a conversation dispatched. The personal agent's
// main conversation hands work to runs in threads of their own, and its
// notices about them carry metadata.personal {runId, threadId}; what a run
// wrote stayed in that thread, so the main conversation's Outputs piled
// everything into one list with no way to tell which run made what. Each
// such run is a choice in the picker beside the heading, under its own
// section, showing the files its thread wrote (else its report).

import (
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// outRunRef is one run the conversation's notices tell of.
type outRunRef struct {
	runID, threadID string
	title, status   string
	report          string // the latest notice's text
	at              time.Time
}

// outRuns reads the runs from a conversation's notices, in the order they
// were first told of; a later notice of a run brings its title, status and
// report up to date. Runs with no thread of their own (a herdr pane's)
// have no outputs here and are left out.
func outRuns(msgs []api.Message) []outRunRef {
	idx := map[string]int{}
	var out []outRunRef
	for i := range msgs {
		m := &msgs[i]
		// Checked before meta is made: it goes to the heap, and this runs
		// over every message each frame the outputs panel shows.
		if m.Role() != "assistant" || m.Metadata.Extra["personal"] == nil {
			continue
		}
		var meta api.D6NoticeMeta
		if !m.Metadata.Get("personal", &meta) || meta.RunID == "" || meta.ThreadID == "" {
			continue
		}
		j, ok := idx[meta.RunID]
		if !ok {
			j = len(out)
			idx[meta.RunID] = j
			out = append(out, outRunRef{runID: meta.RunID, threadID: meta.ThreadID, at: outParseTime(m.CreatedAt)})
		}
		r := &out[j]
		if meta.Title != "" {
			r.title = meta.Title
		}
		if meta.Status != "" {
			r.status = meta.Status
		}
		if t := strings.TrimSpace(messageText(m)); t != "" {
			r.report = t
		}
	}
	return out
}

// outRunActive: a progress notice, or a run still going or waiting.
func outRunActive(status string) bool {
	return status == "progress" || status == "running" || status == "waiting"
}

// outRunThread is a run's thread as last read for the panel. It is read
// on its own (GET, never folded into the thread states): the panel only
// looks, and a thread that was never opened must not become live history.
type outRunThread struct {
	msgs     []api.Message
	ok       bool
	inFlight bool
	at       time.Time // the last read's start
}

const (
	outRunRefresh = 5 * time.Second // re-read a run still going, or one whose read failed
	outRunKeep    = 64
)

// outRunThreads is touched on the UI goroutine only.
var outRunThreads = map[string]*outRunThread{}

// artRunOutputs is a dispatched run's outputs: the files its thread wrote,
// from the open thread's live copy when it is open, else from a read of it.
func (a *App) artRunOutputs(r outRunRef, wsPath string, m *outSubMemo) outTaskOut {
	var msgs []api.Message
	if ts := a.states[r.threadID]; ts != nil && ts.data != nil {
		msgs = ts.data.Messages
	} else {
		e := outRunThreads[r.threadID]
		if e == nil {
			e = &outRunThread{}
			outRunPrune()
			outRunThreads[r.threadID] = e
		}
		if !e.inFlight && (e.at.IsZero() || ((outRunActive(r.status) || !e.ok) && time.Since(e.at) > outRunRefresh)) {
			a.outRunFetch(r.threadID, e)
		}
		if !e.ok {
			return outTaskOut{loading: e.inFlight, result: r.report}
		}
		msgs = e.msgs
	}
	sig := outSig(0, wsPath, len(msgs))
	for i := range msgs {
		sig = artOutSig(sig, msgs[i].ID, msgs[i].Role() == "assistant", msgs[i].Message.Parts)
	}
	files := m.get("run:"+r.threadID, sig, wsPath, a.artFilesHere(), func(col *outCollector, memo *outMemo, links *outLinkMemo) {
		for i := range msgs {
			mm := &msgs[i]
			artCollect(col, memo, links, mm.ID, mm.ID, mm.Role() == "assistant", mm.Message.Parts, outParseTime(mm.CreatedAt), nil)
		}
	})
	return outTaskOut{files: files, result: r.report}
}

func (a *App) outRunFetch(threadID string, e *outRunThread) {
	c := a.client
	if c == nil {
		return
	}
	e.inFlight, e.at = true, time.Now()
	go func() {
		snap, err := c.ThreadWindow(a.ctx, threadID, ltTail, "", 0)
		a.update(func() {
			e.inFlight = false
			if err != nil || snap == nil {
				return // the report stands in; read again after outRunRefresh
			}
			e.msgs, e.ok = snap.Messages, true
		})
	}()
}

// outRunPrune keeps the reads to the outRunKeep most recent.
func outRunPrune() {
	for len(outRunThreads) >= outRunKeep {
		var oldest string
		var at time.Time
		for id, e := range outRunThreads {
			if !e.inFlight && (oldest == "" || e.at.Before(at)) {
				oldest, at = id, e.at
			}
		}
		if oldest == "" {
			return
		}
		delete(outRunThreads, oldest)
	}
}
