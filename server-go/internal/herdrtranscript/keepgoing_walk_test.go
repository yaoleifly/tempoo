package herdrtranscript

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

// foldClaudeLineWas is foldClaudeLine before postmortem/610: every line it
// was handed was parsed whole.
func foldClaudeLineWas(s *claudeState, raw []byte) {
	line, ok := parseJSON(raw)
	if !ok {
		return
	}
	typ := get(line, "type")
	if typ == "user" && get(line, "isMeta") != true {
		text := trim(contentText(get(get(line, "message"), "content")))
		// The person's own words, not a command's echo or a reminder.
		if text != "" && !strings.HasPrefix(text, "<") {
			s.promptAt = lineTime(line, s.now)
		}
	}
	a := get(line, "attachment")
	if typ == "attachment" && is(a, "type", "goal_status") {
		at := lineTime(line, s.now)
		condition, _ := get(a, "condition").(string)
		reason, _ := get(a, "reason").(string)
		met, failed, sentinel := get(a, "met") == true, get(a, "failed") == true, get(a, "sentinel") == true
		if met || failed || condition == "" {
			// /goal clear writes a sentinel with met: true: no outcome to show.
			s.goalEnded = nil
			if condition != "" && !sentinel {
				g := &OngoingGoal{Objective: condition, Status: "met", Since: at, At: at, Checks: 1, Last: &GoalCheck{At: at, Met: met, Reason: reason}, Earlier: []GoalCheck{}}
				if failed {
					g.Status = "failed"
				}
				if sameStr(s.goal, condition) {
					if s.goalSince != nil {
						g.Since = *s.goalSince
					}
					g.Checks = s.goalCount + 1
					for i := len(s.goalChecks) - 1; i >= 0 && len(g.Earlier) < 4; i-- {
						g.Earlier = append(g.Earlier, s.goalChecks[i])
					}
				}
				s.goalEnded = g
			}
			s.goal = nil
		} else {
			if !sameStr(s.goal, condition) {
				s.goalSince = refOf(at)
				s.goalChecks = nil
				s.goalCount = 0
			}
			s.goal = refOf(condition)
			s.goalEnded = nil
			if !sentinel {
				s.goalCount++
				s.goalChecks = append(s.goalChecks, GoalCheck{At: at, Reason: reason})
				if len(s.goalChecks) > 5 {
					s.goalChecks = append([]GoalCheck(nil), s.goalChecks[len(s.goalChecks)-5:]...)
				}
			}
		}
		s.goalAt = at
		return
	}
	if typ == "attachment" && is(a, "type", "session_cron_carry") {
		at := lineTime(line, s.now)
		s.crons, s.cronOrder = map[string]cronJob{}, nil
		tasks, _ := get(a, "tasks").([]any)
		for _, t := range tasks {
			id, ok := get(t, "id").(string)
			if !ok {
				continue
			}
			j := cronJob{at: at, recurring: get(t, "recurring") == true, cron: strOf(get(t, "cron")), prompt: strOf(get(t, "prompt"))}
			if c := msOf(get(t, "createdAt")); c != nil {
				j.at = *c
			}
			s.setCron(id, j)
		}
		s.wakeupDue = msOf(get(get(a, "wakeup"), "scheduledFor"))
		s.wakeupCall = nil
		return
	}
	content, ok := get(get(line, "message"), "content").([]any)
	if !ok {
		return
	}
	at := lineTime(line, s.now)
	for _, b := range content {
		btype := get(b, "type")
		if id, ok := get(b, "id").(string); ok && btype == "tool_use" {
			input := get(b, "input")
			switch get(b, "name") {
			case "ScheduleWakeup":
				if get(input, "stop") == true {
					s.wakeupDue, s.wakeupCall = nil, nil
				} else {
					delay := jsNumber(get(input, "delaySeconds"))
					if math.IsNaN(delay) || math.IsInf(delay, 0) {
						delay = 0
					}
					wait := math.Min(math.Max(delay, 60)*1000, wakeupMaxMs)
					// A wakeup while none is pending starts the loop's count
					// over (a round may take a while before it schedules the next).
					if s.wakeupDue == nil || at > *s.wakeupDue+loopRoundMaxMs || s.wakeupRuns == 0 {
						s.wakeupRuns = 0
						s.wakeupSince = refOf(at)
					}
					s.wakeupRuns++
					s.wakeupLast = refOf(at)
					s.wakeupEvery = refOf(wait / 1000)
					if p, ok := get(input, "prompt").(string); ok {
						s.wakeupPrompt = p
					}
					s.wakeupDue = refOf(at + wait)
					s.wakeupCall = refOf(id)
				}
				s.pending[id] = pendingCall{name: "ScheduleWakeup", at: at}
			case "CronCreate":
				s.pending[id] = pendingCall{name: "CronCreate", at: at, cron: strOf(get(input, "cron")), prompt: strOf(get(input, "prompt"))}
			case "CronDelete":
				if job, ok := get(input, "id").(string); ok {
					s.pending[id] = pendingCall{name: "CronDelete", at: at, jobID: job}
				}
			}
			continue
		}
		useID, ok := get(b, "tool_use_id").(string)
		if btype != "tool_result" || !ok {
			continue
		}
		call, ok := s.pending[useID]
		if !ok {
			continue
		}
		delete(s.pending, useID)
		failed := get(b, "is_error") == true
		switch call.name {
		case "ScheduleWakeup":
			if failed && sameStr(s.wakeupCall, useID) {
				s.wakeupDue, s.wakeupCall = nil, nil
			}
		case "CronCreate":
			if failed {
				continue
			}
			if m := reScheduled.FindStringSubmatch(contentText(get(b, "content"))); m != nil {
				s.setCron(strings.TrimSuffix(m[2], "."), cronJob{at: call.at, recurring: m[1] == "recurring job", cron: nonEmpty(call.cron), prompt: nonEmpty(call.prompt)})
			}
		case "CronDelete":
			if !failed && call.jobID != "" {
				s.deleteCron(call.jobID)
			}
		}
	}
}

