package agents

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A command that says more than maxBuffer isn't believed: os/exec must come
// through capBuffer's Write (postmortem 750).
func TestProbeOverflow(t *testing.T) {
	if os.Getenv("PROBE_SAYS_TOO_MUCH") == "1" {
		os.Stdout.WriteString(strings.Repeat("x", maxBuffer+1))
		os.Exit(0)
	}
	t.Setenv("PROBE_SAYS_TOO_MUCH", "1")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if out, ok, sure := probe(context.Background(), self, []string{"-test.run=^TestProbeOverflow$"}, 20*time.Second); ok || sure || out != nil {
		t.Fatalf("%d bytes, ok %v, sure %v", len(out), ok, sure)
	}
	b := &capBuffer{}
	c := exec.Command(self, "-test.run=^TestProbeOverflow$")
	c.Stdout = b
	if c.Run(); !b.over || b.buf.Len() > maxBuffer {
		t.Fatalf("over %v with %d bytes", b.over, b.buf.Len())
	}
}
