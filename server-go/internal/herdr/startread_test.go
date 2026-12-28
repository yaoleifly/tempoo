package herdr

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
)

// readLines is a Claude Code session of n turns: asks, answers, calls of
// every length and what they gave, files read, sends of files.
func readLines(rnd *rand.Rand, from, n int) string {
	var b strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	for i := from; i < from+n; i++ {
		id := fmt.Sprintf("%06d", i)
		switch rnd.Intn(9) {
		case 0:
			line(`{"type":"user","uuid":"u%s","message":{"role":"user","content":"ask %s, \"type\":\"tool_result\""}}`, id, id)
		case 1:
			line(`{"type":"user","uuid":"u%s","message":{"role":"user","content":[{"type":"text","text":"ask %s"}]}}`, id, id)
		case 2:
			line(`{"type":"attachment","uuid":"q%s","attachment":{"type":"queued_command","prompt":"also %s"}}`, id, id)
		case 3:
			line(`{"type":"assistant","uuid":"a%s","message":{"role":"assistant","content":[{"type":"text","text":"send \"user\" %s"}]}}`, id, id)
		case 4:
			line(`{"type":"assistant","uuid":"a%s","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_%s","name":"Bash","input":{"command":"cd /x && alma send file /out/%s.pdf"}}]}}`, id, id, id)
			if rnd.Intn(4) > 0 {
				line(`{"type":"assistant","uuid":"b%s","message":{"role":"assistant","content":[{"type":"text","text":"on its way"}]}}`, id)
				line(`{"type":"user","uuid":"r%s","message":{"role":"user","content":[{"tool_use_id":"toolu_%s","type":"tool_result","content":%s,"is_error":%v}]}}`, id, id,
					[]string{`"Sent"`, `"done\n✅ Sent /said/` + id + `.pdf to the user: it shows in their Alma chat as a file they can open.\nexit 0"`}[rnd.Intn(2)], rnd.Intn(3) == 0)
			}
		case 5:
			line(`{"type":"assistant","uuid":"a%s","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_%s","name":"Read","input":{"file_path":"/x"}},{"type":"tool_use","id":"toolu_%sb","name":"Bash","input":{"command":"grep send x"}}]}}`, id, id, id)
			line(`{"type":"user","uuid":"r%s","message":{"role":"user","content":[{"tool_use_id":"toolu_%s","type":"tool_result","content":"%s"}]},"toolUseResult":{"type":"text","file":{"content":"alma send file /no/%s"}}}`, id, id, strings.Repeat("send ", rnd.Intn(4000)), id)
		case 6:
			line(`{"type":"user","uuid":"r%s","message":{"role":"user","content":[{"tool_use_id":"none","type":"tool_result","content":[{"type":"text","text":"x"}]},{"type":"text","text":"beside %s"}]}}`, id, id)
		case 7:
			line(`{"type":"user","isMeta":true,"uuid":"m%s","message":{"role":"user","content":"meta"}}`, id)
		default:
			b.WriteString("\n{not json \"user\"\n")
		}
	}
	return b.String()
}

// TestStartReadsMatchFullParse: the rail's marks and the files sent, read by
// parsing only the lines that may tell, are those of every line parsed, over
// a session that grows between reads and has a line longer than a read.
func TestStartReadsMatchFullParse(t *testing.T) {
	file := filepath.Join(t.TempDir(), "s.jsonl")
	tr := &herdrtranscript.Transcript{Path: file, Format: herdrtranscript.Claude}
	full := func() (turns []ChatTurn, sent map[string]bool) {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		whole := raw[:strings.LastIndexByte(string(raw), '\n')+1]
		sent = map[string]bool{}
		items, err := tr.Parse(whole, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if it.Kind == "user" {
				turns = append(turns, clipTurn(it.ID, it.Text, it.Queued))
			}
			if it.Tool != nil && it.Tool.Done() {
				for _, line := range strings.Split(it.Tool.Result(), "\n") {
					if p := herdrtranscript.SentLine(line); p != "" {
						sent[p] = true
					}
				}
			}
			if it.Tool != nil && it.Tool.Done() && !it.Tool.IsError() && it.Tool.Name() == "Bash" {
				for _, f := range SentFiles(it.Tool.Command()) {
					sent[f] = true
				}
			}
		}
		return turns, sent
	}
	rnd := rand.New(rand.NewSource(7))
	x, s := &TurnIndexes{}, &Service{}
	body := ""
	for round, n := range []int{400, 1, 60, 300} {
		add := readLines(rnd, round*1000, n)
		if round == 2 {
			add += `{"type":"user","uuid":"long","message":{"role":"user","content":"` + strings.Repeat("y", rewindChunk*2) + `"}}` + "\n"
		}
		body += add
		// Read with its last line half written, then whole.
		for _, now := range []string{body[:len(body)-5], body} {
			if err := os.WriteFile(file, []byte(now), 0o600); err != nil {
				t.Fatal(err)
			}
			wantTurns, wantSent := full()
			turns, err := x.ChatTurns(tr)
			if err != nil || !reflect.DeepEqual(turns, wantTurns) {
				t.Fatalf("round %d: %d marks (%v), want %d", round, len(turns), err, len(wantTurns))
			}
			sent, err := s.sentIn(tr)
			if err != nil || !reflect.DeepEqual(sent, wantSent) {
				t.Fatalf("round %d: sent %v (%v), want %v", round, sent, err, wantSent)
			}
			if round == 0 && (len(turns) < 100 || len(sent) < 10) {
				t.Fatalf("%d marks and %d files: too few to tell", len(turns), len(sent))
			}
		}
	}
	// Written anew, shorter: from the start again.
	os.WriteFile(file, []byte(readLines(rnd, 90_000, 50)), 0o600)
	wantTurns, wantSent := full()
	if turns, err := x.ChatTurns(tr); err != nil || !reflect.DeepEqual(turns, wantTurns) {
		t.Fatalf("written anew: %v (%v)", turns, err)
	}
	if sent, err := s.sentIn(tr); err != nil || !reflect.DeepEqual(sent, wantSent) {
		t.Fatalf("written anew: sent %v (%v), want %v", sent, err, wantSent)
	}
}