// kgLines makes a session's lines: what tells, and much that only looks so.
func kgLines(r *rand.Rand, n int) [][]byte {
	pick := func(s ...string) string { return s[r.Intn(len(s))] }
	word := func() string {
		return pick("", " ", "\n\t ", "\u00a0", "\u3000 x", "hello", " <command-name>/x", "<system-reminder>", "\n<b", "ScheduleWakeup", "CronCreate and CronDelete",
			`{"type":"user"}`, "goal_status", "session_cron_carry", "tool_result", "\\n", "\\", "\"", "中文", "\u2028<a", "\ufeff", "é <", "🙂", "\u0001", "/goal ship it")
	}
	at := float64(kgT0)
	id := 0
	var calls []string
	var out [][]byte
	for i := 0; i < n; i++ {
		at += float64(r.Intn(400_000))
		line := kgMap{"timestamp": kgISO(at), "uuid": fmt.Sprint(i), "cwd": pick("/a", "/Cron")}
		switch r.Intn(12) {
		case 0:
			delete(line, "timestamp")
		case 1:
			line["timestamp"] = pick("", "soon", "2026-13-40")
		case 2:
			line["timestamp"] = at
		}
		if r.Intn(4) == 0 {
			line["isMeta"] = r.Intn(2) == 0
		}
		blocks := func(kinds ...string) []any {
			var bs []any
			for k := r.Intn(4); k >= 0; k-- {
				switch pick(kinds...) {
				case "text":
					bs = append(bs, kgMap{"type": "text", "text": word()})
				case "odd":
					bs = append(bs, []any{nil, 3.0, "text", kgMap{}, kgMap{"type": "text", "text": nil}, kgMap{"type": "image", "source": kgMap{"data": "iVBOR_Cron_tool_result", "text": "no"}}}[r.Intn(6)])
				case "use":
					id++
					u := kgMap{"type": "tool_use", "id": fmt.Sprintf("t%d", id), "name": pick("ScheduleWakeup", "CronCreate", "CronDelete", "Bash", "CronList"),
						"input": kgMap{"delaySeconds": float64(r.Intn(4000)), "prompt": word(), "cron": pick("", "* * * * *"), "id": pick("c1", "c2", "c3"), "name": "CronCreate", "command": "echo Cron"}}
					switch r.Intn(9) {
					case 0:
						delete(u, "id")
					case 1:
						u["input"].(kgMap)["stop"] = true
					case 2:
						u["input"].(kgMap)["delaySeconds"] = pick("60", "x")
					}
					calls = append(calls, fmt.Sprintf("t%d", id))
					bs = append(bs, u)
				case "result":
					of := "none"
					if len(calls) > 0 && r.Intn(5) > 0 {
						of = calls[len(calls)-1-r.Intn(min(len(calls), 4))]
					}
					var c any = pick("Scheduled recurring job c1 (every)", "Scheduled one-shot task c2.", "Scheduled recurring job c3.", "ok CronCreate", word())
					if r.Intn(2) == 0 {
						c = []any{kgMap{"type": "text", "text": c}}
					}
					bs = append(bs, kgMap{"type": "tool_result", "tool_use_id": of, "content": c, "is_error": r.Intn(4) == 0})
				}
			}
			return bs
		}
		switch r.Intn(7) {
		case 0, 1:
			line["type"] = "user"
			var c any = word() + word()
			if r.Intn(2) == 0 {
				c = blocks("text", "odd", "text")
			}
			line["message"] = kgMap{"role": "user", "content": c}
		case 2:
			line["type"] = "user"
			line["message"] = kgMap{"role": "user", "content": blocks("result", "result", "result", "text", "odd")}
			line["toolUseResult"] = kgMap{"message": word(), "type": "assistant"}
		case 3, 4:
			line["type"] = "assistant"
			line["message"] = kgMap{"role": "assistant", "content": blocks("use", "text", "use", "odd")}
		case 5:
			line["type"] = "attachment"
			a := kgMap{"type": "goal_status", "condition": pick("ship", "test", ""), "reason": word(), "met": r.Intn(5) == 0, "failed": r.Intn(9) == 0, "sentinel": r.Intn(6) == 0}
			switch r.Intn(5) {
			case 0:
				a = kgMap{"type": "session_cron_carry", "tasks": []any{kgMap{"id": pick("c1", "c4"), "cron": "0 * * * *", "prompt": word(), "recurring": r.Intn(2) == 0, "createdAt": at - 1000}, kgMap{"cron": "x"}}}
				if r.Intn(2) == 0 {
					a["wakeup"] = kgMap{"scheduledFor": at + 60_000}
				}
			case 1:
				a = kgMap{"type": "deferred_tools_delta", "names": []any{"CronCreate", "ScheduleWakeup", "goal_status"}}
			}
			line["attachment"] = a
			if r.Intn(9) == 0 {
				line["message"] = kgMap{"content": blocks("use")}
			}
		case 6:
			line["type"] = pick("system", "progress", "queue-operation", "")
			line["content"] = word()
			line["data"] = kgMap{"type": "user", "message": kgMap{"content": blocks("text", "use")}}
			if r.Intn(4) == 0 {
				line["message"] = []any{nil, "Cron", kgMap{"content": blocks("use", "result")}}[r.Intn(3)]
			}
		}
		raw, _ := json.Marshal(line)
		s := strings.NewReplacer(`\u003c`, "<", `\u003e`, ">", `\u0026`, "&").Replace(string(raw)) // as JSON.stringify writes them
		if r.Intn(40) == 0 {
			s = s[:r.Intn(len(s))] // half written
		}
		if r.Intn(30) == 0 {
			s = " " + s + "\r"
		}
		out = append(out, []byte(s))
	}
	return out
}

