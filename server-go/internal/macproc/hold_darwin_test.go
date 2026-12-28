package macproc

import (
	"os"
	"sync"
	"testing"
)

// Looks at once share the room the kernel answers into (postmortem/546):
// each still sees every process, this one among them, with its parent.
func TestLooksAtOnce(t *testing.T) {
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 5 {
				n, me := 0, Proc{}
				if !Each(func(p Proc) {
					n++
					if p.PID == os.Getpid() {
						me = p
					}
				}) {
					t.Error("the processes can't be read")
					return
				}
				if n < 10 || me.PPID != os.Getppid() || me.Start == 0 || me.Zombie {
					t.Errorf("%d processes, this one %+v", n, me)
				}
			}
		})
	}
	wg.Wait()
}
