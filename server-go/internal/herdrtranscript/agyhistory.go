package herdrtranscript

// The steps of an Antigravity (agy) conversation that its transcript
// lacks: agy-history.ts in Go.
//
// agy writes brain/<id>/.system_generated/logs/transcript.jsonl only for
// the steps it takes while it has the transcript open: a conversation begun
// elsewhere (the Antigravity app) and then resumed in a herdr pane has a
// transcript that starts at the resume, or none until the first new step.
// The whole conversation is in <app data>/conversations/<id>.db, a steps
// table of protobuf rows, read here into the transcript's own line shape:
//
//	step_type 14  USER_INPUT        19.2 the user's text
//	step_type 15  PLANNER_RESPONSE  20.1 text, 20.3 thinking, 20.7 calls (.2 name, .3 JSON args)
//	step_type 132 GENERIC           140.2.1 a call's result
//	step_type 17  ERROR_MESSAGE     24.3.1 the error
//
// Every step keeps its time in 5.1 (seconds, nanos). Other step types are
// left out, as the parser leaves them out of the file.

import (
	"bytes"
	"context"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodepath"
	"github.com/yetone/alma/server-go/internal/store"
)

// PbFields is pbFields' answer: one message's fields, by number, in the
// order first seen, each value a float64 (varint) or []byte
// (length-delimited). A nil *PbFields is null: not a message.
type PbFields struct {
	Order []float64
	Vals  map[float64][]any
}

func (m *PbFields) first(f float64) any {
	if m == nil {
		return nil
	}
	if l := m.Vals[f]; len(l) > 0 {
		return l[0]
	}
	return nil
}

// ParsePbFields is pbFields: b read as a protobuf message, its numbers
// added as the TypeScript adds them (doubles, so a varint past 2^53 rounds
// alike); nil when b is not one. Fixed 32- and 64-bit fields are skipped.
func ParsePbFields(b []byte) *PbFields {
	out := &PbFields{Vals: map[float64][]any{}}
	i := 0
	varint := func() (float64, bool) {
		r, mul := 0.0, 1.0
		for n := 0; n < 10; n++ {
			if i >= len(b) {
				return 0, false
			}
			c := b[i]
			i++
			r += float64(c&0x7f) * mul
			if c < 0x80 {
				return r, true
			}
			mul *= 128
		}
		return 0, false
	}
	for i < len(b) {
		key, ok := varint()
		if !ok {
			return nil
		}
		field := math.Floor(key / 8)
		wire := math.Mod(key, 8)
		if field == 0 {
			return nil
		}
		var v any
		switch wire {
		case 0:
			n, ok := varint()
			if !ok {
				return nil
			}
			v = n
		case 1, 5:
			size := 4
			if wire == 1 {
				size = 8
			}
			if i+size > len(b) {
				return nil
			}
			i += size
			continue
		case 2:
			n, ok := varint()
			if !ok || float64(i)+n > float64(len(b)) {
				return nil
			}
			v = b[i : i+int(n)]
			i += int(n)
		default:
			return nil
		}
		if _, seen := out.Vals[field]; !seen {
			out.Order = append(out.Order, field)
		}
		out.Vals[field] = append(out.Vals[field], v)
	}
	return out
}

// pbMessage is the message at path (field numbers, the first of each), or nil.
func pbMessage(fields *PbFields, path ...float64) *PbFields {
	at := fields
	for _, f := range path {
		v, ok := at.first(f).([]byte)
		if !ok {
			return nil
		}
		at = ParsePbFields(v)
	}
	return at
}

func pbText(fields *PbFields, f float64) string {
	if v, ok := fields.first(f).([]byte); ok {
		return decode(v)
	}
	return ""
}

var reAgyFrac = lazyre.New(`\.\d+Z$`)

// agyStepTime is stepTime: the step's time as the transcript writes it
// (2026-11-25T10:02:20Z), undefined when it has none; err when Node's
// toISOString throws.
func agyStepTime(fields *PbFields) (any, error) {
	secs, ok := pbMessage(fields, 5, 1).first(1).(float64)
	if !ok || secs == 0 {
		return undef, nil
	}
	s, err := jsISOString(secs * 1000)
	if err != nil {
		return nil, err
	}
	return reAgyFrac.ReplaceAllString(s, "Z"), nil
}