// TestFoldClaudeLineIsTheSame: a line walked over tells what it told parsed.
func TestFoldClaudeLineIsTheSame(t *testing.T) {
	SetReplaceLoneSurrogates(true)
	defer SetReplaceLoneSurrogates(false)
	state := func() *claudeState {
		return &claudeState{now: func() float64 { return kgT0 + 7e9 }, crons: map[string]cronJob{}, pending: map[string]pendingCall{}}
	}
	show := func(s *claudeState) string {
		c := *s
		c.now = nil
		return fmt.Sprintf("%+v goal=%v ended=%v due=%v", c, strOr(c.goal), c.goalEnded, numOr(c.wakeupDue))
	}
	goals, crons, wakeups, prompts := 0, 0, 0, 0
	for seed := int64(0); seed < 1500; seed++ {
		a, b := state(), state()
		for i, line := range kgLines(rand.New(rand.NewSource(seed)), 60) {
			if claudeWants(a, line) != claudeWants(b, line) {
				t.Fatalf("seed %d line %d: wanted by one", seed, i)
			}
			if !claudeWants(a, line) {
				continue
			}
			if _, parsed := parseJSON(line); parsed && !eachMember(line, 0, func([]byte, int) bool { return true }) {
				t.Fatalf("seed %d line %d %s\nis parsed but can't be walked", seed, i, line)
			}
			foldClaudeLineWas(a, line)
			foldClaudeLine(b, line)
			x, y := *a, *b
			x.now, y.now = nil, nil
			if !reflect.DeepEqual(x, y) {
				t.Fatalf("seed %d line %d %s\n was %s\n got %s", seed, i, line, show(a), show(b))
			}
		}
		if a.goalEnded != nil || a.goal != nil {
			goals++
		}
		if len(a.crons) > 0 {
			crons++
		}
		if a.wakeupRuns > 0 {
			wakeups++
		}
		if a.promptAt > 0 {
			prompts++
		}
	}
	if goals < 500 || crons < 300 || wakeups < 500 || prompts < 1000 {
		t.Fatalf("goals %d, crons %d, wakeups %d, prompts %d: the lines no longer tell", goals, crons, wakeups, prompts)
	}
}

