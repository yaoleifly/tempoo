package cron

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestIntervalRestart(t *testing.T) {
	ago := func(hours int) string {
		return time.UnixMilli(t0).UTC().Add(-time.Duration(hours) * time.Hour).Format(time.RFC3339)
	}
	const id = "interval"
	const period = 6 * time.Hour
	for _, tc := range []struct {
		name                            string
		created, updated, last, started string
		disabled                        bool
		want                            time.Duration
	}{
		{name: "created three hours ago", created: ago(3), updated: ago(3), want: 3 * time.Hour},
		{name: "ran two hours ago", created: ago(9), updated: ago(9), last: ago(2), want: 4 * time.Hour},
		{name: "edited an hour ago", created: ago(9), updated: ago(1), last: ago(2), want: 5 * time.Hour},
		{name: "overdue by several intervals", created: ago(60), updated: ago(60), want: 0},
		{name: "interrupted run an hour ago", created: ago(9), started: ago(1), want: 5 * time.Hour},
		{name: "clock moved back", created: ago(-1), want: period},
		{name: "disabled", created: ago(60), disabled: true},
		{name: "invalid timestamps", created: "invalid", updated: "invalid", want: period},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				job := mkObj("id", id, "name", id, "enabled", !tc.disabled,
					"scheduleType", "every", "schedule", "6h", "executionMode", "main",
					"payload", mkObj("threadId", "current-thread"), "createdAt", tc.created,
					"updatedAt", tc.updated, "lastRunAt", nil)
				if tc.last != "" {
					job.Set("lastRunAt", tc.last)
				}
				// A run by a different job must never advance this job's phase.
				runs := []any{mkObj("id", "other-run", "jobId", "other", "startedAt", ago(0), "completedAt", ago(0))}
				if tc.started != "" {
					runs = append(runs, mkObj("id", "interrupted", "jobId", id, "startedAt", tc.started))
				}
				for file, data := range map[string][]any{"jobs.json": {job}, "runs.json": runs} {
					if err := os.WriteFile(filepath.Join(dir, file), indent(data), 0600); err != nil {
						t.Fatal(err)
					}
				}
				h := newHarnessIn(t, dir)
				defer func() {
					h.s.Stop()
					close(h.s.phases) // retire the per-service phase worker before the clock bubble exits
				}()
				k := mapKey(id)
				h.do(func(*task) {
					p, live := h.s.live[k]
					_, armed := h.s.activeJobs[k]
					if live != !tc.disabled || armed != !tc.disabled {
						t.Errorf("live=%t armed=%t for disabled=%t", live, armed, tc.disabled)
					}
					if !tc.disabled && (p.intervalMs != float64(period.Milliseconds()) || p.nextTickAt != float64(t0+tc.want.Milliseconds())) {
						t.Errorf("phase = %+v, want period %s and delay %s", p, period, tc.want)
					}
				})
				// Move both clocks: the harness supplies Now, and native timers use
				// the synctest clock. Verify the actual dispatch, not just its phase.
				advance := func(d time.Duration) {
					h.advance(d.Milliseconds())
					time.Sleep(d)
					synctest.Wait()
				}
				if tc.disabled {
					advance(2 * period)
					if got := h.sentTypes(); len(got) != 0 {
						t.Errorf("disabled job sent %v", got)
					}
					return
				}
				if tc.want > 0 {
					advance(tc.want - time.Millisecond)
					if got := h.sentTypes(); len(got) != 0 {
						t.Errorf("sent %v before first tick", got)
					}
				}
				advance(time.Millisecond) // a due native timer uses the 1ms minimum
				if got := h.sentTypes(); !eqStrings(got, []string{"generate_response"}) {
					t.Fatalf("first tick sent %v, want one generation", got)
				}
				if tc.want == 0 {
					h.complete(job) // a replay cannot be hidden by the in-flight guard
					advance(time.Minute)
					rows, exists, err := readArray(filepath.Join(dir, "runs.json"))
					if !exists || err != nil {
						t.Fatalf("read run journal: exists=%t err=%v", exists, err)
					}
					var count int
					for _, row := range rows {
						if get(row, "jobId") == id {
							count++
						}
					}
					if count != 1 {
						t.Errorf("got %d persisted runs for overdue job, want one", count)
					}
				}
			})
		})
	}
}

func TestIntervalEditAndEnableStartFresh(t *testing.T) {
	h := newHarness(t)
	job := h.mustAdd(`{"name":"test","scheduleType":"every","schedule":"6h","payload":{}}`)
	id := job.Val("id")
	check := func() {
		t.Helper()
		h.do(func(*task) {
			if p := h.s.live[mapKey(id)]; p.nextTickAt != float64(h.s.nowMS()+(6*time.Hour).Milliseconds()) {
				t.Errorf("expected a full interval, got phase %+v", p)
			}
		})
	}
	check()
	h.advance(time.Hour.Milliseconds())
	if _, err := h.update(id, `{"name":"edited"}`); err != nil {
		t.Fatal(err)
	}
	check()
	h.do(func(task *task) { h.s.toggleJob(task, id, false) })
	h.advance(time.Hour.Milliseconds())
	h.do(func(task *task) { h.s.toggleJob(task, id, true) })
	check()
}

func TestIntervalFromCadenceAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var s Service
		var ticks []time.Duration
		start := time.Now()
		preCanceled := s.setIntervalFrom(1000, 6000, func(*task) {
			t.Error("interval fired after cancellation before first tick")
		})
		s.run(func(*task) { preCanceled.clear() })
		interval := s.setIntervalFrom(2000, 6000, func(*task) {
			ticks = append(ticks, time.Since(start))
		})
		time.Sleep(15 * time.Second)
		synctest.Wait()
		s.run(func(*task) { interval.clear() })
		synctest.Wait()
		time.Sleep(6 * time.Second)
		synctest.Wait()
		want := []time.Duration{2 * time.Second, 8 * time.Second, 14 * time.Second}
		if len(ticks) != len(want) {
			t.Fatalf("ticks = %v, want %v", ticks, want)
		}
		for i := range want {
			if ticks[i] != want[i] {
				t.Errorf("tick %d at %s, want %s", i, ticks[i], want[i])
			}
		}
	})
}