// AgyHistoryStep is agyHistoryStep: one steps row as a transcript line,
// nil for a step the chat doesn't show; err where the TypeScript throws (a
// time past what a Date holds), which leaves the whole conversation unread.
func AgyHistoryStep(index, typ float64, payload []byte) (*jsonx.Object, error) {
	fields := ParsePbFields(payload)
	if fields == nil {
		return nil, nil
	}
	created, err := agyStepTime(fields)
	if err != nil {
		return nil, err
	}
	base := func(kv ...any) *jsonx.Object {
		return obj(append([]any{"step_index", index, "status", "DONE", "created_at", created}, kv...)...)
	}
	switch typ {
	case 14:
		input := pbMessage(fields, 19)
		content := pbText(input, 2)
		if content == "" {
			content = pbText(pbMessage(input, 3), 1)
		}
		if content == "" {
			return nil, nil
		}
		return base("source", "USER_EXPLICIT", "type", "USER_INPUT", "content", content), nil
	case 15:
		res := pbMessage(fields, 20)
		if res == nil {
			return nil, nil
		}
		step := base("source", "MODEL", "type", "PLANNER_RESPONSE")
		content := pbText(res, 1)
		if content == "" {
			content = pbText(res, 8)
		}
		if content != "" {
			step.Set("content", content)
		}
		if thinking := pbText(res, 3); thinking != "" {
			step.Set("thinking", thinking)
		}
		calls := []any{}
		for _, raw := range res.Vals[7] {
			b, ok := raw.([]byte)
			if !ok {
				continue
			}
			call := ParsePbFields(b)
			name := pbText(call, 2)
			if name == "" {
				continue
			}
			// The transcript writes each argument as JSON text; so does this.
			args := jsonx.NewObject()
			text := pbText(call, 3)
			if text == "" {
				text = "{}"
			}
			if parsed, err := jsonx.Parse([]byte(text)); err == nil {
				if o, ok := parsed.(*jsonx.Object); ok && o != nil {
					for _, k := range o.Keys() {
						if k == "__proto__" {
							continue // a string set on __proto__ is dropped
						}
						args.Set(k, jsonx.MarshalString(o.Val(k)))
					}
				}
			}
			calls = append(calls, obj("name", name, "args", args))
		}
		if len(calls) > 0 {
			step.Set("tool_calls", calls)
		}
		return step, nil
	case 132:
		return base("source", "MODEL", "type", "GENERIC", "content", pbText(pbMessage(fields, 140, 2), 1)), nil
	case 17:
		e := pbText(pbMessage(fields, 24, 3), 1)
		if e == "" {
			return nil, nil
		}
		step := base("source", "SYSTEM", "type", "ERROR_MESSAGE", "error", e)
		step.Set("status", "ERROR")
		return step, nil
	}
	return nil, nil
}

// AgyDbOf is agyDbOf: the conversation database next to an agy transcript
// (<root>/brain/<id>/.system_generated/logs/transcript.jsonl).
func AgyDbOf(transcript string) string {
	logs := hostDirname(transcript)
	id := nodeBasename(hostDirname(hostDirname(logs)), runtime.GOOS == "windows")
	root := hostDirname(hostDirname(hostDirname(hostDirname(logs))))
	return filepath.Join(root, "conversations", id+".db")
}

// hostDirname is path.dirname: posix's exactly; on Windows filepath.Dir,
// which agrees for the absolute paths transcripts have.
func hostDirname(p string) string {
	if runtime.GOOS == "windows" {
		return filepath.Dir(p)
	}
	return posixDirname(p)
}

// posixDirname is path.posix.dirname.
func posixDirname(p string) string {
	if p == "" {
		return "."
	}
	abs := p[0] == '/'
	end := -1
	matched := true
	for i := len(p) - 1; i >= 1; i-- {
		if p[i] == '/' {
			if !matched {
				end = i
				break
			}
		} else {
			matched = false
		}
	}
	if end == -1 {
		if abs {
			return "/"
		}
		return "."
	}
	if abs && end == 1 {
		return "//"
	}
	return p[:end]
}

type agyCached struct {
	key   string
	lines []byte
}

var (
	agyMu    sync.Mutex
	agyCache jsMapCache[agyCached]
)

// colNumber is Number(column) for a value better-sqlite3 gives.
func colNumber(v any) float64 {
	switch x := v.(type) {
	case nil:
		return 0
	case int64:
		return float64(x)
	case float64:
		return x
	case string:
		return jsonx.StringToNumber(x)
	case []byte:
		return jsonx.StringToNumber(decode(x)) // a Buffer's primitive is its text
	}
	return math.NaN()
}