func strOr(p *string) string {
	if p == nil {
		return "-"
	}
	return *p
}

func numOr(p *float64) float64 {
	if p == nil {
		return math.NaN()
	}
	return *p
}

// TestFoldClaudeLineReadsLittle: lines that only say a mark's word, results
// of other calls while one is waited for, and a prompt with a picture are
// not parsed.
func TestFoldClaudeLineReadsLittle(t *testing.T) {
	big := strings.Repeat(`a line of output with Cron in it\n`, 4000)
	s := &claudeState{now: func() float64 { return kgT0 }, crons: map[string]cronJob{}, pending: map[string]pendingCall{"left": {name: "CronCreate"}}}
	for name, line := range map[string]string{
		"a word":    `{"type":"user","message":{"role":"user","content":[{"tool_use_id":"t1","type":"tool_result","content":"` + big + `"}]},"timestamp":"` + kgISO(kgT0) + `"}`,
		"a list":    `{"type":"attachment","attachment":{"type":"deferred_tools_delta","text":"` + big + `"}}`,
		"a picture": `{"type":"user","message":{"role":"user","content":[{"type":"image","source":{"data":"` + strings.Repeat("iVBORw0K", 20000) + `"}},{"type":"text","text":"look"}]},"timestamp":"` + kgISO(kgT0) + `"}`,
	} {
		raw := []byte(line)
		if !claudeWants(s, raw) {
			t.Fatalf("%s: not even wanted", name)
		}
		if n := testing.AllocsPerRun(20, func() { foldClaudeLine(s, raw) }); n > 12 {
			t.Errorf("%s: %v allocations", name, n)
		}
	}
	if s.promptAt != kgT0 {
		t.Errorf("the prompt with a picture was not seen: %v", s.promptAt)
	}
}

func benchFold(b *testing.B, fold func(*claudeState, []byte)) {
	big := strings.Repeat(`a line of output with Cron in it\n`, 1000)
	line := []byte(`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"t1","type":"tool_result","content":"` + big + `"}]},"timestamp":"` + kgISO(kgT0) + `"}`)
	s := &claudeState{now: func() float64 { return kgT0 }, crons: map[string]cronJob{}, pending: map[string]pendingCall{"left": {}}}
	b.SetBytes(int64(len(line)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		fold(s, line)
	}
}

func BenchmarkFoldClaudeLineWas(b *testing.B) { benchFold(b, foldClaudeLineWas) }
func BenchmarkFoldClaudeLine(b *testing.B)    { benchFold(b, foldClaudeLine) }
