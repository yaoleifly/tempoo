package herdrtranscript

// keep-going.ts's agy part: an agy (Antigravity CLI) chat's cron jobs. Its
// schedule tool starts one as a background task, and its transcript notes
// it (Task Description: Cron: <expr>, Prompt: <text>), each round
// (sender=<task> … (iteration N)), and its end: a manage_task kill
// (Task "<task>" cancelled.), its last round (Cron schedule completed …),
// or agy restarted (a notice on the next turn). A kill from agy's /tasks
// view and a quit write nothing, so the task panel on agy's screen
// (● [08:51:36] cron (daily at 09:00) running) says which of them still
// run (AgyScreenCrons).

import (
	"bytes"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// AgyCron is an agy cron job its transcript has started and not seen end.
type AgyCron struct {
	// Task is agy's task id, <conversation>/task-N.
	Task   string
	Cron   string
	Prompt string
	// At it was started; Runs so far, the Last one's time (ms).
	At   float64
	Runs float64
	Last *float64
}

type agyState struct {
	now   func() float64
	crons map[string]*AgyCron
}

var (
	agyMarks     = [][]byte{[]byte("Task Description: Cron:"), []byte(" cancelled."), []byte("sender=")}
	agyStarted   = lazyre.New(`task id: (\S+)\s*\nTask Description: Cron: (.+?), Prompt: ([\s\S]*?)(?:\nTask logs are available at:|$)`)
	agyCancelled = lazyre.New(`(?m)^Task "([^"]+)" cancelled\.`)
	agyMessage   = lazyre.New(`\[Message\] timestamp=(\S+) sender=(\S+) [^\n]*?content=([^\n]*)`)
	agyRound     = lazyre.New(`\(iteration (\d+)\)\s*$`)
	agyTaskRow   = lazyre.New(`^[●○◉◌•]\s*\[\d{1,2}:\d{2}(:\d{2})?\]\s`)
	agyCronRow   = lazyre.New(`\]\s+cron\b`)
	agyRowEnded  = lazyre.New(`\b(completed|cancell?ed|failed|killed|stopped)\s*$`)
	agyTasks     = lazyre.New(`\b(\d+) task\(s\)`)
	agyFrame     = strings.NewReplacer("│", "", "┃", "", "║", "")
)

const agyRestarted = "[Notice] All your subagents and background tasks have been stopped"

func agyWants(b []byte) bool {
	for _, m := range agyMarks {
		if bytes.Contains(b, m) {
			return true
		}
	}
	return false
}

// foldAgyLine folds one agy transcript.jsonl line into its cron jobs.
func foldAgyLine(s *agyState, raw []byte) {
	var line struct {
		Type      any `json:"type"`
		CreatedAt any `json:"created_at"`
		Content   any `json:"content"`
	}
	if json.Unmarshal(raw, &line) != nil {
		return
	}
	content, _ := line.Content.(string)
	if content == "" {
		return
	}
	at := s.now()
	if c, ok := line.CreatedAt.(string); ok {
		if t, ok := parseISODate(c); ok {
			at = t
		}
	}
	switch line.Type {
	case "GENERIC":
		if m := agyStarted.FindStringSubmatch(content); m != nil {
			s.crons[m[1]] = &AgyCron{Task: m[1], Cron: strings.TrimSpace(m[2]), Prompt: strings.TrimSpace(m[3]), At: at}
			return
		}
		if m := agyCancelled.FindStringSubmatch(content); m != nil {
			delete(s.crons, m[1])
		}
	case "SYSTEM_MESSAGE":
		if strings.Contains(content, agyRestarted) {
			s.crons = map[string]*AgyCron{}
			return
		}
		for _, m := range agyMessage.FindAllStringSubmatch(content, -1) {
			job := s.crons[m[2]]
			if job == nil {
				continue
			}
			if strings.HasPrefix(m[3], "Cron schedule completed") {
				delete(s.crons, m[2])
				continue
			}
			r := agyRound.FindStringSubmatch(m[3])
			if r == nil {
				continue
			}
			n, _ := strconv.ParseFloat(r[1], 64)
			job.Runs = n
			last := at
			if t, ok := parseISODate(m[1]); ok {
				last = t
			}
			job.Last = &last
		}
	}
}

// list is the jobs oldest first, copied.
func (s *agyState) list() []AgyCron {
	out := make([]AgyCron, 0, len(s.crons))
	for _, c := range s.crons {
		out = append(out, *c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].At != out[j].At {
			return out[i].At < out[j].At
		}
		return out[i].Task < out[j].Task
	})
	return out
}

// AgyTaskRow is whether line, of an agy screen, is one of its task panel.
func AgyTaskRow(line string) bool {
	return agyTaskRow.MatchString(strings.TrimSpace(agyFrame.Replace(line)))
}

// AgyScreenCrons is agyScreenCrons: how many cron jobs agy's task panel
// shows running; ok false when the screen can't tell (no footer, or more
// tasks than rows shown).
func AgyScreenCrons(screen string) (n int, ok bool) {
	rows, crons, tasks := 0, 0, -1
	footer := false
	for _, raw := range strings.Split(screen, "\n") {
		t := strings.TrimSpace(agyFrame.Replace(raw))
		if t == "" {
			continue
		}
		if agyTaskRow.MatchString(t) {
			rows++
			if agyCronRow.MatchString(t) && !agyRowEnded.MatchString(t) {
				crons++
			}
			continue
		}
		if strings.HasPrefix(t, "? for shortcuts") {
			footer = true
		}
		if m := agyTasks.FindStringSubmatch(t); m != nil {
			tasks, _ = strconv.Atoi(m[1])
		}
	}
	if tasks >= 0 && tasks > rows {
		return 0, false
	}
	if rows > 0 {
		return crons, true
	}
	if footer && tasks < 0 {
		return 0, true
	}
	return 0, false
}

// AgyLoop is agyLoop: an agy chat's loop. Of the cron jobs its transcript
// has running (oldest first), the newest onScreen (as many as its screen
// shows; known false: all), the one that fires next.
func AgyLoop(crons []AgyCron, onScreen int, known bool, now float64) *OngoingLoop {
	var live []AgyCron
	switch {
	case !known:
		for _, c := range crons {
			if now-c.At < CronRecurringMaxMs {
				live = append(live, c)
			}
		}
	case onScreen > 0:
		live = crons[max(0, len(crons)-onScreen):]
	}
	var pick *AgyCron
	var next *float64
	for i := range live {
		job := &live[i]
		n, ok := CronNext(job.Cron, now)
		if pick == nil || ok && (next == nil || n < *next) {
			pick = job
			next = nil
			if ok {
				next = &n
			}
		}
	}
	if pick == nil {
		return nil
	}
	cron := pick.Cron
	return &OngoingLoop{Prompt: pick.Prompt, Cron: &cron, Next: next, Runs: pick.Runs, Since: pick.At, Last: pick.Last}
}

// AgyCrons is the cron jobs an agy transcript has running, oldest first.
func (o *OngoingScan) AgyCrons(file string) []AgyCron {
	var out []AgyCron
	o.agy.scan(file, func(s *agyState) { out = s.list() })
	o.agy.trim(maxOngoingScans)
	return out
}

// AgyCronsWhole is the same, for the sleep sweep: a long transcript is
// read whole first.
func (o *OngoingScan) AgyCronsWhole(file string) []AgyCron {
	crons := o.AgyCrons(file)
	reading := o.agy.readingOf(file)
	if reading == nil {
		return crons
	}
	<-reading
	return o.AgyCrons(file)
}
