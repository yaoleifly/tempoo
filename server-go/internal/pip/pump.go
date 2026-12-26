package pip

// pump.go is pipFrameSources.ts' Computer-Use mirror: a capture loop per
// computer item, started by its first frame poll, asking the computer-use
// daemon for a picture of the app the agent drives (or the display) about
// three times a second, and standing aside while an action is under way.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Daemon is the computer-use daemon: one command and its reply's data.
type Daemon interface {
	Call(cmd string, args any, timeout time.Duration) (json.RawMessage, error)
}

const (
	computerFPS      = 3
	pumpInterval     = 333 * time.Millisecond // Math.round(1000 / COMPUTER_FPS)
	yieldToAction    = 1200 * time.Millisecond
	computerMaxWidth = 1024
	computerQuality  = 0.5
	captureWatchdog  = 4 * time.Second
	shotTimeout      = 30 * time.Second // SHOT_TIMEOUT_MS
)

type pump struct {
	stop          func()
	latest        string
	cursor        any // undefined until a shot reports one
	outPath       string
	inFlight      bool
	inFlightSince time.Time
	failures      int
}

var unsafeID = lazyre.New(`[^a-zA-Z0-9_-]+`)

func (s *Service) pumpOutPath(id string) string {
	return filepath.Join(s.opts.TempDir, "alma-pip-"+unsafeID.ReplaceAllString(id, "_")+".jpg")
}

// ensurePumpLocked is ensureComputerPump.
func (s *Service) ensurePumpLocked(k, id string, displayID any) {
	if s.pumps[k] != nil || s.opts.Daemon == nil {
		return
	}
	p := &pump{outPath: s.pumpOutPath(id), cursor: undefined}
	s.pumps[k] = p
	p.stop = s.opts.Every(pumpInterval, func() { s.tick(k, p, displayID) })
}

// tick is one beat of the pump's interval.
func (s *Service) tick(k string, p *pump, displayID any) {
	s.mu.Lock()
	if s.pumps[k] != p {
		s.mu.Unlock()
		return
	}
	now := s.opts.Now()
	if p.inFlight {
		if now.Sub(p.inFlightSince) > captureWatchdog {
			s.logf("[PIP] desktop capture wedged past watchdog — dropping it and retrying")
			p.inFlight = false
		}
		s.mu.Unlock()
		return
	}
	if !s.lastAction.IsZero() && now.Sub(s.lastAction) < yieldToAction {
		s.mu.Unlock()
		return
	}
	p.inFlight = true
	p.inFlightSince = now
	var bundle, pid any = undefined, undefined
	if it := s.items[k]; it != nil {
		bundle, pid = it.get("targetBundle"), it.get("targetPid")
	}
	s.mu.Unlock()
	go s.capture(p, bundle, pid, displayID)
}

// capture is the interval's body: the driven app's window when there is
// one, else the display.
func (s *Service) capture(p *pump, bundle, pid, displayID any) {
	shot, err := s.shoot(p.outPath, bundle, pid, displayID)
	var latest string
	var cursor any = undefined
	if err == nil {
		cursor = shot.get("cursor")
		if d := shot.get("data"); !nullish(d) {
			latest = jsonx.ToString(d)
		} else if raw, rerr := os.ReadFile(p.outPath); rerr != nil {
			err = rerr
		} else {
			latest = base64.StdEncoding.EncodeToString(raw)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p.inFlight = false
	if err != nil {
		p.failures++
		if p.failures == 1 || p.failures%(computerFPS*5) == 0 {
			s.logf("[PIP] desktop capture failed (%dx): %v", p.failures, err)
		}
		return
	}
	p.cursor = cursor
	p.latest = latest
	p.failures = 0
}

func (s *Service) shoot(out string, bundle, pid, displayID any) (*record, error) {
	if truthy(bundle) || isNumber(pid) {
		args := map[string]any{"out": out, "max_width": computerMaxWidth}
		if truthy(bundle) {
			args["bundle"] = bundle
		}
		if isNumber(pid) {
			args["pid"] = pid
		}
		if data, err := s.opts.Daemon.Call("shot", args, shotTimeout); err == nil {
			if r := recordOf(data); r != nil {
				return r, nil
			}
		}
	}
	args := map[string]any{"out": out, "max_width": computerMaxWidth, "quality": computerQuality, "inline": true}
	if isNumber(displayID) {
		args["display_id"] = displayID
	}
	data, err := s.opts.Daemon.Call("shot_display", args, shotTimeout)
	if err != nil {
		return nil, err
	}
	r := recordOf(data)
	if r == nil {
		return nil, errors.New("Cannot read properties of " + jsonx.ToString(rawValue(data)) + " (reading 'width')")
	}
	return r, nil
}

func rawValue(data json.RawMessage) any {
	if len(data) == 0 {
		return undefined
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return undefined
	}
	return v
}

// recordOf is the reply's data as an object; nil for none (null, absent).
func recordOf(data json.RawMessage) *record {
	v := rawValue(data)
	if v == nil || v == undefined {
		return nil
	}
	r := newRecord()
	if o, ok := jsonx.AsObject(v); ok {
		for _, k := range o.Keys() {
			r.set(k, o.Val(k))
		}
	}
	return r
}

// stopPumpLocked is stopComputerPump.
func (s *Service) stopPumpLocked(k string) {
	p := s.pumps[k]
	if p == nil {
		return
	}
	delete(s.pumps, k)
	if p.stop != nil {
		p.stop()
	}
	_ = os.Remove(p.outPath)
}

func (s *Service) stopPumpsLocked() {
	for k := range s.pumps {
		s.stopPumpLocked(k)
	}
}

// Frame is pipFrameFor(id): the item's latest picture.
func (s *Service) Frame(id string) *jsonx.Object {
	s.mu.Lock()
	k := mapKey(id)
	it := s.items[k]
	if it == nil {
		s.mu.Unlock()
		return frameError("No such PIP item")
	}
	if it.get("kind") == "computer" {
		var display any = undefined
		if isNumber(it.get("displayId")) {
			display = it.get("displayId")
		}
		s.ensurePumpLocked(k, id, display)
		defer s.mu.Unlock()
		if p := s.pumps[k]; p != nil && p.latest != "" {
			o := jsonx.NewRecord(4)
			o.Set("success", true)
			o.Set("image_base64", p.latest)
			if l := it.get("label"); l != undefined {
				o.Set("title", l)
			}
			if p.cursor != undefined {
				o.Set("cursor", p.cursor)
			}
			return o
		}
		return frameError("Waiting for the first desktop frame")
	}
	ws := it.get("workspace")
	s.mu.Unlock()
	if ws == undefined {
		ws = nil
	}
	msg := "No in-app browser"
	if s.opts.NoBrowser != nil {
		msg = s.opts.NoBrowser(ws)
	}
	return frameError(msg)
}

func frameError(msg string) *jsonx.Object {
	o := jsonx.NewRecord(2)
	o.Set("success", false)
	o.Set("error", msg)
	return o
}