// AgyHistoryLines is agyHistoryLines: the conversation's steps before step
// before (math.Inf(1) for all), as transcript lines (one JSON object a
// line), read from its database; empty when there is none. Read again
// only when the database changes.
func AgyHistoryLines(db string, before float64) []byte {
	fi, err := os.Stat(db)
	if err != nil {
		return []byte{}
	}
	wal := 0.0
	if wf, err := os.Stat(db + "-wal"); err == nil {
		wal = mtimeMs(wf)
	}
	key := jsonx.FormatNumber(mtimeMs(fi)) + ":" + strconv.FormatInt(fi.Size(), 10) + ":" + jsonx.FormatNumber(wal) + ":" + jsonx.FormatNumber(before)
	agyMu.Lock()
	defer agyMu.Unlock()
	if had, ok := agyCache.get(db); ok && had.key == key {
		return had.lines
	}
	lines := agyReadSteps(db, before)
	agyCache.set(db, agyCached{key: key, lines: lines})
	agyCache.trimTo(32)
	return lines
}

func agyReadSteps(db string, before float64) []byte {
	sdb, err := store.OpenReadOnly(db)
	if err != nil {
		return []byte{}
	}
	defer sdb.Close()
	limit := before
	if math.IsInf(before, 0) || math.IsNaN(before) {
		limit = 9007199254740991 // Number.MAX_SAFE_INTEGER
	}
	// typeof tells a zero-length blob (a Buffer to Node) from NULL.
	rows, err := sdb.QueryContext(context.Background(), "SELECT idx, step_type AS type, step_payload AS payload, typeof(step_payload) AS kind FROM steps WHERE idx < ? ORDER BY idx", limit)
	if err != nil {
		return []byte{}
	}
	type row struct {
		idx, typ any
		payload  []byte
		blob     bool
	}
	var all []row
	for rows.Next() {
		var r row
		var payload any
		var kind string
		if err := rows.Scan(&r.idx, &r.typ, &payload, &kind); err != nil {
			rows.Close()
			return []byte{}
		}
		if kind == "blob" {
			r.blob = true
			r.payload, _ = payload.([]byte)
			if r.payload == nil {
				r.payload = []byte{}
			}
		}
		all = append(all, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return []byte{}
	}
	var out []string
	for _, r := range all {
		if !r.blob {
			continue
		}
		step, err := AgyHistoryStep(colNumber(r.idx), colNumber(r.typ), r.payload)
		if err != nil {
			return []byte{}
		}
		if step != nil {
			out = append(out, jsonx.MarshalString(step))
		}
	}
	if len(out) == 0 {
		return []byte{}
	}
	return []byte(strings.Join(out, "\n") + "\n")
}

// AgyCopiesDir is where copies of agy conversations with no transcript of
// their own are written.
func AgyCopiesDir() string { return filepath.Join(nodeTmpdir(), "alma-agy-history") }

// IsAgyHistoryCopy is isAgyHistoryCopy: whether transcript is such a copy,
// not agy's own file.
func IsAgyHistoryCopy(transcript string) bool {
	return strings.HasPrefix(nodepath.Resolve(transcript), nodepath.Resolve(AgyCopiesDir())+string(filepath.Separator))
}

var reAgyID = lazyre.New(`(?i)^[0-9a-f-]{36}$`)

// AgyHistoryCopy is agyHistoryCopy: for a conversation agy has written no
// transcript for yet, a transcript-shaped copy of its steps from its
// database, laid out as agy's own; ok=false when no app data folder has
// the conversation (the first that has its database decides). Written
// again when the steps change.
func AgyHistoryCopy(id string, roots []string, dir string) (string, bool) {
	if !reAgyID.MatchString(id) {
		return "", false
	}
	lower := strings.ToLower(id)
	for _, root := range roots {
		db := filepath.Join(root, "conversations", lower+".db")
		if !exists(db) {
			continue
		}
		lines := AgyHistoryLines(db, math.Inf(1))
		if len(lines) == 0 {
			return "", false
		}
		file := filepath.Join(dir, "brain", lower, ".system_generated", "logs", "transcript.jsonl")
		if had, err := os.ReadFile(file); err == nil && bytes.Equal(had, lines) {
			return file, true
		}
		if err := os.MkdirAll(filepath.Dir(file), 0o777); err != nil {
			return "", false
		}
		tmp := file + "." + strconv.Itoa(os.Getpid()) + ".tmp"
		if err := os.WriteFile(tmp, lines, 0o666); err != nil {
			return "", false
		}
		if err := os.Rename(tmp, file); err != nil {
			return "", false
		}
		return file, true
	}
	return "", false
}
