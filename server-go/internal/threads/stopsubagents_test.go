package threads

import "testing"

// A client's Stop ends the conversation's subagent runs; a cron's stop of
// its own generation and other frames leave them (Discord: 周一凡).
func TestStopSubagentsOf(t *testing.T) {
	var got, told []string
	s := &Service{ctl: &Controls{StopSubagents: func(tid string) []string {
		got = append(got, tid)
		return nil
	}, UserStopped: func(tid string) { told = append(told, tid) }}}
	for _, msg := range []string{
		`{"type":"stop_generation","data":{"threadId":"t1"}}`,
		`{"type":"stop_generation","data":{"threadId":"t2","expectedCronGeneration":{"jobId":"j"}}}`,
		`{"type":"generate_response","data":{"threadId":"t3"}}`,
		`{"type":"stop_generation","data":{"threadId":"t4","goesOn":true}}`,
		`{"type":"stop_generation","data":{"threadId":""}}`,
		`{"type":"stop_generation"}`,
		`not json`,
	} {
		s.stopSubagentsOf([]byte(msg))
	}
	if len(got) != 2 || got[0] != "t1" || got[1] != "t4" {
		t.Fatalf("stopped %v", got)
	}
	// A turn stopped to make way for the next one is no stop of the work.
	if len(told) != 1 || told[0] != "t1" {
		t.Fatalf("told of %v", told)
	}
	(&Service{}).stopSubagentsOf([]byte(`{"type":"stop_generation","data":{"threadId":"t1"}}`))
}
